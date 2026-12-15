package egress

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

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
		Handler:           http.HandlerFunc(a.serve),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       time.Minute,
	}
	go func() {
		if serveErr := server.Serve(ln); !errors.Is(serveErr, http.ErrServerClosed) {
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
	ctx := context.WithoutCancel(r.Context())
	resolved, addrs, err := a.p.lookup(ctx, host)
	if err != nil {
		refuse(w, r, http.StatusBadGateway, "cloudfield: "+err.Error())
		return
	}
	if addrs = a.p.unblocked(addrs); len(addrs) == 0 {
		a.deny(w, r, host, fmt.Sprintf("cloudfield: egress to %s denied: it resolves to %s, and the proxy never connects to loopback, private, link-local or this server's addresses", host, joinAddrs(resolved)))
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

func (a *assistantServer) deny(w http.ResponseWriter, r *http.Request, host, msg string) {
	a.p.noteAssistant(a.member, host, msg)
	refuse(w, r, http.StatusForbidden, msg)
}

// noteAssistant logs msg the first time member's Assistant is refused host.
func (p *Proxy) noteAssistant(member domain.MemberID, host, msg string) {
	p.mu.Lock()
	hosts := p.assistantReported[member]
	if hosts == nil {
		if len(p.assistantReported) >= maxReportedRuns {
			clear(p.assistantReported)
		}
		hosts = map[string]bool{}
		p.assistantReported[member] = hosts
	}
	first := !hosts[host] && len(hosts) < maxReportedHosts
	if first {
		hosts[host] = true
	}
	p.mu.Unlock()
	if first {
		slog.Warn("egress: the Assistant's sandbox was refused a host", "member", member, "host", host, "reason", msg)
	}
}
