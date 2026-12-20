// Package forgetest is a fake GitHub for tests: git over smart HTTP from
// bare repositories, the REST calls Cloudfield makes, and a record of every
// request and connection it received. It listens on 127.0.0.1 only.
//
// api.github.com serves only the API and github.com only git; f.URL serves
// both. avatars.githubusercontent.com serves the pictures SetAvatar gives. A git child pointed at the forge with GitConfig matches
// http.<url>.* keys after the insteadOf rewrite, so a child that sets
// http.https://github.com/.extraHeader must be given f.URL directly.
package forgetest

import (
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	// Login and Token are the made-up GitHub account every fake repository
	// accepts. Token has no real GitHub token prefix.
	Login = "octocat"
	Token = "forgetest-token-not-a-real-credential"
	// UserID is Login's account id.
	UserID = 1
)

// Request is one HTTP request the forge received. Listener is "forge" for
// github.com and api.github.com, "content" for the githubusercontent hosts.
// Review marks a call that submits, edits or dismisses a review.
type Request struct {
	Listener      string
	Method        string
	Host          string
	Path          string
	Query         string
	Authorization string
	Status        int
	Review        bool
}

type Forge struct {
	// URL is the base of the API and git listener, https://127.0.0.1:<port>.
	URL string
	// CAFile is the PEM certificate both listeners present; it names
	// 127.0.0.1 and the GitHub hosts.
	CAFile string

	tb      testing.TB
	root    string
	gitPath string
	forge   *httptest.Server
	content *httptest.Server
	pool    *x509.CertPool

	mu       sync.Mutex
	requests []*Request
	conns    int
	repos    map[string]*repo
	failures map[string]int
	avatars  map[int64]Avatar
}

// Avatar is what the avatar host answers for an account's picture: Status,
// 200 when 0, with Header and Body. With an ETag, a request whose
// If-None-Match names it is answered 304.
type Avatar struct {
	Status int
	Header http.Header
	Body   []byte
	ETag   string
}

// SetAvatar makes the avatar host answer a for the picture of account id.
func (f *Forge) SetAvatar(id int64, a Avatar) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.avatars[id] = a
}

// New starts a forge with no repositories; tb's cleanup stops it.
func New(tb testing.TB) *Forge {
	tb.Helper()
	gitBin, err := exec.LookPath("git")
	if err != nil {
		tb.Fatalf("forgetest: git is required: %v", err)
	}
	dir := tb.TempDir()
	cert, pemData := newCertificate(tb)
	f := &Forge{
		tb:       tb,
		root:     filepath.Join(dir, "repos"),
		gitPath:  gitBin,
		CAFile:   filepath.Join(dir, "forge-ca.pem"),
		pool:     x509.NewCertPool(),
		repos:    map[string]*repo{},
		failures: map[string]int{},
		avatars:  map[int64]Avatar{},
	}
	if err := os.WriteFile(f.CAFile, pemData, 0o600); err != nil {
		tb.Fatalf("forgetest: %v", err)
	}
	if err := os.MkdirAll(f.root, 0o700); err != nil {
		tb.Fatalf("forgetest: %v", err)
	}
	f.pool.AppendCertsFromPEM(pemData)
	f.forge = f.start(cert, "forge", http.HandlerFunc(f.serveForge))
	f.content = f.start(cert, "content", http.HandlerFunc(f.serveContent))
	f.URL = f.forge.URL
	tb.Cleanup(func() {
		f.forge.Close()
		f.content.Close()
	})
	return f
}

func (f *Forge) start(cert tls.Certificate, listener string, handler http.Handler) *httptest.Server {
	srv := httptest.NewUnstartedServer(f.record(listener, handler))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			f.mu.Lock()
			f.conns++
			f.mu.Unlock()
		}
	}
	srv.StartTLS()
	return srv
}

