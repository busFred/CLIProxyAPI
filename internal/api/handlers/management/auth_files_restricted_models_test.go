package management

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/MoeForge/moego/json"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

func TestListAuthFilesReportsRestrictedModels(t *testing.T) {
	t.Setenv("MANAGEMENT_PASSWORD", "")
	gin.SetMode(gin.TestMode)
	contents := map[string]string{
		"listed.json":  `{"type":"claude","restricted_models":["claude-mythos-5-2"]}`,
		"plain.json":   `{"type":"claude"}`,
		"invalid.json": `{"type":"claude","restricted_models":"claude-mythos-5-2"}`,
		"other.json":   `{"type":"codex","restricted_models":["claude-mythos-5-2"]}`,
	}
	want := map[string]any{
		"listed.json":  []any{"claude-mythos-5-2"},
		"plain.json":   []any{},
		"invalid.json": []any{},
		"other.json":   nil,
	}
	authDir := t.TempDir()
	manager := coreauth.NewManager(nil, nil, nil)
	for name, content := range contents {
		if err := os.WriteFile(filepath.Join(authDir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		var metadata map[string]any
		if err := json.Unmarshal([]byte(content), &metadata); err != nil {
			t.Fatal(err)
		}
		record := &coreauth.Auth{ID: name, FileName: name, Provider: metadata["type"].(string), Metadata: metadata, Attributes: map[string]string{"runtime_only": "true"}}
		if _, err := manager.Register(context.Background(), record); err != nil {
			t.Fatal(err)
		}
	}
	for source, authManager := range map[string]*coreauth.Manager{"runtime": manager, "disk": nil} {
		for _, v8 := range []bool{true, false} {
			rec := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(rec)
			ctx.Request = httptest.NewRequest(http.MethodGet, "/v8/management/credentials", nil)
			if v8 {
				ctx.Set(ConfigV8ContextKey, true)
			}
			NewHandlerWithoutConfigFilePath(&config.Config{AuthDir: authDir}, authManager).ListAuthFiles(ctx)
			var response struct {
				Files []map[string]any `json:"files"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil || len(response.Files) != len(contents) {
				t.Fatalf("%s: list = %s (err %v)", source, rec.Body.String(), err)
			}
			for _, file := range response.Files {
				name := file["name"].(string)
				got, exists := file["restricted_models"]
				if !v8 {
					// The deprecated v0 response keeps its frozen shape.
					if exists {
						t.Errorf("%s: v0 exposes restricted_models for %s", source, name)
					}
					continue
				}
				if !reflect.DeepEqual(got, want[name]) {
					t.Errorf("%s: %s restricted_models = %#v, want %#v", source, name, got, want[name])
				}
			}
		}
	}
}

func TestUploadAuthFileRejectsInvalidRestrictedModels(t *testing.T) {
	t.Setenv("MANAGEMENT_PASSWORD", "")
	gin.SetMode(gin.TestMode)
	for _, value := range []string{`"claude-mythos-5-2"`, `[1]`, `null`} {
		authDir := t.TempDir()
		h := NewHandlerWithoutConfigFilePath(&config.Config{AuthDir: authDir}, coreauth.NewManager(nil, nil, nil))
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v8/management/credentials?name=bad.json", strings.NewReader(`{"type":"claude","restricted_models":`+value+`}`))
		c.Request.Header.Set("Content-Type", "application/json")
		h.UploadAuthFile(c)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "restricted_models") {
			t.Fatalf("%s: status = %d body = %s, want 400", value, rec.Code, rec.Body.String())
		}
		if entries, err := os.ReadDir(authDir); err != nil || len(entries) != 0 {
			t.Fatalf("%s: auth dir entries = %v (err %v), want no file written", value, entries, err)
		}
	}
}
