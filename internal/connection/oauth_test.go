package connection

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/connection/connectiontest"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type oauthTest struct {
	*SignIns
	db           *testStore
	auth         *connectiontest.OAuth
	tracker      *connectiontest.Tracker
	p            Person
	block        chan struct{}
	startRefresh chan struct{}
	pause        atomic.Bool
}

func testOAuth(t *testing.T) *oauthTest {
	t.Helper()
	ctx := t.Context()
	f := &oauthTest{
		db:           fakeStore("oauth"),
		auth:         connectiontest.NewOAuth(),
		tracker:      connectiontest.NewTracker(),
		p:            Person{Member: "member", Device: "laptop"},
		block:        make(chan struct{}),
		startRefresh: make(chan struct{}, 1),
	}
	f.auth.BaseURL = testOrigin
	f.auth.Resource = testOrigin + "/mcp"
	f.auth.Account = "reader"
	f.tracker.Account = f.auth.Authorize
	n := testNetwork(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mcp" {
			f.tracker.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/token" && f.pause.Load() {
			f.startRefresh <- struct{}{}
			select {
			case <-f.block:
			case <-r.Context().Done():
				return
			}
		}
		f.auth.ServeHTTP(w, r)
	}))
	s, err := OpenSignIns(ctx, t.TempDir(), f.db, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.SignIns = s
	s.net = n
	t.Cleanup(func() { _ = s.Close() })
	options, err := n.discover(ctx, f.auth.Resource, OAuthConfig{ClientMode: "dynamic", Scopes: []string{"read"}})
	if err != nil {
		t.Fatal(err)
	}
	c := f.db.configs["one"]
	c.OAuthMode = options.ClientMode
	c.OAuthDigest = OAuthDigest(options)
	_, err = s.Configure(ctx, c.Endpoint, options, "", c.Disabled, func() (domain.Connection, error) { f.db.configs[c.ID] = c; return c, nil })
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *oauthTest) start(t *testing.T) (protocol.ConnectionSignInResult, protocol.ConnectionReturn) {
	t.Helper()
	port := 0
	if f.p.Device != "" {
		port = 45987
	}
	a, err := f.Handle(t.Context(), f.p, protocol.MethodConnectionSignInStart, protocol.ConnectionSignInParams{ConnectionID: "one", Generation: 1, Port: port}, allow)
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Handle) != 43 || len(a.State) != 43 || a.State == a.Handle {
		t.Fatal("opaque values")
	}
	req := httptest.NewRequest("GET", a.AuthorizationURL, nil)
	rec := httptest.NewRecorder()
	f.auth.ServeHTTP(rec, req)
	if rec.Code != 302 {
		t.Fatal(rec.Code)
	}
	callback := httptest.NewRequest("GET", rec.Header().Get("Location"), nil)
	result, ok := protocol.ConnectionCallback(callback)
	if !ok || result.State != a.State {
		t.Fatal("callback")
	}
	return a, result
}

func (f *oauthTest) login(t *testing.T) domain.ConnectionMember {
	t.Helper()
	a, r := f.start(t)
	result, err := f.Handle(t.Context(), f.p, protocol.MethodConnectionSignInFinish, protocol.ConnectionSignInParams{Handle: a.Handle, ConnectionReturn: r}, allow)
	if err != nil || result.Status != "active" {
		t.Fatal(result.Status, err)
	}
	m, _ := f.db.GetConnectionMember(t.Context(), f.p.Member, "one", 1)
	return m
}

