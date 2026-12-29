package auth

import (
	"slices"
	"testing"

	internalconfig "github.com/router-for-me/CLIProxyAPI/v8/internal/config"
)

func TestParseRestrictedModels(t *testing.T) {
	got, err := ParseRestrictedModels([]any{" claude-mythos-5-2 ", "CLAUDE-MYTHOS-5-2", "claude-mythos-5-1"})
	if err != nil || !slices.Equal(got, []string{"claude-mythos-5-2", "claude-mythos-5-1"}) {
		t.Fatalf("ParseRestrictedModels() = %v, %v", got, err)
	}
	if got, err := ParseRestrictedModels([]any{}); err != nil || len(got) != 0 {
		t.Fatalf("empty array = %v, %v", got, err)
	}
	for _, bad := range []any{nil, "claude-mythos-5-2", true, map[string]any{}, []any{1}, []any{"claude-mythos-5-2", nil}, []any{" "}} {
		if got, err := ParseRestrictedModels(bad); err == nil {
			t.Errorf("ParseRestrictedModels(%#v) = %v, want an error", bad, got)
		}
	}
}

func TestAllowsClaudeModel(t *testing.T) {
	listed := &Auth{Provider: "claude", Metadata: map[string]any{RestrictedModelsMetadataKey: []any{"claude-mythos-5-2"}}}
	for model, want := range map[string]bool{
		"claude-mythos-5-2":             true,
		"Claude-Mythos-5-2":             true,
		"claude-mythos-5-2[1m]":         true,
		"claude-mythos-5-2(high)":       true,
		"claude-mythos-5-2[1m](high)":   true,
		"acct-x/claude-mythos-5-2":      true,
		"claude-mythos-5-1":             false,
		"claude-mythos-5-20":            false,
		"claude-mythos-6":               false,
		"claude-mythos-5-2-20261109":    false,
		"anthropic/claude-mythos-5[1m]": false,
		"claude-fable-5-2":              true,
		"":                              true,
	} {
		if got := listed.AllowsClaudeModel(model); got != want {
			t.Errorf("listed credential: AllowsClaudeModel(%q) = %v, want %v", model, got, want)
		}
	}
	for name, auth := range map[string]*Auth{
		"no metadata":   {Provider: "claude"},
		"empty list":    {Provider: "claude", Metadata: map[string]any{RestrictedModelsMetadataKey: []any{}}},
		"invalid value": {Provider: "Claude", Metadata: map[string]any{RestrictedModelsMetadataKey: "claude-mythos-5-2"}},
		"invalid item":  {Provider: "claude", Metadata: map[string]any{RestrictedModelsMetadataKey: []any{"claude-mythos-5-2", 1}}},
	} {
		if auth.AllowsClaudeModel("claude-mythos-5-2") {
			t.Errorf("%s allows claude-mythos-5-2", name)
		}
		if !auth.AllowsClaudeModel("claude-opus-5-6") {
			t.Errorf("%s blocks claude-opus-5-6", name)
		}
	}
	if !(&Auth{Provider: "vertex"}).AllowsClaudeModel("claude-mythos-5-2") {
		t.Error("another provider must be unaffected")
	}
}

// An alias can reuse the name of a model that every account serves. Only an
// account that has Mythos may follow it.
func TestAliasToRestrictedModelNeedsListedCredential(t *testing.T) {
	aliases := []internalconfig.OAuthModelAlias{
		{Name: "claude-mythos-5-2", Alias: "claude-opus-5-6"},
		{Name: "claude-mythos-5-2[1m]", Alias: "big", ForceMapping: true},
	}
	withAliases := &Auth{Attributes: map[string]string{AttributeAuthKind: AuthKindOAuth}}
	SetOAuthModelAliasesAttribute(withAliases, aliases)

	for name, attributes := range map[string]map[string]string{
		"global":         {AttributeAuthKind: AuthKindOAuth},
		"per credential": withAliases.Attributes,
	} {
		t.Run(name, func(t *testing.T) {
			manager := NewManager(nil, nil, nil)
			if name == "global" {
				manager.SetOAuthModelAlias(map[string][]internalconfig.OAuthModelAlias{"claude": aliases})
			}
			plain := &Auth{ID: "plain", Provider: "claude", Prefix: "acct-x", Attributes: attributes}
			listed := plain.Clone()
			listed.Metadata = map[string]any{RestrictedModelsMetadataKey: []any{"claude-mythos-5-2"}}
			for request, target := range map[string]string{
				"claude-opus-5-6":        "claude-mythos-5-2",
				"claude-opus-5-6(high)":  "claude-mythos-5-2(high)",
				"acct-x/claude-opus-5-6": "claude-mythos-5-2",
				"big":                    "claude-mythos-5-2[1m]",
			} {
				if got := manager.ResolveExecutionModel(listed, request); got != target {
					t.Errorf("listed credential sends %q as %q, want %q", request, got, target)
				}
				if got := manager.ResolveExecutionModel(plain, request); !plain.AllowsClaudeModel(got) {
					t.Errorf("unlisted credential sends %q as %q", request, got)
				}
			}
			if got := manager.ResolveExecutionModel(plain, "claude-opus-5-6"); got != "claude-opus-5-6" {
				t.Errorf("unlisted credential sends claude-opus-5-6 as %q", got)
			}
		})
	}
}