// Hosts maps each host name the forge serves to its 127.0.0.1 listener.
func (f *Forge) Hosts() map[string]string {
	api, content := f.forge.Listener.Addr().String(), f.content.Listener.Addr().String()
	return map[string]string{
		"github.com":                    api,
		"api.github.com":                api,
		"raw.githubusercontent.com":     content,
		"objects.githubusercontent.com": content,
		"avatars.githubusercontent.com": content,
	}
}

// Transport sends requests for the hosts of Hosts, on any port, to the forge
// and trusts its certificate. Every other host fails to dial.
func (f *Forge) Transport() *http.Transport {
	hosts := f.Hosts()
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	return &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: f.pool, MinVersion: tls.VersionTLS12},
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			target, ok := hosts[host]
			if !ok && host == "127.0.0.1" {
				target, ok = addr, addr == hosts["github.com"] || addr == hosts["raw.githubusercontent.com"]
			}
			if !ok {
				return nil, fmt.Errorf("forgetest: no route to %s", addr)
			}
			return dialer.DialContext(ctx, network, target)
		},
	}
}

// Client uses Transport and, as Cloudfield's clients do, follows no redirect.
func (f *Forge) Client() *http.Client {
	return &http.Client{
		Transport:     f.Transport(),
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// GitConfig is the git configuration, as key=value pairs, that sends
// https://github.com/ URLs to the forge and trusts its certificate. git
// matches http.<url>.* keys against the rewritten URL, f.URL.
func (f *Forge) GitConfig() []string {
	return []string{"http.sslCAInfo=" + f.CAFile, "url." + f.URL + "/.insteadOf=https://github.com/"}
}

// GitEnv is the environment a git child needs to reach the forge by its
// https://github.com/ URLs, with no system or global configuration and no
// prompt. It sets GIT_CONFIG_COUNT to carry GitConfig; a caller that sets
// its own GIT_CONFIG_* pairs appends GitConfig to them instead.
func (f *Forge) GitEnv() []string {
	env := []string{"GIT_SSL_CAINFO=" + f.CAFile, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0"}
	pairs := f.GitConfig()
	env = append(env, "GIT_CONFIG_COUNT="+strconv.Itoa(len(pairs)))
	for i, pair := range pairs {
		key, value, _ := strings.Cut(pair, "=")
		env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, key), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, value))
	}
	return env
}

// Route matches requests with method and path, the path without its query.
func Route(method, path string) func(Request) bool {
	return func(r Request) bool { return r.Method == method && r.Path == path }
}

// ExpectOnly fails tb once for each request received that none of allowed
// matches. With nothing allowed it asserts the forge received no request.
func (f *Forge) ExpectOnly(tb testing.TB, allowed ...func(Request) bool) {
	tb.Helper()
	for _, r := range f.Requests() {
		if !slices.ContainsFunc(allowed, func(match func(Request) bool) bool { return match(r) }) {
			tb.Errorf("forgetest: unexpected request on %s: %s %s (host %s, query %q, status %d)", r.Listener, r.Method, r.Path, r.Host, r.Query, r.Status)
		}
	}
}

// GitURL is fullName's clone URL on the forge.
func (f *Forge) GitURL(fullName string) string {
	return f.URL + "/" + fullName + ".git"
}

// Requests returns every request received, in order of arrival. Status is
// 0 while the forge is still answering it.
func (f *Forge) Requests() []Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Request, 0, len(f.requests))
	for _, r := range f.requests {
		out = append(out, *r)
	}
	return out
}

// ResetRequests forgets the requests received so far.
func (f *Forge) ResetRequests() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = nil
}

// Conns is how many connections both listeners accepted, including those
// that never completed a TLS handshake or a request.
func (f *Forge) Conns() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.conns
}

// Fail makes every later API request with method and path (without query)
// answer status, with a message that echoes the request's Authorization
// header as a careless forge would. Status 0 ends the failure.
func (f *Forge) Fail(method, path string, status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if status == 0 {
		delete(f.failures, method+" "+path)
		return
	}
	f.failures[method+" "+path] = status
}

