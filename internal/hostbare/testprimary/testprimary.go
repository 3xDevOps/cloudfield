// Package testprimary is a stand-in for the Cloudfield server a host
// joins, for tests of the bare VMs a host runs. It speaks the link with
// the messages of the wire module alone, takes one join, shows its team
// and placement key in every Hello and hands the test the connection on
// which the host answers calls.
package testprimary

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/chanconn"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	linkv1 "github.com/cloudfield-ai/cloudfield/wire/link/v1"
	workerv1 "github.com/cloudfield-ai/cloudfield/wire/worker/v1"
)

// HostID is the id the primary knows its one host by.
const HostID = "host1"

// Primary is a primary that one host joins.
type Primary struct {
	// ServerID names the primary's SSH key and Code joins a host to it.
	ServerID, Code string
	// Key signs placement grants; every Hello shows its public half. Nil
	// shows none.
	Key ed25519.PrivateKey
	// Epoch is what every Hello shows, until Show.
	Epoch int64

	ln     net.Listener
	cfg    *ssh.ServerConfig
	signer ssh.Signer

	mu sync.Mutex
	// joined is the key of the host the code joined.
	joined []byte
	// conn is the host's current answer channel, and changed closes when
	// it is replaced or lost.
	conn    *grpc.ClientConn
	changed chan struct{}
	// open holds every connection a host has open.
	open  map[net.Conn]struct{}
	beats atomic.Int64
	// held, when set, is the next bulk channel's wait.
	held *Held
}

// Held is a bulk channel a host asked for and the primary has not taken
// yet: the host has said Hello and brought no link up.
type Held struct {
	Reached chan struct{}
	release chan struct{}
	once    sync.Once
}

// Release lets the primary take the channel.
func (h *Held) Release() { h.once.Do(func() { close(h.release) }) }

// HoldBulk makes the primary wait before it takes the next bulk channel a
// host opens, until Release or the test's end.
func (p *Primary) HoldBulk(t testing.TB) *Held {
	h := &Held{Reached: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(h.Release)
	p.mu.Lock()
	p.held = h
	p.mu.Unlock()
	return h
}

// Start listens on addr, such as 127.0.0.1:0, until the test ends.
func Start(t testing.TB, addr string) *Primary {
	t.Helper()
	_, hostKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(hostKey)
	if err != nil {
		t.Fatal(err)
	}
	return start(t, addr, signer)
}

// Rekeyed starts a primary with p's SSH key, so the same server to a
// host, a placement key of its own and a new join code.
func (p *Primary) Rekeyed(t testing.TB) *Primary {
	t.Helper()
	return start(t, "127.0.0.1:0", p.signer)
}

// Unkeyed starts a primary with p's SSH key that shows no team and no
// placement key, as a server that places no bare VMs.
func (p *Primary) Unkeyed(t testing.TB) *Primary {
	t.Helper()
	q := start(t, "127.0.0.1:0", p.signer)
	q.Key = nil
	return q
}

// Joined is whether a host has joined.
func (p *Primary) Joined() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.joined != nil
}

func start(t testing.TB, addr string, signer ssh.Signer) *Primary {
	t.Helper()
	_, placement, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p := &Primary{ServerID: edgeproto.ServerID(signer.PublicKey()), Key: placement, Epoch: 2, signer: signer, changed: make(chan struct{}), open: map[net.Conn]struct{}{}}
	if p.Code, err = hostproto.NewJoinCode(p.ServerID); err != nil {
		t.Fatal(err)
	}
	joinUser, _, err := hostproto.JoinUser(p.Code)
	if err != nil {
		t.Fatal(err)
	}
	p.cfg = &ssh.ServerConfig{PublicKeyCallback: func(cm ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		p.mu.Lock()
		defer p.mu.Unlock()
		switch {
		case cm.User() == joinUser && p.joined == nil:
			p.joined = key.Marshal()
		case cm.User() == linkv1.User && string(p.joined) == string(key.Marshal()):
		default:
			return nil, errors.New("not the host this primary joined")
		}
		return &ssh.Permissions{}, nil
	}}
	p.cfg.AddHostKey(signer)
	if p.ln, err = net.Listen("tcp", addr); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.ln.Close() })
	go func() {
		for {
			c, err := p.ln.Accept()
			if err != nil {
				return
			}
			go p.serve(c)
		}
	}()
	return p
}

// Addr is where the primary listens.
func (p *Primary) Addr() string { return p.ln.Addr().String() }

