package hostlink

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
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

	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/chanconn"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linktest"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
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
	// hostname is what the last Hello called its machine.
	hostname string
	refuse   error
	// mode is what Hello and heartbeats answer.
	mode string
	// controls, downs and streams get each control connection, each down
	// channel's client and each stream a host opens, when a test reads
	// them; nil drops them.
	controls chan *ssh.ServerConn
	downs    chan hostpb.HostClient
	streams  chan ssh.NewChannel
	// noFleet has the primary know no fleet channel, as an older server.
	// Where it does, it echoes what comes on one.
	noFleet bool
	// verified, when set, is what the primary does with a connection whose
	// key it has just proved.
	verified func(net.Conn) error
	// bulks gets each bulk connection the same way.
	bulks chan *ssh.ServerConn
	// copies gets connections whose copy channel opens are left unanswered.
	copies    chan *ssh.ServerConn
	copyBusy  atomic.Bool
	copyOpens chan ssh.NewChannel
}

func give[T any](c chan T, v T) {
	select {
	case c <- v:
	default:
	}
}

func (p *fakePrimary) setMode(mode string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.mode = mode
}

func startPrimary(t *testing.T) *fakePrimary {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &fakePrimary{key: newKey(t), ln: ln, mode: "joined", copies: make(chan *ssh.ServerConn, 1)}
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
	p.mu.Lock()
	verified := p.verified
	p.mu.Unlock()
	if verified != nil {
		own := *cfg
		own.VerifiedPublicKeyCallback = func(_ ssh.ConnMetadata, _ ssh.PublicKey, perms *ssh.Permissions, _ string) (*ssh.Permissions, error) {
			return perms, verified(c)
		}
		cfg = &own
	}
	sconn, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	defer sconn.Close() //nolint:errcheck // test
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		if nc.ChannelType() == hostproto.ChannelCopy {
			if p.copyOpens != nil {
				give(p.copyOpens, nc)
				continue
			}
			if p.copyBusy.Load() {
				_ = nc.Reject(ssh.ResourceShortage, "busy")
				continue
			}
			give(p.copies, sconn)
			continue
		}
		if nc.ChannelType() == hostproto.ChannelStream {
			give(p.streams, nc)
			continue
		}
		if nc.ChannelType() == hostproto.ChannelFleet && p.noFleet {
			_ = nc.Reject(ssh.UnknownChannelType, "unsupported channel type")
			continue
		}
		ch, chReqs, err := nc.Accept()
		if err != nil {
			return
		}
		go ssh.DiscardRequests(chReqs)
		conn := chanconn.New(ch, sconn.LocalAddr(), sconn.RemoteAddr())
		switch nc.ChannelType() {
		case hostproto.ChannelControl:
			g := grpc.NewServer()
			hostpb.RegisterPrimaryServer(g, p)
			go func() { _ = g.Serve(chanconn.Listen(conn)) }()
			give(p.controls, sconn)
		case hostproto.ChannelBulk:
			give(p.bulks, sconn)
		case hostproto.ChannelFleet:
			go func() {
				_, _ = io.Copy(ch, ch)
				_ = ch.Close()
			}()
		case hostproto.ChannelDown:
			gc, err := chanconn.Client(conn)
			if err != nil {
				return
			}
			give(p.downs, hostpb.NewHostClient(gc))
		}
	}
}

func (p *fakePrimary) Hello(_ context.Context, req *hostpb.HelloRequest) (*hostpb.HelloReply, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.refuse != nil {
		return nil, p.refuse
	}
	p.hellos.Add(1)
	p.hostname = req.GetHostname()
	return &hostpb.HelloReply{HostId: "host-hello", ServerId: edgeproto.ServerID(p.key.PublicKey()),
		Protocol: hostproto.Version, MinProtocol: hostproto.MinVersion, Mode: p.mode, Release: "v1.0.0 (test)"}, nil
}

