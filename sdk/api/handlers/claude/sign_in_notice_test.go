package claude

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	internalconfig "github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/logging"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	coreexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

const (
	signInTestModel = "claude-opus-5-5-sign-in"
	signInTestReset = 3723 * time.Second // 1h 2m 3s

	signInNoticeHT = `Also, 1 Claude account is signed out: \"ht\". Sign in again in the console to use it.`
)

// signInLimitExecutor answers with each account's own usage limit.
type signInLimitExecutor struct {
	cooldownTestExecutor
	headers map[string]http.Header
	calls   []string
}

func (e *signInLimitExecutor) fail(ctx context.Context, auth *coreauth.Auth) error {
	e.calls = append(e.calls, auth.ID)
	h := e.headers[auth.ID]
	logging.SetResponseHeaders(ctx, h)
	reset, _ := strconv.ParseInt(h.Get("Anthropic-Ratelimit-Unified-Reset"), 10, 64)
	// The proxy cooldown ends just before the window, whose whole-second reset
	// then decides the reported time.
	return exhaustingClaudeError{headers: h, retryAfter: time.Until(time.Unix(reset, 0)) - time.Second}
}

func (e *signInLimitExecutor) Execute(ctx context.Context, auth *coreauth.Auth, _ coreexecutor.Request, _ coreexecutor.Options) (coreexecutor.Response, error) {
	return coreexecutor.Response{}, e.fail(ctx, auth)
}

func (e *signInLimitExecutor) ExecuteStream(ctx context.Context, auth *coreauth.Auth, _ coreexecutor.Request, _ coreexecutor.Options) (*coreexecutor.StreamResult, error) {
	return nil, e.fail(ctx, auth)
}

type signInPool struct {
	t        *testing.T
	base     time.Time
	manager  *coreauth.Manager
	executor *signInLimitExecutor
	router   *gin.Engine
}

// newSignInPool freezes the clock of the token-mode writer at a whole second, so
// the reset text is exact. Without limits no account is signed in.
func newSignInPool(t *testing.T, disableCooling bool, limits ...time.Duration) *signInPool {
	t.Helper()
	gin.SetMode(gin.TestMode)
	base := time.Now().Truncate(time.Second)
	previous := claudeNow
	claudeNow = func() time.Time { return base }
	t.Cleanup(func() { claudeNow = previous })

	p := &signInPool{t: t, base: base, executor: &signInLimitExecutor{headers: map[string]http.Header{}}}
	p.manager = coreauth.NewManager(nil, &coreauth.FillFirstSelector{}, nil)
	p.manager.SetConfig(&internalconfig.Config{DisableCooling: disableCooling})
	p.manager.SetRetryConfig(0, 0, 0)
	p.manager.RegisterExecutor(p.executor)
	for i, limit := range limits {
		id := "limit-" + strconv.Itoa(i)
		reset := strconv.FormatInt(base.Add(limit).Unix(), 10)
		p.executor.headers[id] = http.Header{
			"Anthropic-Ratelimit-Unified-Status":               {"rejected"},
			"Anthropic-Ratelimit-Unified-Reset":                {reset},
			"Anthropic-Ratelimit-Unified-Representative-Claim": {"seven_day"},
			"Anthropic-Ratelimit-Unified-7d-Status":            {"rejected"},
			"Anthropic-Ratelimit-Unified-7d-Utilization":       {"1.0"},
			"Anthropic-Ratelimit-Unified-7d-Reset":             {reset},
		}
		p.add(&coreauth.Auth{ID: id, Provider: "claude", Status: coreauth.StatusActive})
	}
	handler := NewClaudeCodeAPIHandler(handlers.NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, p.manager))
	p.router = gin.New()
	p.router.POST("/v1/messages", handler.ClaudeMessages)
	return p
}