// Cut closes every connection a host has open, as a reset of the network
// between them would, and returns once the host's answer channel is gone
// or replaced.
func (p *Primary) Cut(t testing.TB, limit time.Duration) {
	t.Helper()
	p.mu.Lock()
	was := p.conn
	for c := range p.open {
		_ = c.Close()
	}
	p.mu.Unlock()
	p.wait(t, "replaced", limit, func(now *grpc.ClientConn) bool { return now != was })
}

func (p *Primary) serve(c net.Conn) {
	p.mu.Lock()
	p.open[c] = struct{}{}
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.open, c)
		p.mu.Unlock()
	}()
	sconn, chans, reqs, err := ssh.NewServerConn(c, p.cfg)
	if err != nil {
		_ = c.Close()
		return
	}
	defer sconn.Close() //nolint:errcheck // the link is over either way
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		if nc.ChannelType() == hostproto.ChannelBulk {
			p.mu.Lock()
			h := p.held
			p.held = nil
			p.mu.Unlock()
			if h != nil {
				close(h.Reached)
				<-h.release
			}
		}
		ch, chReqs, err := nc.Accept()
		if err != nil {
			return
		}
		go ssh.DiscardRequests(chReqs)
		conn := chanconn.New(ch, sconn.LocalAddr(), sconn.RemoteAddr())
		switch nc.ChannelType() {
		case linkv1.ChannelControl:
			g := grpc.NewServer()
			linkv1.RegisterController(g, p)
			go func() { _ = g.Serve(chanconn.Listen(conn)) }()
			defer g.Stop()
		case linkv1.ChannelDown:
			cc, err := chanconn.Client(conn)
			if err != nil {
				return
			}
			// A host keeps its VMs frozen from its start until its primary
			// says otherwise. One that runs no session VMs answers
			// Unimplemented, and has nothing frozen.
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			_, _ = linkv1.NewWorkerClient(cc).Group(ctx, &linkv1.GroupRequest{Action: linkv1.GroupThaw, Reason: "test primary"})
			cancel()
			p.set(cc)
			defer p.drop(cc)
		}
	}
}

func (p *Primary) set(cc *grpc.ClientConn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.conn = cc
	close(p.changed)
	p.changed = make(chan struct{})
}

func (p *Primary) drop(cc *grpc.ClientConn) {
	_ = cc.Close()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.conn == cc {
		p.conn = nil
		close(p.changed)
		p.changed = make(chan struct{})
	}
}

// wait returns the answer channel once ok says it is the awaited one.
func (p *Primary) wait(t testing.TB, what string, limit time.Duration, ok func(*grpc.ClientConn) bool) *grpc.ClientConn {
	t.Helper()
	deadline := time.After(limit)
	for {
		p.mu.Lock()
		cc, changed := p.conn, p.changed
		p.mu.Unlock()
		if ok(cc) {
			return cc
		}
		select {
		case <-changed:
		case <-deadline:
			t.Fatalf("after %s the host's answer channel is not %s", limit, what)
		}
	}
}

// Conn waits for the host's answer channel, on which the primary has
// thawed the host's VMs.
func (p *Primary) Conn(t testing.TB, limit time.Duration) *grpc.ClientConn {
	t.Helper()
	return p.wait(t, "up", limit, func(cc *grpc.ClientConn) bool { return cc != nil })
}

// Show makes every later Hello show epoch.
func (p *Primary) Show(epoch int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.Epoch = epoch
}

// Beats is how many heartbeats hosts have sent.
func (p *Primary) Beats() int64 { return p.beats.Load() }

func (p *Primary) Hello(context.Context, *linkv1.HelloRequest) (*linkv1.HelloReply, error) {
	p.mu.Lock()
	epoch := p.Epoch
	p.mu.Unlock()
	reply := &linkv1.HelloReply{
		HostId: HostID, ServerId: p.ServerID, Protocol: linkv1.Version, MinProtocol: linkv1.MinVersion, Release: "test primary",
		Mode: linkv1.ModeOn, Epoch: epoch,
	}
	if p.Key != nil {
		reply.Team, reply.PlacementKey = workerv1.TeamLocal, p.Key.Public().(ed25519.PublicKey)
	}
	return reply, nil
}

func (p *Primary) Heartbeat(_ context.Context, r *linkv1.HeartbeatRequest) (*linkv1.HeartbeatReply, error) {
	p.beats.Add(1)
	return &linkv1.HeartbeatReply{Seq: r.GetSeq(), Mode: linkv1.ModeOn}, nil
}

func (p *Primary) Report(context.Context, *linkv1.MachineReport) (*linkv1.ReportReply, error) {
	return &linkv1.ReportReply{}, nil
}
