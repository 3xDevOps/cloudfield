package hostlink

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/hostlink/chanconn"
	"github.com/3xDevOps/cloudfield/internal/hostlink/linktest"
	"github.com/3xDevOps/cloudfield/internal/hostproto"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
)

func newKey(t *testing.T) ssh.Signer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// fakePrimary answers a host's link as a primary does, with a refusal to
// give Hello when set.
type fakePrimary struct {
	hostpb.UnimplementedPrimaryServer
	key    ssh.Signer
	ln     net.Listener
	hellos atomic.Int32
	mu     sync.Mutex
	refuse error
}

func startPrimary(t *testing.T) *fakePrimary {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &fakePrimary{key: newKey(t), ln: ln}
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(cm ssh.ConnMetadata, _ ssh.PublicKey) (*ssh.Permissions, error) {
		if kind, _ := hostproto.ParseUser(cm.User()); kind == hostproto.UserMember {
			return nil, errors.New("not a host")
		}
		return &ssh.Permissions{}, nil
	}}
	cfg.AddHostKey(p.key)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go p.serve(c, cfg)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return p
}

func (p *fakePrimary) serve(c net.Conn, cfg *ssh.ServerConfig) {
	sconn, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	defer sconn.Close() //nolint:errcheck // test
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		ch, chReqs, err := nc.Accept()
		if err != nil {
			return
		}
		go ssh.DiscardRequests(chReqs)
		if nc.ChannelType() == hostproto.ChannelControl {
			g := grpc.NewServer()
			hostpb.RegisterPrimaryServer(g, p)
			go func() { _ = g.Serve(chanconn.Listen(chanconn.New(ch, sconn.LocalAddr(), sconn.RemoteAddr()))) }()
		}
	}
}

func (p *fakePrimary) Hello(context.Context, *hostpb.HelloRequest) (*hostpb.HelloReply, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.refuse != nil {
		return nil, p.refuse
	}
	p.hellos.Add(1)
	return &hostpb.HelloReply{HostId: "host-hello", ServerId: edgeproto.ServerID(p.key.PublicKey()),
		Protocol: hostproto.Version, MinProtocol: hostproto.MinVersion, Mode: "joined", Release: "v1.0.0 (test)"}, nil
}

func (p *fakePrimary) Heartbeat(_ context.Context, r *hostpb.HeartbeatRequest) (*hostpb.HeartbeatReply, error) {
	return &hostpb.HeartbeatReply{Seq: r.GetSeq(), Mode: "joined"}, nil
}

func (p *fakePrimary) Report(context.Context, *hostpb.MachineReport) (*hostpb.ReportReply, error) {
	return &hostpb.ReportReply{}, nil
}