// BasicAuth is the Authorization header value git sends for token.
func BasicAuth(token string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+token))
}

// WriteHostsYAML writes gh's hosts.yml for Login and Token under home.
func WriteHostsYAML(tb testing.TB, home string) {
	tb.Helper()
	dir := filepath.Join(home, ".config", "gh")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		tb.Fatalf("forgetest: %v", err)
	}
	data := fmt.Sprintf("github.com:\n    user: %s\n    oauth_token: %s\n    git_protocol: https\n    users:\n        %s:\n            oauth_token: %s\n", Login, Token, Login, Token)
	if err := os.WriteFile(filepath.Join(dir, "hosts.yml"), []byte(data), 0o600); err != nil {
		tb.Fatalf("forgetest: %v", err)
	}
}

func (f *Forge) record(listener string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		entry := &Request{
			Listener: listener, Method: r.Method, Host: r.Host, Path: r.URL.Path, Query: r.URL.RawQuery,
			Authorization: r.Header.Get("Authorization"), Review: isReviewCall(r),
		}
		f.mu.Lock()
		f.requests = append(f.requests, entry)
		f.mu.Unlock()
		next.ServeHTTP(rec, r)
		f.mu.Lock()
		entry.Status = rec.status
		f.mu.Unlock()
	})
}

func (f *Forge) serveForge(w http.ResponseWriter, r *http.Request) {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	owner, name, _, git := gitPath(r.URL.Path)
	switch {
	case git && host != "api.github.com":
		f.serveGit(w, r, owner+"/"+name)
	case !git && host != "github.com":
		f.serveAPI(w, r)
	default:
		writeMessage(w, http.StatusNotFound, "Not Found")
	}
}

func (f *Forge) serveContent(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSuffix(r.Host, ":443") == "avatars.githubusercontent.com" {
		f.serveAvatar(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	_, _ = fmt.Fprintf(w, "forgetest content %s\n", r.URL.Path)
}

// serveAvatar answers /u/<id> with the picture SetAvatar gave id.
func (f *Forge) serveAvatar(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, "/u/"), 10, 64)
	f.mu.Lock()
	a, ok := f.avatars[id]
	f.mu.Unlock()
	if err != nil || !ok {
		http.NotFound(w, r)
		return
	}
	for key, values := range a.Header {
		w.Header()[key] = values
	}
	if a.ETag != "" {
		w.Header().Set("ETag", a.ETag)
		if r.Header.Get("If-None-Match") == a.ETag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	w.WriteHeader(cmp.Or(a.Status, http.StatusOK))
	_, _ = w.Write(a.Body)
}

// gitPath splits /<owner>/<repo>.git/<rest>.
func gitPath(path string) (owner, name, rest string, ok bool) {
	parts := strings.SplitN(strings.TrimPrefix(path, "/"), "/", 3)
	if len(parts) < 3 || !strings.HasSuffix(parts[1], ".git") || parts[0] == "repos" {
		return "", "", "", false
	}
	return parts[0], strings.TrimSuffix(parts[1], ".git"), parts[2], true
}

type statusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *statusWriter) WriteHeader(status int) {
	if !w.wrote {
		w.status, w.wrote = status, true
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	w.wrote = true
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func newCertificate(tb testing.TB) (tls.Certificate, []byte) {
	tb.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		tb.Fatalf("forgetest: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "forgetest"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              []string{"github.com", "api.github.com", "raw.githubusercontent.com", "objects.githubusercontent.com", "avatars.githubusercontent.com"},
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		tb.Fatalf("forgetest: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		tb.Fatalf("forgetest: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	cert, err := tls.X509KeyPair(certPEM, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
	if err != nil {
		tb.Fatalf("forgetest: %v", err)
	}
	return cert, certPEM
}
