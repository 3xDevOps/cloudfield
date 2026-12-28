package connection

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/oauth2"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

const operationLimit = 30 * time.Second

type AuthError struct {
	Operation   string `json:"operation"`
	StatusCode  int    `json:"status,omitempty"`
	Code        string `json:"code,omitempty"`
	NeedsSignIn bool   `json:"needs_signin,omitempty"`
}

func (e *AuthError) Error() string {
	switch e.Code {
	case "changed":
		return "The connection changed. Reopen Settings to sign in."
	case "expired":
		return "Sign-in expired. Start again."
	case "loopback":
		return "Local sign-in requires a client that accepts any loopback port. For a fixed callback, use the HTTPS dashboard."
	}
	text := "Connection refused " + e.Operation
	var details []string
	if e.StatusCode > 0 {
		details = append(details, fmt.Sprintf("HTTP %d", e.StatusCode))
	}
	if e.Code != "" {
		details = append(details, e.Code)
	}
	if len(details) > 0 {
		text += " (" + strings.Join(details, ", ") + ")"
	}
	return text + "."
}

func refusal(operation, code string) *AuthError { return &AuthError{Operation: operation, Code: code} }

var (
	hostPart   = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
	numberHost = regexp.MustCompile(`(?i)^(0x[0-9a-f]+|[0-9]+)$`)
	special    = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("192.31.196.0/24"),
		netip.MustParsePrefix("192.52.193.0/24"),
		netip.MustParsePrefix("192.175.48.0/24"),
		netip.MustParsePrefix("168.63.129.16/32"),
		netip.MustParsePrefix("192.88.99.0/24"),
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"),
		netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
		netip.MustParsePrefix("3fff::/20"),
	}
	ipv6Global = netip.MustParsePrefix("2000::/3")
)

