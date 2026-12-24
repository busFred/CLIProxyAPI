package auth

import (
	"context"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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

func TestSanitizeClaudeAccountNameDropsPrivateWords(t *testing.T) {
	for _, word := range []string{
		"sk-ant-example", "key=sk-ant-example", "sk-proj-x", "a:sk-1", "(sk-ant-x)", `s"k-ant-oat01-abc`, "s\u200bk-ant-x",
		"keysk-ant-oat01-abcdef", "KEY=SK-ANT-X", "token=ya29.a0Af_x", "x=1//0gAbc", "x?plt=abc", "jwt=eyJhbGciOiJIUzI1NiJ9.e30.x",
		"/home/example/account.json", "file=/home/example/account.json", "file:/home", "(/home", "x(/home", "~/auths", "a=~/auths",
		"./x", "../x", "C:/Users", `C:\Users`, "home/example/x", "auths/ht.json", "dir=auths/ht", "file:///x", "https://example.com",
		"ht@example.com", "mail=ht@example.com",
	} {
		if got := sanitizeClaudeAccountName("work " + word + " two"); got != "work two" {
			t.Errorf("%q: name = %q, want it dropped", word, got)
		}
	}
	for _, name := range []string{
		"work/home", "ht-social", "work/home-2", "1/2", "Tài/khoản", "desk-1", "task-force", "disk-ant-farm", "ask-me", "Risk-Sky",
		"key=1", "eyJay", "v1.2", "ht.experiment", "pb_72", "R&D", "a=b",
	} {
		if got := sanitizeClaudeAccountName(name); got != name {
			t.Errorf("name = %q, want %q unchanged", got, name)
		}
	}
}

// Failing requests read the accounts while others change them. A second read
// lock on the manager under the first one would deadlock behind a waiting writer.
func TestSignInNoticeWhileAccountsChange(t *testing.T) {
	for _, disableCooling := range []bool{false, true} {
		t.Run("disable-cooling="+strconv.FormatBool(disableCooling), func(t *testing.T) {
			manager, model := newClaudeAccountsManager(t, disableCooling, fiveHourSoon, fiveHourLater)
			addSignedOutClaude(t, manager, "signed-out", model)
			addSignedOutClaude(t, manager, "signed-out-comes-and-goes", model)

			stop := make(chan struct{})
			var writers, readers sync.WaitGroup
			var noticed atomic.Int64
			write := func(change func(i int)) {
				writers.Go(func() {
					for i := 0; ; i++ {
						select {
						case <-stop:
							return
						default:
							change(i)
						}
					}
				})
			}
			for _, id := range []string{"signed-out", "accounts-0-" + t.Name()} {
				write(func(i int) {
					if auth, ok := manager.GetByID(id); ok {
						auth.Metadata = map[string]any{"access_token": auth.Metadata["access_token"], "refresh_token": auth.Metadata["refresh_token"], "expired": auth.Metadata["expired"], "note": "n" + strconv.Itoa(i)}
						_, _ = manager.Update(context.Background(), auth)
					}
				})
			}
			write(func(int) {
				manager.Remove(context.Background(), "signed-out-comes-and-goes")
				_, _ = manager.Register(context.Background(), signedOutClaudeAuth("signed-out-comes-and-goes"))
			})
			for n := range 4 {
				readers.Go(func() {
					for range 30 {
						err := execClaudeFormat(manager, model, translator.FormatClaude, "", n%2 == 1)
						if err == nil {
							t.Error("want an error")
						}
						if ClaudeSignInNotice(err) != "" && err.Error() != "" {
							noticed.Add(1)
						}
					}
				})
			}
			done := make(chan struct{})
			go func() { readers.Wait(); close(stop); writers.Wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(60 * time.Second):
				buf := make([]byte, 1<<20)
				t.Fatalf("deadlock:\n%s", buf[:runtime.Stack(buf, true)])
			}
			if noticed.Load() == 0 {
				t.Fatal("no request carried the notice")
			}
			if got := ClaudeSignInNotice(execClaudeFormat(manager, model, translator.FormatClaude, "", false)); !strings.Contains(got, "2 Claude accounts are signed out") {
				t.Fatalf("notice afterwards = %q", got)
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