func TestConnectionOAuthDiscoveryAndRegistration(t *testing.T) {
	f := testOAuth(t)
	for range 2 {
		a, _ := f.start(t)
		u, _ := url.Parse(a.AuthorizationURL)
		q := u.Query()
		if q.Get("redirect_uri") != "http://127.0.0.1:45987/connection/callback" ||
			q.Get("resource") != f.auth.Resource ||
			q.Get("scope") != "read" ||
			q.Get("code_challenge_method") != "S256" {
			t.Fatal("authorization binding")
		}
	}
	if f.auth.Count("", "register") != 1 {
		t.Fatal("registration count")
	}
	f.login(t)
	if f.tracker.Count("reader", "tools/list") != 1 {
		t.Fatal("member probe")
	}
	for _, test := range []string{"oidc", "resource", "s256", "issuer", "scope", "duplicate"} {
		t.Run(test, func(t *testing.T) {
			n := testNetwork(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/mcp":
					w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+testOrigin+`/custom"`)
					w.WriteHeader(401)
				case "/custom":
					resource := f.auth.Resource
					if test == "resource" {
						resource += "/"
					}
					_, _ = fmt.Fprintf(w, `{"resource":%q,"authorization_servers":[%q]}`, resource, testOrigin)
				case "/.well-known/openid-configuration":
					issuer, method, scope, extra := testOrigin, "S256", "read", ""
					switch test {
					case "issuer":
						issuer += "/"
					case "s256":
						method = "plain"
					case "scope":
						scope = "other"
					case "duplicate":
						extra = `"issuer":"other",`
					}
					_, _ = fmt.Fprintf(w, `{%s"issuer":%q,"authorization_endpoint":%q,"token_endpoint":%q,"scopes_supported":[%q],"code_challenge_methods_supported":[%q],"response_types_supported":["code"]}`, extra, issuer, testOrigin+"/auth", testOrigin+"/token", scope, method)
				default:
					w.WriteHeader(404)
				}
			}))
			_, err := n.discover(t.Context(), f.auth.Resource, OAuthConfig{ClientMode: "registered", ClientID: "test", AuthMethod: "none", Scopes: []string{"read"}})
			if (err == nil) != (test == "oidc") {
				t.Fatal(err)
			}
		})
	}
}

func TestConnectionReturnToOriginalDeviceOnce(t *testing.T) {
	f := testOAuth(t)
	ctx := t.Context()
	a, r := f.start(t)
	p := protocol.ConnectionSignInParams{Handle: a.Handle, ConnectionReturn: r}
	finish := func(person Person, params protocol.ConnectionSignInParams, check func(context.Context) error) error {
		_, err := f.Handle(ctx, person, protocol.MethodConnectionSignInFinish, params, check)
		return err
	}
	other := f.p
	other.Device = "phone"
	if finish(other, p, allow) == nil {
		t.Fatal("wrong device")
	}
	if finish(f.p, p, func(context.Context) error { return errChanged }) == nil {
		t.Fatal("revoked")
	}
	for _, what := range []string{"state", "issuer", "missing", "cancel", "expired", "denied"} {
		a, r = f.start(t)
		p = protocol.ConnectionSignInParams{Handle: a.Handle, ConnectionReturn: r}
		switch what {
		case "state":
			p.State += "a"
		case "issuer":
			p.Issuer += "/"
		case "missing":
			p.Issuer = ""
		case "cancel":
			_, _ = f.Handle(ctx, f.p, protocol.MethodConnectionSignInCancel, protocol.ConnectionSignInParams{Handle: p.Handle}, allow)
		case "expired":
			f.mu.Lock()
			f.pending[owner{f.p.Member, "one"}].expires = time.Now()
			f.mu.Unlock()
		case "denied":
			p.Error = "access_denied"
			p.Code = ""
		}
		if finish(f.p, p, allow) == nil {
			t.Fatal(what)
		}
	}
	if f.auth.Count("reader", "authorization_code") != 0 {
		t.Fatal("unexpected exchange")
	}
	a, r = f.start(t)
	p = protocol.ConnectionSignInParams{Handle: a.Handle, ConnectionReturn: r}
	var group sync.WaitGroup
	var ok atomic.Int32
	for range 6 {
		group.Go(func() {
			if finish(f.p, p, allow) == nil {
				ok.Add(1)
			}
		})
	}
	group.Wait()
	if ok.Load() != 1 || f.auth.Count("reader", "authorization_code") != 1 {
		t.Fatal(ok.Load())
	}
}

