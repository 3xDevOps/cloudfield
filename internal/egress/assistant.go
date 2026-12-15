package egress

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/netutil"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// AssistantSocket is the name of the Assistant proxy's socket in the
// member's tool-socket directory.
const AssistantSocket = "egress.sock"

// ForwardCommand is the server binary's subcommand that runs as the
// Assistant sandbox's main process and pipes loopback connections to
// AssistantSocket.
const ForwardCommand = "egress-forward"

// AssistantProxyAddr is where the forwarder listens in the sandbox.
const AssistantProxyAddr = "127.0.0.1:3128"

const (
	// assistantReadTimeout bounds reading a request and writing its answer
	// before a tunnel opens.
	assistantReadTimeout = 10 * time.Second
	assistantMaxHeader   = 16 << 10
	// assistantConns caps one member's open connections.
	assistantConns = 64
	// assistantLookupTimeout bounds one name lookup, which a request's
	// deadlines do not end.
	assistantLookupTimeout = 10 * time.Second
)

// notGlobal are the IANA special-purpose ranges not globally reachable
// that publicAddrs keeps.
var notGlobal = []netip.Prefix{
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("100:0:0:1::/64"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("3fff::/20"),
	netip.MustParsePrefix("5f00::/16"),
}

// AssistantHosts are the hosts each agent's Assistant sandbox reaches, for
// its turns and for its sign-in.
var AssistantHosts = map[string][]string{
	"claude": {"api.anthropic.com", "platform.claude.com", "claude.ai"},
	"codex":  {"chatgpt.com", "api.openai.com", "auth.openai.com"},
}

// ServeAssistant listens on <dir>/egress.sock for member's sandbox running
// agent; Close it when the container goes. The socket names the member, so
// no source address is read. The path stays when the listener closes, for
// the next listener to bind at.
func (p *Proxy) ServeAssistant(dir string, member domain.MemberID, agent string) (io.Closer, error) {
	hosts, ok := AssistantHosts[agent]
	if !ok {
		return nil, fmt.Errorf("egress: agent %q has no Assistant host list", agent)
	}
	path := filepath.Join(dir, AssistantSocket)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("egress: remove the stale %s: %w", AssistantSocket, err)
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("egress: listen on %s: %w", path, err)
	}
	ln.SetUnlinkOnClose(false)
	// The container's user is not the server's.
	if err = os.Chmod(path, 0o666); err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("egress: open %s to the Assistant: %w", path, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	a := &assistantServer{p: p, ctx: ctx, member: member, agent: agent, hosts: hosts}
	server := &http.Server{
		Handler:                      http.HandlerFunc(a.serve),
		DisableGeneralOptionsHandler: true,
		ReadHeaderTimeout:            assistantReadTimeout,
		ReadTimeout:                  assistantReadTimeout,
		WriteTimeout:                 assistantReadTimeout,
		IdleTimeout:                  time.Minute,
		MaxHeaderBytes:               assistantMaxHeader,
	}
	limited := netutil.LimitListener(ln, p.assistantConns)
	go func() {
		if serveErr := server.Serve(limited); !errors.Is(serveErr, http.ErrServerClosed) {
			slog.Error("egress: the Assistant's proxy stopped", "member", member, "error", serveErr)
		}
	}()
	return closerFunc(func() error {
		cancel()
		return server.Close()
	}), nil
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

type assistantServer struct {
	p      *Proxy
	ctx    context.Context
	member domain.MemberID
	agent  string
	hosts  []string
}

func (a *assistantServer) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect || r.URL.Host == "" {
		refuse(w, r, http.StatusMethodNotAllowed, "cloudfield: the Assistant's proxy takes CONNECT only")
		return
	}
	host := strings.TrimSuffix(strings.ToLower(r.URL.Hostname()), ".")
	port := r.URL.Port()
	if port != "443" || !allowed(a.hosts, host) {
		a.deny(w, r, host, fmt.Sprintf("cloudfield: egress to %s denied; the Assistant reaches only %s's hosts: %s", net.JoinHostPort(host, port), a.agent, strings.Join(a.hosts, ", ")))
		return
	}
	// The listener's context ends every step once its container goes.
	ctx := a.ctx
	lookup, cancel := context.WithTimeout(ctx, a.p.assistantLookup)
	resolved, addrs, err := a.reachable(lookup, host)
	cancel()
	if err != nil {
		refuse(w, r, http.StatusBadGateway, "cloudfield: "+err.Error())
		return
	}
	if len(addrs) == 0 {
		a.deny(w, r, host, fmt.Sprintf("cloudfield: egress to %s denied: it resolves to %s, and the proxy connects only to globally reachable addresses other than this server's", host, joinAddrs(resolved)))
		return
	}
	check := func(client io.Reader) ([]byte, error) {
		hello, err := readClientHello(client)
		if err != nil {
			return nil, err
		}
		if msg := hello.refusal(host); msg != "" {
			a.p.noteAssistant(a.member, host, msg)
			return nil, errors.New(msg)
		}
		return hello.raw, nil
	}
	watch := func(done <-chan struct{}, end func()) {
		select {
		case <-done:
		case <-a.ctx.Done():
			end()
		}
	}
	a.p.tunnel(w, r.WithContext(context.WithValue(ctx, addrsKey{}, addrs)), port, check, watch)
}

// reachable resolves host as an absolute name, so no search domain of the
// server's resolver changes it, and keeps the globally reachable addresses
// that are not this server's or blocked.
func (a *assistantServer) reachable(ctx context.Context, host string) (resolved, reachable []netip.Addr, err error) {
	if resolved, err = a.p.resolve(ctx, host+"."); err != nil {
		return nil, nil, fmt.Errorf("resolve %s: %w", host, err)
	}
	public, err := publicAddrs(resolved)
	if err != nil {
		return nil, nil, err
	}
	for _, addr := range a.p.unblocked(public) {
		if !slices.ContainsFunc(notGlobal, func(p netip.Prefix) bool { return p.Contains(addr) }) {
			reachable = append(reachable, addr)
		}
	}
	return resolved, reachable, nil
}

func (a *assistantServer) deny(w http.ResponseWriter, r *http.Request, host, msg string) {
	a.p.noteAssistant(a.member, host, msg)
	refuse(w, r, http.StatusForbidden, msg)
}

// noteAssistant logs msg the first time member's Assistant is refused host,
// for its first maxReportedHosts hosts, then once that it was refused more.
func (p *Proxy) noteAssistant(member domain.MemberID, host, msg string) {
	switch p.assistantNote(member, host) {
	case noteFirst:
		slog.Warn("egress: the Assistant's sandbox was refused a host", "member", member, "host", host, "reason", msg)
	case noteFull:
		slog.Warn("egress: the Assistant's sandbox was refused more hosts than are logged; later ones are not", "member", member, "logged", maxReportedHosts)
	}
}

type noteKind int

const (
	noteNone noteKind = iota
	noteFirst
	noteFull
)

// assistantRefusals are the hosts a member's Assistant was refused that
// were logged, and whether the limit on them was.
type assistantRefusals struct {
	hosts map[string]bool
	full  bool
}

// assistantNote records host for member and says what to log. An empty
// host is no name and is not logged. Past maxReportedRuns members, one
// other member's record goes, not all.
func (p *Proxy) assistantNote(member domain.MemberID, host string) noteKind {
	if host == "" {
		return noteNone
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	r := p.assistantReported[member]
	if r == nil {
		if len(p.assistantReported) >= maxReportedRuns {
			for m := range p.assistantReported {
				delete(p.assistantReported, m)
				break
			}
		}
		r = &assistantRefusals{hosts: map[string]bool{}}
		p.assistantReported[member] = r
	}
	switch {
	case r.hosts[host]:
		return noteNone
	case len(r.hosts) < maxReportedHosts:
		r.hosts[host] = true
		return noteFirst
	case !r.full:
		r.full = true
		return noteFull
	}
	return noteNone
}
