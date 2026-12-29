// Package quota reads the read-only subscription quota exposed by Claude Code
// and Codex OAuth accounts. It deliberately does not refresh credentials or
// import the wire protocol package.
package quota

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
)

const (
	claudeCredentialFile = ".claude/.credentials.json"
	codexCredentialFile  = ".codex/auth.json"
	claudeUsageEndpoint  = "https://api.anthropic.com/api/oauth/usage"
	codexUsageEndpoint   = "https://chatgpt.com/backend-api/wham/usage"
	maxCredentialBytes   = 1 << 20
	maxUsageBodyBytes    = 256 << 10
	cacheTTL             = 60 * time.Second
	requestTimeout       = 45 * time.Second
	requestFloor         = 10 * time.Second
	errorRetryFloor      = 60 * time.Second
)

var usageHTTPClient = &http.Client{
	Timeout: 15 * time.Second,
	// Quota endpoints are fixed vendor HTTPS origins. A redirect must not
	// carry an Authorization header to an arbitrary host.
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	},
	// Leave the standard transport in place so deployment-scoped
	// HTTP(S)_PROXY settings work for these fixed vendor origins without
	// introducing a second transport policy.
	Transport: http.DefaultTransport,
}

// Provider is the provider-neutral quota result consumed by the RPC layer.
type Provider struct {
	Provider    string
	Status      string
	Windows     []Window
	CreditNotes []string
	Plan        string
	UpdatedAt   *time.Time
	CheckedAt   time.Time
	RetryAt     *time.Time
	Error       string
}

// Window is one vendor-reported rolling quota window. UsedPercent is retained
// only when the vendor actually reported a finite value in [0, 100].
type Window struct {
	ID    string
	Label string
	// Model is the model whose own limit this is, empty for a limit every
	// model draws on.
	Model       string
	UsedPercent float64
	ResetsAt    *time.Time
}

// Service reads quota for member homes. Credential bytes are never retained in
// this object; only a digest identifies the credential used for a cache entry.
type Service struct {
	Disabled func() bool
	// LoginChanged invalidates launch holds when a read observes a new
	// sign-in or an increase in available credit.
	LoginChanged func(domain.Account, string)
	homes        *memberhome.Manager
	logins       *memberhome.Logins

	mu     sync.Mutex
	cache  map[cacheKey]cacheState
	flight map[string]*readFlight
	now    func() time.Time
}

type cacheKey struct {
	account  string
	provider string
}

type cacheState struct {
	fingerprint   string
	balance       claudeMoney
	provider      Provider
	success       bool
	fetchedAt     time.Time
	lastAttempt   time.Time
	retryAt       time.Time
	failureStatus string
	failureError  string
}

type readFlight struct {
	done    chan struct{}
	refresh bool
	// cached: a provider's row came from the cache, not the vendor.
	cached    bool
	providers []Provider
	err       error
}

// New returns a quota service using homes and logins for read-only
// credential access.
func New(homes *memberhome.Manager, logins *memberhome.Logins) *Service {
	return &Service{
		homes:  homes,
		logins: logins,
		cache:  make(map[cacheKey]cacheState),
		flight: make(map[string]*readFlight),
		now:    time.Now,
	}
}

type credential struct {
	status    string
	err       string
	token     string
	accountID string
	plan      string
	expired   bool
	// signedOut: the file holds an OAuth login the agent cannot sign in with.
	signedOut bool
	// absent: the file holds no OAuth login the server can read.
	absent      bool
	fingerprint string
}

type credentials struct {
	claude credential
	codex  credential
}

// Read returns both supported provider rows, including explicit rows for
// missing, unsupported, unavailable, or malformed credentials. Calls for an
// account are coalesced, a fresh one only with another fresh one, and
// every caller, the first included, returns when its ctx is done without
// cancelling the shared read.
func (s *Service) Read(ctx context.Context, account domain.MemberID, refresh bool) ([]Provider, error) {
	return s.read(ctx, domain.AccountOf(account), refresh)
}

