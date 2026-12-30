package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
)

// The answer for Claude Code's picker is only for its question about the list: a
// question about one model still finds every model, and other clients see them all.
func TestClaudeCodeDiscoveryFiltersOnlyTheModelList(t *testing.T) {
	const clientID = "claude-discovery-route-test"
	registry.GetGlobalRegistry().RegisterClient(clientID, "claude", []*registry.ModelInfo{
		{ID: "claude-opus-5-6", Object: "model", OwnedBy: "anthropic"},
		{ID: "claude-mythos-5-2", Object: "model", OwnedBy: "anthropic"},
	})
	t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(clientID) })
	server := newTestServer(t)
	get := func(path, userAgent string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer test-key")
		req.Header.Set("Anthropic-Version", "2023-06-01")
		req.Header.Set("User-Agent", userAgent)
		recorder := httptest.NewRecorder()
		server.engine.ServeHTTP(recorder, req)
		return recorder
	}
	listed := func(userAgent string) map[string]bool {
		recorder := get("/v1/models?limit=1000", userAgent)
		var body struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if errDecode := json.Unmarshal(recorder.Body.Bytes(), &body); recorder.Code != http.StatusOK || errDecode != nil {
			t.Fatalf("status %d, error %v, body %s", recorder.Code, errDecode, recorder.Body.String())
		}
		ids := make(map[string]bool, len(body.Data))
		for _, model := range body.Data {
			ids[model.ID] = true
		}
		return ids
	}

	if ids := listed("claude-code/2.1.358"); len(ids) != 1 || !ids["claude-mythos-5-2"] {
		t.Fatalf("discovery lists %v, want only claude-mythos-5-2", ids)
	}
	if ids := listed("claude-cli/2.1.358 (external, cli)"); !ids["claude-mythos-5-2"] || !ids["claude-opus-5-6"] {
		t.Fatalf("another client lists %v, want both models", ids)
	}
	if recorder := get("/v1/models/claude-opus-5-6", "claude-code/2.1.358"); recorder.Code != http.StatusOK {
		t.Fatalf("one model: status %d, body %s", recorder.Code, recorder.Body.String())
	}
}
