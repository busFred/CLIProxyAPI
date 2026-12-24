package auth

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

func signedOutClaudeAuth(id string) *Auth {
	auth := &Auth{ID: id, Provider: "claude", Status: StatusActive, FileName: id + ".json", Metadata: map[string]any{
		"access_token": "access", "refresh_token": "refresh", "expired": time.Now().Add(-time.Hour).Format(time.RFC3339),
	}}
	ApplyCredentialRefreshFailure(auth, &Error{Code: "invalid_grant", Message: `{"error":"invalid_grant","error_description":"Refresh token expired"}`, HTTPStatus: http.StatusBadRequest}, time.Now(), RefreshFailureOptions{})
	return auth
}

func addSignedOutClaude(t *testing.T, manager *Manager, id string, models ...string) {
	t.Helper()
	auth := signedOutClaudeAuth(id)
	if _, err := manager.Register(context.Background(), auth); err != nil {
		t.Fatal(err)
	}
	infos := make([]*registry.ModelInfo, 0, len(models))
	for _, model := range models {
		infos = append(infos, &registry.ModelInfo{ID: model})
	}
	registry.GetGlobalRegistry().RegisterClient(id, "claude", infos)
	t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(id) })
	manager.RefreshSchedulerEntry(id)
}

func execClaudeFormat(manager *Manager, model string, format translator.Format, pinned string, stream bool) error {
	req := cliproxyexecutor.Request{Model: model}
	opts := cliproxyexecutor.Options{SourceFormat: format}
	if pinned != "" {
		opts.Metadata = map[string]any{cliproxyexecutor.PinnedAuthMetadataKey: pinned}
	}
	if stream {
		_, err := manager.ExecuteStream(context.Background(), []string{"claude"}, req, opts)
		return err
	}
	_, err := manager.Execute(context.Background(), []string{"claude"}, req, opts)
	return err
}

// The signed-out account neither hides the usage limit of the others nor shifts
// the earliest recovery, whichever account was tried last.
func TestSignedOutClaudeKeepsUsageLimit(t *testing.T) {
	for _, disableCooling := range []bool{true, false} {
		for _, stream := range []bool{false, true} {
			t.Run("disable-cooling="+strconv.FormatBool(disableCooling)+"/stream="+strconv.FormatBool(stream), func(t *testing.T) {
				manager, model := newClaudeAccountsManager(t, disableCooling, fiveHourSoon, fiveHourLater, weeklyDrained)
				addSignedOutClaude(t, manager, "signed-out", model)
				for range 3 {
					err := execClaudeFormat(manager, model, translator.FormatClaude, "", stream)
					if got := statusCodeFromError(err); got != http.StatusTooManyRequests {
						t.Fatalf("status = %d, want 429: %v", got, err)
					}
					checkClaudeReset(t, err, 15*time.Minute, "five_hour")
					if got := ClaudeSignInNotice(err); !strings.Contains(got, `signed out: "signed-out".`) {
						t.Fatalf("notice = %q", got)
					}
					if strings.Contains(err.Error(), "signed out") {
						t.Fatalf("notice leaked into the error text: %v", err)
					}
				}
			})
		}
	}
}

func TestSignInNoticeScope(t *testing.T) {
	const pinned = "signed-out-scope"
	setup := func(t *testing.T) (*Manager, string) {
		manager, model := newClaudeAccountsManager(t, true, fiveHourSoon)
		addSignedOutClaude(t, manager, pinned, model)
		return manager, model
	}
	t.Run("other client formats", func(t *testing.T) {
		manager, model := setup(t)
		if got := ClaudeSignInNotice(execClaudeFormat(manager, model, translator.FormatOpenAI, "", false)); got != "" {
			t.Fatalf("notice = %q", got)
		}
	})
	t.Run("request pinned to another account", func(t *testing.T) {
		manager, model := setup(t)
		if got := ClaudeSignInNotice(execClaudeFormat(manager, model, translator.FormatClaude, "accounts-0-"+t.Name(), false)); got != "" {
			t.Fatalf("notice = %q", got)
		}
	})
	t.Run("account without the model", func(t *testing.T) {
		manager, model := newClaudeAccountsManager(t, true, fiveHourSoon)
		addSignedOutClaude(t, manager, "signed-out-other-model", "claude-other")
		if got := ClaudeSignInNotice(execClaudeFormat(manager, model, translator.FormatClaude, "", false)); got != "" {
			t.Fatalf("notice = %q", got)
		}
	})
	t.Run("another account is still available", func(t *testing.T) {
		manager, model := newClaudeAccountsManager(t, true, fiveHourSoon, fiveHourLater)
		manager.SetRetryConfig(0, 0, 1)
		addSignedOutClaude(t, manager, "signed-out-available", model)
		if got := ClaudeSignInNotice(execClaudeFormat(manager, model, translator.FormatClaude, "", false)); got != "" {
			t.Fatalf("notice = %q", got)
		}
	})
}

