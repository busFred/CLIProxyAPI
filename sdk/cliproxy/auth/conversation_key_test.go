package auth

import (
	"context"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	executor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

const (
	convUser      = `{"role":"user","content":[{"type":"text","text":"Fix the bug in main.go","cache_control":{"type":"ephemeral"}}]}`
	convAssistant = `{"role":"assistant","content":[{"type":"text","text":"Looking at main.go."},{"type":"tool_use","id":"toolu_1","name":"Read","input":{"path":"main.go"}}]}`
	convToolTurn  = `{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"package main"}]}`
	convReply     = `{"role":"assistant","content":[{"type":"text","text":"Done."}]}`
)

func conversationBody(messages ...string) []byte {
	return []byte(`{"model":"claude-opus-5-6","system":[{"type":"text","text":"sys"}],"messages":[` + strings.Join(messages, ",") + `]}`)
}

func conversationKeyFor(t *testing.T, payload []byte) string {
	t.Helper()
	_, key := requestSchedulerHints(payload, true)
	return key
}

func TestConversationKeyStableAsTurnsAreAdded(t *testing.T) {
	first := conversationKeyFor(t, conversationBody(convUser, convAssistant))
	if len(first) != 32 || strings.Trim(first, "0123456789abcdef") != "" {
		t.Fatalf("key %q is not 32 hex chars", first)
	}
	grown := conversationKeyFor(t, conversationBody(convUser, convAssistant, convToolTurn, convReply))
	pending := conversationKeyFor(t, conversationBody(convUser, convAssistant, convToolTurn))
	if grown != first || pending != first {
		t.Fatalf("key changed as turns were added: %q, %q, %q", first, pending, grown)
	}
	// A fork that copied the history (another session ID, other system prompt) shares the key.
	fork := []byte(`{"model":"claude-sonnet-5-6","metadata":{"user_id":"session-b"},"system":"other","messages":[` + convUser + "," + convAssistant + `]}`)
	if got := conversationKeyFor(t, fork); got != first {
		t.Fatalf("fork key %q, want %q", got, first)
	}
}

func TestConversationKeyIgnoresCacheControl(t *testing.T) {
	want := conversationKeyFor(t, conversationBody(convUser, convAssistant))
	variants := map[string][]string{
		"removed": {`{"role":"user","content":[{"type":"text","text":"Fix the bug in main.go"}]}`, convAssistant},
		"changed": {`{"role":"user","content":[{"type":"text","text":"Fix the bug in main.go","cache_control":{"type":"ephemeral","ttl":"1h"}}]}`, convAssistant},
		"moved to assistant": {
			`{"role":"user","content":[{"type":"text","text":"Fix the bug in main.go"}]}`,
			`{"role":"assistant","content":[{"type":"text","text":"Looking at main.go."},{"type":"tool_use","id":"toolu_1","name":"Read","input":{"path":"main.go"},"cache_control":{"type":"ephemeral"}}]}`,
		},
		"first key and whitespace": {
			`{ "role" : "user", "content" : [ { "cache_control" : { "type" : "ephemeral" } , "type":"text","text":"Fix the bug in main.go" } ] }`,
			convAssistant,
		},
		"message level": {`{"role":"user","cache_control":{"type":"ephemeral"},"content":[{"type":"text","text":"Fix the bug in main.go"}]}`, convAssistant},
	}
	for name, messages := range variants {
		if got := conversationKeyFor(t, conversationBody(messages...)); got != want {
			t.Errorf("%s: key %q, want %q", name, got, want)
		}
	}
}

func TestConversationKeyDiffersForAnotherStart(t *testing.T) {
	base := conversationKeyFor(t, conversationBody(convUser, convAssistant))
	otherPrompt := conversationKeyFor(t, conversationBody(`{"role":"user","content":[{"type":"text","text":"Fix the bug in util.go"}]}`, convAssistant))
	otherAnswer := conversationKeyFor(t, conversationBody(convUser, `{"role":"assistant","content":[{"type":"text","text":"Looking at util.go."}]}`))
	if otherPrompt == base || otherAnswer == base || otherPrompt == otherAnswer {
		t.Fatalf("keys collide: base %q, other prompt %q, other answer %q", base, otherPrompt, otherAnswer)
	}
}

func TestConversationKeyAbsent(t *testing.T) {
	tests := map[string]string{
		"no assistant yet": string(conversationBody(convUser)),
		"no messages":      `{"model":"claude-opus-5-6","prompt":"hi"}`,
		"responses body":   `{"model":"gpt-5","input":[{"role":"user","content":"hi"}]}`,
		"invalid json":     `{"messages":[` + convUser + "," + convAssistant,
		"empty":            ``,
	}
	for name, payload := range tests {
		if got := conversationKeyFor(t, []byte(payload)); got != "" {
			t.Errorf("%s: key %q, want none", name, got)
		}
	}
	if _, got := requestSchedulerHints(conversationBody(convUser, convAssistant), false); got != "" {
		t.Errorf("key %q computed although not requested", got)
	}
}

func TestConversationKeyReachesSchedulerOptions(t *testing.T) {
	payload := conversationBody(convUser, convAssistant)
	want := conversationKeyFor(t, payload)
	original := map[string]any{"other": "value", executor.ConversationKeyMetadataKey: "injected"}
	opts := withRequestSchedulerMetadata(executor.Request{Payload: payload}, executor.Options{Metadata: original, SourceFormat: sdktranslator.FormatClaude})
	got := schedulerOptions(opts)
	if got.Metadata[executor.ConversationKeyMetadataKey] != want || got.Metadata["other"] != "value" {
		t.Fatalf("metadata: %#v", got.Metadata)
	}
	if original[executor.ConversationKeyMetadataKey] != "injected" {
		t.Fatal("caller metadata mutated")
	}

	// No assistant message yet: an incoming value is dropped, as cache_ttl does.
	opts = withRequestSchedulerMetadata(executor.Request{Payload: conversationBody(convUser)}, executor.Options{Metadata: original, SourceFormat: sdktranslator.FormatClaude})
	if _, ok := opts.Metadata[executor.ConversationKeyMetadataKey]; ok {
		t.Fatalf("stale key kept: %#v", opts.Metadata)
	}
	// Another inbound schema never yields the key.
	opts = withRequestSchedulerMetadata(executor.Request{Payload: payload}, executor.Options{SourceFormat: sdktranslator.FormatOpenAI})
	if _, ok := opts.Metadata[executor.ConversationKeyMetadataKey]; ok {
		t.Fatalf("key set for an OpenAI request: %#v", opts.Metadata)
	}
}

type conversationKeySelector struct{ got any }

func (s *conversationKeySelector) Pick(_ context.Context, _, _ string, opts executor.Options, auths []*Auth) (*Auth, error) {
	s.got = schedulerOptions(opts).Metadata[executor.ConversationKeyMetadataKey]
	return auths[0], nil
}

func TestExecuteConversationKeyReachesSelection(t *testing.T) {
	ctx := context.Background()
	selector := &conversationKeySelector{}
	manager := NewManager(nil, selector, nil)
	manager.SetRetryConfig(0, 0, 0)
	manager.RegisterExecutor(&mockCustomErrorExecutor{identifier: "codex"})
	auth := &Auth{ID: "conversation-key-selection", Provider: "codex", Status: StatusActive}
	registry.GetGlobalRegistry().RegisterClient(auth.ID, "codex", []*registry.ModelInfo{{ID: "conversation-key-model"}})
	t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(auth.ID) })
	if _, err := manager.Register(ctx, auth); err != nil {
		t.Fatal(err)
	}
	payload := conversationBody(convUser, convAssistant)
	_, _ = manager.Execute(ctx, []string{"codex"}, executor.Request{Model: "conversation-key-model", Payload: payload}, executor.Options{SourceFormat: sdktranslator.FormatClaude})
	if want := conversationKeyFor(t, payload); selector.got != want {
		t.Fatalf("selector metadata: %v, want %s", selector.got, want)
	}
}

