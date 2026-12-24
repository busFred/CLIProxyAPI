package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/MoeForge/moego/regexp"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

// A Claude sign-in ends about four weeks after login. When Anthropic refuses to
// renew it, the account stops serving once its access token runs out, whatever
// quota it has left. The remaining accounts then hit their limits and the client
// sees an ordinary usage limit, so nothing tells the user that signing in would
// bring capacity back. For Anthropic Messages requests the final error therefore
// names the signed-out accounts, and those accounts do not hide the usage limit
// of the others.

const (
	claudeSignedOutNamesMax   = 3
	claudeSignedOutNameMaxLen = 40
)

// claudeSignInNoticeError attaches the notice for the Claude error writer. The
// text, status, headers and identity of the wrapped error are untouched.
type claudeSignInNoticeError struct {
	cause  error
	notice string
}

func (e *claudeSignInNoticeError) Error() string { return e.cause.Error() }
func (e *claudeSignInNoticeError) Unwrap() error { return e.cause }

// ClaudeSignInNotice returns the sentence naming the signed-out Claude accounts
// that err carries, or "".
func ClaudeSignInNotice(err error) string {
	var noticed *claudeSignInNoticeError
	if errors.As(err, &noticed) && noticed != nil {
		return noticed.notice
	}
	return ""
}

// MapClaudeSignInNoticeCause applies fn below the notice, so rewriting the error
// does not drop it. ok is false when err carries no notice at its top level.
func MapClaudeSignInNoticeCause(err error, fn func(error) error) (mapped error, ok bool) {
	noticed, ok := err.(*claudeSignInNoticeError)
	if !ok || noticed == nil {
		return err, false
	}
	return &claudeSignInNoticeError{cause: fn(noticed.cause), notice: noticed.notice}, true
}

// isClaudeSignedOut reports whether auth stopped serving because Anthropic
// rejected its sign-in. While the access token still works it is not signed out,
// and an account that is off is never reported.
func isClaudeSignedOut(auth *Auth, now time.Time) bool {
	return !isAuthDisabled(auth) && isClaudeCooldownProvider(auth.Provider) &&
		auth.RenewalStateAt(now) == RenewalStateExpiredSignInRequired
}

// claudeSignInRestoresModel reports whether signing in again is all a signed-out
// auth needs to serve model: no quota cooldown, exhausted usage window or other
// failure also blocks it.
func claudeSignInRestoresModel(auth *Auth, model string, now time.Time) bool {
	probe := auth.Clone()
	if hasUnauthorizedAuthFailure(probe) {
		probe.LastError, probe.Unavailable, probe.Status = nil, false, StatusActive
	}
	blocked, reason, _ := isAuthBlockedForModelWithOptions(nil, probe, model, now, true)
	if blocked && (reason != blockReasonOther ||
		statusCodeFromError(modelStateBlockingError(existingModelState(auth, model), auth)) != http.StatusUnauthorized) {
		return false
	}
	signals, modelScoped := claudeSignalsForModel(auth, model)
	availableAt, _ := claudeAvailableAt(signals, modelScoped, now, now)
	return !availableAt.After(now)
}

// claudePoolLocked lists the enabled credentials a request for model may use,
// with the signed-out Claude accounts apart. It ignores the per-request tried
// set and has no selection side effects. Callers hold m.mu.
func (m *Manager) claudePoolLocked(ctx context.Context, providers []string, model string, opts cliproxyexecutor.Options, now time.Time) (serving, signedOut []*Auth) {
	providerSet := make(map[string]struct{}, len(providers))
	for _, provider := range providers {
		if p := canonicalSchedulingProvider(provider); p != "" {
			providerSet[p] = struct{}{}
		}
	}
	if len(providerSet) == 0 {
		return nil, nil
	}
	pinnedAuthID := pinnedAuthIDFromMetadata(opts.Metadata)
	eligibility := authSelectionEligibilityForRequest(ctx, opts)
	registryRef := registry.GetGlobalRegistry()
	modelKey := strings.TrimSpace(model)
	for _, candidate := range m.auths {
		if isAuthDisabled(candidate) {
			continue
		}
		if pinnedAuthID != "" && candidate.ID != pinnedAuthID {
			continue
		}
		if !eligibility.allows(candidate, model) {
			continue
		}
		providerKey := executorKeyFromAuth(candidate)
		if providerKey == "" {
			continue
		}
		if _, ok := providerSet[providerKey]; !ok {
			continue
		}
		if _, ok := m.executorLocked(providerKey); !ok {
			continue
		}
		if modelKey != "" && !m.authSupportsRouteModel(registryRef, candidate, model) {
			continue
		}
		if isClaudeSignedOut(candidate, now) {
			signedOut = append(signedOut, candidate)
			continue
		}
		serving = append(serving, candidate)
	}
	return serving, signedOut
}

