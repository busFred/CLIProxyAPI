package chat_completions

import "testing"

func TestMythosDefaultMaxTokensMatchFable(t *testing.T) {
	for _, version := range []string{"5-1", "5-2", "5-2[1m]"} {
		got, want := defaultClaudeChatMaxTokensForModel("claude-mythos-"+version), defaultClaudeChatMaxTokensForModel("claude-fable-"+version)
		if got != want {
			t.Errorf("default max_tokens for Mythos %s = %d, want %d", version, got, want)
		}
	}
}
