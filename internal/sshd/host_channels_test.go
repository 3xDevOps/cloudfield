package sshd

import (
	"context"
	"crypto/ed25519"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/chanconn"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/linkwire"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workeradmission"
)

type fakeHostCalls struct {
	hostpb.UnimplementedHostServer
}

func (fakeHostCalls) List(context.Context, *hostpb.ListRequest) (*hostpb.ListReply, error) {
	return &hostpb.ListReply{GroupFrozen: true}, nil
}

// Egress answers Canceled itself, as a host's handler may.
func (fakeHostCalls) Egress(context.Context, *hostpb.EgressRequest) (*hostpb.EgressReply, error) {
	return nil, status.Error(codes.Canceled, "the host gave up")
}

// Group answers when the call ends, as a call in flight on a cut link.
func (fakeHostCalls) Group(ctx context.Context, _ *hostpb.GroupRequest) (*hostpb.GroupReply, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

type hostStream struct {
	host domain.HostID
	nc   ssh.NewChannel
}

func prohibited(t *testing.T, what string, err error, text string) {
	t.Helper()
	var open *ssh.OpenChannelError
	if !errors.As(err, &open) || open.Reason != ssh.Prohibited || !strings.Contains(open.Message, text) {
		t.Fatalf("%s = %v; want it prohibited: %q", what, err, text)
	}
}

func openRaw(t *testing.T, client *ssh.Client, kind string, extra []byte) (ssh.Channel, error) {
	t.Helper()
	ch, reqs, err := client.OpenChannel(kind, extra)
	if err == nil {
		go ssh.DiscardRequests(reqs)
	}
	return ch, err
}

// A host that said Hello and is turned on opens one down channel, whose
// calls this server makes; the server opens guest streams to it; the
// streams it opens reach HostStreams. When its link drops, a call in
// flight fails at once and the host is no longer linked.
func TestHostChannelsOnThePrimary(t *testing.T) {
	t.Parallel()
	streams := make(chan hostStream, 1)
	e := newTestEnv(t, func(c *Config) {
		c.HostStreams = func(_ context.Context, host domain.HostID, nc ssh.NewChannel) { streams <- hostStream{host, nc} }
	})
	signer, h := e.joinHost(t)
	client := e.linkHost(t, signer)
	guests := client.HandleChannelOpen(hostproto.ChannelGuest)
	pc, err := openControl(t, client)
	if err != nil {
		t.Fatal(err)
	}
	_, err = openRaw(t, client, hostproto.ChannelStream, nil)
	prohibited(t, "stream before hello", err, errHostChannelEarly)
	hello(t, pc)
	if _, err = e.srv.HostCalls(h.ID); !errors.Is(err, ErrHostNotLinked) {
		t.Fatalf("calls of a host with no down channel = %v", err)
	}
	_, err = openRaw(t, client, hostproto.ChannelDown, nil)
	prohibited(t, "down channel of a joined host", err, "until it is turned on")

	ctx := context.Background()
	asSuperAdmin(t, e)
	named := domain.HostNamed
	if _, err = e.db.UpdateHost(ctx, h.ID, domain.HostChange{Mode: &named}, e.member.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	down, err := openRaw(t, client, hostproto.ChannelDown, nil)
	if err != nil {
		t.Fatalf("down channel: %v", err)
	}
	g := grpc.NewServer()
	hostpb.RegisterHostServer(g, fakeHostCalls{})
	go func() { _ = g.Serve(chanconn.Listen(chanconn.New(down, client.LocalAddr(), client.RemoteAddr()))) }()
	t.Cleanup(g.Stop)
	_, err = openRaw(t, client, hostproto.ChannelDown, nil)
	prohibited(t, "second down channel", err, "one down channel")
	var calls hostpb.HostClient
	for deadline := time.Now().Add(5 * time.Second); calls == nil; time.Sleep(10 * time.Millisecond) {
		if calls, _ = e.srv.HostCalls(h.ID); time.Now().After(deadline) {
			t.Fatal("the down channel's calls never became the host's")
		}
	}
	if reply, lerr := calls.List(ctx, &hostpb.ListRequest{}); lerr != nil || !reply.GetGroupFrozen() {
		t.Fatalf("List = %v, %v", reply, lerr)
	}
	if _, eerr := calls.Egress(ctx, &hostpb.EgressRequest{}); status.Code(eerr) != codes.Canceled {
		t.Fatalf("a host's own Canceled = %v; want it kept", eerr)
	}
	// Calls on the down channel are no heartbeat: the control connection
	// is still judged silent by heartbeats alone.
	e.srv.hosts.mu.Lock()
	control := e.srv.hosts.hosts[h.ID].control
	e.srv.hosts.mu.Unlock()
	if now := time.Now(); e.srv.hosts.silent(h.ID, control, now) || !e.srv.hosts.silent(h.ID, control, now.Add(hostproto.Grace+time.Second)) {
		t.Fatal("silent with the down channel open: want false within grace and true after it")
	}

	payload := []byte(`{"run_id":"run-a","generation":1,"port":2}`)
	go func() {
		ch, oerr := openRaw(t, client, hostproto.ChannelStream, payload)
		if oerr == nil {
			_, _ = ch.Write([]byte("up"))
			_ = ch.Close()
		}
	}()
	s := <-streams
	if s.host != h.ID || string(s.nc.ExtraData()) != string(payload) {
		t.Fatalf("stream from %s with %q", s.host, s.nc.ExtraData())
	}
	ch, reqs, err := s.nc.Accept()
	if err != nil {
		t.Fatal(err)
	}
	go ssh.DiscardRequests(reqs)
	if got, rerr := io.ReadAll(ch); rerr != nil || string(got) != "up" {
		t.Fatalf("stream read %q, %v", got, rerr)
	}

	go func() {
		nc := <-guests
		ch, reqs, aerr := nc.Accept()
		if aerr != nil {
			return
		}
		go ssh.DiscardRequests(reqs)
		_, _ = ch.Write(nc.ExtraData())
		_ = ch.Close()
	}()
	guest, err := e.srv.OpenHostGuest(ctx, h.ID, payload)
	if err != nil {
		t.Fatalf("open a guest stream: %v", err)
	}
	if got, rerr := io.ReadAll(guest); rerr != nil || string(got) != string(payload) {
		t.Fatalf("guest stream read %q, %v", got, rerr)
	}

	bulk := e.linkHost(t, signer)
	if _, err = openRaw(t, bulk, hostproto.ChannelBulk, nil); err != nil {
		t.Fatal(err)
	}
	_, err = openRaw(t, bulk, hostproto.ChannelStream, nil)
	prohibited(t, "stream on the bulk connection", err, errHostChannelEarly)

	inFlight := make(chan error, 1)
	go func() {
		_, gerr := calls.Group(ctx, &hostpb.GroupRequest{})
		inFlight <- gerr
	}()
	time.Sleep(100 * time.Millisecond)
	_ = client.Close()
	select {
	case err = <-inFlight:
		if status.Code(err) != codes.Unavailable {
			t.Fatalf("call in flight on a dropped link = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("a call in flight on a dropped link did not fail within a second")
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		_, cerr := e.srv.HostCalls(h.ID)
		_, gerr := e.srv.OpenHostGuest(ctx, h.ID, nil)
		if errors.Is(cerr, ErrHostNotLinked) && errors.Is(gerr, ErrHostNotLinked) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after the link dropped: calls %v, guest %v", cerr, gerr)
		}
	}
	// A client held from before the drop fails the same way once this
	// server closed it.
	time.Sleep(100 * time.Millisecond)
	if _, err = calls.List(ctx, &hostpb.ListRequest{}); status.Code(err) != codes.Unavailable {
		t.Fatalf("call after the link dropped = %v; want Unavailable", err)
	}
}

type failingHello struct {
	store.Store
	store.HandoffOutboxStore
}

func (failingHello) SetHostHello(context.Context, domain.HostID, string, string, int, string) error {
	return errors.New("database is locked")
}

// A Hello the server could not record opens nothing on its connection.
func TestUnrecordedHelloOpensNothing(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) {
		c.Store = failingHello{c.Store, c.Store.(store.HandoffOutboxStore)}
		c.HostStreams = func(_ context.Context, _ domain.HostID, nc ssh.NewChannel) { _ = nc.Reject(ssh.Prohibited, "admitted") }
	})
	signer, h := e.joinHost(t)
	client := e.linkHost(t, signer)
	pc, err := openControl(t, client)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pc.Hello(context.Background(), &hostpb.HelloRequest{Protocol: hostproto.Version, MinProtocol: hostproto.MinVersion}); status.Code(err) != codes.Unavailable {
		t.Fatalf("hello the server cannot record = %v", err)
	}
	_, err = openRaw(t, client, hostproto.ChannelStream, nil)
	prohibited(t, "stream after an unrecorded hello", err, errHostChannelEarly)
	if _, err = e.srv.OpenHostGuest(context.Background(), h.ID, nil); !errors.Is(err, ErrHostNotLinked) {
		t.Fatalf("guest stream after an unrecorded hello = %v", err)
	}
}

// slowHosts reads a host slowly and counts the reads at once.
type slowHosts struct {
	store.Store
	store.HandoffOutboxStore
	slow      atomic.Bool
	now, most atomic.Int32
}

func (s *slowHosts) GetHost(ctx context.Context, id domain.HostID) (*domain.Host, error) {
	if s.slow.Load() {
		n := s.now.Add(1)
		defer s.now.Add(-1)
		for m := s.most.Load(); n > m && !s.most.CompareAndSwap(m, n); m = s.most.Load() {
		}
		time.Sleep(20 * time.Millisecond)
	}
	return s.Store.GetHost(ctx, id)
}

// A host opening its down channel many times at once costs the server
// one read of the host, not one per open.
func TestDownChannelFloodReadsOnce(t *testing.T) {
	t.Parallel()
	var hosts *slowHosts
	e := newTestEnv(t, func(c *Config) {
		hosts = &slowHosts{Store: c.Store, HandoffOutboxStore: c.Store.(store.HandoffOutboxStore)}
		c.Store = hosts
	})
	signer, _ := e.joinHost(t)
	client := e.linkHost(t, signer)
	pc, err := openControl(t, client)
	if err != nil {
		t.Fatal(err)
	}
	hello(t, pc)
	hosts.slow.Store(true)
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			if _, oerr := openRaw(t, client, hostproto.ChannelDown, nil); oerr == nil {
				t.Error("a joined host's down channel was accepted")
			}
		})
	}
	wg.Wait()
	// One for the opens, one for a removal check that may run beside it.
	if most := hosts.most.Load(); most > 2 {
		t.Fatalf("%d reads of the host at once for 50 opens; want at most 2", most)
	}
}

