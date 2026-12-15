// Package githubtest is a fake GitHub for the pull request reads: an HTTPS
// proxy that answers CONNECT for GitHub's API host and its job log host
// with certificates from a throwaway CA, and serves canned answers for
// pull request Number of Repository, read with Token as Login.
package githubtest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	APIHost = "api.github.com"
	LogHost = "logs.fake-github.test"

	Login      = "octo-fake"
	Token      = "fake-github-token"
	Repository = "acme/shop"
	Number     = 42
	Head       = "4242424242424242424242424242424242424242"

	// FailingCheck is a failed GitHub Actions check run on Head whose job
	// log ends with FailingTest; OtherCheck is a check run on another
	// commit.
	FailingCheck = 101
	OtherCheck   = 202
	FailingTest  = "FAIL TestCheckoutTotals"
)

// HostsFile is a gh hosts.yml that signs in as Login with Token.
const HostsFile = "github.com:\n  user: " + Login + "\n  oauth_token: " + Token + "\n"

// Fake is a running proxy.
type Fake struct {
	addr string
	ln   net.Listener
	tls  *tls.Config
	pool *x509.CertPool

	mu      sync.Mutex
	logAuth []string
}

// Start serves the proxy on a local port until Close.
func Start() (*Fake, error) {
	leaf, ca, err := certificates()
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("githubtest: listen: %w", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	f := &Fake{addr: ln.Addr().String(), ln: ln, pool: pool,
		tls: &tls.Config{Certificates: []tls.Certificate{leaf}, NextProtos: []string{"http/1.1"}}}
	go func() {
		_ = (&http.Server{Handler: http.HandlerFunc(f.connect), ReadHeaderTimeout: 10 * time.Second}).Serve(ln)
	}()
	return f, nil
}

// Transport reaches GitHub through the proxy and trusts its CA, as
// HTTPS_PROXY and SSL_CERT_FILE set to the proxy and CA do.
func (f *Fake) Transport() *http.Transport {
	return &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: f.addr}), TLSClientConfig: &tls.Config{RootCAs: f.pool}}
}

// LogAuthorization is the Authorization header of each job log request,
// "" where it had none.
func (f *Fake) LogAuthorization() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.logAuth...)
}

func (f *Fake) Close() error { return f.ln.Close() }

func (f *Fake) connect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect || r.Host != APIHost+":443" && r.Host != LogHost+":443" {
		http.Error(w, "this proxy only knows "+APIHost+" and "+LogHost, http.StatusForbidden)
		return
	}
	conn, _, err := w.(http.Hijacker).Hijack()
	if err != nil {
		return
	}
	if _, err := conn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
		_ = conn.Close()
		return
	}
	handler := http.HandlerFunc(f.api)
	if r.Host == LogHost+":443" {
		handler = f.log
	}
	_ = (&http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}).Serve(&oneConn{conns: oneConnChan(tls.Server(conn, f.tls))})
}

// FailingLog is the job log of FailingCheck: more than 16 KiB of output,
// then FailingTest.
func FailingLog() string {
	return strings.Repeat("ok  shop/internal/cart\n", 1024) + "--- " + FailingTest + " (0.01s)\n    totals_test.go:31: got 41, want 42\nFAIL\n"
}

func (f *Fake) log(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.logAuth = append(f.logAuth, r.Header.Get("Authorization"))
	f.mu.Unlock()
	if r.URL.Path != "/job/"+strconv.Itoa(FailingCheck) {
		http.NotFound(w, r)
		return
	}
	_, _ = io.WriteString(w, FailingLog())
}

