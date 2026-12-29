//go:build linux

package sshd

import (
	"context"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
)

// AdmissionEnv is a server with this package's test fixtures, for the test
// of worker admission in package sshd_test, which runs the real host end
// of the link against it.
type AdmissionEnv struct{ e *testEnv }

func NewAdmissionEnv(t *testing.T) *AdmissionEnv {
	t.Helper()
	return &AdmissionEnv{e: newTestEnv(t, nil)}
}

func (a *AdmissionEnv) Addr() string { return a.e.addr }

// HostKey is the key the server proves on every connection.
func (a *AdmissionEnv) HostKey() ssh.PublicKey { return a.e.srv.hostKey.PublicKey() }

// JoinCode stores a join code and returns it as a host is given it.
func (a *AdmissionEnv) JoinCode(t *testing.T) string {
	t.Helper()
	code, err := hostproto.NewJoinCode(edgeproto.ServerID(a.e.srv.hostKey.PublicKey()))
	if err != nil {
		t.Fatal(err)
	}
	normalized, _, err := hostproto.ParseJoinCode(code)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.e.db.SetHostJoinCode(context.Background(), hostproto.HashJoinCode(normalized), time.Now().Add(time.Hour), hostproto.JoinCodeAttempts, ""); err != nil {
		t.Fatal(err)
	}
	return code
}

// TurnOn lets the one host that joined take calls, and returns its id and
// the key its record pins: the only key a connection of that host proves.
func (a *AdmissionEnv) TurnOn(t *testing.T) (domain.HostID, ssh.PublicKey) {
	t.Helper()
	ctx := context.Background()
	hosts, err := a.e.db.ListHosts(ctx)
	if err != nil || len(hosts) != 1 {
		t.Fatalf("hosts after one join: %d, %v", len(hosts), err)
	}
	asSuperAdmin(t, a.e)
	named := domain.HostNamed
	if _, err = a.e.db.UpdateHost(ctx, hosts[0].ID, domain.HostChange{Mode: &named}, a.e.member.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(hosts[0].PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	return hosts[0].ID, key
}

// Greeted is one control connection of a host that said Hello, with the
// calls of the down channel the host opened on that very connection. It
// never answers for a later connection of the same host.
type Greeted struct {
	s     *Server
	id    domain.HostID
	c     *hostConn
	calls hostpb.HostClient
}

// Greeted returns the connection host is linked on now, once it has its
// down channel, and nil before.
func (a *AdmissionEnv) Greeted(host domain.HostID) *Greeted {
	c, calls := a.e.srv.hosts.current(host)
	if c == nil || calls == nil {
		return nil
	}
	return &Greeted{s: a.e.srv, id: host, c: c, calls: calls}
}

func (g *Greeted) Calls() hostpb.HostClient { return g.calls }

// Current reports whether g is still the connection its host is linked on.
func (g *Greeted) Current() bool { return g.s.hosts.isCurrent(g.id, g.c) }

// Same reports whether o is the same connection.
func (g *Greeted) Same(o *Greeted) bool { return o != nil && g.c == o.c }

// OpenGuest opens a guest stream on this very connection, with extra as its
// payload, and on none after it stopped being its host's.
func (g *Greeted) OpenGuest(extra []byte) (ssh.Channel, error) {
	if !g.Current() {
		return nil, ErrHostNotLinked
	}
	ch, reqs, err := g.c.sconn.OpenChannel(hostproto.ChannelGuest, extra)
	if err != nil {
		return nil, err
	}
	go ssh.DiscardRequests(reqs)
	return ch, nil
}

// Abort closes the connection.
func (g *Greeted) Abort() { g.c.abort() }
