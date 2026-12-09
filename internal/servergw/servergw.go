// Package servergw serves the dashboard gateway from aether-server over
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
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/sshd"
	"github.com/3xDevOps/cloudfield/internal/webgate"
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
	g.core = core
	return g, nil
}

// ServeHTTP answers a page a browser opens with a plain page naming the
// way in when its tailnet login is no member's, instead of a dashboard
// that cannot load.
func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html") &&
		!strings.HasPrefix(r.URL.Path, "/api/") && !strings.HasPrefix(r.URL.Path, "/ws/") {
		var notMember *sshd.NotMemberError
		if _, err := g.member(r); errors.As(err, &notMember) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, notMember.Error()+".\n\nThis dashboard knows you by your tailnet login once your computer, signed in with GitHub, "+
				"connects to this server over the tailnet, if that login is your GitHub account (<login>@github) or its verified email. "+
				"A computer linked before this server announced its tailnet address connects over the tailnet after: cloudfield link "+
				edgeproto.ServerID(g.ssh.HostKey().PublicKey())+"\n")
			return
		}
	}
	g.core.ServeHTTP(w, r)
}

func (g *Gateway) member(r *http.Request) (*domain.Member, error) {
	ctx, cancel := context.WithTimeout(r.Context(), identityTimeout)
	defer cancel()
	return g.ssh.TailnetMember(ctx, r.RemoteAddr)
}

// authorize resolves every request afresh so revocation follows the tailnet
// immediately, with no session to outlive it.
func (g *Gateway) authorize(r *http.Request, _ bool) (webgate.Backend, *webgate.Refusal) {
	m, err := g.member(r)
	var notMember *sshd.NotMemberError
	if errors.As(err, &notMember) {
		return nil, &webgate.Refusal{
			Status: http.StatusForbidden,
			Error:  &protocol.Error{Code: protocol.CodeDenied, Message: notMember.Error()},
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
	return backend{local: g.ssh.Local(m.ID)}, nil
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