// startLink runs a linker to addr, pinned to serverID, with short timings.
func startLink(t *testing.T, addr, serverID string) *linker {
	t.Helper()
	l := &linker{
		dataDir: t.TempDir(), link: Link{Primary: addr, ServerID: serverID, HostID: "host-test"}, signer: newKey(t),
		heartbeat: 50 * time.Millisecond, report: 100 * time.Millisecond, grace: 600 * time.Millisecond, refusedRetry: 300 * time.Millisecond,
	}
	l.status = Status{State: StateConnecting, Since: time.Now()}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		l.run(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return l
}

func waitStatus(t *testing.T, l *linker, what string, ok func(Status) bool) Status {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		st, err := ReadStatus(l.dataDir)
		if err == nil && ok(st) {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("status never %s: last %+v, %v", what, st, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A quiet spell shorter than the grace period keeps the link; a longer
// one replaces it once a last heartbeat goes unanswered, and the link
// comes back by itself.
func TestQuietLinkIsProbedBeforeItIsReplaced(t *testing.T) {
	t.Parallel()
	p := startPrimary(t)
	proxy := linktest.New(t, p.ln.Addr().String())
	l := startLink(t, proxy.Addr(), edgeproto.ServerID(p.key.PublicKey()))
	waitStatus(t, l, "connected", func(s Status) bool { return s.State == StateConnected })

	proxy.SetDrop(true)
	time.Sleep(300 * time.Millisecond)
	proxy.SetDrop(false)
	time.Sleep(300 * time.Millisecond)
	if n := p.hellos.Load(); n != 1 {
		t.Fatalf("hellos after a short quiet spell = %d; want the link kept", n)
	}

	proxy.SetDrop(true)
	st := waitStatus(t, l, "unreachable", func(s Status) bool { return s.State == StateUnreachable })
	if !strings.Contains(st.Error, "answered no heartbeat") && !strings.Contains(st.Error, "answered nothing") {
		t.Fatalf("unreachable for %q", st.Error)
	}
	proxy.SetDrop(false)
	proxy.Cut()
	waitStatus(t, l, "connected again", func(s Status) bool { return s.State == StateConnected })
	if n := p.hellos.Load(); n < 2 {
		t.Fatalf("hellos = %d; want a new link", n)
	}
}

// A refusal keeps the primary's words and is retried after its own wait;
// a primary whose key the server id does not name is refused before the
// host authenticates.
func TestRefusalsKeepTheirReason(t *testing.T) {
	t.Parallel()
	p := startPrimary(t)
	p.refuse = status.Error(codes.PermissionDenied, "this machine is not a host of this server")
	l := startLink(t, p.ln.Addr().String(), edgeproto.ServerID(p.key.PublicKey()))
	waitStatus(t, l, "refused", func(s Status) bool {
		return s.State == StateRefused && s.Error == "this machine is not a host of this server"
	})
	p.mu.Lock()
	p.refuse = nil
	p.mu.Unlock()
	waitStatus(t, l, "connected after the refusal ended", func(s Status) bool { return s.State == StateConnected && s.Error == "" })

	other := startLink(t, p.ln.Addr().String(), edgeproto.ServerID(newKey(t).PublicKey()))
	st := waitStatus(t, other, "refused", func(s Status) bool { return s.State == StateRefused })
	if !strings.Contains(st.Error, "is not the Cloudfield server the join code named") {
		t.Fatalf("pin refusal = %q", st.Error)
	}
	if n := p.hellos.Load(); n != 1 {
		t.Fatalf("hellos = %d; the mispinned host reached Hello", n)
	}
}

func TestRefuseServerDataDir(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"aether.db", "homes"} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := RefuseServerDataDir(dir); err == nil || !strings.Contains(err.Error(), "a Cloudfield server's data directory") {
			t.Fatalf("data dir with %s = %v", name, err)
		}
	}
	if err := RefuseServerDataDir(t.TempDir()); err != nil {
		t.Fatalf("empty dir = %v", err)
	}
}

// A primary that completes the SSH handshake and then answers nothing
// leaves the status file fresh, and host serve still stops when told.
func TestStalledPrimaryKeepsStatusFreshAndStops(t *testing.T) {
	t.Parallel()
	key := newKey(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) { return &ssh.Permissions{}, nil }}
	cfg.AddHostKey(key)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				sconn, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				defer sconn.Close() //nolint:errcheck // test
				go ssh.DiscardRequests(reqs)
				for range chans {
				}
			}()
		}
	}()
	l := &linker{
		dataDir: t.TempDir(), link: Link{Primary: ln.Addr().String(), ServerID: edgeproto.ServerID(key.PublicKey()), HostID: "host-test"}, signer: newKey(t),
		heartbeat: 50 * time.Millisecond, report: 100 * time.Millisecond, grace: 600 * time.Millisecond, refusedRetry: time.Minute,
	}
	l.status = Status{State: StateConnecting, Since: time.Now()}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	start := time.Now()
	go func() {
		l.run(ctx)
		close(done)
	}()
	waitStatus(t, l, "written a second into the stall", func(s Status) bool { return s.UpdatedAt.After(start.Add(time.Second)) })
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("host serve did not stop while a channel open stalled")
	}
}