// withClaudeSignedOutAccounts finishes the error of an Anthropic Messages
// request that no account could serve. When every account that is still signed
// in is cooling down, a signed-out one must not turn that usage limit into a
// plain "no auth available", which clients cannot resume from. The signed-out
// accounts that could serve the model again are then named in a notice.
// attempted holds the credentials this request already tried.
func (m *Manager) withClaudeSignedOutAccounts(ctx context.Context, providers []string, model string, opts cliproxyexecutor.Options, attempted map[string]struct{}, err error) error {
	if m == nil || err == nil || opts.SourceFormat != translator.FormatClaude || m.HomeEnabled() {
		return err
	}
	selectionErr := isAuthUnavailableError(err)
	if !selectionErr && statusCodeFromError(err) != http.StatusTooManyRequests {
		return err
	}
	excludeZeroWeight := selectorExcludesZeroWeight(m.Selector())
	now := time.Now()

	m.mu.RLock()
	defer m.mu.RUnlock()
	serving, signedOut := m.claudePoolLocked(ctx, providers, model, opts, now)
	if len(signedOut) == 0 {
		return err
	}
	for _, candidate := range serving {
		if _, tried := attempted[candidate.ID]; tried {
			continue
		}
		if blocked, _, _ := isAuthBlockedForModel(candidate, m.selectionModelForAuth(candidate, model), now); !blocked {
			return err
		}
	}

	var unavailable *authUnavailableError
	if len(serving) > 0 && errors.As(err, &unavailable) {
		provider := "mixed"
		if len(providers) == 1 {
			provider = providers[0]
		}
		_, errServing := m.availableAuthsForRouteModelAcrossPriorities(serving, provider, model, now)
		var cooldown *modelCooldownError
		if errors.As(errServing, &cooldown) && cooldown != nil {
			err = errServing
		}
	}

	names := make([]string, 0, len(signedOut))
	for _, candidate := range signedOut {
		if excludeZeroWeight && authWeight(candidate) <= 0 {
			continue
		}
		// With every account signed out, each of them needs the sign-in.
		if len(serving) > 0 && !claudeSignInRestoresModel(candidate, m.selectionModelForAuth(candidate, model), now) {
			continue
		}
		names = append(names, claudeAccountDisplayName(candidate))
	}
	if len(names) == 0 {
		return err
	}
	return &claudeSignInNoticeError{cause: err, notice: claudeSignInNoticeText(names, len(serving) > 0)}
}

func claudeSignInNoticeText(names []string, also bool) string {
	slices.Sort(names)
	quoted := make([]string, 0, claudeSignedOutNamesMax)
	for _, name := range names[:min(len(names), claudeSignedOutNamesMax)] {
		quoted = append(quoted, `"`+name+`"`)
	}
	list := strings.Join(quoted, ", ")
	if more := len(names) - len(quoted); more > 0 {
		list += fmt.Sprintf(" and %d more", more)
	}
	subject, object := "1 Claude account is", "it"
	if len(names) > 1 {
		subject, object = fmt.Sprintf("%d Claude accounts are", len(names)), "them"
	}
	if also {
		subject = "Also, " + subject
	}
	return fmt.Sprintf("%s signed out: %s. Sign in again in the console to use %s.", subject, list, object)
}

// claudeAccountDisplayName is the user's note for the account, else its file
// name without the email. The result is safe inside the token-mode error text.
func claudeAccountDisplayName(auth *Auth) string {
	note := authAttribute(auth, "note")
	if note == "" {
		note = authMetadataString(auth, "note")
	}
	if name := sanitizeClaudeAccountName(note); name != "" {
		return name
	}
	file := strings.ReplaceAll(auth.FileName, `\`, "/")
	file = strings.TrimSuffix(filepath.Base(file), ".json")
	if email := authMetadataString(auth, "email"); email != "" {
		file = strings.ReplaceAll(file, email, "")
	}
	if name := sanitizeClaudeAccountName(strings.Trim(file, "-_. ")); name != "" {
		return name
	}
	return "unnamed"
}

var (
	// An absolute or home path after any delimiter, more than one slash, a slash
	// in the value of name=value, or a relative path to a file. A single slash
	// between two plain words (work/home) is an ordinary name.
	claudeNamePathPattern = regexp.MustCompile(`(?:^|[^\p{L}\p{M}\p{N}])/|/.*/|[=:].*/|/.*\.[A-Za-z]{2,5}$`)
	// Anthropic and OpenAI style keys and JWTs, also when shortened. "sk-" counts
	// only at the start of a part, so that desk-1 and task-force stay.
	claudeNameTokenPattern = regexp.MustCompile(`(?:^|[^A-Za-z0-9])(?:(?i:sk-)|eyJ[A-Za-z0-9_-]{8})|sk-ant-[a-z]+[0-9]{2}`)
)

// claudeNameWordIsPrivate reports whether a word of a label carries an email
// address, a path or an API token anywhere in it.
func claudeNameWordIsPrivate(word string) bool {
	return strings.ContainsAny(word, `@＠\`) ||
		claudeNamePathPattern.MatchString(word) ||
		claudeNameTokenPattern.MatchString(word) ||
		util.RedactCredentialSecrets(word) != word
}

// sanitizeClaudeAccountName keeps a free-text label harmless inside an error
// message: whole words with an email address, a path or an API token are
// dropped, as are control characters, quotes, brackets and parentheses.
func sanitizeClaudeAccountName(raw string) string {
	words := strings.FieldsFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
	kept := make([]string, 0, len(words))
	for _, raw := range words {
		word := strings.Map(func(r rune) rune {
			if !unicode.IsPrint(r) || strings.ContainsRune("\"'`´<>＂＇＜＞", r) ||
				unicode.In(r, unicode.Ps, unicode.Pe, unicode.Pi, unicode.Pf) {
				return -1
			}
			return r
		}, raw)
		// Removing characters can join the halves of a token or hide where a path starts.
		if word == "" || claudeNameWordIsPrivate(raw) || claudeNameWordIsPrivate(word) {
			continue
		}
		kept = append(kept, word)
	}
	name := []rune(strings.Join(kept, " "))
	if len(name) > claudeSignedOutNameMaxLen {
		return strings.TrimSpace(string(name[:claudeSignedOutNameMaxLen-3])) + "..."
	}
	return string(name)
}
