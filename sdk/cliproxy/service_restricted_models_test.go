package cliproxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/api"
	claudeauth "github.com/router-for-me/CLIProxyAPI/v8/internal/auth/claude"
	internalconfig "github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	internalregistry "github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/watcher/synthesizer"
	sdkAuth "github.com/router-for-me/CLIProxyAPI/v8/sdk/auth"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
	"golang.org/x/crypto/bcrypt"
)

const (
	mythos52 = "claude-mythos-5-2"
	mythos51 = "claude-mythos-5-1"
	opus56   = "claude-opus-5-6"
)

func registeredModelIDs(t *testing.T, cfg *config.Config, auth *coreauth.Auth) []string {
	t.Helper()
	reg := internalregistry.GetGlobalRegistry()
	auth.ID, auth.Status = t.Name(), coreauth.StatusActive
	reg.UnregisterClient(auth.ID)
	t.Cleanup(func() { reg.UnregisterClient(auth.ID) })
	(&Service{cfg: cfg}).registerModelsForAuth(context.Background(), auth)
	var ids []string
	for _, model := range reg.GetModelsForClient(auth.ID) {
		ids = append(ids, model.ID)
	}
	return ids
}

func TestRestrictedModelsRegistration(t *testing.T) {
	oauth := func(restricted ...any) *coreauth.Auth {
		auth := &coreauth.Auth{Provider: "claude", Attributes: map[string]string{"auth_kind": "oauth"}, Metadata: map[string]any{"access_token": "test"}}
		if restricted != nil {
			auth.Metadata[coreauth.RestrictedModelsMetadataKey] = restricted
		}
		return auth
	}
	aliasConfig := &config.Config{OAuthModelAlias: map[string][]config.OAuthModelAlias{"claude": {
		{Name: mythos52, Alias: "global-alias", Fork: true},
	}}}
	withAttribute := func(auth *coreauth.Auth, key, value string) *coreauth.Auth {
		auth.Attributes[key] = value
		return auth
	}
	withPrefix := func(auth *coreauth.Auth) *coreauth.Auth { auth.Prefix = "acct-x"; return auth }
	perCredentialAlias := `[{"name":"claude-mythos-5-2","alias":"local-alias","fork":true}]`

	for _, tt := range []struct {
		name string
		cfg  *config.Config
		auth *coreauth.Auth
		want []string
		deny []string
	}{
		{"no key", nil, oauth(), []string{opus56}, []string{mythos52, mythos51}},
		{"one listed", nil, oauth(mythos52), []string{opus56, mythos52}, []string{mythos51}},
		{"both listed", nil, oauth(mythos52, mythos51), []string{mythos52, mythos51}, nil},
		{"invalid list", nil, oauth(mythos52, 1), []string{opus56}, []string{mythos52, mythos51}},
		{"other models need no entry", nil, oauth("claude-other"), []string{opus56}, []string{mythos52}},
		{"credential exclusion wins", nil, withAttribute(oauth(mythos52, mythos51), "excluded_models", mythos52), []string{mythos51}, []string{mythos52}},
		{"global exclusion wins", &config.Config{OAuthExcludedModels: map[string][]string{"claude": {"claude-mythos-*"}}}, oauth(mythos52), []string{opus56}, []string{mythos52}},
		{"global alias, unlisted", aliasConfig, oauth(), []string{opus56}, []string{mythos52, "global-alias"}},
		{"global alias, listed", aliasConfig, oauth(mythos52), []string{mythos52, "global-alias"}, nil},
		{"credential alias, unlisted", nil, withAttribute(oauth(), "model_aliases", perCredentialAlias), []string{opus56}, []string{mythos52, "local-alias"}},
		{"credential alias, listed", nil, withAttribute(oauth(mythos52), "model_aliases", perCredentialAlias), []string{mythos52, "local-alias"}, nil},
		{"prefix, unlisted", nil, withPrefix(oauth()), []string{"acct-x/" + opus56}, []string{mythos52, "acct-x/" + mythos52}},
		{"prefix, listed", nil, withPrefix(oauth(mythos52)), []string{mythos52, "acct-x/" + mythos52}, []string{"acct-x/" + mythos51}},
		{"API key without configured models", nil,
			&coreauth.Auth{Provider: "claude", Attributes: map[string]string{"auth_kind": "apikey", "api_key": "k"}},
			[]string{opus56}, []string{mythos52}},
		{"API key with configured models",
			&config.Config{ClaudeKey: []config.ClaudeKey{{APIKey: "k", Models: []internalconfig.ClaudeModel{{Name: mythos52, Alias: "my-mythos"}, {Name: mythos51}}}}},
			&coreauth.Auth{Provider: "claude", Attributes: map[string]string{"auth_kind": "apikey", "api_key": "k", "source": "config:claude[token]"}},
			[]string{"my-mythos", mythos51}, []string{opus56}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := tt.cfg
			if cfg == nil {
				cfg = &config.Config{}
			}
			ids := registeredModelIDs(t, cfg, tt.auth)
			for _, id := range tt.want {
				if !slices.Contains(ids, id) {
					t.Errorf("%s is not registered: %v", id, ids)
				}
			}
			for _, id := range tt.deny {
				if slices.Contains(ids, id) {
					t.Errorf("%s is registered: %v", id, ids)
				}
			}
			for _, id := range ids {
				if strings.Contains(id, "[") {
					t.Errorf("unexpected context variant %s", id)
				}
			}
		})
	}
}