func TestSchedulerHintsDoNotAllocateOnLargePayload(t *testing.T) {
	// Escaped text would be decoded (copied) by a regular JSON lookup.
	big := strings.Repeat(`line \"quoted\"\n`, 1<<18) // about 4.5 MB
	user := `{"role":"user","content":"` + big + `"}`
	assistant := `{"role":"assistant","content":[{"type":"text","text":"` + big + `","cache_control":{"type":"ephemeral","ttl":"1h"}}]}`
	turns := make([]string, 0, 200)
	turns = append(turns, user, assistant)
	for len(turns) < 200 {
		turns = append(turns, convToolTurn, convReply)
	}
	payload := []byte(`{"system":"` + big + `","messages":[` + strings.Join(turns, ",") + `]}`)
	var ttl, key string
	allocs := testing.AllocsPerRun(5, func() {
		ttl, key = requestSchedulerHints(payload, true)
	})
	if ttl != "1h" || key == "" {
		t.Fatalf("ttl %q, key %q", ttl, key)
	}
	// sha256 state and the hex string only; nothing proportional to the body.
	if allocs > 4 {
		t.Fatalf("requestSchedulerHints allocated %.0f times on a %d byte payload", allocs, len(payload))
	}
	var stats testing.BenchmarkResult = testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_, _ = requestSchedulerHints(payload, true)
		}
	})
	if perOp := stats.AllocedBytesPerOp(); perOp > 4096 {
		t.Fatalf("requestSchedulerHints allocated %d bytes per call on a %d byte payload", perOp, len(payload))
	}
}

func TestSchedulerHintsReadEscapedNames(t *testing.T) {
	plainTTL, plainKey := requestSchedulerHints(conversationBody(
		`{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral","ttl":"1h"}}]}`, convAssistant), true)
	if plainTTL != "1h" || plainKey == "" {
		t.Fatalf("plain: %q %q", plainTTL, plainKey)
	}
	for name, user := range map[string]string{
		"ttl name":      `{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral","\u0074tl":"1h"}}]}`,
		"ttl value":     `{"role":"user","content":[{"type":"text","text":"hi","cache_control":{"type":"ephemeral","ttl":"1\u0068"}}]}`,
		"cache_control": `{"role":"user","content":[{"type":"text","text":"hi","\u0063ache\u005fcontrol":{"type":"ephemeral","ttl":"1h"}}]}`,
	} {
		if ttl, key := requestSchedulerHints(conversationBody(user, convAssistant), true); ttl != plainTTL || key != plainKey {
			t.Errorf("%s: %q %q, want %q %q", name, ttl, key, plainTTL, plainKey)
		}
	}
	if key := conversationKeyFor(t, conversationBody(`{"role":"u\u0073er","content":"hi"}`, convAssistant)); key == "" {
		t.Error("escaped role: no key")
	}
}