func (f *Fake) api(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+Token {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"message":"Bad credentials"}`)
		return
	}
	repo := "/repos/" + Repository
	pull := repo + "/pulls/" + strconv.Itoa(Number)
	check := func(id int, sha string) map[string]any {
		return map[string]any{"id": id, "head_sha": sha, "name": "test", "status": "completed", "conclusion": "failure",
			"details_url": "https://github.com/" + Repository + "/actions/runs/7/job/" + strconv.Itoa(id),
			"app":         map[string]any{"id": 15368, "slug": "github-actions", "name": "GitHub Actions"},
			"output":      map[string]any{"title": "1 test failed", "summary": "cart totals are off by one", "annotations_count": 1}}
	}
	var answer any
	switch path := r.URL.Path; {
	case path == "/user":
		answer = map[string]any{"id": 4242, "login": Login}
	case path == pull:
		answer = map[string]any{"number": Number, "title": "Fix cart totals", "state": "open", "head": map[string]any{"sha": Head},
			"additions": 12, "deletions": 3, "changed_files": 3}
	case path == pull+"/files":
		answer = []map[string]any{
			{"filename": "internal/cart/totals.go", "status": "modified", "additions": 10, "deletions": 3},
			{"filename": "internal/cart/totals_test.go", "status": "modified", "additions": 2, "deletions": 0},
			{"filename": "deploy/.env", "status": "added", "additions": 0, "deletions": 0},
		}
	case path == repo+"/commits/"+Head+"/check-runs":
		answer = map[string]any{"total_count": 1, "check_runs": []any{check(FailingCheck, Head)}}
	case path == repo+"/check-runs/"+strconv.Itoa(FailingCheck):
		answer = check(FailingCheck, Head)
	case path == repo+"/check-runs/"+strconv.Itoa(OtherCheck):
		answer = check(OtherCheck, strings.Repeat("7", 40))
	case path == repo+"/check-runs/"+strconv.Itoa(FailingCheck)+"/annotations":
		answer = []map[string]any{{"path": "internal/cart/totals_test.go", "start_line": 31, "message": "got 41, want 42"}}
	case path == repo+"/actions/jobs/"+strconv.Itoa(FailingCheck)+"/logs":
		w.Header().Set("Location", "https://"+LogHost+"/job/"+strconv.Itoa(FailingCheck))
		w.WriteHeader(http.StatusFound)
		return
	case path == "/graphql" && r.Method == http.MethodPost:
		answer = graphQL(r)
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"message":"Not Found"}`)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(answer)
}

// graphQL answers the merge queue state query and the queue entries query:
// the pull request was removed from the queue for failed checks, and two
// others are queued.
func graphQL(r *http.Request) any {
	var q struct {
		Query string `json:"query"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&q); err != nil {
		return map[string]any{"errors": []any{map[string]any{"message": "invalid query"}}}
	}
	if strings.Contains(q.Query, "entries(first:") {
		entry := func(position, number int, title string) map[string]any {
			return map[string]any{"position": position, "state": "AWAITING_CHECKS", "enqueuedAt": "2026-12-01T10:0" + strconv.Itoa(position) + ":00Z",
				"pullRequest": map[string]any{"number": number, "title": title}}
		}
		return map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{"mergeQueue": map[string]any{
			"entries": map[string]any{"totalCount": 2, "nodes": []any{entry(1, 40, "Speed up search"), entry(2, 41, "Add gift cards")}}}}}}}
	}
	return map[string]any{"data": map[string]any{"repository": map[string]any{
		"defaultBranchRef": map[string]any{"name": "main"}, "viewerPermission": "WRITE",
		"pullRequest": map[string]any{"state": "OPEN", "isDraft": false, "isInMergeQueue": false, "mergeable": "MERGEABLE",
			"mergeStateStatus": "BLOCKED", "reviewDecision": "APPROVED", "headRefOid": Head, "baseRefName": "main",
			"reviewRequests": map[string]any{"totalCount": 0},
			"timelineItems": map[string]any{"nodes": []any{map[string]any{"__typename": "RemovedFromMergeQueueEvent",
				"createdAt": "2026-12-01T09:00:00Z", "reason": "failed_checks"}}}}}}}
}

// certificates makes a CA and a certificate it signs for APIHost and
// LogHost.
func certificates() (tls.Certificate, *x509.Certificate, error) {
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("githubtest: CA key: %w", err)
	}
	caTmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "fake GitHub CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("githubtest: CA certificate: %w", err)
	}
	ca, err := x509.ParseCertificate(caDER)
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("githubtest: CA certificate: %w", err)
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("githubtest: host key: %w", err)
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: big.NewInt(2),
		Subject: pkix.Name{CommonName: APIHost}, DNSNames: []string{APIHost, LogHost},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}, ca, &leafKey.PublicKey, caKey)
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("githubtest: host certificate: %w", err)
	}
	return tls.Certificate{Certificate: [][]byte{leafDER}, PrivateKey: leafKey}, ca, nil
}

func oneConnChan(c net.Conn) chan net.Conn {
	conns := make(chan net.Conn, 1)
	conns <- c
	return conns
}

// oneConn is a listener that yields its connection once, then blocks until
// the connection ends.
type oneConn struct{ conns chan net.Conn }

type closeNotifier struct {
	net.Conn
	once sync.Once
	done chan struct{}
}

func (c *closeNotifier) Close() error {
	c.once.Do(func() { close(c.done) })
	return c.Conn.Close()
}

func (l *oneConn) Accept() (net.Conn, error) {
	c, ok := <-l.conns
	if !ok {
		return nil, net.ErrClosed
	}
	n := &closeNotifier{Conn: c, done: make(chan struct{})}
	go func() { <-n.done; close(l.conns) }()
	return n, nil
}

func (l *oneConn) Close() error   { return nil }
func (l *oneConn) Addr() net.Addr { return &net.TCPAddr{} }