func public(ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.Zone() != "" || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Is6() && !ipv6Global.Contains(ip) {
		return false
	}
	for _, p := range special {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

func ValidateEndpoint(raw string) error {
	invalid := refusal("endpoint", "invalid_url")
	u, err := url.Parse(raw)
	if err != nil ||
		len(raw) > 2048 ||
		u.Scheme != "https" ||
		u.Host == "" ||
		u.User != nil ||
		strings.ContainsAny(raw, "?#%\\") ||
		u.String() != raw ||
		strings.HasSuffix(u.Host, ":") {
		return invalid
	}
	if p := u.Port(); p != "" {
		port, err := strconv.ParseUint(p, 10, 16)
		if err != nil || port == 0 || strconv.Itoa(int(port)) != p {
			return invalid
		}
	}
	if u.Path != "" && u.Path != "/" && path.Clean(u.Path) != strings.TrimSuffix(u.Path, "/") {
		return invalid
	}
	h := u.Hostname()
	if ip, err := netip.ParseAddr(h); err == nil {
		if !public(ip) || ip.Is4() && strings.HasPrefix(u.Host, "[") {
			return invalid
		}
	} else {
		parts := strings.Split(h, ".")
		if len(h) > 253 || len(parts) < 2 || numberHost.MatchString(parts[len(parts)-1]) || strings.HasPrefix(u.Host, "[") {
			return invalid
		}
		for _, part := range parts {
			if !hostPart.MatchString(part) {
				return invalid
			}
		}
	}
	return nil
}

type network struct {
	lookup func(context.Context, string, string) ([]netip.Addr, error)
	dial   func(context.Context, string, string) (net.Conn, error)
	roots  *x509.CertPool
}

func (n network) resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	lookup := n.lookup
	if lookup == nil {
		lookup = net.DefaultResolver.LookupNetIP
	}
	ips, err := lookup(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return nil, refusal("resolve", "unavailable")
	}
	own, err := net.InterfaceAddrs()
	if err != nil {
		return nil, refusal("resolve", "unavailable")
	}
	for _, ip := range ips {
		if !public(ip) {
			return nil, refusal("resolve", "non_public")
		}
		for _, a := range own {
			if prefix, err := netip.ParsePrefix(a.String()); err == nil && ip.Unmap() == prefix.Addr().Unmap() {
				return nil, refusal("resolve", "local")
			}
		}
	}
	return ips, nil
}

func (n network) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, refusal("dial", "invalid_url")
	}
	ips, err := n.resolve(ctx, host)
	if err != nil {
		return nil, err
	}
	dial := n.dial
	if dial == nil {
		dial = (&net.Dialer{Timeout: 10 * time.Second}).DialContext
	}
	for _, ip := range ips {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		conn, err := dial(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if err == nil {
			return conn, nil
		}
	}
	return nil, refusal("dial", "unavailable")
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func (n network) client() *http.Client {
	return &http.Client{Timeout: operationLimit, Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		if err := ValidateEndpoint(req.URL.String()); err != nil {
			return nil, err
		}
		// Each dial shares the request's deadline and cancellation.
		transport := &http.Transport{
			DialContext: func(_ context.Context, network, addr string) (net.Conn, error) {
				return n.dialContext(req.Context(), network, addr)
			},
			TLSClientConfig:        &tls.Config{RootCAs: n.roots, MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout:    10 * time.Second,
			ResponseHeaderTimeout:  operationLimit,
			MaxResponseHeaderBytes: 64 << 10,
			DisableKeepAlives:      true,
		}
		resp, err := transport.RoundTrip(req)
		if err != nil {
			transport.CloseIdleConnections()
			if req.Context().Err() != nil {
				return nil, req.Context().Err()
			}
			return nil, refusal("request", "unavailable")
		}
		guard, mcpRequest := req.Context().Value(confidentialKey{}).(*responseGuard)
		if mcpRequest {
			RecordStatus(req.Context(), resp.StatusCode)
			if resp.StatusCode == 401 || resp.StatusCode == 403 {
				_ = resp.Body.Close()
				resp.Body = http.NoBody
				resp.ContentLength = 0
				return resp, nil
			}
		}
		if resp.StatusCode >= 300 && resp.StatusCode < 400 || resp.Header.Get("Content-Encoding") != "" {
			_ = resp.Body.Close()
			return nil, &AuthError{Operation: "request", StatusCode: resp.StatusCode}
		}
		if secret, ok := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer "); ok && !mcpRequest {
			guard = &responseGuard{secrets: []string{secret}}
		}
		input := &io.LimitedReader{R: resp.Body, N: 1<<20 + 1}
		media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
		if mcpRequest && resp.StatusCode >= 200 && resp.StatusCode < 300 && media == "text/event-stream" {
			resp.Body = &guardedEvents{body: resp.Body, ctx: req.Context(), guard: guard, input: input, lines: bufio.NewReader(input)}
			return resp, nil
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(input)
		if input.N == 0 {
			return nil, ErrLimit
		}
		if err != nil {
			if req.Context().Err() != nil {
				return nil, req.Context().Err()
			}
			return nil, refusal("request", "unavailable")
		}
		if guard != nil && guard.echoes(body) {
			return nil, refusal("response", "credential")
		}
		out := *resp
		out.Body = io.NopCloser(bytes.NewReader(body))
		out.ContentLength = int64(len(body))
		return &out, nil
	})}
}

// Validate a whole event before the SDK sees it. A server may wait for a
// ping reply between events, so the byte budget spans all of them.
type guardedEvents struct {
	body    io.ReadCloser
	ctx     context.Context
	guard   *responseGuard
	input   *io.LimitedReader
	lines   *bufio.Reader
	frame   []byte
	err     error
	release func()
}

