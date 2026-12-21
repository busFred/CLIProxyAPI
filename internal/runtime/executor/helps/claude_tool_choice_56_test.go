package helps

import (
	"testing"

	"github.com/MoeForge/moego/ojson"
)

// Claude 5.6 rejects forced tool_choice (any/tool) like Claude 5.5, so it is
// downgraded to auto for bare, dated, context and suffixed model names.
func TestNormalizeClaudeToolChoiceDowngradesClaude56(t *testing.T) {
	for _, model := range []string{
		"claude-opus-5-6",
		"claude-opus-5-6[1m]",
		"claude-opus-5-6-20261210",
		"claude-opus-5-6(high)",
		"claude-sonnet-5-6",
		"claude-sonnet-5-6[1m]",
		"claude-sonnet-5-6-20261210",
		"claude-sonnet-5-6-20261210[1m]",
	} {
		for _, choice := range []string{`{"type":"any"}`, `{"type":"tool","name":"lookup"}`} {
			payload := []byte(`{"model":"` + model + `","tool_choice":` + choice + `}`)
			out := NormalizeClaudeToolChoice("claude", model, payload)
			if got := ojson.GetBytes(out, "tool_choice").Raw; got != `{"type":"auto"}` {
				t.Fatalf("%s %s: tool_choice = %s, want {\"type\":\"auto\"}", model, choice, got)
			}
		}
	}
	// Models outside 5.5/5.6 keep forced tool use.
	for _, model := range []string{"claude-opus-5", "claude-sonnet-5", "claude-opus-5-7", "claude-opus-5-60"} {
		payload := []byte(`{"model":"` + model + `","tool_choice":{"type":"any"}}`)
		if out := NormalizeClaudeToolChoice("claude", model, payload); ojson.GetBytes(out, "tool_choice.type").String() != "any" {
			t.Fatalf("%s: forced tool_choice was downgraded: %s", model, out)
		}
	}
}
