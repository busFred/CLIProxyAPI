package thinking_test

import (
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/thinking"
	_ "github.com/router-for-me/CLIProxyAPI/v8/internal/thinking/provider/claude"
	_ "github.com/router-for-me/CLIProxyAPI/v8/internal/thinking/provider/openai"
	claudeopenai "github.com/router-for-me/CLIProxyAPI/v8/internal/translator/claude/openai/chat-completions"
)

// Claude Opus 5.6 and Sonnet 5.6 always think: thinking.type "disabled",
// "enabled" with budget_tokens and "between_tools" all return 400. Every input
// must leave the proxy as adaptive thinking with an output_config.effort level.
func assertClaude56Adaptive(t *testing.T, out []byte, wantEffort string) {
	t.Helper()
	if got := ojson.GetBytes(out, "thinking.type").String(); got != "adaptive" {
		t.Fatalf("thinking.type = %q, want adaptive; body=%s", got, out)
	}
	if ojson.GetBytes(out, "thinking.budget_tokens").Exists() {
		t.Fatalf("thinking retained budget_tokens: %s", out)
	}
	if got := ojson.GetBytes(out, "output_config.effort").String(); got != wantEffort {
		t.Fatalf("output_config.effort = %q, want %q; body=%s", got, wantEffort, out)
	}
}

var claude56Models = []string{
	"claude-opus-5-6",
	"claude-opus-5-6[1m]",
	"claude-sonnet-5-6",
	"claude-sonnet-5-6[1m]",
	"claude-sonnet-5-6-20261210",
}

func TestApplyThinking_Claude56OpenAIReasoningEffort(t *testing.T) {
	for _, model := range claude56Models {
		for _, tc := range []struct{ effort, want string }{
			{"low", "low"},
			{"medium", "medium"},
			{"high", "high"},
			{"xhigh", "xhigh"},
			{"max", "max"},
			{"none", "low"},
		} {
			t.Run(model+"/"+tc.effort, func(t *testing.T) {
				source := []byte(`{"model":"` + model + `","messages":[{"role":"user","content":"hi"}],"reasoning_effort":"` + tc.effort + `"}`)
				translated, errTranslate := claudeopenai.ConvertOpenAIRequestToClaude(model, source, false)
				if errTranslate != nil {
					t.Fatalf("ConvertOpenAIRequestToClaude: %v", errTranslate)
				}
				out, err := thinking.ApplyThinkingWithSourceAndSummary(translated, source, model, "openai", "claude", "claude", thinking.ExtractSummaryConfig(source, "openai"))
				if err != nil {
					t.Fatalf("ApplyThinkingWithSourceAndSummary: %v", err)
				}
				assertClaude56Adaptive(t, out, tc.want)
			})
		}
	}
}

func TestApplyThinking_Claude56ClaudeBodies(t *testing.T) {
	const msgs = `"messages":[{"role":"user","content":"hi"}]`
	for _, model := range claude56Models {
		for _, tc := range []struct {
			name       string
			body       string
			suffix     string
			wantEffort string
		}{
			{name: "suffix high", body: `"thinking":{"type":"adaptive"},"output_config":{"effort":"low"}`, suffix: "(high)", wantEffort: "high"},
			{name: "enabled budget", body: `"max_tokens":32000,"thinking":{"type":"enabled","budget_tokens":16384}`, wantEffort: "high"},
			{name: "disabled", body: `"thinking":{"type":"disabled"}`, wantEffort: "low"},
			{name: "disabled with extras", body: `"thinking":{"type":"disabled","budget_tokens":8000,"display":"summarized"},"output_config":{"effort":"xhigh"}`, wantEffort: "low"},
			{name: "suffix none", body: `"thinking":{"type":"adaptive"},"output_config":{"effort":"max"}`, suffix: "(none)", wantEffort: "low"},
			{name: "zero budget", body: `"thinking":{"type":"enabled","budget_tokens":0}`, wantEffort: "low"},
		} {
			t.Run(model+"/"+tc.name, func(t *testing.T) {
				body := `{"model":"` + model + `",` + msgs + `,` + tc.body + `}`
				out, err := thinking.ApplyThinking([]byte(body), model+tc.suffix, "claude", "claude", "claude")
				if err != nil {
					t.Fatalf("ApplyThinking: %v", err)
				}
				assertClaude56Adaptive(t, out, tc.wantEffort)
			})
		}
	}
}