func TestConnectionSignInReturnOutsideInitiatingBrowser(t *testing.T) {
	f := testOAuth(t)
	f.p = Person{Member: "member", Peer: "100.64.0.1", Origin: "https://dashboard.example", Tab: "app"}
	a, r := f.start(t)
	if !strings.Contains(a.AuthorizationURL, url.QueryEscape(f.p.Origin+protocol.ConnectionCallbackPath)) {
		t.Fatal("configured callback")
	}
	params := protocol.ConnectionSignInParams{Handle: a.Handle}
	poll := func(p Person) (protocol.ConnectionSignInResult, error) {
		return f.Handle(t.Context(), p, protocol.MethodConnectionSignInFinish, params, allow)
	}
	if res, err := poll(f.p); err != nil || !res.Pending {
		t.Fatal(err)
	}
	browser := f.p
	browser.Tab = ""
	browser.Peer = "100.64.0.2"
	if f.Return(browser, r) {
		t.Fatal("wrong peer")
	}
	browser.Peer = f.p.Peer
	if !f.Return(browser, r) || f.Return(browser, r) {
		t.Fatal("callback once")
	}
	if _, err := poll(browser); err == nil {
		t.Fatal("browser finished")
	}
	if res, err := poll(f.p); err != nil || res.Status != "active" {
		t.Fatal(err)
	}
}