// ReadLogin reads a member's own login, keyed by its unique ID.
func (s *Service) ReadLogin(ctx context.Context, account domain.Account, refresh bool) ([]Provider, error) {
	if account.Login.Added() && (s == nil || s.logins == nil) {
		return nil, errors.New("quota: added logins are not configured")
	}
	return s.read(ctx, account, refresh)
}

// Cached returns the last successful read of each of account's providers,
// however old, without reading its credentials or asking the vendor. Its
// status is stale once a later request failed, as a read answers then.
func (s *Service) Cached(account domain.Account) []Provider {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Provider
	for _, provider := range []string{"claude", "codex"} {
		if state := s.cache[cacheKey{account: account.String(), provider: provider}]; state.success {
			row := cloneProvider(state.provider)
			if state.failureError != "" {
				row.Status = "stale"
			}
			out = append(out, row)
		}
	}
	return out
}

// CachedClaudeWindows returns only a successful reading for the current
// sign-in. A launch never asks the provider or waits for a refresh here.
func (s *Service) CachedClaudeWindows(ctx context.Context, account domain.Account) []Window {
	if s == nil || s.homes == nil || account.Login.Added() && s.logins == nil || s.Disabled != nil && s.Disabled() {
		return nil
	}
	creds, err := s.readCredentials(ctx, account)
	if err != nil || creds.claude.status != "ok" {
		return nil
	}
	state := s.getState(cacheKey{account: account.String(), provider: "claude"}, creds.claude.fingerprint)
	if !state.success || state.failureError != "" {
		return nil
	}
	windows := cloneWindows(state.provider.Windows)
	// Without a reset date an old reading could block starts indefinitely.
	if s.now().Sub(state.fetchedAt) >= cacheTTL {
		windows = slices.DeleteFunc(windows, func(w Window) bool { return w.ResetsAt == nil })
	}
	return windows
}

