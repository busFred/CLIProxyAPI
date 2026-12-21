package cliproxy

import (
	"context"
	"slices"
	"testing"

	internalregistry "github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

// A Claude OAuth credential must publish Opus 5.6 and Sonnet 5.6 so routing
// resolves them to the claude provider instead of "unknown provider".
func TestRegisterModelsForAuthClaudeOAuthIncludesClaude56(t *testing.T) {
	const authID = "claude-56-oauth"
	modelRegistry := internalregistry.GetGlobalRegistry()
	modelRegistry.UnregisterClient(authID)
	t.Cleanup(func() { modelRegistry.UnregisterClient(authID) })

	service := &Service{cfg: &config.Config{}}
	service.registerModelsForAuth(context.Background(), &coreauth.Auth{
		ID: authID, Provider: "claude", Status: coreauth.StatusActive,
		Metadata: map[string]any{"access_token": "sk-ant-oat-claude-56-test"},
	})

	registered := make(map[string]bool)
	for _, model := range modelRegistry.GetModelsForClient(authID) {
		registered[model.ID] = true
	}
	for _, id := range []string{"claude-opus-5-6", "claude-sonnet-5-6"} {
		if !registered[id] {
			t.Fatalf("Claude OAuth credential did not register %s", id)
		}
		if providers := modelRegistry.GetModelProviders(id); !slices.Contains(providers, "claude") {
			t.Fatalf("GetModelProviders(%q) = %v, want claude", id, providers)
		}
	}
}
