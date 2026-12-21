package executor

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

type claudeFastModeCapture struct {
	body    []byte
	headers http.Header
}

func newClaudeFastModeServer(t *testing.T, model string, capture *claudeFastModeCapture) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capture.body, _ = io.ReadAll(r.Body)
		capture.headers = r.Header.Clone()
		if ojson.GetBytes(capture.body, "stream").Bool() {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, strings.Join([]string{
				`event: message_start` + "\n" + `data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"` + model + `","content":[],"stop_reason":null,"usage":{"input_tokens":1,"output_tokens":0}}}`,
				`event: content_block_start` + "\n" + `data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
				`event: content_block_delta` + "\n" + `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
				`event: content_block_stop` + "\n" + `data: {"type":"content_block_stop","index":0}`,
				`event: message_delta` + "\n" + `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`,
				`event: message_stop` + "\n" + `data: {"type":"message_stop"}`,
			}, "\n\n")+"\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","model":"` + model + `","role":"assistant","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":1,"output_tokens":1}}`))
	}))
}

func runClaudeFastModeRequest(t *testing.T, model string, payload []byte, from sdktranslator.Format, stream bool) claudeFastModeCapture {
	t.Helper()
	var capture claudeFastModeCapture
	server := newClaudeFastModeServer(t, model, &capture)
	defer server.Close()
	auth := &cliproxyauth.Auth{ID: "fast-" + model, Metadata: claudeOAuthTestMetadata(), Attributes: map[string]string{
		"api_key": "sk-ant-oat-fast-mode-test", "base_url": server.URL,
	}}
	executor := NewClaudeExecutor(&config.Config{})
	req := cliproxyexecutor.Request{Model: model, Payload: payload}
	opts := cliproxyexecutor.Options{SourceFormat: from, Stream: stream}
	if stream {
		result, err := executor.ExecuteStream(context.Background(), auth, req, opts)
		if err != nil {
			t.Fatalf("ExecuteStream: %v", err)
		}
		for chunk := range result.Chunks {
			if chunk.Err != nil {
				t.Fatalf("stream chunk: %v", chunk.Err)
			}
		}
	} else if _, err := executor.Execute(context.Background(), auth, req, opts); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	return capture
}

// Codex sends service_tier "priority" when its fast toggle is on; the Responses
// translator turns it into speed "fast". Opus 5.6 and Sonnet 5.6 have no
// first-party fast mode, so both the field and the beta must be dropped, while
// Opus 5.5 keeps them.
func TestClaudeExecutor_ResponsesPriorityFastModeByModel(t *testing.T) {
	for _, tc := range []struct {
		model    string
		wantFast bool
	}{
		{model: "claude-opus-5-6"},
		{model: "claude-opus-5-6[1m]"},
		{model: "claude-sonnet-5-6"},
		{model: "claude-opus-5-5", wantFast: true},
	} {
		for _, stream := range []bool{false, true} {
			name := tc.model + "/execute"
			if stream {
				name = tc.model + "/stream"
			}
			t.Run(name, func(t *testing.T) {
				payload := []byte(`{"model":"` + tc.model + `","service_tier":"priority","input":[{"role":"user","content":[{"type":"input_text","text":"hi"}]}]}`)
				capture := runClaudeFastModeRequest(t, tc.model, payload, sdktranslator.FormatOpenAIResponse, stream)
				gotSpeed := ojson.GetBytes(capture.body, "speed").String()
				gotBeta := strings.Contains(capture.headers.Get("Anthropic-Beta"), claudeFastModeBeta)
				if tc.wantFast {
					if gotSpeed != "fast" || !gotBeta {
						t.Fatalf("speed = %q, fast beta = %v; want fast with beta (betas %s)", gotSpeed, gotBeta, capture.headers.Get("Anthropic-Beta"))
					}
					return
				}
				if ojson.GetBytes(capture.body, "speed").Exists() {
					t.Fatalf("speed was forwarded: %s", capture.body)
				}
				if gotBeta {
					t.Fatalf("fast-mode beta was forwarded: %s", capture.headers.Get("Anthropic-Beta"))
				}
			})
		}
	}
}

func TestClaudeExecutor_NativeSpeedFastDroppedForClaude56(t *testing.T) {
	for _, model := range []string{"claude-opus-5-6", "claude-sonnet-5-6-20261210"} {
		payload := []byte(`{"model":"` + model + `","speed":"fast","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`)
		capture := runClaudeFastModeRequest(t, model, payload, sdktranslator.FormatClaude, false)
		if ojson.GetBytes(capture.body, "speed").Exists() {
			t.Fatalf("%s: speed was forwarded: %s", model, capture.body)
		}
		if strings.Contains(capture.headers.Get("Anthropic-Beta"), claudeFastModeBeta) {
			t.Fatalf("%s: fast-mode beta was forwarded: %s", model, capture.headers.Get("Anthropic-Beta"))
		}
	}
}

// A caller that declares fast-mode in Anthropic-Beta loses it on 5.6 in every
// fingerprint mode; Opus 5.5 keeps it.
func TestApplyClaudeHeaders_CallerFastModeBetaByModel(t *testing.T) {
	auth := &cliproxyauth.Auth{ID: "fast-header", Metadata: map[string]any{"access_token": "sk-ant-oat-fast-header"}}
	for _, tc := range []struct {
		model    string
		wantFast bool
	}{
		{model: "claude-opus-5-6"},
		{model: "claude-sonnet-5-6[1m]"},
		{model: "claude-opus-5-5", wantFast: true},
	} {
		for _, confirmed := range []bool{false, true} {
			body := []byte(`{"model":"` + tc.model + `","speed":"fast","messages":[{"role":"user","content":"hi"}]}`)
			if !tc.wantFast {
				body = []byte(`{"model":"` + tc.model + `","messages":[{"role":"user","content":"hi"}]}`)
			}
			incoming := http.Header{}
			incoming.Set("Anthropic-Beta", claudeFastModeBeta)
			req, err := http.NewRequest(http.MethodPost, "https://api.anthropic.com/v1/messages", bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			if errApply := applyClaudeHeaders(req, auth, "sk-ant-oat-fast-header", false, nil, body, &config.Config{}, incoming, confirmed); errApply != nil {
				t.Fatalf("applyClaudeHeaders: %v", errApply)
			}
			got := strings.Contains(req.Header.Get("Anthropic-Beta"), claudeFastModeBeta)
			if got != tc.wantFast {
				t.Fatalf("%s confirmed=%v: fast-mode beta = %v, want %v (betas %s)", tc.model, confirmed, got, tc.wantFast, req.Header.Get("Anthropic-Beta"))
			}
		}
	}
	if claudeRequestUsesFastMode([]byte(`{"model":"claude-opus-5-6","speed":"fast"}`), map[string]bool{claudeFastModeBeta: true}) {
		t.Fatal("claudeRequestUsesFastMode reported fast mode for claude-opus-5-6")
	}
	if !claudeRequestUsesFastMode([]byte(`{"model":"claude-opus-5-5","speed":"fast"}`), nil) {
		t.Fatal("claudeRequestUsesFastMode lost fast mode for claude-opus-5-5")
	}
}