// A join whose Hello fails after the primary joined the key still writes
// the link, so host serve can finish it: the code is spent and the key is
// held, and joining again would be refused.
func TestJoinKeepsTheLinkWhenHelloFails(t *testing.T) {
	t.Parallel()
	p := startPrimary(t)
	p.refuse = status.Error(codes.Unavailable, "the database is busy")
	serverID := edgeproto.ServerID(p.key.PublicKey())
	code, err := hostproto.NewJoinCode(serverID)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	// A status an earlier join left behind names that join's host.
	if err = writeJSON(statusPath(dir), Status{State: StateRefused, HostID: "host-removed"}); err != nil {
		t.Fatal(err)
	}
	j, err := Join(context.Background(), dir, p.ln.Addr().String(), code)
	if err != nil || j.HelloErr == nil || j.HostID != "" {
		t.Fatalf("join = %+v, %v; want joined with the hello error", j, err)
	}
	link, err := ReadLink(dir)
	if err != nil || link.Primary != p.ln.Addr().String() || link.ServerID != serverID {
		t.Fatalf("link.json = %+v, %v", link, err)
	}
	if _, err = ReadStatus(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("status after a new join = %v; want the earlier join's status gone", err)
	}
	p.mu.Lock()
	p.refuse = nil
	p.mu.Unlock()
	l := startLink(t, link.Primary, link.ServerID)
	st := waitStatus(t, l, "connected with the primary's host id", func(s Status) bool { return s.State == StateConnected && s.HostID == "host-hello" })
	if st.Mode != "joined" {
		t.Fatalf("status = %+v", st)
	}
}

// A link cut without a reset is unreachable once grace has passed since
// the last answered heartbeat, whatever the heartbeat in flight is doing.
// The last answer comes at most a heartbeat before the cut; the bounds
// leave a busy machine a second for scheduling and closing, and stay
// below grace and a heartbeat's own timeout, which the link used to wait
// out before judging the grace.
func TestSilentCutIsUnreachableAtGrace(t *testing.T) {
	t.Parallel()
	p := startPrimary(t)
	proxy := linktest.New(t, p.ln.Addr().String())
	l := &linker{
		dataDir: t.TempDir(), link: Link{Primary: proxy.Addr(), ServerID: edgeproto.ServerID(p.key.PublicKey()), HostID: "host-test"}, signer: newKey(t),
		heartbeat: 200 * time.Millisecond, report: 500 * time.Millisecond, grace: 6 * time.Second, refusedRetry: time.Minute,
	}
	l.status = Status{State: StateConnecting, Since: time.Now()}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		l.run(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	waitStatus(t, l, "connected", func(s Status) bool { return s.State == StateConnected })
	time.Sleep(time.Second)
	cut := time.Now()
	proxy.SetDrop(true)
	st := waitStatus(t, l, "unreachable", func(s Status) bool { return s.State == StateUnreachable })
	if after := st.Since.Sub(cut); after < l.grace-time.Second || after > l.grace+time.Second+l.heartbeat {
		t.Fatalf("unreachable %s after the cut (%q); want about %s", after, st.Error, l.grace)
	}
}

// A join the primary refuses before it authenticates leaves no key behind.
func TestRefusedJoinLeavesNoKey(t *testing.T) {
	t.Parallel()
	p := startPrimary(t)
	code, err := hostproto.NewJoinCode(edgeproto.ServerID(newKey(t).PublicKey()))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if _, err = Join(context.Background(), dir, p.ln.Addr().String(), code); err == nil || !strings.Contains(err.Error(), "is not the Cloudfield server the join code named") {
		t.Fatalf("join with another server's code = %v", err)
	}
	if _, err = os.Stat(KeyPath(dir)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("key after a refused join: %v; want none", err)
	}
}
