package claude

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/MoeForge/moego/json"
	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

func TestClaudeModelsResponseUsesConfiguredDisplayName(t *testing.T) {
	const clientID = "claude-display-name-catalog-test"
	const modelID = "claude-display-name-catalog-test"
	registryRef := registry.GetGlobalRegistry()
	registryRef.RegisterClient(clientID, "claude", []*registry.ModelInfo{{
		ID: modelID, Object: "model", OwnedBy: "test", DisplayName: "Configured Claude Name",
	}})
	t.Cleanup(func() {
		registryRef.UnregisterClient(clientID)
	})

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	NewClaudeCodeAPIHandler(&handlers.BaseAPIHandler{}).ClaudeModels(ctx)

	var response struct {
		Data []struct {
			ID          string `json:"id"`
			DisplayName string `json:"display_name"`
		} `json:"data"`
	}
	if errUnmarshal := json.Unmarshal(recorder.Body.Bytes(), &response); errUnmarshal != nil {
		t.Fatalf("decode response: %v", errUnmarshal)
	}
	for _, model := range response.Data {
		if model.ID == modelID {
			if model.DisplayName != "Configured Claude Name" {
				t.Fatalf("display_name = %q, want Configured Claude Name", model.DisplayName)
			}
			return
		}
	}
	t.Fatalf("model %q not found in response", modelID)
}

func TestClaudeModelsResponseDisablesModelListCloaking(t *testing.T) {
	const clientID = "claude-disable-model-list-cloaking-test"
	const modelID = "gpt-disable-model-list-cloaking-test"
	registryRef := registry.GetGlobalRegistry()
	registryRef.RegisterClient(clientID, "claude", []*registry.ModelInfo{{
		ID: modelID, Object: "model", OwnedBy: "test",
	}})
	t.Cleanup(func() {
		registryRef.UnregisterClient(clientID)
	})

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	baseHandler := &handlers.BaseAPIHandler{Cfg: &sdkconfig.SDKConfig{
		ClaudeCode: sdkconfig.ClaudeCodeConfig{DisableCloakingModelList: true},
	}}
	NewClaudeCodeAPIHandler(baseHandler).ClaudeModels(ctx)

	var response struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if errUnmarshal := json.Unmarshal(recorder.Body.Bytes(), &response); errUnmarshal != nil {
		t.Fatalf("decode response: %v", errUnmarshal)
	}
	for _, model := range response.Data {
		if model.ID == modelID {
			return
		}
	}
	t.Fatalf("uncloaked model %q not found in response", modelID)
}

func TestRewriteClaudeDDModelInBody(t *testing.T) {
	tests := []struct {
		name      string
		body      string
		wantModel string
	}{
		{
			name:      "encoded model is decoded",
			body:      `{"model":"claude-fable-5-dd-o4-tpg","messages":[]}`,
			wantModel: "gpt-4o",
		},
		{
			name:      "plain claude model unchanged",
			body:      `{"model":"claude-sonnet-4-6","messages":[]}`,
			wantModel: "claude-sonnet-4-6",
		},
		{
			name:      "encoded model with thinking suffix",
			body:      `{"model":"claude-fable-5-dd-o4-tpg(high)","stream":true}`,
			wantModel: "gpt-4o(high)",
		},
		{
			name:      "missing model field unchanged",
			body:      `{"messages":[]}`,
			wantModel: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := rewriteClaudeDDModelInBody([]byte(tt.body))
			if model := ojson.GetBytesNoCopy(got, "model").String(); model != tt.wantModel {
				t.Fatalf("model = %q, want %q; body=%s", model, tt.wantModel, string(got))
			}
		})
	}
}

// Claude Code adds every model of the discovery answer to its picker, so it gets only
// the ones it cannot know: those that only some accounts have.
func TestClaudeModelsAnswersGatewayDiscoveryWithAccountOnlyModels(t *testing.T) {
	const clientID = "claude-gateway-discovery-test"
	registryRef := registry.GetGlobalRegistry()
	register := func(ids ...string) {
		models := make([]*registry.ModelInfo, 0, len(ids))
		for _, id := range ids {
			models = append(models, &registry.ModelInfo{ID: id, Object: "model", OwnedBy: "test"})
		}
		registryRef.RegisterClient(clientID, "claude", models)
	}
	t.Cleanup(func() { registryRef.UnregisterClient(clientID) })
	list := func(userAgent string) []string {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/models?limit=1000", nil)
		ctx.Request.Header.Set("User-Agent", userAgent)
		NewClaudeCodeAPIHandler(&handlers.BaseAPIHandler{}).ClaudeModels(ctx)
		if data := ojson.GetBytes(recorder.Body.Bytes(), "data"); recorder.Code != http.StatusOK || !data.IsArray() {
			t.Fatalf("status %d, body %s", recorder.Code, recorder.Body.String())
		}
		ids := []string{}
		for _, id := range ojson.GetBytes(recorder.Body.Bytes(), "data.#.id").Array() {
			ids = append(ids, id.String())
		}
		return ids
	}

	register("claude-opus-5-6", "claude-mythos-5-1", "claude-mythos-5-2", "team/claude-mythos-5-2", "gpt-6.3-astra")
	if got, want := list("claude-code/2.1.358"), []string{"claude-mythos-5-1", "claude-mythos-5-2"}; !slices.Equal(got, want) {
		t.Fatalf("discovery = %v, want %v", got, want)
	}
	for _, userAgent := range []string{"claude-cli/2.1.358 (external, cli)", "curl/8", ""} {
		if got := list(userAgent); !slices.Contains(got, "claude-opus-5-6") || !slices.Contains(got, "claude-mythos-5-2") {
			t.Fatalf("%q does not get the full list: %v", userAgent, got)
		}
	}

	// Claude Code keeps the last list when the answer is empty, so without such an account
	// it gets a model that it has a row for already, whatever models are served.
	for _, served := range [][]string{{"claude-haiku-5-5", "claude-opus-5-6"}, {"claude-opus-5-6", "claude-haiku-custom"}, {"gpt-6.3-astra"}} {
		register(served...)
		if got, want := list("claude-code/2.1.358"), []string{"claude-haiku-5-5"}; !slices.Equal(got, want) {
			t.Fatalf("discovery with %v = %v, want %v", served, got, want)
		}
	}
}