func (s *Service) read(ctx context.Context, account domain.Account, refresh bool) ([]Provider, error) {
	if s != nil && s.Disabled != nil && s.Disabled() {
		return nil, errors.New("usage reads disabled by your operator")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if s == nil || s.homes == nil {
		return nil, errors.New("quota: member homes are not configured")
	}
	if account.Member == "" {
		return nil, errors.New("quota: account is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	key := account.String()

	s.mu.Lock()
	flight := s.flight[key]
	var waited *readFlight
	if refresh && flight != nil && !flight.refresh {
		// A vendor read it makes starts the request floor, which would
		// answer this one from the cache; this one takes that read, or
		// reads after one the cache answered.
		s.mu.Unlock()
		select {
		case <-flight.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		s.mu.Lock()
		waited, flight = flight, s.flight[key]
	}
	switch {
	case waited != nil && !waited.cached:
		flight = waited
	case flight == nil || (refresh && !flight.refresh):
		flight = &readFlight{done: make(chan struct{}), refresh: refresh}
		s.flight[key] = flight
		go s.lead(key, account, flight)
	}
	s.mu.Unlock()
	select {
	case <-flight.done:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if flight.err != nil {
		return nil, flight.err
	}
	return cloneProviders(flight.providers), nil
}

// lead performs one coalesced read on its own deadline, so a caller that
// stops waiting never cancels it and its result still fills the cache.
func (s *Service) lead(key string, account domain.Account, flight *readFlight) {
	requestCtx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	creds, readErr := s.readCredentials(requestCtx, account)
	var providers []Provider
	if readErr == nil {
		providers, readErr = s.readLeader(requestCtx, account, creds, flight)
	}
	if readErr == nil {
		latest, latestErr := s.readCredentials(requestCtx, account)
		if latestErr != nil {
			readErr = latestErr
		} else if latest.fingerprints() != creds.fingerprints() {
			providers = s.statusRows(latest, "credential changed while usage was fetched")
		}
	}
	flight.providers = cloneProviders(providers)
	flight.err = readErr
	s.mu.Lock()
	if s.flight[key] == flight {
		delete(s.flight, key)
	}
	s.mu.Unlock()
	close(flight.done)
}

func (s *Service) readLeader(ctx context.Context, account domain.Account, creds credentials, flight *readFlight) ([]Provider, error) {
	claude, err := s.readProvider(ctx, account, creds.claude, "claude", flight)
	if err != nil {
		return nil, err
	}
	codex, err := s.readProvider(ctx, account, creds.codex, "codex", flight)
	if err != nil {
		return nil, err
	}
	return []Provider{claude, codex}, nil
}

func (s *Service) readCredentials(ctx context.Context, account domain.Account) (credentials, error) {
	if err := ctx.Err(); err != nil {
		return credentials{}, err
	}
	if account.Login.Added() {
		return s.loginCredentials(account), nil
	}
	claudeBytes, claudeErr := s.homes.ReadCredential(account.Member, claudeCredentialFile, maxCredentialBytes)
	if err := ctx.Err(); err != nil {
		return credentials{}, err
	}
	codexBytes, codexErr := s.homes.ReadCredential(account.Member, codexCredentialFile, maxCredentialBytes)
	if err := ctx.Err(); err != nil {
		return credentials{}, err
	}
	return credentials{
		claude: s.consoleCredential(account.Member, parseClaudeCredential(claudeBytes, claudeErr, s.now())),
		codex:  parseCodexCredential(codexBytes, codexErr, s.now()),
	}, nil
}

// loginCredentials reads an added Claude Code or Codex login from its
// own directory. API billing has no subscription usage windows.
func (s *Service) loginCredentials(account domain.Account) credentials {
	identity, err := s.logins.Identity(account.Member, "claude", account.Login)
	recorded, codexErr := s.logins.Identity(account.Member, "codex", account.Login)
	if !errors.Is(codexErr, fs.ErrNotExist) {
		unavailable := credential{status: "unavailable", err: "cannot verify login identity", fingerprint: fingerprint("unknown-login")}
		if codexErr != nil || !errors.Is(err, fs.ErrNotExist) {
			return credentials{claude: unavailable, codex: unavailable}
		}
		data, readErr := s.logins.ReadCredential(account.Member, "codex", account.Login, maxCredentialBytes)
		other := credential{status: "unsupported", err: "this is a Codex login", fingerprint: fingerprint("claude-other-login")}
		if got, parseErr := memberhome.CodexIdentity(data); readErr != nil || parseErr != nil || got != recorded {
			return credentials{claude: other, codex: unavailable}
		}
		return credentials{claude: other, codex: parseCodexCredential(data, nil, s.now())}
	}
	codex := credential{status: "unsupported", err: "this is a Claude Code login", fingerprint: fingerprint("codex-added-login")}
	if err != nil {
		return credentials{claude: credential{status: "unavailable", err: "credential file unavailable", fingerprint: fingerprint("claude-read-error")}, codex: codex}
	}
	if identity.Kind == memberhome.LoginConsole {
		return credentials{claude: credential{status: "unsupported", err: "an Anthropic Console sign-in is billed by the API and has no usage windows", fingerprint: fingerprint("claude-console-login")}, codex: codex}
	}
	data, readErr := s.logins.ReadCredential(account.Member, "claude", account.Login, maxCredentialBytes)
	return credentials{claude: parseClaudeCredential(data, readErr, s.now()), codex: codex}
}

// consoleCredential replaces a missing or signed-out subscription login
// with the Anthropic Console sign-in Claude Code then uses, which the API
// bills and no usage window measures. A sign-in the server cannot read
// leaves what the login file says; the row is read by everyone the account
// is shared with, so it does not carry the error.
func (s *Service) consoleCredential(account domain.MemberID, cred credential) credential {
	if !cred.absent && !cred.signedOut {
		return cred
	}
	own, err := s.homes.OwnerLogin(account, "claude")
	switch {
	case err != nil:
		cred.err += "; a sign-in outside the login file cannot be read"
		return cred
	case own == nil:
		return cred
	}
	return credential{
		status:      "unsupported",
		err:         "Anthropic Console sign-in (~/" + own.File + ") is billed by the API and has no usage windows",
		fingerprint: fingerprint("claude-console", own.File, own.Stamp),
	}
}

func (c credentials) fingerprints() [2]string {
	return [2]string{c.claude.fingerprint, c.codex.fingerprint}
}

func (s *Service) readProvider(ctx context.Context, account domain.Account, cred credential, provider string, flight *readFlight) (Provider, error) {
	now := s.now().UTC()
	key := cacheKey{account: account.String(), provider: provider}
	state, changed := s.prepareState(key, cred.fingerprint)
	if changed && s.LoginChanged != nil {
		s.LoginChanged(account, provider)
	}
	if cred.status != "ok" {
		s.clearState(key, cred.fingerprint)
		return credentialProvider(provider, cred, now), nil
	}
	if state.success && !state.retryAt.IsZero() {
		if now.Before(state.retryAt) {
			return staleProvider(state.provider, now, state.failureError, state.retryAt), nil
		}
	}
	if state.success && state.retryAt.IsZero() && !flight.refresh && now.Sub(state.fetchedAt) < cacheTTL && !windowsExpired(state.provider.Windows, now) {
		flight.cached = true
		return cloneProvider(state.provider), nil
	}
	if state.success && windowsExpired(state.provider.Windows, now) && now.Sub(state.lastAttempt) < requestFloor {
		return staleProvider(state.provider, now, "quota window elapsed; refresh is cooling down", addDuration(now, requestFloor)), nil
	}
	if !state.retryAt.IsZero() && now.Before(state.retryAt) {
		return cachedOrUnavailable(state, provider, cred, now, "provider requested a retry later", state.retryAt), nil
	}
	if !state.lastAttempt.IsZero() && now.Before(state.lastAttempt.Add(requestFloor)) {
		return cachedOrUnavailable(state, provider, cred, now, "quota request cooldown", state.lastAttempt.Add(requestFloor)), nil
	}

	s.markAttempt(key, cred.fingerprint, now)
	var result usageResult
	var err error
	if provider == "claude" {
		result, err = fetchClaude(ctx, cred.token)
	} else {
		result, err = fetchCodex(ctx, cred.token, cred.accountID)
	}
	if err != nil {
		if ctx.Err() != nil {
			return Provider{}, ctx.Err()
		}
		status, safeErr, retryAt := classifyFetchError(err, s.now().UTC())
		s.markFailure(key, cred.fingerprint, status, safeErr, retryAt)
		state = s.getState(key, cred.fingerprint)
		if state.success {
			return staleProvider(state.provider, now, state.failureError, state.retryAt), nil
		}
		return failedProvider(provider, cred.plan, status, now, retryAt, safeErr), nil
	}

	plan := result.plan
	if plan == "" {
		plan = cred.plan
	}
	measured := Provider{
		Provider:    provider,
		Status:      "ok",
		Windows:     cloneWindows(result.windows),
		CreditNotes: result.creditNotes,
		Plan:        plan,
		UpdatedAt:   pointerTime(now),
		CheckedAt:   now,
	}
	s.markSuccess(key, cred.fingerprint, measured, result.balance, now)
	if result.balance.increasedFrom(state.balance) && s.LoginChanged != nil {
		s.LoginChanged(account, provider)
	}
	return cloneProvider(measured), nil
}

type usageResult struct {
	windows     []Window
	creditNotes []string
	balance     claudeMoney
	plan        string
}

func (s *Service) prepareState(key cacheKey, fingerprint string) (cacheState, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, ok := s.cache[key]
	changed := ok && state.fingerprint != fingerprint
	if !ok || changed {
		state = cacheState{fingerprint: fingerprint}
		s.cache[key] = state
	}
	return state, changed
}

func (s *Service) clearState(key cacheKey, fingerprint string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cache[key] = cacheState{fingerprint: fingerprint}
}

func (s *Service) getState(key cacheKey, fingerprint string) cacheState {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.cache[key]
	if state.fingerprint != fingerprint {
		return cacheState{fingerprint: fingerprint}
	}
	return state
}

func (s *Service) markAttempt(key cacheKey, fingerprint string, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.cache[key]
	if state.fingerprint == fingerprint {
		state.lastAttempt = at
		s.cache[key] = state
	}
}

func (s *Service) markFailure(key cacheKey, fingerprint, status, reason string, retryAt time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.cache[key]
	if state.fingerprint == fingerprint {
		state.retryAt = retryAt
		state.failureStatus = status
		state.failureError = reason
		s.cache[key] = state
	}
}

func (s *Service) markSuccess(key cacheKey, fingerprint string, provider Provider, balance claudeMoney, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if state := s.cache[key]; state.fingerprint == fingerprint {
		state.provider = cloneProvider(provider)
		if balance.Amount != nil {
			state.balance = balance
		}
		state.success = true
		state.fetchedAt = at
		state.lastAttempt = at
		state.retryAt = time.Time{}
		state.failureStatus = ""
		state.failureError = ""
		s.cache[key] = state
	}
}

func credentialProvider(provider string, cred credential, now time.Time) Provider {
	status := cred.status
	if status == "" {
		status = "error"
	}
	return Provider{Provider: provider, Status: status, Plan: cred.plan, CheckedAt: now, Error: cred.err}
}

func failedProvider(provider, plan, status string, now time.Time, retryAt time.Time, errText string) Provider {
	result := Provider{Provider: provider, Status: status, Plan: plan, CheckedAt: now, Error: errText}
	if !retryAt.IsZero() {
		result.RetryAt = pointerTime(retryAt)
	}
	return result
}

func cachedOrUnavailable(state cacheState, provider string, cred credential, now time.Time, reason string, retryAt time.Time) Provider {
	if state.failureError != "" {
		if state.success {
			return staleProvider(state.provider, now, state.failureError, state.retryAt)
		}
		status := state.failureStatus
		if status == "" {
			status = "unavailable"
		}
		return failedProvider(provider, cred.plan, status, now, state.retryAt, state.failureError)
	}
	if state.success {
		return staleProvider(state.provider, now, reason, retryAt)
	}
	return failedProvider(provider, cred.plan, "unavailable", now, retryAt, reason)
}

// Recent reports whether p holds what the vendor reported less than the
// request floor before now, which a fresh read within the floor is answered
// with as a stale row.
func Recent(p Provider, now time.Time) bool {
	return p.Status == "ok" || p.Status == "stale" && p.UpdatedAt != nil && now.Sub(*p.UpdatedAt) < requestFloor
}

func staleProvider(cached Provider, now time.Time, reason string, retryAt time.Time) Provider {
	result := cloneProvider(cached)
	result.Status = "stale"
	result.CheckedAt = now
	result.Error = reason
	result.RetryAt = pointerIfTime(retryAt)
	filtered := result.Windows[:0]
	for _, window := range result.Windows {
		if window.ResetsAt != nil && !now.Before(*window.ResetsAt) {
			continue
		}
		filtered = append(filtered, window)
	}
	result.Windows = filtered
	return result
}

// windowsExpired reports whether windows must be read again before the cache
// ends. A model_scoped window's reset ends no reading, which every other
// launch still goes by: ModelWindows leaves it out.
func windowsExpired(windows []Window, now time.Time) bool {
	for _, window := range windows {
		if !strings.HasPrefix(window.ID, modelScopedID) && window.ResetsAt != nil && !now.Before(*window.ResetsAt) {
			return true
		}
	}
	return false
}

func (s *Service) statusRows(creds credentials, reason string) []Provider {
	now := s.now().UTC()
	return []Provider{
		statusRow("claude", creds.claude, now, reason),
		statusRow("codex", creds.codex, now, reason),
	}
}

func statusRow(provider string, cred credential, now time.Time, reason string) Provider {
	if cred.status != "ok" {
		return credentialProvider(provider, cred, now)
	}
	return failedProvider(provider, cred.plan, "unavailable", now, now.Add(errorRetryFloor), reason)
}

func parseJSON(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return errors.New("trailing JSON")
		}
		return err
	}
	return nil
}

func fingerprint(parts ...string) string {
	h := sha256.New()
	for _, part := range parts {
		_, _ = io.WriteString(h, part)
		_, _ = io.WriteString(h, "\x00")
	}
	return hex.EncodeToString(h.Sum(nil))
}

func sortedScopes(scopes []string) string {
	copyScopes := append([]string(nil), scopes...)
	sort.Strings(copyScopes)
	return strings.Join(copyScopes, "\x00")
}

func pointerTime(value time.Time) *time.Time {
	value = value.UTC()
	return &value
}

func addDuration(now time.Time, duration time.Duration) time.Time {
	return now.Add(duration)
}

func pointerIfTime(value time.Time) *time.Time {
	if value.IsZero() {
		return nil
	}
	return pointerTime(value)
}

func cloneProviders(in []Provider) []Provider {
	out := make([]Provider, len(in))
	for i := range in {
		out[i] = cloneProvider(in[i])
	}
	return out
}

func cloneProvider(in Provider) Provider {
	out := in
	out.Windows = cloneWindows(in.Windows)
	out.CreditNotes = slices.Clone(in.CreditNotes)
	if in.UpdatedAt != nil {
		out.UpdatedAt = pointerTime(*in.UpdatedAt)
	}
	if in.RetryAt != nil {
		out.RetryAt = pointerTime(*in.RetryAt)
	}
	return out
}

func cloneWindows(in []Window) []Window {
	if in == nil {
		return nil
	}
	out := make([]Window, len(in))
	for i := range in {
		out[i] = in[i]
		if in[i].ResetsAt != nil {
			out[i].ResetsAt = pointerTime(*in[i].ResetsAt)
		}
	}
	return out
}

func classifyFetchError(err error, now time.Time) (string, string, time.Time) {
	var httpErr *httpStatusError
	if errors.As(err, &httpErr) {
		return httpErr.status, httpErr.reason, httpErr.retryAt
	}
	var responseErr *responseError
	if errors.As(err, &responseErr) {
		return "error", responseErr.reason, now.Add(errorRetryFloor)
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "unavailable", "provider request timed out", now.Add(errorRetryFloor)
	}
	return "unavailable", "provider request unavailable", now.Add(errorRetryFloor)
}

type responseError struct {
	reason string
}

func (e *responseError) Error() string { return e.reason }

type httpStatusError struct {
	status  string
	reason  string
	retryAt time.Time
}

func (e *httpStatusError) Error() string { return e.reason }

func safeHTTPError(status int, headers http.Header, now time.Time) error {
	retryAt := now.Add(errorRetryFloor)
	if status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable {
		retryAt = retryAfter(headers.Get("Retry-After"), now)
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return &httpStatusError{status: "unauthenticated", reason: "provider rejected the OAuth credential", retryAt: retryAt}
	case http.StatusTooManyRequests:
		return &httpStatusError{status: "unavailable", reason: "provider rate limit reached", retryAt: retryAt}
	default:
		return &httpStatusError{status: "error", reason: fmt.Sprintf("provider returned HTTP %d", status), retryAt: retryAt}
	}
}

func retryAfter(raw string, now time.Time) time.Time {
	deadline := now.Add(errorRetryFloor)
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return deadline
	}
	if seconds, err := time.ParseDuration(raw + "s"); err == nil && seconds > 0 {
		if seconds > 7*24*time.Hour {
			seconds = 7 * 24 * time.Hour
		}
		candidate := now.Add(seconds)
		if candidate.After(deadline) {
			return candidate
		}
		return deadline
	}
	if parsed, err := http.ParseTime(raw); err == nil {
		maximum := now.Add(7 * 24 * time.Hour)
		if parsed.After(maximum) {
			return maximum
		}
		if parsed.After(deadline) {
			return parsed.UTC()
		}
	}
	return deadline
}

func readResponse(resp *http.Response) ([]byte, error) {
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxUsageBodyBytes+1))
	if err != nil {
		return nil, errors.New("provider response could not be read")
	}
	if len(body) > maxUsageBodyBytes {
		return nil, errors.New("provider response exceeded size limit")
	}
	return body, nil
}