func (p *fakePrimary) Heartbeat(_ context.Context, r *hostpb.HeartbeatRequest) (*hostpb.HeartbeatReply, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return &hostpb.HeartbeatReply{Seq: r.GetSeq(), Mode: p.mode}, nil
}

func (p *fakePrimary) Report(context.Context, *hostpb.MachineReport) (*hostpb.ReportReply, error) {
	return &hostpb.ReportReply{}, nil
}

// startLink runs a linker to addr, pinned to serverID, with short timings.
func startLink(t *testing.T, addr, serverID string) *linker {
	t.Helper()
	return startLinkWith(t, addr, serverID, ServeOptions{})
}

func startLinkWith(t *testing.T, addr, serverID string, opts ServeOptions) *linker {
	t.Helper()
	l := &linker{
		dataDir: t.TempDir(), link: Link{Primary: addr, ServerID: serverID, HostID: "host-test"}, signer: newKey(t), opts: opts,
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
	if !strings.Contains(st.Error, "is not the main machine the join code named") {
		t.Fatalf("pin refusal = %q", st.Error)
	}
	if n := p.hellos.Load(); n != 1 {
		t.Fatalf("hellos = %d; the mispinned host reached Hello", n)
	}
}

func TestRefuseServerDataDir(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"cloudfield.db", "homes"} {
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

func TestCopyChannelLimitLeavesTheOtherStreamOpen(t *testing.T) {
	t.Parallel()
	p := startPrimary(t)
	client, err := dial(t.Context(), p.ln.Addr().String(), edgeproto.ServerID(p.key.PublicKey()), newKey(t))
	if err != nil {
		t.Fatal(err)
	}
	copies := &Copies{client: client}
	defer func() { _ = copies.Close() }()
	stream, err := openChannel(client, hostproto.ChannelFleet)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	p.copyBusy.Store(true)
	var refused *ssh.OpenChannelError
	if _, err = copies.DialContext(t.Context(), "", ""); !errors.As(err, &refused) || refused.Reason != ssh.ResourceShortage {
		t.Fatalf("extra channel: %v", err)
	}
	if _, err = stream.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if _, err = io.ReadFull(stream, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
}

func TestCopiesCloseStopsAnUnansweredOpen(t *testing.T) {
	t.Parallel()
	p := startPrimary(t)
	code, err := hostproto.NewJoinCode(edgeproto.ServerID(p.key.PublicKey()))
	if err != nil {
		t.Fatal(err)
	}
	copies := &Copies{DataDir: t.TempDir()}
	if _, err = Join(t.Context(), copies.DataDir, p.ln.Addr().String(), code, "", false); err != nil {
		t.Fatal(err)
	}
	// net/http can keep a dial in progress after its request is canceled.
	transport := &http.Transport{DialContext: copies.DialContext, DisableKeepAlives: true}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://server.example/", nil)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		resp, requestErr := transport.RoundTrip(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		done <- requestErr
	}()
	peer := receive(t, "copy channel open", p.copies)
	defer func() { _ = peer.Close() }()
	cancel()
	if err = receive(t, "canceled request", done); !errors.Is(err, context.Canceled) {
		t.Fatalf("request = %v, want cancellation", err)
	}
	go func() {
		_ = copies.Close()
		done <- peer.Wait()
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Close waited for the primary to answer the copy channel open")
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
	j, err := Join(context.Background(), dir, p.ln.Addr().String(), code, "", false)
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
	if _, err = Join(context.Background(), dir, p.ln.Addr().String(), code, "", false); err == nil || !strings.Contains(err.Error(), "is not the main machine the join code named") {
		t.Fatalf("join with another server's code = %v", err)
	}
	if _, err = os.Stat(KeyPath(dir)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("key after a refused join: %v; want none", err)
	}
}

// A join whose answer is lost keeps its key and its link, so that Resume
// finishes it with no other code where the primary took it.
func TestAJoinWhoseAnswerIsLostIsResumed(t *testing.T) {
	t.Parallel()
	p := startPrimary(t)
	p.mu.Lock()
	p.verified = func(c net.Conn) error { return c.Close() }
	p.mu.Unlock()
	code, err := hostproto.NewJoinCode(edgeproto.ServerID(p.key.PublicKey()))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if _, err = Join(t.Context(), dir, p.ln.Addr().String(), code, "build-box", false); err == nil || !strings.Contains(err.Error(), "run the same command again") {
		t.Fatalf("join whose answer was lost = %v", err)
	}
	key, err := os.ReadFile(KeyPath(dir))
	if err != nil {
		t.Fatalf("the key the primary may hold is gone: %v", err)
	}
	p.mu.Lock()
	p.verified = nil
	p.mu.Unlock()
	j, err := Resume(t.Context(), dir, "")
	if err != nil || j.HelloErr != nil || j.HostID != "host-hello" {
		t.Fatalf("resume = %+v, %v", j, err)
	}
	p.mu.Lock()
	name := p.hostname
	p.mu.Unlock()
	if name != "build-box" {
		t.Errorf("the primary was told the name %q, want the one the join was given", name)
	}
	if link, linkErr := ReadLink(dir); linkErr != nil || link.HostID != "host-hello" {
		t.Errorf("link.json = %+v, %v", link, linkErr)
	}
	if after, readErr := os.ReadFile(KeyPath(dir)); readErr != nil || string(after) != string(key) {
		t.Errorf("the key changed, %v", readErr)
	}
}

// A join the primary refuses once it knows the key leaves the machine as it
// was.
func TestAJoinWithARefusedCodeLeavesNothing(t *testing.T) {
	t.Parallel()
	p := startPrimary(t)
	p.mu.Lock()
	p.verified = func(net.Conn) error {
		return &ssh.BannerError{Err: errors.New("refused"), Message: "this join code expired\n"}
	}
	p.mu.Unlock()
	code, err := hostproto.NewJoinCode(edgeproto.ServerID(p.key.PublicKey()))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if _, err = Join(t.Context(), dir, p.ln.Addr().String(), code, "", false); err == nil || !strings.Contains(err.Error(), "this join code expired") {
		t.Fatalf("join with an expired code = %v", err)
	}
	for _, path := range []string{KeyPath(dir), linkPath(dir)} {
		if _, err = os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s after a refused join: %v; want none", path, err)
		}
	}
}

type fakeHost struct {
	hostpb.UnimplementedHostServer
}

func (fakeHost) List(context.Context, *hostpb.ListRequest) (*hostpb.ListReply, error) {
	return &hostpb.ListReply{GroupFrozen: true}, nil
}

// echoTunnel answers each guest stream with its payload and hands over
// each link's way to open streams.
type echoTunnel struct {
	opens chan func([]byte) (ssh.Channel, error)
}

func (echoTunnel) Guest(_ context.Context, nc ssh.NewChannel) {
	ch, reqs, err := nc.Accept()
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	_, _ = ch.Write(nc.ExtraData())
	_ = ch.Close()
}

func (e echoTunnel) Linked(_ context.Context, open func([]byte) (ssh.Channel, error)) {
	e.opens <- open
}

func receive[T any](t *testing.T, what string, c <-chan T) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(10 * time.Second):
		t.Fatalf("no %s", what)
		panic("unreachable")
	}
}

