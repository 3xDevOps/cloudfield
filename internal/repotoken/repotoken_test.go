package repotoken

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fixture is a broker and a forge with made-up data: team tabcdefghijkl
// installed example/alpha and example/beta, team tmnopqrstuvw only
// example/beta. The broker reads the team from a header the test's
// transport sets, standing in for the identity of the connection.
type fixture struct {
	broker *httptest.Server
	forge  *httptest.Server
	mu     sync.Mutex
	minted map[string]string
	reply  func(w http.ResponseWriter, repository string) bool
}

var installed = map[string][]string{
	"tabcdefghijkl": {"example/alpha", "example/beta"},
	"tmnopqrstuvw":  {"example/beta"},
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{minted: map[string]string{}}
	f.broker = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Repository string `json:"repository"`
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/repository-token" || json.NewDecoder(r.Body).Decode(&req) != nil {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_request"}`))
			return
		}
		allowed := false
		for _, repository := range installed[r.Header.Get("X-Test-Team")] {
			allowed = allowed || repository == req.Repository
		}
		if !allowed {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"denied"}`))
			return
		}
		if f.reply != nil && f.reply(w, req.Repository) {
			return
		}
		f.mu.Lock()
		token := fmt.Sprintf("test-token-%d", len(f.minted))
		f.minted[token] = req.Repository
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]string{"token": token, "expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)})
	}))
	t.Cleanup(f.broker.Close)
	f.forge = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		repository := f.minted[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		f.mu.Unlock()
		if repository == "" || r.URL.Path != "/repos/"+repository {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(f.forge.Close)
	return f
}

type teamTransport struct {
	team string
	base http.RoundTripper
}

func (t teamTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("X-Test-Team", t.team)
	return t.base.RoundTrip(r)
}

func (f *fixture) client(t *testing.T, team string) *Client {
	t.Helper()
	c, err := New(f.broker.URL, &http.Client{Transport: teamTransport{team, f.broker.Client().Transport}})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (f *fixture) forgeStatus(t *testing.T, token, repository string) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, f.forge.URL+"/repos/"+repository, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

func TestTokenReachesOnlyItsRepository(t *testing.T) {
	f := newFixture(t)
	token, err := f.client(t, "tabcdefghijkl").Token(context.Background(), "example/alpha")
	if err != nil {
		t.Fatal(err)
	}
	if left := time.Until(token.ExpiresAt); left <= 0 || left > MaxLifetime+clockSkew {
		t.Fatalf("lifetime %s, want within (0, %s]", left, MaxLifetime)
	}
	if got := f.forgeStatus(t, token.Value, "example/alpha"); got != http.StatusOK {
		t.Fatalf("example/alpha with its own token: %d", got)
	}
	if got := f.forgeStatus(t, token.Value, "example/beta"); got != http.StatusNotFound {
		t.Fatalf("example/beta with the token of example/alpha: %d, want 404", got)
	}
}

func TestOtherTeamIsDeniedBeforeAToken(t *testing.T) {
	f := newFixture(t)
	_, err := f.client(t, "tmnopqrstuvw").Token(context.Background(), "example/alpha")
	if !errors.Is(err, ErrDenied) {
		t.Fatalf("got %v, want ErrDenied", err)
	}
	if len(f.minted) != 0 {
		t.Fatalf("the broker minted %d tokens for a denied request", len(f.minted))
	}
	if _, err = f.client(t, "tmnopqrstuvw").Token(context.Background(), "example/beta"); err != nil {
		t.Fatalf("its own repository: %v", err)
	}
}

func TestRefusedReplies(t *testing.T) {
	stamp := func(d time.Duration) string { return time.Now().Add(d).UTC().Format(time.RFC3339) }
	cases := []struct {
		name  string
		reply func(w http.ResponseWriter, repository string) bool
		want  string
	}{
		{"expired", func(w http.ResponseWriter, _ string) bool {
			_, _ = fmt.Fprintf(w, `{"token":"test-token","expires_at":%q}`, stamp(-time.Second))
			return true
		}, "expired"},
		{"over an hour", func(w http.ResponseWriter, _ string) bool {
			_, _ = fmt.Fprintf(w, `{"token":"test-token","expires_at":%q}`, stamp(2*time.Hour))
			return true
		}, "over the 1h0m0s limit"},
		{"no expiry", func(w http.ResponseWriter, _ string) bool {
			_, _ = w.Write([]byte(`{"token":"test-token"}`))
			return true
		}, "expiry"},
		{"no token", func(w http.ResponseWriter, _ string) bool {
			_, _ = fmt.Fprintf(w, `{"token":"","expires_at":%q}`, stamp(time.Minute))
			return true
		}, "no usable token"},
		{"token with a line break", func(w http.ResponseWriter, _ string) bool {
			_, _ = fmt.Fprintf(w, `{"token":"test\ntoken","expires_at":%q}`, stamp(time.Minute))
			return true
		}, "no usable token"},
		{"too large", func(w http.ResponseWriter, _ string) bool {
			_, _ = w.Write([]byte(`{"token":"` + strings.Repeat("a", maxReply) + `"}`))
			return true
		}, "bytes"},
		{"unavailable", func(w http.ResponseWriter, _ string) bool {
			w.WriteHeader(http.StatusServiceUnavailable)
			return true
		}, ErrUnavailable.Error()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.reply = tc.reply
			token, err := f.client(t, "tabcdefghijkl").Token(context.Background(), "example/alpha")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error holding %q", err, tc.want)
			}
			if token != (Token{}) {
				t.Fatalf("a refused reply returned %+v", token)
			}
		})
	}
}

func TestRedirectIsNotFollowed(t *testing.T) {
	f := newFixture(t)
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("the request followed a redirect")
	}))
	t.Cleanup(other.Close)
	f.reply = func(w http.ResponseWriter, _ string) bool {
		w.Header().Set("Location", other.URL+"/v1/repository-token")
		w.WriteHeader(http.StatusTemporaryRedirect)
		return true
	}
	_, err := f.client(t, "tabcdefghijkl").Token(context.Background(), "example/alpha")
	if err == nil || !strings.Contains(err.Error(), "307") {
		t.Fatalf("got %v, want the redirect refused", err)
	}
}

func TestRequestNamesOneRepository(t *testing.T) {
	f := newFixture(t)
	c := f.client(t, "tabcdefghijkl")
	for _, repository := range []string{"", "example", "example/alpha/extra", "example/alpha example/beta", "https://github.com/example/alpha"} {
		if _, err := c.Token(context.Background(), repository); err == nil {
			t.Errorf("%q was sent to the broker", repository)
		}
	}
	if len(f.minted) != 0 {
		t.Fatalf("minted %d tokens", len(f.minted))
	}
}

func TestNewRefusesOtherURLs(t *testing.T) {
	for _, base := range []string{"http://broker.example", "https://broker.example/path", "https://user@broker.example", "https://broker.example?x=1", "broker.example"} {
		if _, err := New(base, http.DefaultClient); err == nil {
			t.Errorf("New(%q) succeeded", base)
		}
	}
	if _, err := New("https://broker.example", nil); err == nil {
		t.Error("New without a client succeeded")
	}
}
