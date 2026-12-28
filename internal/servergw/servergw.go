// Package servergw serves the dashboard gateway from cloudfield-server over
// HTTPS on its tailnet addresses, identifying each request by Tailscale WhoIs.
package servergw

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/webgate"
)

// identityTimeout bounds the WhoIs lookup a request waits on, so a
// stalled tailscaled cannot pin handlers.
const identityTimeout = 10 * time.Second

type Config struct {
	// Required.
	SSH *sshd.Server
	// Static is the built SPA; nil means the embedded web/dist.
	Static fs.FS
}

type Gateway struct {
	core *webgate.Gateway
	ssh  *sshd.Server
	// node is the server's own tailnet addresses; Start sets it before
	// any listener serves.
	node []netip.Addr
	lns  []net.Listener
	// Bounds the certificate refresh Start begins; Close cancels it.
	ctx    context.Context
	cancel context.CancelFunc
}

// New refuses a server that cannot identify HTTP callers (no tailscaled at
// startup, or tailnet-sign-in false). It binds nothing until Start.
func New(cfg Config) (*Gateway, error) {
	if cfg.SSH == nil {
		return nil, errors.New("servergw: config requires SSH")
	}
	if err := cfg.SSH.WebIdentity(); err != nil {
		return nil, fmt.Errorf("servergw: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	g := &Gateway{ssh: cfg.SSH, ctx: ctx, cancel: cancel}
	core, err := webgate.New(webgate.Config{
		Authorize: g.authorize,
		Capabilities: protocol.GatewayCapabilities{
			Gateway: "server",
			WS:      []string{"events", "attach", "acp", "assistant", "terminal", "dev/browser"},
		},
		Static: cfg.Static,
	})
	if err != nil {
		cancel()
		return nil, err
	}
	core.Handler(g)
	g.core = core
	core.HandleFunc(protocol.ConnectionCallbackPath, g.connectionReturn)
	return g, nil
}

// ServeHTTP answers a page a browser opens with a plain page naming the
// way in when its tailnet login is no member's, instead of a dashboard
// that cannot load.
func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	page := !strings.HasPrefix(r.URL.Path, "/api/") && !strings.HasPrefix(r.URL.Path, "/ws/")
	if page && g.ownNode(r) {
		if r.URL.Path == protocol.ConnectionCallbackPath {
			protocol.WriteConnectionReturn(w, http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, errOwnNode.Error()+".\n")
		return
	}
	if page && r.URL.Path != protocol.ConnectionCallbackPath && r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html") {
		var notMember *sshd.NotMemberError
		if _, err := g.member(r); errors.As(err, &notMember) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			if notMember.Unclaimed {
				_, _ = io.WriteString(w, notMember.Error()+".\n")
				return
			}
			_, _ = io.WriteString(w, notMember.Error()+".\n\nThis dashboard is for members who joined by Tailscale login, before this server signed people in with GitHub. "+
				"Everyone else signs in with GitHub, then uses the Cloudfield app or runs: cloudfield link "+
				edgeproto.ServerID(g.ssh.HostKey().PublicKey())+"\n")
			return
		}
	}
	g.core.ServeHTTP(w, r)
}

var errOwnNode = errors.New("the server's own tailnet node; the tailnet dashboard is for a person's own machines: open it from another machine signed in to the tailnet as you")

func (g *Gateway) ownNode(r *http.Request) bool {
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	return err == nil && slices.Contains(g.node, ap.Addr().Unmap())
}

func (g *Gateway) member(r *http.Request) (*domain.Member, error) {
	m, _, err := g.tailnetNode(r)
	return m, err
}

// tailnetNode is the member behind r and the stable ID of the tailnet node
// it came from; the server's own node is refused.
func (g *Gateway) tailnetNode(r *http.Request) (*domain.Member, string, error) {
	if g.ownNode(r) {
		return nil, "", errOwnNode
	}
	ctx, cancel := context.WithTimeout(r.Context(), identityTimeout)
	defer cancel()
	return g.ssh.TailnetNode(ctx, r.RemoteAddr)
}

// authorize resolves every request afresh so revocation follows the tailnet
// immediately, with no session to outlive it.
func (g *Gateway) authorize(r *http.Request, _ bool) (webgate.Backend, *webgate.Refusal) {
	m, node, err := g.tailnetNode(r)
	var notMember *sshd.NotMemberError
	if errors.As(err, &notMember) {
		return nil, &webgate.Refusal{
			Status: http.StatusForbidden,
			Error:  &protocol.Error{Code: protocol.CodeDenied, Message: notMember.Error()},
		}
	}
	if errors.Is(err, errOwnNode) {
		return nil, &webgate.Refusal{
			Status: http.StatusForbidden,
			Error:  &protocol.Error{Code: protocol.CodeDenied, Message: err.Error()},
		}
	}
	if errors.Is(err, sshd.ErrTaggedNode) {
		return nil, &webgate.Refusal{
			Status: http.StatusForbidden,
			Error: &protocol.Error{
				Code:    protocol.CodeDenied,
				Message: "tagged tailnet node; the dashboard identifies members by their tailnet login and a tagged node has none",
			},
		}
	}
	if err != nil {
		return nil, &webgate.Refusal{
			Status: http.StatusServiceUnavailable,
			Error: &protocol.Error{
				Code:    protocol.CodeUnavailable,
				Message: "tailnet identity unavailable: " + err.Error(),
			},
		}
	}
	b := backend{local: g.ssh.TailnetLocal(m.ID, node)}
	if r.TLS != nil && g.ssh.ConnectionSignInEnabled() {
		peer, origin := r.RemoteAddr, "https://"+r.Host
		b.dashboard = func(ctx context.Context) context.Context {
			return sshd.WithConnectionDashboard(ctx, m.ID, peer, origin)
		}
	}
	return b, nil
}

// Done is closed when every tailnet listener has died with an error.
func (g *Gateway) Done() <-chan struct{} { return g.core.Done() }

// Err is valid once Done is closed.
func (g *Gateway) Err() error { return g.core.Err() }

// Close is safe before Start and safe to call twice.
func (g *Gateway) Close() error {
	g.cancel()
	err := g.core.Close()
	for _, ln := range g.lns {
		_ = ln.Close()
	}
	return err
}
