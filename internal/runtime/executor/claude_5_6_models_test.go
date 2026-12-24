package executor

import (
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

// claudeCode2354Body mirrors the body shape Claude Code 2.1.354 sends for the
// 5.5 and 5.6 models: adaptive thinking with display omitted, effort medium,
// 128K max tokens and a trailing role=system turn.
func claudeCode2354Body(model string) []byte {
	return []byte(`{"model":"` + model + `","max_tokens":128000,` +
		`"thinking":{"type":"adaptive","display":"omitted"},"output_config":{"effort":"medium"},` +
		`"messages":[{"role":"user","content":"hi"},{"role":"system","content":"note"}]}`)
}

func TestClaude56HelperClassification(t *testing.T) {
	for _, model := range []string{
		"claude-opus-5-6", "claude-opus-5-6[1m]", "claude-opus-5-6-20261210",
		"claude-sonnet-5-6", "claude-sonnet-5-6[1m]", "claude-sonnet-5-6-20261210",
		"anthropic/claude-sonnet-5-6",
	} {
		if isClaudeSonnet5Model(model) {
			t.Errorf("isClaudeSonnet5Model(%q) = true, want false", model)
		}
		if isClaudeOpus55Model(model) || isClaudeSonnet55Model(model) {
			t.Errorf("%q classified as a 5.5 model", model)
		}
		if !claudeModelHasPerTurnEffort(model) {
			t.Errorf("claudeModelHasPerTurnEffort(%q) = false", model)
		}
		if !claudeModelUsesProgressDisplay(model) {
			t.Errorf("claudeModelUsesProgressDisplay(%q) = false", model)
		}
		if !isClaudePreservedThinkingModel(model) {
			t.Errorf("isClaudePreservedThinkingModel(%q) = false", model)
		}
		if !claudeThinkingTypeAcceptsBlockBinding(model, "adaptive") {
			t.Errorf("%q must accept block_binding with adaptive thinking", model)
		}
		for _, thinkingType := range []string{"enabled", "disabled", "between_tools"} {
			if claudeThinkingTypeAcceptsBlockBinding(model, thinkingType) {
				t.Errorf("%q must not accept block_binding with %s thinking", model, thinkingType)
			}
		}
	}
	if !isClaudeOpus56Model("claude-opus-5-6") || isClaudeOpus56Model("claude-opus-5-60") || isClaudeOpus56Model("claude-opus-5-5") {
		t.Error("isClaudeOpus56Model matched the wrong family")
	}
	if !isClaudeSonnet56Model("claude-sonnet-5-6") || isClaudeSonnet56Model("claude-sonnet-5-5") {
		t.Error("isClaudeSonnet56Model matched the wrong family")
	}
	if !isClaudeSonnet5Model("claude-sonnet-5") || !isClaudeSonnet5Model("claude-sonnet-5-20260401") {
		t.Error("Sonnet 5 itself must stay classified as Sonnet 5")
	}
}

// Claude Code 2.1.354 sends identical beta lists for 5.5 and 5.6 models.
func TestClaude56BetasMatchClaude55(t *testing.T) {
	pairs := [][2]string{
		{"claude-sonnet-5-6", "claude-sonnet-5-5"},
		{"claude-sonnet-5-6[1m]", "claude-sonnet-5-5[1m]"},
		{"claude-opus-5-6", "claude-opus-5-5"},
		{"claude-opus-5-6[1m]", "claude-opus-5-5[1m]"},
	}
	for _, pair := range pairs {
		for _, oauth := range []bool{false, true} {
			var requested map[string]bool
			if strings.HasSuffix(pair[0], "[1m]") {
				requested = map[string]bool{claudeContext1MBeta: true}
			}
			got := claudeCodeCLIBetas(claudeCode2354Body(pair[0]), requested, oauth)
			want := claudeCodeCLIBetas(claudeCode2354Body(pair[1]), requested, oauth)
			if got != want {
				t.Errorf("%s oauth=%v betas differ from %s:\n got  %s\n want %s", pair[0], oauth, pair[1], got, want)
			}
			for _, beta := range []string{claudePerTurnControlBeta, claudeMidConvToolChangesBeta, claudeEffortBeta, claudeThinkingBindingBeta, claudeMidConvSystemClearAtBeta} {
				if !strings.Contains(got, beta) {
					t.Errorf("%s oauth=%v betas missing %s: %s", pair[0], oauth, beta, got)
				}
			}
			for _, beta := range []string{claudeServerSideFallbackBeta, claudeFastModeBeta} {
				if strings.Contains(got, beta) {
					t.Errorf("%s oauth=%v betas unexpectedly include %s: %s", pair[0], oauth, beta, got)
				}
			}
		}
	}
}

func TestClaude56PreservedThinkingDropsBoundBlocks(t *testing.T) {
	const history = `"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":[{"type":"thinking","thinking":"x","signature":"sig"},{"type":"text","text":"ok"}]},{"role":"user","content":"again"}]`
	for _, model := range []string{"claude-opus-5-6", "claude-sonnet-5-6[1m]"} {
		out := applyClaudePreservedThinkingBinding([]byte(`{"model":"` + model + `",` + history + `}`))
		if got := ojson.GetBytes(out, "thinking.block_binding.prefix_mismatch_behavior").String(); got != "drop_block" {
			t.Fatalf("%s omitted thinking: prefix_mismatch_behavior = %q; body=%s", model, got, out)
		}
		if got := ojson.GetBytes(out, "thinking.type").String(); got != "adaptive" {
			t.Fatalf("%s omitted thinking: thinking.type = %q; body=%s", model, got, out)
		}
		enabled := []byte(`{"model":"` + model + `","thinking":{"type":"enabled","budget_tokens":2048},` + history + `}`)
		if out := applyClaudePreservedThinkingBinding(enabled); ojson.GetBytes(out, "thinking.block_binding").Exists() {
			t.Fatalf("%s enabled thinking gained block_binding: %s", model, out)
		}
	}
}

// Since v8.1.37 upstream injects the opt-in Opus 4.8 refusal fallback for Opus
// 5.6 as for Opus 5.5 (0a50e3490); Sonnet 5.6 has no fallback target.
func TestApplyCloaking_Claude56ServerSideFallback(t *testing.T) {
	cfg := &config.Config{
		Claude: config.ClaudeConfig{ServerSideFallback: true},
		ClaudeKey: []config.ClaudeKey{{
			APIKey: "sk-ant-oat-claude56-test", Cloak: &config.CloakConfig{},
		}},
	}
	auth := &cliproxyauth.Auth{Attributes: map[string]string{"api_key": "sk-ant-oat-claude56-test"}}
	for model, want := range map[string]string{
		"claude-opus-5-6":     `[{"model":"claude-opus-4-8"}]`,
		"claude-opus-5-6[1m]": `[{"model":"claude-opus-4-8"}]`,
		"claude-sonnet-5-6":   "",
	} {
		payload := []byte(`{"model":"` + model + `","messages":[{"role":"user","content":"test"}]}`)
		body, cloaked, err := applyCloaking(context.Background(), cfg, auth, payload, "sk-ant-oat-claude56-test", false, true)
		if err != nil {
			t.Fatal(err)
		}
		if !cloaked {
			t.Fatalf("%s: request was not cloaked", model)
		}
		if got := ojson.GetBytes(body, "fallbacks").Raw; got != want {
			t.Fatalf("%s: fallbacks %q, want %q", model, got, want)
		}
	}
}

func TestClaudeExecutor_CloakedClaude56WireShape(t *testing.T) {
	for _, model := range []string{"claude-opus-5-6", "claude-sonnet-5-6"} {
		t.Run(model, func(t *testing.T) {
			var seenBody []byte
			var seenHeaders http.Header
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seenBody, _ = io.ReadAll(r.Body)
				seenHeaders = r.Header.Clone()
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","model":"` + model + `","role":"assistant","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":1,"output_tokens":1}}`))
			}))
			defer server.Close()

			auth := &cliproxyauth.Auth{ID: "cloaked-" + model, Metadata: claudeOAuthTestMetadata(), Attributes: map[string]string{
				"api_key": "sk-ant-oat-cloaked-claude56", "base_url": server.URL,
			}}
			payload := []byte(`{"model":"` + model + `","tool_choice":{"type":"any"},"tools":[{"name":"lookup","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"test"}]}`)
			executor := NewClaudeExecutor(&config.Config{Claude: config.ClaudeConfig{ServerSideFallback: true}})
			if _, err := executor.Execute(context.Background(), auth, cliproxyexecutor.Request{
				Model: model, Payload: payload,
			}, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatClaude}); err != nil {
				t.Fatal(err)
			}
			wantFallback := model == "claude-opus-5-6"
			if fallbacks := ojson.GetBytes(seenBody, "fallbacks"); fallbacks.Exists() != wantFallback {
				t.Errorf("fallbacks %s, want present=%v", fallbacks.Raw, wantFallback)
			}
			if got := ojson.GetBytes(seenBody, "tool_choice.type").String(); got != "auto" {
				t.Errorf("tool_choice.type = %q, want auto", got)
			}
			if got := ojson.GetBytes(seenBody, "thinking.type").String(); got == "disabled" || got == "enabled" {
				t.Errorf("thinking.type = %q on an always-on adaptive model", got)
			}
			betas := seenHeaders.Get("Anthropic-Beta")
			for _, beta := range []string{claudePerTurnControlBeta, claudeMidConvToolChangesBeta} {
				if !strings.Contains(betas, beta) {
					t.Errorf("missing %s beta: %s", beta, betas)
				}
			}
			if strings.Contains(betas, claudeServerSideFallbackBeta) != wantFallback {
				t.Errorf("%s beta present=%v, want %v: %s", claudeServerSideFallbackBeta, !wantFallback, wantFallback, betas)
			}
			if strings.Contains(betas, claudeFastModeBeta) {
				t.Errorf("unexpected %s beta: %s", claudeFastModeBeta, betas)
			}
		})
	}
}