func (p *signInPool) add(auth *coreauth.Auth) {
	p.t.Helper()
	if _, err := p.manager.Register(context.Background(), auth); err != nil {
		p.t.Fatal(err)
	}
	registry.GetGlobalRegistry().RegisterClient(auth.ID, "claude", []*registry.ModelInfo{{ID: signInTestModel}})
	p.t.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(auth.ID) })
	p.manager.RefreshSchedulerEntry(auth.ID)
}

// refusedAccount is an account whose renewal Anthropic rejected; its access
// token ends at expiry. All IDs sort after the limited accounts.
func refusedAccount(id, note string, expiry time.Time) *coreauth.Auth {
	auth := &coreauth.Auth{
		ID: "refused-" + id, Provider: "claude", Status: coreauth.StatusActive,
		FileName: "claude-0a1b2c3d-" + id + "@example.com.json",
		Metadata: map[string]any{
			"type": "claude", "email": id + "@example.com", "access_token": "sk-ant-oat01-secret",
			"refresh_token": "sk-ant-ort01-secret", "expired": expiry.Format(time.RFC3339), "note": note,
		},
	}
	coreauth.ApplyCredentialRefreshFailure(auth, &coreauth.Error{
		Code: "invalid_grant", Message: `{"error":"invalid_grant","error_description":"Refresh token expired"}`, HTTPStatus: http.StatusBadRequest,
	}, time.Now(), coreauth.RefreshFailureOptions{})
	return auth
}

func (p *signInPool) signOut(names ...string) {
	for _, name := range names {
		p.add(refusedAccount(name, name, p.base.Add(-time.Hour)))
	}
}

func (p *signInPool) request(tokenMode, stream bool) *httptest.ResponseRecorder {
	body := `{"model":"` + signInTestModel + `","messages":[{"role":"user","content":"hi"}],"stream":` + strconv.FormatBool(stream) + `}`
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if tokenMode {
		req.Header.Set("User-Agent", "claude-cli/2.1.357 (external, cli)")
	}
	recorder := httptest.NewRecorder()
	p.router.ServeHTTP(recorder, req)
	return recorder
}