// A host opens fleet channels on its control connection once it said
// Hello, before anyone turned it on: each reaches HostFleet with the id and
// the key the connection proved, and a ninth at once is refused. A server
// with no endpoints answers as one that does not know the type, and says
// why.
func TestAHostReachesTheFleetEndpointsOnItsLink(t *testing.T) {
	t.Parallel()
	type served struct {
		host domain.HostID
		key  ed25519.PublicKey
	}
	calls, release := make(chan served, maxFleetChannels), make(chan struct{})
	e := newTestEnv(t, func(c *Config) {
		c.HostFleet = func(_ context.Context, host domain.HostID, key ed25519.PublicKey, conn net.Conn) {
			calls <- served{host, key}
			<-release
			_ = conn.Close()
		}
	})
	signer, h := e.joinHost(t)
	client := e.linkHost(t, signer)
	pc, err := openControl(t, client)
	if err != nil {
		t.Fatal(err)
	}
	_, err = openRaw(t, client, hostproto.ChannelFleet, nil)
	prohibited(t, "fleet channel before hello", err, errHostChannelEarly)
	hello(t, pc)
	for range maxFleetChannels {
		if _, err = openRaw(t, client, hostproto.ChannelFleet, nil); err != nil {
			t.Fatal(err)
		}
		if got := <-calls; got.host != h.ID || !got.key.Equal(signer.PublicKey().(ssh.CryptoPublicKey).CryptoPublicKey()) {
			t.Fatalf("a fleet channel was served as host %s", got.host)
		}
	}
	var refused *ssh.OpenChannelError
	if _, err = openRaw(t, client, hostproto.ChannelFleet, nil); !errors.As(err, &refused) || refused.Reason != ssh.ResourceShortage {
		t.Fatalf("one fleet channel too many = %v", err)
	}
	close(release)

	off := newTestEnv(t, func(c *Config) { c.HostFleetOff = "turn on durable-commits" })
	signer, _ = off.joinHost(t)
	client = off.linkHost(t, signer)
	if pc, err = openControl(t, client); err != nil {
		t.Fatal(err)
	}
	hello(t, pc)
	if _, err = openRaw(t, client, hostproto.ChannelFleet, nil); !errors.As(err, &refused) || refused.Reason != ssh.UnknownChannelType || refused.Message != "turn on durable-commits" {
		t.Fatalf("a fleet channel to a server with no endpoints = %v", err)
	}
}

