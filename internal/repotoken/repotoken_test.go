package repotoken

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	if left := time.Until(token.ExpiresAt); left <= 0 || left > MaxLifetime {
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

// writePair writes a made-up self-signed certificate and its key in dir.
func writePair(t *testing.T, dir, name string) (certFile, keyFile string) {
	t.Helper()
	public, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, public, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certFile, keyFile = filepath.Join(dir, name+".pem"), filepath.Join(dir, name+".key")
	if err = os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile
}

func TestNewTLSPresentsItsCertificateAndTrustsOnlyItsAuthorities(t *testing.T) {
	dir := t.TempDir()
	var presented string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, signs := r.TLS.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
		if !signs || r.TLS.Version != tls.VersionTLS13 || r.Header.Get(TeamCertificateHeader) != "made-up.team-certificate" || r.Header.Get(KeyCertificateHeader) != "made-up.key-certificate" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		presented = r.TLS.PeerCertificates[0].Subject.CommonName
		_, _ = fmt.Fprintf(w, `{"token":"test-token","expires_at":%q}`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	})
	server := httptest.NewUnstartedServer(handler)
	server.TLS = &tls.Config{ClientAuth: tls.RequireAnyClientCert}
	server.StartTLS()
	t.Cleanup(server.Close)
	ca := filepath.Join(dir, "broker-ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	certFile, keyFile := writePair(t, dir, "controller")
	team, keyCert := filepath.Join(dir, "team"), filepath.Join(dir, "key")
	for file, document := range map[string]string{team: "made-up.team-certificate\n", keyCert: "made-up.key-certificate\n"} {
		if err := os.WriteFile(file, []byte(document), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c, err := NewTLS(server.URL, ca, certFile, keyFile, team, keyCert)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Token(context.Background(), "example/alpha"); err != nil || presented != "controller" {
		t.Fatalf("the broker saw %q: %v", presented, err)
	}
	// Pinned to another authority, the same broker is not trusted.
	if c, err = NewTLS(server.URL, certFile, certFile, keyFile, team, keyCert); err != nil {
		t.Fatal(err)
	}
	presented = ""
	if _, err = c.Token(context.Background(), "example/alpha"); err == nil || presented != "" || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("a broker its authorities did not sign: %v, want the connection refused", err)
	}
	if _, err = NewTLS(server.URL, certFile+".missing", certFile, keyFile, team, keyCert); err == nil {
		t.Error("NewTLS without certificate authorities succeeded")
	}
	if _, err = NewTLS(server.URL, ca, certFile, certFile, team, keyCert); err == nil {
		t.Error("NewTLS without a key succeeded")
	}
	if _, err = NewTLS(server.URL, ca, certFile, keyFile, team, certFile); err == nil {
		t.Error("NewTLS with a key certificate of several lines succeeded")
	}
	// A renewed document is sent without a new client.
	if c, err = NewTLS(server.URL, ca, certFile, keyFile, team, keyCert); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(team, []byte("made-up.another-team\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Token(context.Background(), "example/alpha"); !errors.Is(err, ErrDenied) {
		t.Fatalf("with a team certificate the broker does not know: %v, want ErrDenied", err)
	}
}

func TestATokenLastsAnHourAtMost(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for seconds, accepted := range map[int]bool{0: false, 1: true, 3600: true, 3601: false} {
		f := newFixture(t)
		f.reply = func(w http.ResponseWriter, _ string) bool {
			_, _ = fmt.Fprintf(w, `{"token":"test-token","expires_at":%q}`, now.Add(time.Duration(seconds)*time.Second).Format(time.RFC3339))
			return true
		}
		c := f.client(t, "tabcdefghijkl")
		c.now = func() time.Time { return now }
		if _, err := c.Token(context.Background(), "example/alpha"); (err == nil) != accepted {
			t.Errorf("a token with %d s to live: %v, accepted should be %v", seconds, err, accepted)
		}
	}
}