func TestClaudeAccountDisplayName(t *testing.T) {
	tests := []struct{ name, note, file, email, want string }{
		{"note", " ht ", "claude-ht@example.com.json", "ht@example.com", "ht"},
		{"file name without email", "", "/srv/auths/claude-0a1b2c3d-ht@example.com.json", "ht@example.com", "claude-0a1b2c3d"},
		{"file name with only the email", "", "claude-ht@example.com.json", "ht@example.com", "claude"},
		{"unknown email in file name", "", "claude-ht@example.com.json", "", "unnamed"},
		{"note is an email", "ht@example.com", "claude-0a1b2c3d-ht@example.com.json", "ht@example.com", "claude-0a1b2c3d"},
		{"note with email, path and token", "work (ht@example.com) /home/ht/x.json sk-ant-oat01-abc", "", "", "work"},
		{"hostile", "x\" (reset after 9h)]", "", "", "x reset after 9h"},
		{"controls and brackets", "a\r\nb\x00\x1b[31m{c}\u202e“d”", "", "", "a b 31mcd"},
		{"long", strings.Repeat("ab", 40), "", "", strings.Repeat("ab", 18) + "a..."},
		{"unicode", "Tài khoản 2", "", "", "Tài khoản 2"},
		{"nothing", "", "", "", "unnamed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			auth := &Auth{FileName: tt.file, Metadata: map[string]any{"note": tt.note, "email": tt.email}}
			if got := claudeAccountDisplayName(auth); got != tt.want {
				t.Fatalf("name = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestClaudeSignInNoticeText(t *testing.T) {
	if got, want := claudeSignInNoticeText([]string{"b", "a"}, true), `Also, 2 Claude accounts are signed out: "a", "b". Sign in again in the console to use them.`; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got, want := claudeSignInNoticeText([]string{"d", "c", "b", "a"}, false), `4 Claude accounts are signed out: "a", "b", "c" and 1 more. Sign in again in the console to use them.`; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// As on 2026-12-24: the renewal is refused hours before the access token ends.
// The account is signed out from that end on, without any further event.
func TestClaudeSignedOutWhenAccessTokenEnds(t *testing.T) {
	manager, model := newClaudeAccountsManager(t, false, fiveHourSoon)
	now := time.Now()
	auth := &Auth{ID: "refused-early", Provider: "claude", Status: StatusActive, FileName: "refused-early.json", Metadata: map[string]any{
		"access_token": "access", "refresh_token": "refresh", "expired": now.Add(4 * time.Hour).Format(time.RFC3339),
	}}
	ApplyCredentialRefreshFailure(auth, &Error{Code: "invalid_grant", Message: `{"error":"invalid_grant","error_description":"Refresh token expired"}`, HTTPStatus: http.StatusBadRequest}, now, RefreshFailureOptions{})
	if _, err := manager.Register(context.Background(), auth); err != nil {
		t.Fatal(err)
	}
	registry.GetGlobalRegistry().RegisterClient(auth.ID, "claude", []*registry.ModelInfo{{ID: model}})
	t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(auth.ID) })

	current := manager.auths[auth.ID]
	if isClaudeSignedOut(current, now) || !IsAuthAvailableForModel(current, model, now) || current.RenewalStateAt(now) != RenewalStateSignInRequired {
		t.Fatalf("a refused renewal must not stop a working access token: %s", current.RenewalStateAt(now))
	}
	later := now.Add(5 * time.Hour)
	if !isClaudeSignedOut(current, later) || !claudeSignInRestoresModel(current, model, later) {
		t.Fatal("want signed out once the access token has ended")
	}
}