func (s *guardedEvents) Read(p []byte) (int, error) {
	if s.err != nil {
		return 0, s.err
	}
	if len(s.frame) == 0 {
		for {
			line, err := s.lines.ReadBytes('\n')
			switch {
			case s.ctx.Err() != nil:
				return s.stop(s.ctx.Err())
			case s.input.N == 0:
				return s.stop(ErrLimit)
			case err != nil && err != io.EOF:
				return s.stop(refusal("request", "unavailable"))
			}
			s.frame = append(s.frame, line...)
			if err == io.EOF || len(bytes.TrimRight(line, "\r\n")) == 0 {
				break
			}
		}
		if len(s.frame) == 0 {
			return 0, io.EOF
		}
		if s.guard.echoes(s.frame) {
			return s.stop(refusal("response", "credential"))
		}
	}
	n := copy(p, s.frame)
	s.frame = s.frame[n:]
	return n, nil
}

func (s *guardedEvents) stop(err error) (int, error) {
	s.err = err
	if call, ok := s.ctx.Value(wireCallKey{}).(*wireCall); ok {
		call.streamErr.Store(&err)
	}
	return 0, err
}

func (s *guardedEvents) Close() error {
	s.release()
	return s.body.Close()
}

type confidentialKey struct{}

// Ping replies can add credentials while the operation's stream is open.
type responseGuard struct {
	mu      sync.Mutex
	secrets []string
}

func (g *responseGuard) remember(r credential) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, secret := range []string{r.Access, r.Refresh, r.clientSecret, r.code, r.verifier} {
		if secret != "" && !slices.Contains(g.secrets, secret) {
			g.secrets = append(g.secrets, secret)
		}
	}
}

func (g *responseGuard) echoes(body []byte) bool {
	g.mu.Lock()
	secrets := g.secrets
	g.mu.Unlock()
	return len(secrets) != 0 && echoes(body, secrets...)
}