func TestConnectionClientSecretBoundToGenerationAndIssuer(t *testing.T) {
	f := testOAuth(t)
	ctx := t.Context()
	c := f.db.configs["one"]
	var got atomic.Int32
	f.net = testNetwork(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, password, ok := r.BasicAuth()
		if r.URL.Path != "/token" || !ok || password != "made-up-secret" {
			t.Error("token endpoint")
		}
		got.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"access","token_type":"Bearer","scope":"write"}`)
	}))
	opts, _ := f.OAuth(ctx, c)
	opts.ClientMode = "registered"
	opts.ClientID = "sample"
	opts.AuthMethod = "client_secret_basic"
	opts.AnyPort = true
	c.Generation++
	c.OAuthMode = opts.ClientMode
	c.OAuthDigest = OAuthDigest(opts)
	_, err := f.Configure(ctx, c.Endpoint, opts, "made-up-secret", c.Disabled, func() (domain.Connection, error) { f.db.configs[c.ID] = c; return c, nil })
	if err != nil {
		t.Fatal(err)
	}
	reg, err := f.registration(ctx, c, opts, "http://127.0.0.1:3210/connection/callback")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.net.exchange(ctx, reg, opts.Scopes, url.Values{"code": {"sample-code"}}); err == nil || got.Load() != 1 {
		t.Fatal("scope")
	}
	opts.Issuer += "/changed"
	if _, err = f.registration(ctx, c, opts, reg.RedirectURI); err == nil {
		t.Fatal("changed issuer")
	}
	c.Generation++
	if _, err = f.registration(ctx, c, opts, reg.RedirectURI); err == nil {
		t.Fatal("changed generation")
	}
}

func TestConnectionEightCallersOneRotation(t *testing.T) {
	f := testOAuth(t)
	m := f.login(t)
	before, err := f.credential(t.Context(), m, "")
	if err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			after, err := f.credential(t.Context(), m, before.Access)
			if err != nil || after.Access == before.Access {
				t.Error("rotation", err)
			}
		})
	}
	group.Wait()
	if n := f.auth.Count("reader", "refresh_token"); n != 1 {
		t.Fatal(n)
	}
}

func TestConnectionRefreshRespectsSignOut(t *testing.T) {
	f := testOAuth(t)
	m := f.login(t)
	before, _ := f.credential(t.Context(), m, "")
	f.pause.Store(true)
	ch := make(chan error, 1)
	go func() { _, err := f.credential(t.Context(), m, before.Access); ch <- err }()
	select {
	case <-f.startRefresh:
	case <-time.After(5 * time.Second):
		t.Fatal("refresh")
	}
	_, err := f.signOut(t.Context(), f.p, "one", m.Epoch)
	close(f.block)
	if err != nil || <-ch == nil {
		t.Fatal("sign out", err)
	}
	if _, err := f.Transport(t.Context(), m, false); err == nil {
		t.Fatal("old session")
	}
}

func TestConnectionRotationRecovery(t *testing.T) {
	f := testOAuth(t)
	m := f.login(t)
	record, _ := f.credential(t.Context(), m, "")
	record.Rotating = true
	if err := f.write(memberFile(m), record); err != nil {
		t.Fatal(err)
	}
	if err := f.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f.path(memberFile(m))); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if got, _ := f.db.GetConnectionMember(t.Context(), m.MemberID, m.ConnectionID, m.Generation); got.State != "needs_signin" {
		t.Fatal(got.State)
	}
}

func TestConnectionWriteSingleSendOnAuthResponse(t *testing.T) {
	for _, status := range []int{401, 403} {
		f := testOAuth(t)
		m := f.login(t)
		f.tracker.CallStatus = status
		ctx := t.Context()
		tr, err := f.Transport(ctx, m, true)
		if err != nil {
			t.Fatal(err)
		}
		session, err := Open(ctx, tr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = session.List(ctx); err != nil {
			t.Fatal(err)
		}
		_, err = session.Call(ctx, "create_issue", json.RawMessage(`{"title":"test"}`))
		_ = session.Close()
		var auth *AuthError
		if !errors.As(err, &auth) ||
			auth.StatusCode != status ||
			f.tracker.Count("reader", "create_issue") != 1 ||
			f.auth.Count("reader", "refresh_token") != 0 {
			t.Fatal(err)
		}
	}
}

func TestConnectionOperationEndsWithSignOut(t *testing.T) {
	s, err := OpenSignIns(t.Context(), t.TempDir(), fakeStore("none"), testProbe)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	ctx := t.Context()
	p := Person{Member: "member", Device: "laptop"}
	result, err := s.Handle(ctx, p, protocol.MethodConnectionSignInStart, protocol.ConnectionSignInParams{ConnectionID: "one", Generation: 1}, allow)
	if err != nil || result.Mode != "none" || result.Status != "active" {
		t.Fatal(err)
	}
	m, _ := s.store.GetConnectionMember(ctx, p.Member, "one", 1)
	op, cancel, err := s.Operation(ctx, m)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	if deadline, ok := op.Deadline(); !ok || time.Until(deadline) > 30*time.Second {
		t.Fatal("deadline")
	}
	params := protocol.ConnectionSignInParams{ConnectionID: "one", Epoch: m.Epoch}
	out, err := s.Handle(ctx, p, protocol.MethodConnectionSignOut, params, allow)
	if err != nil || !out.Changed {
		t.Fatal(err)
	}
	select {
	case <-op.Done():
	case <-time.After(time.Second):
		t.Fatal("sign out")
	}
	params.Epoch = ""
	out, err = s.Handle(ctx, p, protocol.MethodConnectionSignOut, params, allow)
	if err != nil || out.Changed {
		t.Fatal(err)
	}
}

func TestConnectionDisableDropsSecretAndRetainsApproval(t *testing.T) {
	f := testOAuth(t)
	c := f.db.configs["one"]
	ctx := t.Context()
	options, err := f.OAuth(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	options.ClientMode, options.ClientID, options.AuthMethod = "registered", "sample", "client_secret_post"
	c.OAuthMode, c.OAuthDigest = options.ClientMode, OAuthDigest(options)
	for _, disabled := range []bool{false, true} {
		c.Generation++
		c.Disabled = disabled
		secret := "made-up"
		if disabled {
			secret = ""
		}
		_, err = f.Configure(ctx, c.Endpoint, options, secret, c.Disabled, func() (domain.Connection, error) { f.db.configs[c.ID] = c; return c, nil })
		if err != nil {
			t.Fatal(err)
		}
		approved, err := f.approved(c)
		if err != nil || approved.Secret != secret || OAuthDigest(approved.Options) != c.OAuthDigest {
			t.Fatal("approval", err)
		}
	}
}

func TestConnectionReadRefreshAndWriteResponse(t *testing.T) {
	for _, tc := range []struct {
		scenario       string
		write          bool
		status         int
		calls, refresh int
	}{
		{"read401", false, 401, 2, 1}, {"read403", false, 403, 1, 0}, {"lost", true, 0, 1, 0}, {"large", true, 0, 1, 0},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			f := testOAuth(t)
			m := f.login(t)
			f.tracker.CallStatus = tc.status
			f.tracker.LostReply = tc.scenario == "lost"
			if tc.scenario == "large" {
				f.tracker.ReplyBytes = 1 << 20
			}
			ctx := t.Context()
			tr, err := f.Transport(ctx, m, tc.write)
			if err != nil {
				t.Fatal(err)
			}
			session, err := Open(ctx, tr)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = session.List(ctx); err != nil {
				t.Fatal(err)
			}
			_, err = session.Call(ctx, "search_issues", json.RawMessage(`{}`))
			_ = session.Close()
			var auth *AuthError
			if err == nil ||
				tc.status != 0 && (!errors.As(err, &auth) ||
					auth.StatusCode != tc.status) ||
				tc.scenario == "large" && !errors.Is(err, ErrLimit) {
				t.Fatalf("%#v", err)
			}
			if calls, refresh := f.tracker.Count("reader", "search_issues"), f.auth.Count("reader", "refresh_token"); calls != tc.calls ||
				refresh != tc.refresh {
				t.Fatalf("calls %d, refresh %d", calls, refresh)
			}
		})
	}
}

func TestConnectionSignOutDuringExchange(t *testing.T) {
	f := testOAuth(t)
	a, r := f.start(t)
	f.pause.Store(true)
	ch := make(chan error, 1)
	go func() {
		_, err := f.Handle(t.Context(), f.p, protocol.MethodConnectionSignInFinish, protocol.ConnectionSignInParams{Handle: a.Handle, ConnectionReturn: r}, allow)
		ch <- err
	}()
	select {
	case <-f.startRefresh:
	case <-time.After(5 * time.Second):
		t.Fatal("exchange")
	}
	_, err := f.signOut(t.Context(), f.p, "one", "")
	close(f.block)
	if err != nil || <-ch == nil {
		t.Fatal("sign out", err)
	}
	m, _ := f.db.GetConnectionMember(t.Context(), f.p.Member, "one", 1)
	if m.State != "" {
		t.Fatal(m.State)
	}
}

func TestConnectionDashboardIssuerRefusalEndsWait(t *testing.T) {
	f := testOAuth(t)
	f.p = Person{Member: "member", Origin: "https://dashboard.example", Peer: "100.64.0.1", Tab: "original"}
	a, r := f.start(t)
	browser := f.p
	browser.Tab = ""
	r.Issuer = ""
	if f.Return(browser, r) {
		t.Fatal("issuer")
	}
	result, err := f.Handle(t.Context(), f.p, protocol.MethodConnectionSignInFinish, protocol.ConnectionSignInParams{Handle: a.Handle}, allow)
	if err == nil || result.Pending || f.auth.Count("reader", "authorization_code") != 0 {
		t.Fatal("issuer refusal")
	}
}

func TestConnectionOAuthResponseBindings(t *testing.T) {
	for _, body := range []string{
		`{"token_type":"bearer","access_token":"one","access_token":"two"}`,
		`{"token_type":"bearer","access_token":"one","error":"outside"}`,
		`{"token_type":"bearer","access_token":"one","expires_in":0}`,
		`{"token_type":"bearer","access_token":"one","scope":"read write"}`,
		`{"token_type":"bearer","access_token":"made-up-code"}`,
		`{"token_type":"bearer","access_token":"made-up-secret"}`,
		`{"token_type":"bearer","access_token":"made-up-verifier"}`,
		`{"token_type":"bearer","access_token":"one","scope":null}`,
		`{"token_type":"other","access_token":"one"}`,
	} {
		n := testNetwork(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, body)
		}))
		_, err := n.exchange(t.Context(), registration{TokenEndpoint: testOrigin + "/token", ClientSecret: "made-up-secret", AuthMethod: "client_secret_post"}, []string{"read"}, url.Values{"code": {"made-up-code"}, "code_verifier": {"made-up-verifier"}})
		if err == nil || strings.Contains(err.Error(), "made-up") || strings.Contains(err.Error(), "outside") {
			t.Fatal("token response")
		}
	}
}

func TestConnectionProtectedResourcePath(t *testing.T) {
	for _, missing := range []bool{false, true} {
		auth := connectiontest.NewOAuth()
		auth.BaseURL, auth.Resource = testOrigin, testOrigin+"/mcp"
		n := testNetwork(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/.well-known/oauth-protected-resource/mcp" {
				if missing {
					w.WriteHeader(404)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"resource":"https://other.example/mcp","authorization_servers":["https://example.com"]}`)
				return
			}
			auth.ServeHTTP(w, r)
		}))
		_, err := n.discover(t.Context(), auth.Resource, OAuthConfig{ClientMode: "dynamic"})
		if (err == nil) != missing {
			t.Fatal(missing, err)
		}
	}
}

