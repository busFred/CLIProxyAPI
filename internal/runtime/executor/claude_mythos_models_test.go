package executor

import (
	"strings"
	"testing"
)

// Mythos is the Fable model of the same version, so every request rule that
// depends on the model name must give both the same answer.
func TestClaudeMythosFollowsFable(t *testing.T) {
	gates := map[string]func(string) bool{
		"per-turn effort":    claudeModelHasPerTurnEffort,
		"per-turn timing":    claudeModelHasPerTurnTiming,
		"progress display":   claudeModelUsesProgressDisplay,
		"preserved thinking": isClaudePreservedThinkingModel,
		"fast mode":          claudeModelSupportsFastMode,
	}
	for _, version := range []string{"5-1", "5-2", "5-1[1m]", "5-2[1m]", "5-1-20260901", "5-2-20261109"} {
		mythos, fable := "claude-mythos-"+version, "claude-fable-"+version
		for name, gate := range gates {
			if got, want := gate(mythos), gate(fable); got != want || !got {
				t.Errorf("%s: %s = %v, %s = %v, want both true", name, mythos, got, fable, want)
			}
		}
		for _, oauth := range []bool{false, true} {
			var requested map[string]bool
			if strings.HasSuffix(version, "[1m]") {
				requested = map[string]bool{claudeContext1MBeta: true}
			}
			got := claudeCodeCLIBetas(claudeCode2354Body(mythos), requested, oauth)
			if want := claudeCodeCLIBetas(claudeCode2354Body(fable), requested, oauth); got != want {
				t.Errorf("oauth=%v: betas for %s differ from %s:\n got  %s\n want %s", oauth, mythos, fable, got, want)
			}
		}
	}
	for _, model := range []string{"claude-mythos-5-10", "claude-mythos-5-20", "claude-mythos-5"} {
		if isClaudeMythos51Model(model) || isClaudeMythos52Model(model) || claudeModelHasPerTurnTiming(model) {
			t.Errorf("%s classified as Mythos 5.1 or 5.2", model)
		}
	}
}