func echoes(body []byte, secrets ...string) bool {
	for _, secret := range secrets {
		if secret != "" && bytes.Contains(body, []byte(secret)) {
			return true
		}
	}
	if !bytes.ContainsRune(body, '\\') {
		return false
	}
	// Inspect escaped strings in the JSON document or individual SSE data fields.
	if !json.Valid(body) {
		var fields []byte
		for line := range bytes.Lines(body) {
			if data, ok := bytes.CutPrefix(line, []byte("data:")); ok {
				fields = append(fields, data...)
			}
		}
		body = fields
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	for {
		token, err := d.Token()
		if err != nil {
			return err != io.EOF
		}
		if value, ok := token.(string); ok {
			for _, secret := range secrets {
				if secret != "" && strings.Contains(value, secret) {
					return true
				}
			}
		}
	}
}

type operationAuth struct {
	parent   context.Context
	deadline time.Time
	lifetime context.Context
	service  *SignIns
	member   domain.ConnectionMember
	resource string
	write    bool
	rejected atomic.Bool
	guard    responseGuard
	probe    func(context.Context) (credential, error)
}

func (s *SignIns) Transport(ctx context.Context, m domain.ConnectionMember, write bool) (mcp.Transport, error) {
	deadline := time.Now().Add(operationLimit)
	s.mu.Lock()
	c, life, err := s.current(ctx, m)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if c.Transport != "http" || ValidateEndpoint(c.Endpoint) != nil {
		return nil, errBinding
	}
	a := &operationAuth{parent: ctx, deadline: deadline, lifetime: life.ctx, service: s, member: m, resource: c.Endpoint, write: write}
	bounded, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	r, err := s.credential(bounded, m, "")
	if err != nil {
		return nil, err
	}
	a.guard.remember(r)
	return a.transport(), nil
}

func (s *SignIns) probeTransport(ctx context.Context, resource string, r credential, check func(context.Context) error, pending *attempt) mcp.Transport {
	deadline, _ := ctx.Deadline()
	a := &operationAuth{parent: ctx, deadline: deadline, lifetime: pending.ctx, service: s, resource: resource}
	r.clientSecret, r.code, r.verifier = pending.reg.ClientSecret, pending.result.Code, pending.verifier
	a.probe = func(ctx context.Context) (credential, error) { return r, check(ctx) }
	return a.transport()
}

func (a *operationAuth) transport() *mcp.StreamableClientTransport {
	client := a.service.net.client()
	base := client.Transport
	client.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != a.resource || a.lifetime.Err() != nil || a.parent.Err() != nil {
			return nil, errBinding
		}
		if a.write && a.rejected.Load() {
			return nil, &AuthError{Operation: "request", StatusCode: 401}
		}
		ctx, cancel := context.WithDeadline(req.Context(), a.deadline)
		stop := context.AfterFunc(a.parent, cancel)
		stopLife := context.AfterFunc(a.lifetime, cancel)
		release := func() { stop(); stopLife(); cancel() }
		defer func() {
			if release != nil {
				release()
			}
		}()
		var r credential
		var err error
		if a.probe != nil {
			r, err = a.probe(ctx)
		} else {
			r, err = a.service.credential(ctx, a.member, "")
		}
		if err != nil {
			return nil, err
		}
		req = req.Clone(ctx)
		if r.Access != "" {
			req.Header.Set("Authorization", "Bearer "+r.Access)
		}
		if ctx.Err() != nil || a.lifetime.Err() != nil {
			return nil, errBinding
		}
		a.guard.remember(r)
		ctx = context.WithValue(ctx, confidentialKey{}, &a.guard)
		resp, err := base.RoundTrip(req.WithContext(ctx))
		if err != nil {
			return nil, err
		}
		if events, ok := resp.Body.(*guardedEvents); ok {
			events.release, release = release, nil
		}
		if resp.StatusCode != 401 && resp.StatusCode != 403 {
			return resp, nil
		}
		// A session DELETE is cleanup, independent of the read's refresh outcome.
		if resp.StatusCode == 401 && !a.write && a.probe == nil && (req.Method == http.MethodDelete || !a.rejected.Load()) {
			return resp, nil
		}
		failure := &AuthError{Operation: "request", StatusCode: resp.StatusCode}
		if resp.StatusCode == 403 || a.probe != nil || r.Access == "" {
			return nil, failure
		}
		a.rejected.Store(true)
		s := a.service
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.directory == nil {
			return nil, errStorage
		}
		current, err := s.readMember(a.member)
		if err != nil || current.Access != r.Access {
			return nil, failure
		}
		if a.write && current.Refresh != "" {
			// The next operation rotates under the member's refresh lock.
			current.Expiry = time.Now()
			if s.write(memberFile(a.member), current) == nil {
				return nil, failure
			}
			failure.Code = errStorage.Code
		}
		return nil, s.needsSignIn(ctx, a.member, failure)
	})
	t := &mcp.StreamableClientTransport{Endpoint: a.resource, HTTPClient: client, DisableStandaloneSSE: true, MaxRetries: -1}
	if !a.write && a.probe == nil {
		t.OAuthHandler = a
	}
	return t
}

// The HTTP transport supplies the current credential on every request, including DELETE.
func (a *operationAuth) TokenSource(context.Context) (oauth2.TokenSource, error) { return nil, nil }

func (a *operationAuth) Authorize(ctx context.Context, _ *http.Request, resp *http.Response) error {
	_ = resp.Body.Close()
	if resp.StatusCode != 401 || !a.rejected.CompareAndSwap(false, true) {
		return &AuthError{Operation: "request", StatusCode: resp.StatusCode}
	}
	token := strings.TrimPrefix(resp.Request.Header.Get("Authorization"), "Bearer ")
	if token == "" {
		return &AuthError{Operation: "request", StatusCode: 401}
	}
	ctx, cancel := context.WithDeadline(ctx, a.deadline)
	defer cancel()
	stop := context.AfterFunc(a.parent, cancel)
	defer stop()
	r, err := a.service.credential(ctx, a.member, token)
	if err != nil {
		return err
	}
	a.guard.remember(r)
	return nil
}
