package responses

import "testing"

func TestMythosFollowsFableRequestDefaults(t *testing.T) {
	for _, version := range []string{"5-1", "5-2", "5-2[1m]"} {
		mythos, fable := "claude-mythos-"+version, "claude-fable-"+version
		if got, want := defaultClaudeResponsesMaxTokensForModel(mythos), defaultClaudeResponsesMaxTokensForModel(fable); got != want {
			t.Errorf("default max_tokens for %s = %d, want %d", mythos, got, want)
		}
		if !claudeModelRejectsAssistantPrefill(mythos) {
			t.Errorf("%s must reject assistant prefill", mythos)
		}
	}
}