// Where every worker is a joined host, a key signs in as a worker only
// while it is one's: a stranger's key and a removed host's are refused
// before they hold a connection.
func TestOnlyAJoinedHostSignsInAsAWorker(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) {
		c.WorkersAreHosts = true
		c.WorkerAdmit = func(context.Context, *HostConn, workeradmission.Presented) (string, func(), error) {
			return "", nil, errors.New("not in this test")
		}
	})
	signsIn := func(signer ssh.Signer) bool {
		t.Helper()
		client, _, err := e.dialHost(linkwire.UserWorker, signer)
		if err == nil {
			_ = client.Close()
		}
		return err == nil
	}
	if signsIn(newSigner(t)) {
		t.Fatal("a key of no host signed in as a worker")
	}
	signer, h := e.joinHost(t)
	if !signsIn(signer) {
		t.Fatal("a joined host's key does not sign in as a worker")
	}
	asSuperAdmin(t, e)
	if err := e.db.RemoveHost(t.Context(), h.ID, e.member.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if signsIn(signer) {
		t.Fatal("a removed host's key signed in as a worker")
	}
}

// A stream asked of a machine whose link is cut before it answers fails as
// one of a machine that does not answer.
func TestAStreamToACutMachineSaysItDoesNotAnswer(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	signer, h := e.joinHost(t)
	client := e.linkHost(t, signer)
	asked := client.HandleChannelOpen(hostproto.ChannelGuest)
	pc, err := openControl(t, client)
	if err != nil {
		t.Fatal(err)
	}
	hello(t, pc)
	go func() {
		<-asked
		_ = client.Close()
	}()
	if _, err = e.srv.OpenHostGuest(t.Context(), h.ID, nil); !errors.Is(err, ErrHostNotLinked) || !strings.Contains(err.Error(), "the machine is not connected to the main machine: it does not answer") {
		t.Fatalf("a stream on a link that was cut = %v", err)
	}
}