// A host opens its down channel once its mode is past joined and serves
// its calls there, answers guest streams through its tunnel, and opens
// streams to the primary. A cut link ends the calls on it at once and the
// next link opens a new down channel.
func TestHostChannels(t *testing.T) {
	t.Parallel()
	p := startPrimary(t)
	p.controls, p.downs, p.streams = make(chan *ssh.ServerConn, 4), make(chan hostpb.HostClient, 4), make(chan ssh.NewChannel, 4)
	proxy := linktest.New(t, p.ln.Addr().String())
	tunnel := echoTunnel{opens: make(chan func([]byte) (ssh.Channel, error), 4)}
	l := startLinkWith(t, proxy.Addr(), edgeproto.ServerID(p.key.PublicKey()), ServeOptions{Calls: fakeHost{}, Tunnel: tunnel})
	waitStatus(t, l, "connected", func(s Status) bool { return s.State == StateConnected })
	control := receive(t, "control connection", p.controls)

	time.Sleep(200 * time.Millisecond)
	if len(p.downs) != 0 {
		t.Fatal("a joined host opened its down channel")
	}
	p.setMode("named")
	calls := receive(t, "down channel after the mode changed", p.downs)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if reply, err := calls.List(ctx, &hostpb.ListRequest{}); err != nil || !reply.GetGroupFrozen() {
		t.Fatalf("List on the down channel = %v, %v", reply, err)
	}

	payload := []byte(`{"run_id":"run-a","generation":1,"port":2}`)
	guest, reqs, err := control.OpenChannel(hostproto.ChannelGuest, payload)
	if err != nil {
		t.Fatalf("open a guest stream: %v", err)
	}
	go ssh.DiscardRequests(reqs)
	if got, rerr := io.ReadAll(guest); rerr != nil || string(got) != string(payload) {
		t.Fatalf("guest stream answered %q, %v", got, rerr)
	}

	open := receive(t, "stream opener", tunnel.opens)
	opened := make(chan ssh.Channel, 1)
	go func() {
		ch, oerr := open([]byte("from a VM"))
		if oerr != nil {
			t.Errorf("open a stream: %v", oerr)
		}
		opened <- ch
	}()
	nc := receive(t, "stream", p.streams)
	if string(nc.ExtraData()) != "from a VM" {
		t.Fatalf("stream payload %q", nc.ExtraData())
	}
	ch, sreqs, err := nc.Accept()
	if err != nil {
		t.Fatal(err)
	}
	go ssh.DiscardRequests(sreqs)
	_, _ = ch.Write([]byte("x"))
	_ = ch.Close()
	if got, err := io.ReadAll(receive(t, "opened stream", opened)); err != nil || string(got) != "x" {
		t.Fatalf("stream read %q, %v", got, err)
	}

	proxy.Cut()
	start := time.Now()
	if _, err := calls.List(ctx, &hostpb.ListRequest{}); status.Code(err) != codes.Unavailable || time.Since(start) > time.Second {
		t.Fatalf("List on a cut link = %v after %s; want Unavailable at once", err, time.Since(start))
	}
	if _, err := open(nil); err == nil {
		t.Fatal("a stream opened on a cut link")
	}
	again := receive(t, "down channel on the next link", p.downs)
	if _, err := again.List(ctx, &hostpb.ListRequest{}); err != nil {
		t.Fatalf("List on the next link: %v", err)
	}
	receive(t, "stream opener of the next link", tunnel.opens)
}

// A host given no calls and no tunnel opens no down channel and refuses
// guest streams, as before either existed.
func TestHostWithoutOptionsServesNothingNew(t *testing.T) {
	t.Parallel()
	p := startPrimary(t)
	p.controls, p.downs = make(chan *ssh.ServerConn, 4), make(chan hostpb.HostClient, 4)
	p.setMode("on")
	l := startLink(t, p.ln.Addr().String(), edgeproto.ServerID(p.key.PublicKey()))
	waitStatus(t, l, "connected", func(s Status) bool { return s.State == StateConnected })
	control := receive(t, "control connection", p.controls)
	_, _, err := control.OpenChannel(hostproto.ChannelGuest, nil)
	var open *ssh.OpenChannelError
	if !errors.As(err, &open) || open.Reason != ssh.UnknownChannelType {
		t.Fatalf("guest stream to a host without a tunnel = %v; want unknown channel type", err)
	}
	time.Sleep(200 * time.Millisecond)
	if len(p.downs) != 0 {
		t.Fatal("a host without calls opened its down channel")
	}
}