func TestConnectionExchangeKeepsPrivateValuesOffResource(t *testing.T) {
	const issuer = "https://issuer.example.com"
	for _, field := range []string{"client_secret", "code_verifier", "code", "refresh_token"} {
		t.Run(field, func(t *testing.T) {
			f := testOAuth(t)
			ctx := t.Context()
			c := f.db.configs["one"]
			var exchange, authenticated atomic.Int32
			f.net = testNetwork(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch "https://" + r.Host + r.URL.Path {
				case c.Endpoint:
					if r.Header.Get("Authorization") != "" {
						authenticated.Add(1)
					}
					w.WriteHeader(http.StatusUnauthorized)
				case testOrigin + "/.well-known/oauth-protected-resource/mcp":
					_, _ = fmt.Fprintf(w, `{"resource":%q,"authorization_servers":[%q]}`, c.Endpoint, issuer)
				case issuer + "/.well-known/oauth-authorization-server":
					_, _ = fmt.Fprintf(w, `{"issuer":%q,"authorization_endpoint":%q,"token_endpoint":%q,"response_types_supported":["code"],"code_challenge_methods_supported":["S256"],"token_endpoint_auth_methods_supported":["client_secret_post"]}`, issuer, issuer+"/authorize", issuer+"/token")
				case issuer + "/token":
					exchange.Add(1)
					access, refresh := "prefix-"+r.PostFormValue(field), "sample-refresh"
					if field == "refresh_token" {
						access = refresh
					} else if r.PostFormValue(field) == "" {
						t.Error("expected exchange field", field)
					}
					_, _ = fmt.Fprintf(w, `{"token_type":"Bearer","access_token":%q,"refresh_token":%q}`, access, refresh)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			o := OAuthConfig{
				ClientMode: "registered", ClientID: "sample", AuthMethod: "client_secret_post", AnyPort: true,
				Issuer: issuer, AuthorizationEndpoint: issuer + "/authorize", TokenEndpoint: issuer + "/token",
			}
			c.Generation++
			c.OAuthMode, c.OAuthDigest = o.ClientMode, OAuthDigest(o)
			_, err := f.Configure(ctx, c.Endpoint, o, "sample-secret", c.Disabled, func() (domain.Connection, error) {
				f.db.configs[c.ID] = c
				return c, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			start, err := f.Handle(ctx, f.p, protocol.MethodConnectionSignInStart, protocol.ConnectionSignInParams{ConnectionID: c.ID, Generation: c.Generation, Port: 45987}, allow)
			if err != nil {
				t.Fatal(err)
			}
			params := protocol.ConnectionSignInParams{Handle: start.Handle, ConnectionReturn: protocol.ConnectionReturn{State: start.State, Code: "sample-code", Issuer: issuer}}
			_, err = f.Handle(ctx, f.p, protocol.MethodConnectionSignInFinish, params, allow)
			var auth *AuthError
			if !errors.As(err, &auth) || auth.Operation != "exchange" || auth.Code != "invalid_response" || exchange.Load() != 1 || authenticated.Load() != 0 {
				t.Fatal("exchange", exchange.Load(), "authenticated requests", authenticated.Load(), err)
			}
		})
	}
}

func TestConnectionTransientRefreshPreservesGrant(t *testing.T) {
	for _, failure := range []string{"temporarily_unavailable", "dns"} {
		t.Run(failure, func(t *testing.T) {
			f := testOAuth(t)
			ctx := t.Context()
			m := f.login(t)
			op, cancel, err := f.Operation(ctx, m)
			if err != nil {
				t.Fatal(err)
			}
			defer cancel()
			before, err := f.readMember(m)
			if err != nil {
				t.Fatal(err)
			}
			original := f.net
			if failure == "dns" {
				f.net.lookup = func(context.Context, string, string) ([]netip.Addr, error) { return nil, errChanged }
			} else {
				f.net = testNetwork(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != "/token" || r.PostFormValue("refresh_token") != before.Refresh {
						t.Error("expected refresh")
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = io.WriteString(w, `{"error":"temporarily_unavailable"}`)
				}))
			}
			_, err = f.credential(ctx, m, before.Access)
			var auth *AuthError
			if !errors.As(err, &auth) || auth.NeedsSignIn || auth.Operation != "refresh" {
				t.Fatal("refresh", err)
			}
			if failure != "dns" && (auth.StatusCode != http.StatusServiceUnavailable || auth.Code != failure) {
				t.Fatal(auth)
			}
			if got, memberErr := f.db.GetConnectionMember(ctx, m.MemberID, m.ConnectionID, m.Generation); memberErr != nil || got != m {
				t.Fatal(got, memberErr)
			}
			if saved, readErr := f.readMember(m); readErr != nil || saved.Refresh != before.Refresh || saved.Access != before.Access {
				t.Fatal("retained grant", readErr)
			}
			f.net = original
			after, err := f.credential(op, m, before.Access)
			if err != nil || after.Epoch != m.Epoch || after.Refresh == before.Refresh || f.auth.Count("reader", "refresh_token") != 1 {
				t.Fatal("retry", err)
			}
		})
	}
}

func TestConnectionRefreshRequiresSignInAfterLostRotationOrInvalidGrant(t *testing.T) {
	for _, failure := range []string{"lost", "invalid_grant"} {
		t.Run(failure, func(t *testing.T) {
			f := testOAuth(t)
			ctx := t.Context()
			m := f.login(t)
			before, err := f.readMember(m)
			if err != nil {
				t.Fatal(err)
			}
			f.net = testNetwork(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if failure == "lost" {
					f.auth.ServeHTTP(httptest.NewRecorder(), r)
					panic(http.ErrAbortHandler)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":"invalid_grant"}`)
			}))
			_, err = f.credential(ctx, m, before.Access)
			var auth *AuthError
			if !errors.As(err, &auth) || !auth.NeedsSignIn {
				t.Fatal(err)
			}
			if failure == "lost" && f.auth.Count("reader", "refresh_token") != 1 {
				t.Fatal("expected one rotation")
			}
			if got, err := f.db.GetConnectionMember(ctx, m.MemberID, m.ConnectionID, m.Generation); err != nil || got.State != "needs_signin" {
				t.Fatal(got, err)
			}
			if _, err := os.Stat(f.path(memberFile(m))); !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
		})
	}
}