// Downloads go on a connection of their own: one that a machine reads
// nothing of holds up no heartbeat. That connection is taken only beside a
// link that is up, carries nothing else and two channels at most, and a
// newer one takes over from it.
func TestADownloadHoldsUpNoHeartbeat(t *testing.T) {
	t.Parallel()
	sent := make(chan struct{}, 4)
	e := newTestEnv(t, func(c *Config) {
		c.HostFleet = func(context.Context, domain.HostID, ed25519.PublicKey, net.Conn) {}
		c.HostCopy = func(_ context.Context, _ domain.HostID, _ ed25519.PublicKey, conn net.Conn) {
			sent <- struct{}{}
			block := make([]byte, 1<<20)
			for {
				if _, err := conn.Write(block); err != nil {
					return
				}
			}
		}
	})
	signer, _ := e.joinHost(t)
	early := e.linkHost(t, signer)
	_, err := openRaw(t, early, hostproto.ChannelCopy, nil)
	prohibited(t, "a copy connection of a machine with no link", err, errHostCopyEarly)

	link := e.linkHost(t, signer)
	pc, err := openControl(t, link)
	if err != nil {
		t.Fatal(err)
	}
	hello(t, pc)
	_, err = openRaw(t, link, hostproto.ChannelCopy, nil)
	prohibited(t, "a download on the control connection", err, "carries one channel")

	copying := e.linkHost(t, signer)
	for range maxCopyChannels {
		if _, err = openRaw(t, copying, hostproto.ChannelCopy, nil); err != nil {
			t.Fatal(err)
		}
		<-sent
	}
	var refused *ssh.OpenChannelError
	if _, err = openRaw(t, copying, hostproto.ChannelCopy, nil); !errors.As(err, &refused) || refused.Reason != ssh.ResourceShortage {
		t.Fatalf("one download too many = %v", err)
	}
	_, err = openRaw(t, copying, hostproto.ChannelFleet, nil)
	prohibited(t, "a fleet channel on the copy connection", err, errHostChannelEarly)
	_, err = openRaw(t, copying, hostproto.ChannelControl, nil)
	prohibited(t, "a control channel on the copy connection", err, "carries one channel")

	// Nothing reads the downloads: their windows are full by now.
	for seq := range uint64(20) {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		_, err = pc.Heartbeat(ctx, &hostpb.HeartbeatRequest{Seq: seq + 1})
		cancel()
		if err != nil {
			t.Fatalf("heartbeat %d beside two downloads: %v", seq+1, err)
		}
	}

	newer := e.linkHost(t, signer)
	if _, err = openRaw(t, newer, hostproto.ChannelCopy, nil); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() {
		_ = copying.Wait()
		close(ended)
	}()
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("the older copy connection is still open beside the newer one")
	}
	if _, err = pc.Heartbeat(t.Context(), &hostpb.HeartbeatRequest{Seq: 21}); err != nil {
		t.Fatalf("a heartbeat after the copy connection was replaced: %v", err)
	}
}
