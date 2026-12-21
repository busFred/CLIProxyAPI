package thinking_test

import (
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/thinking"
	_ "github.com/router-for-me/CLIProxyAPI/v8/internal/thinking/provider/claude"
)

// Claude Opus 5.6 and Sonnet 5.6 reject thinking.type "between_tools" with 400.
// Like "disabled", it must become adaptive thinking at the lowest effort.
func TestApplyThinking_Claude56BetweenToolsBecomesLowestLevel(t *testing.T) {
	for _, model := range []string{
		"claude-opus-5-6",
		"claude-opus-5-6[1m]",
		"claude-sonnet-5-6",
		"claude-sonnet-5-6-20261210",
	} {
		for _, extra := range []string{"", `,"output_config":{"effort":"high"}`} {
			body := `{"model":"` + model + `","messages":[{"role":"user","content":"hi"}],"thinking":{"type":"between_tools"}` + extra + `}`
			out, err := thinking.ApplyThinking([]byte(body), model, "claude", "claude", "claude")
			if err != nil {
				t.Fatalf("%s: ApplyThinking: %v", model, err)
			}
			if got := ojson.GetBytes(out, "thinking.type").String(); got != "adaptive" {
				t.Fatalf("%s: thinking.type = %q, want adaptive; body=%s", model, got, out)
			}
			if got := ojson.GetBytes(out, "output_config.effort").String(); got != "low" {
				t.Fatalf("%s: output_config.effort = %q, want low; body=%s", model, got, out)
			}
		}
	}
}

// Models that accept or own between_tools keep the body as sent: Sonnet 5.5
// (disable_type between_tools) and zero_allowed models such as Haiku 5.5.
func TestApplyThinking_BetweenToolsUnchangedOnOtherModels(t *testing.T) {
	for _, model := range []string{"claude-sonnet-5-5", "claude-sonnet-5-5[1m]", "claude-haiku-5-5", "claude-opus-5"} {
		body := `{"model":"` + model + `","messages":[{"role":"user","content":"hi"}],"thinking":{"type":"between_tools"},"output_config":{"effort":"high"}}`
		out, err := thinking.ApplyThinking([]byte(body), model, "claude", "claude", "claude")
		if err != nil {
			t.Fatalf("%s: ApplyThinking: %v", model, err)
		}
		if got := ojson.GetBytes(out, "thinking").Raw; got != `{"type":"between_tools"}` {
			t.Fatalf("%s: thinking = %s, want between_tools unchanged; body=%s", model, got, out)
		}
		if got := ojson.GetBytes(out, "output_config.effort").String(); got != "high" {
			t.Fatalf("%s: output_config.effort = %q, want high unchanged; body=%s", model, got, out)
		}
	}
}