// A Mythos model that a later upstream catalog adds needs the entry as well.
func TestRestrictedModelsCoverFutureCatalogEntries(t *testing.T) {
	catalog := []*ModelInfo{{ID: "claude-mythos-6"}, {ID: "Claude-Mythos-5-3"}, {ID: opus56}, nil}
	listed := &coreauth.Auth{Provider: "claude", Metadata: map[string]any{coreauth.RestrictedModelsMetadataKey: []any{"claude-mythos-5-3"}}}
	if got := allowedClaudeModels(listed, catalog); len(got) != 3 || got[0].ID != "Claude-Mythos-5-3" {
		t.Fatalf("listed credential got %v", got)
	}
	if got := allowedClaudeModels(&coreauth.Auth{Provider: "claude"}, catalog); len(got) != 2 || got[0].ID != opus56 {
		t.Fatalf("unlisted credential got %v", got)
	}
	if got := allowedClaudeModels(&coreauth.Auth{Provider: "codex"}, catalog); len(got) != len(catalog) {
		t.Fatalf("another provider got %v", got)
	}
}

// A registration computed before the list changed must not publish afterwards.
func TestModelRegistrationRejectsObsoleteRestrictedModels(t *testing.T) {
	service := &Service{cfg: &config.Config{}, coreManager: coreauth.NewManager(nil, nil, nil)}
	auth, err := service.coreManager.Register(t.Context(), &coreauth.Auth{
		ID: t.Name(), Provider: "claude", Attributes: map[string]string{"auth_kind": "oauth"},
		Metadata: map[string]any{coreauth.RestrictedModelsMetadataKey: []any{mythos52}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { GlobalModelRegistry().UnregisterClient(auth.ID) })
	fence := newModelRegistrationFence(auth, service.cfg)
	updated := auth.Clone()
	delete(updated.Metadata, coreauth.RestrictedModelsMetadataKey)
	if _, err := service.coreManager.Update(coreauth.WithSkipPersist(t.Context()), updated); err != nil {
		t.Fatal(err)
	}
	if fence.publishModels(service, auth.ID, "claude", []*ModelInfo{{ID: mythos52}}) {
		t.Fatal("obsolete registration was published")
	}
	if GlobalModelRegistry().ClientSupportsModel(auth.ID, mythos52) {
		t.Fatal("cleared credential still serves Mythos")
	}
}

func TestRestrictedModelsManagementRoundTrip(t *testing.T) {
	const fileName, otherName, secret = "claude-restricted.json", "claude-unlisted.json", "restricted-secret"
	authDir := t.TempDir()
	filePath := filepath.Join(authDir, fileName)
	initial := `{"type":"claude","email":"a@example.test","access_token":"test-access","refresh_token":"test-refresh","expired":"2099-01-01T00:00:00Z"}`
	for _, name := range []string{fileName, otherName} {
		if err := os.WriteFile(filepath.Join(authDir, name), []byte(initial), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	hashed, err := bcrypt.GenerateFromPassword([]byte(secret), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{AuthDir: authDir}
	// A regression must fail here instead of sending the test token to Anthropic.
	cfg.ProxyURL = "http://127.0.0.1:1"
	cfg.RemoteManagement.SecretKey = string(hashed)
	cfg.RemoteManagement.AllowRemote = true
	service, err := NewBuilder().WithConfig(cfg).WithConfigPath(filepath.Join(authDir, "config.yaml")).Build()
	if err != nil {
		t.Fatal(err)
	}
	handler := api.NewServer(service.cfg, service.coreManager, service.accessManager, service.configPath, service.serverOptions...).Handler()
	reg := internalregistry.GetGlobalRegistry()

	// load reads a credential file the way startup and the file watcher do.
	load := func(name string) *coreauth.Auth {
		t.Helper()
		path := filepath.Join(authDir, name)
		data, errRead := os.ReadFile(path)
		if errRead != nil {
			t.Fatal(errRead)
		}
		auths, errLoad := synthesizer.SynthesizeAuthFile(&synthesizer.SynthesisContext{
			Config: cfg, AuthDir: authDir, Now: time.Unix(0, 0), IDGenerator: synthesizer.NewStableIDGenerator(),
		}, path, data)
		if errLoad != nil || len(auths) != 1 {
			t.Fatalf("load %s: %d credentials, err %v", name, len(auths), errLoad)
		}
		return auths[0]
	}
	var ids []string
	for _, name := range []string{fileName, otherName} {
		auth := load(name)
		ids = append(ids, auth.ID)
		t.Cleanup(func() { reg.UnregisterClient(auth.ID) })
		service.applyCoreAuthAddOrUpdate(coreauth.WithSkipPersist(t.Context()), auth)
	}

	call := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(rec, req)
		return rec
	}
	patch := func(value string, wantStatus int) string {
		t.Helper()
		rec := call(http.MethodPatch, "/v8/management/credentials/fields", `{"name":"`+fileName+`",`+value+`}`)
		if rec.Code != wantStatus {
			t.Fatalf("PATCH %s: status = %d, want %d: %s", value, rec.Code, wantStatus, rec.Body.String())
		}
		return rec.Body.String()
	}
	check := func(step string, want ...string) {
		t.Helper()
		for _, model := range []string{mythos52, mythos51} {
			if got := reg.ClientSupportsModel(ids[0], model); got != slices.Contains(want, model) {
				t.Errorf("%s: %s registered = %v", step, model, got)
			}
			if reg.ClientSupportsModel(ids[1], model) {
				t.Errorf("%s: the other credential serves %s", step, model)
			}
			listed := strings.Contains(call(http.MethodGet, "/v1/models", "").Body.String(), `"`+model+`"`)
			if listed != slices.Contains(want, model) {
				t.Errorf("%s: %s in /v1/models = %v", step, model, listed)
			}
		}
		var listing struct {
			Files []struct {
				Name             string    `json:"name"`
				RestrictedModels *[]string `json:"restricted_models"`
			} `json:"files"`
		}
		if errDecode := json.Unmarshal(call(http.MethodGet, "/v8/management/credentials", "").Body.Bytes(), &listing); errDecode != nil {
			t.Fatal(errDecode)
		}
		if len(listing.Files) != 2 {
			t.Fatalf("%s: listing has %d files", step, len(listing.Files))
		}
		for _, file := range listing.Files {
			expected := want
			if file.Name != fileName {
				expected = nil
			}
			if file.RestrictedModels == nil || !slices.Equal(*file.RestrictedModels, expected) {
				t.Errorf("%s: %s reports %v, want %v", step, file.Name, file.RestrictedModels, expected)
			}
		}
		if got := load(fileName).RestrictedModels(); !slices.Equal(got, want) {
			t.Errorf("%s: file holds %v, want %v", step, got, want)
		}
	}
	unknown := func(model string) {
		t.Helper()
		rec := call(http.MethodPost, "/v1/messages", `{"model":"`+model+`","max_tokens":1,"messages":[{"role":"user","content":"hi"}]}`)
		reference := call(http.MethodPost, "/v1/messages", `{"model":"claude-no-such-model","max_tokens":1,"messages":[{"role":"user","content":"hi"}]}`)
		if rec.Code != reference.Code || strings.ReplaceAll(rec.Body.String(), model, "X") != strings.ReplaceAll(reference.Body.String(), "claude-no-such-model", "X") {
			t.Errorf("%s answered %d %s, an unknown model %d %s", model, rec.Code, rec.Body.String(), reference.Code, reference.Body.String())
		}
	}

	check("start")
	unknown(mythos52)
	unknown(mythos52 + "[1m]")

	patch(`"restricted_models":["claude-mythos-5-2"," claude-mythos-5-2 "]`, http.StatusOK)
	check("set one", mythos52)
	unknown(mythos51)
	patch(`"restricted_models":["claude-mythos-5-2","claude-mythos-5-1"]`, http.StatusOK)
	check("set two", mythos52, mythos51)

	for _, bad := range []string{`"claude-mythos-5-2"`, `null`, `5`, `{}`, `[1]`, `[""]`, `["claude-mythos-5-2",null]`} {
		if body := patch(`"restricted_models":`+bad, http.StatusBadRequest); !strings.Contains(body, "restricted_models") {
			t.Errorf("400 for %s does not name the field: %s", bad, body)
		}
	}
	patch(`"restricted_models.0":"claude-mythos-5-2"`, http.StatusBadRequest)
	patch(`"note":"unrelated"`, http.StatusOK)
	check("after bad and unrelated input", mythos52, mythos51)

	// A token refresh and a second sign-in keep the list.
	current, _ := service.coreManager.GetByID(ids[0])
	refreshed, err := sdkAuth.RefreshClaude(t.Context(), cfg, current.Clone(), nil, func(context.Context, *coreauth.Auth, string) (*claudeauth.ClaudeTokenData, error) {
		return &claudeauth.ClaudeTokenData{AccessToken: "new-access", RefreshToken: "new-refresh", Expire: "2099-02-01T00:00:00Z"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	merged := coreauth.MergeRefreshedAuth(current, current, refreshed)
	if merged.Metadata["access_token"] != "new-access" || !slices.Equal(merged.RestrictedModels(), []string{mythos52, mythos51}) {
		t.Fatalf("refresh result: %v", merged.Metadata)
	}
	if _, err := service.coreManager.Update(t.Context(), merged); err != nil {
		t.Fatal(err)
	}
	check("token refresh", mythos52, mythos51)
	signedIn := &coreauth.Auth{Provider: "claude", Metadata: map[string]any{"type": "claude", "access_token": "login-access"}}
	coreauth.MergeExistingAuthMetadata(signedIn, merged.Metadata)
	if !slices.Equal(signedIn.RestrictedModels(), []string{mythos52, mythos51}) {
		t.Fatalf("second sign-in lost the list: %v", signedIn.Metadata)
	}

	// Restart: only the file is left.
	reg.UnregisterClient(ids[0])
	service.coreManager.Remove(t.Context(), ids[0])
	service.applyCoreAuthAddOrUpdate(coreauth.WithSkipPersist(t.Context()), load(fileName))
	check("restart", mythos52, mythos51)

	patch(`"restricted_models":[]`, http.StatusOK)
	check("cleared")
	unknown(mythos52)
	if raw, _ := os.ReadFile(filePath); strings.Contains(string(raw), "restricted_models") {
		t.Errorf("cleared file still has the key: %s", raw)
	}
}