func tokenModeBody(innerMessage string) string {
	quote := func(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`) }
	return `{"error":{"message":"[claude/` + signInTestModel + `] [429]: ` +
		quote(`{"type":"error","error":{"type":"rate_limit_error","message":"`+innerMessage+`"}}`) + ` (reset after 1h 2m 3s)"}}`
}

func messageOf(r *httptest.ResponseRecorder) string {
	return ojson.GetBytes(r.Body.Bytes(), "error.message").String()
}

// stableHeaders drops the countdown of the native format, which runs on the real
// clock; it is compared separately.
func stableHeaders(h http.Header) http.Header {
	h = h.Clone()
	h.Del("Retry-After")
	return h
}

// The signed-out account changes nothing but the sentence, for the request that
// exhausts the last account and for later ones, with cooling on or off, streaming
// or not, in the token-mode and the native format.
func TestSignInNoticeOnlyAddsSentence(t *testing.T) {
	for _, disableCooling := range []bool{false, true} {
		for _, stream := range []bool{false, true} {
			for _, tokenMode := range []bool{true, false} {
				name := "disable-cooling=" + strconv.FormatBool(disableCooling) + "/stream=" + strconv.FormatBool(stream) + "/token-mode=" + strconv.FormatBool(tokenMode)
				t.Run(name, func(t *testing.T) {
					run := func(signedOut bool) []*httptest.ResponseRecorder {
						pool := newSignInPool(t, disableCooling, signInTestReset, 5*time.Hour)
						if signedOut {
							pool.signOut("ht")
						}
						return []*httptest.ResponseRecorder{pool.request(tokenMode, stream), pool.request(tokenMode, stream)}
					}
					plain, noticed := run(false), run(true)
					for i, phase := range []string{"exhausting", "later"} {
						want, got := plain[i], noticed[i]
						inner := "limit"
						if phase == "later" && !disableCooling {
							inner = "All credentials for model " + signInTestModel + " are cooling down via provider claude (last error: rate_limit_error: limit)"
						}
						if got.Code != want.Code {
							t.Fatalf("%s: status = %d, want %d: %s", phase, got.Code, want.Code, got.Body)
						}
						if tokenMode {
							if got.Code != http.StatusServiceUnavailable || got.Header().Get("X-Should-Retry") != "false" || got.Header().Get("Retry-After") != "3723" {
								t.Fatalf("%s: %d %v", phase, got.Code, got.Header())
							}
							if want.Body.String() != tokenModeBody(inner) {
								t.Fatalf("%s without a signed-out account:\n got %s\nwant %s", phase, want.Body, tokenModeBody(inner))
							}
							if got.Body.String() != tokenModeBody(inner+". "+signInNoticeHT) {
								t.Fatalf("%s:\n got %s\nwant %s", phase, got.Body, tokenModeBody(inner+". "+signInNoticeHT))
							}
							text := messageOf(got)
							if t3ResumeRegexp.FindStringSubmatch("API Error: 503 "+text) == nil || strings.Count(text, "(reset after ") != 1 {
								t.Fatalf("%s: T3 cannot resume from %q", phase, text)
							}
						} else {
							if got.Code != http.StatusTooManyRequests || ojson.GetBytes(got.Body.Bytes(), "error.type").String() != "rate_limit_error" {
								t.Fatalf("%s: %d %s", phase, got.Code, got.Body)
							}
							sentence := strings.ReplaceAll(signInNoticeHT, `\`, "")
							text := messageOf(got)
							if !strings.HasPrefix(text, inner+". "+sentence+" (retry after 1h2m") || strings.Count(text, "(retry after ") != 1 {
								t.Fatalf("%s: message = %q", phase, text)
							}
							if !strings.HasPrefix(messageOf(want), inner+" (retry after 1h2m") {
								t.Fatalf("%s: message without a signed-out account = %q", phase, messageOf(want))
							}
							gotRetry, _ := strconv.Atoi(got.Header().Get("Retry-After"))
							wantRetry, _ := strconv.Atoi(want.Header().Get("Retry-After"))
							if gotRetry <= 0 || gotRetry-wantRetry > 3 || wantRetry-gotRetry > 3 {
								t.Fatalf("%s: Retry-After = %d, want about %d", phase, gotRetry, wantRetry)
							}
						}
						gotHeaders, wantHeaders := stableHeaders(got.Header()), stableHeaders(want.Header())
						if len(gotHeaders) != len(wantHeaders) {
							t.Fatalf("%s: headers = %v, want %v", phase, gotHeaders, wantHeaders)
						}
						for key := range wantHeaders {
							a, errA := strconv.ParseInt(gotHeaders.Get(key), 10, 64)
							b, errB := strconv.ParseInt(wantHeaders.Get(key), 10, 64)
							if errA == nil && errB == nil && a-b <= 2 && b-a <= 2 { // the two pools start at different seconds
								continue
							}
							if gotHeaders.Get(key) != wantHeaders.Get(key) {
								t.Fatalf("%s: %s = %q, want %q", phase, key, gotHeaders.Get(key), wantHeaders.Get(key))
							}
						}
					}
				})
			}
		}
	}
}

func TestSignInNoticeHostileNote(t *testing.T) {
	pool := newSignInPool(t, false, signInTestReset)
	pool.add(refusedAccount("a", "x\" (reset after 9h)]\r\n", pool.base.Add(-time.Hour)))
	for range 2 {
		got := pool.request(true, false)
		text := messageOf(got)
		m := t3ResumeRegexp.FindStringSubmatch("API Error: 503 " + text)
		if m == nil || m[1] != "1" || m[2] != "2" || m[3] != "3" || strings.Count(text, "(reset after ") != 1 {
			t.Fatalf("hostile note broke the resume text: %q", text)
		}
		if !strings.Contains(text, `signed out: \"x reset after 9h\".`) || !strings.HasSuffix(text, "}} (reset after 1h 2m 3s)") {
			t.Fatalf("message = %q", text)
		}
	}
}

func TestSignInNoticeSkippedAccounts(t *testing.T) {
	hour := time.Hour
	drained := map[string]string{
		"Anthropic-Ratelimit-Unified-7d-Status": "rejected",
		"Anthropic-Ratelimit-Unified-7d-Reset":  strconv.FormatInt(time.Now().Add(48*hour).Unix(), 10),
	}
	tests := []struct {
		name string
		edit func(*coreauth.Auth)
	}{
		{"switched off or paused by the quota guard", func(a *coreauth.Auth) { a.Disabled, a.Status = true, coreauth.StatusDisabled }},
		{"weekly window also drained", func(a *coreauth.Auth) { a.Quota.Signals = drained }},
		{"also in a quota cooldown", func(a *coreauth.Auth) {
			a.Quota = coreauth.QuotaState{Exceeded: true, Reason: "credential_quota", NextRecoverAt: time.Now().Add(hour)}
		}},
	}
	for _, disableCooling := range []bool{false, true} {
		for _, tt := range tests {
			t.Run(tt.name+"/disable-cooling="+strconv.FormatBool(disableCooling), func(t *testing.T) {
				pool := newSignInPool(t, disableCooling, signInTestReset)
				auth := refusedAccount("ht", "ht", pool.base.Add(-hour))
				tt.edit(auth)
				pool.add(auth)
				for range 2 {
					got := pool.request(true, false)
					if got.Code != http.StatusServiceUnavailable || strings.Contains(got.Body.String(), "signed out") ||
						!strings.HasSuffix(messageOf(got), " (reset after 1h 2m 3s)") {
						t.Fatalf("%d %s", got.Code, got.Body)
					}
				}
			})
		}
	}
}

// Until its access token ends, an account whose renewal was refused still serves.
func TestSignInNoticeRefusedAccountKeepsServing(t *testing.T) {
	pool := newSignInPool(t, false, signInTestReset)
	auth := refusedAccount("ht", "ht", pool.base.Add(4*time.Hour))
	pool.executor.headers[auth.ID] = pool.executor.headers["limit-0"]
	pool.add(auth)
	got := pool.request(true, false)
	if len(pool.executor.calls) != 2 || strings.Contains(got.Body.String(), "signed out") {
		t.Fatalf("calls = %v, body = %s", pool.executor.calls, got.Body)
	}
}

// With every account signed out the sign-in error keeps its status and text.
func TestSignInNoticeEveryAccountSignedOut(t *testing.T) {
	for _, tokenMode := range []bool{true, false} {
		for _, stream := range []bool{false, true} {
			pool := newSignInPool(t, false)
			pool.signOut("a", "b", "c", "d", "e")
			got := pool.request(tokenMode, stream)
			text := messageOf(got)
			if got.Code != http.StatusServiceUnavailable || strings.Contains(text, "[429]") || got.Header().Get("X-Should-Retry") != "" {
				t.Fatalf("%d %v %s", got.Code, got.Header(), got.Body)
			}
			if !strings.HasPrefix(text, "auth_unavailable: no auth available (providers=claude, model="+signInTestModel) ||
				!strings.HasSuffix(text, `. 5 Claude accounts are signed out: "a", "b", "c" and 2 more. Sign in again in the console to use them.`) {
				t.Fatalf("message = %q", text)
			}
		}
	}
}

func TestAppendClaudeSignInNotice(t *testing.T) {
	tests := []struct{ message, notice, want string }{
		{"limit (retry after 5s)", "", "limit (retry after 5s)"},
		{"limit", "N.", "limit. N."},
		{"Try later.", "N.", "Try later. N."},
		{"limit (reset after 1h) (retry after 1h0m0s)", "N.", "limit. N. (reset after 1h) (retry after 1h0m0s)"},
		{"", "N.", "N."},
	}
	for _, tt := range tests {
		if got := appendClaudeSignInNotice(tt.message, tt.notice); got != tt.want {
			t.Errorf("append(%q, %q) = %q, want %q", tt.message, tt.notice, got, tt.want)
		}
	}
}
