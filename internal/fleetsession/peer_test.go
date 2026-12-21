package fleetsession

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"net"
	"slices"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/fleetlink"
	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostlink/chanconn"
	"github.com/3xDevOps/cloudfield/internal/hostlink/linktest"
	"github.com/3xDevOps/cloudfield/internal/hostproto"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/hosttunnel"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	"github.com/3xDevOps/cloudfield/internal/workercheck/checktest"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

// statementHeader carries a create's statement in these tests alone: no
// machine reads it.
const statementHeader = "cloudfield-test-create-statement"

// workerKey is the SSH key the tests' worker dials with, and the only one
// a peer lets in.
var workerKey = testKey(90)

// peer stands in for one controller on the far end of a connection the
// worker dials: an SSH server that holds the controller's key and lets in
// the tests' worker alone. It is no controller: it checks nothing of what
// a controller must before it admits a worker, and proves nothing of that.
type peer struct {
	t       *testing.T
	proxy   *linktest.Proxy
	primary *hosttunnel.Primary
	// links gets the Host client of each connection, once the worker has
	// opened its down channel on it.
	links chan hostpb.HostClient

	mu         sync.Mutex
	conn       *ssh.ServerConn
	handshakes int
}

// newPeer listens on a loopback port, behind a proxy the test cuts, with
// host as its SSH host key. It lets in the tests' own worker key, on as
// many connections as that worker makes.
func newPeer(t *testing.T, host ed25519.PrivateKey) *peer {
	t.Helper()
	return newPeerFor(t, host, workerKey.Public().(ed25519.PublicKey), false)
}

// newPeerFor is newPeer for the worker that holds expected and no other:
// a peer is never made that lets in a worker it was not given. With single
// it takes one connection in its life and then listens no more, so a
// second dial, by anyone, reaches nothing.
//
// For a worker that joined, the peer is made after the join, which is
// where expected comes from, and before the worker is assigned its team
// and the team's certificate is issued: the order names the peer's
// address and the certificate its host key.
func newPeerFor(t *testing.T, host ed25519.PrivateKey, expected ed25519.PublicKey, single bool) *peer {
	t.Helper()
	if len(expected) != ed25519.PublicKeySize {
		t.Fatalf("a peer needs the Ed25519 key of the one worker it lets in, and got %d bytes", len(expected))
	}
	signer, err := ssh.NewSignerFromKey(host)
	if err != nil {
		t.Fatal(err)
	}
	worker, err := ssh.NewPublicKey(expected)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if c.User() != hostproto.UserLink || !bytes.Equal(key.Marshal(), worker.Marshal()) {
			return nil, errors.New("not the worker this peer stands in for")
		}
		return &ssh.Permissions{}, nil
	}}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	p := &peer{t: t, links: make(chan hostpb.HostClient, 4)}
	p.primary = hosttunnel.NewPrimary(p, nil)
	go func() {
		for {
			c, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			go p.serve(c, cfg)
			if single {
				_ = ln.Close()
				return
			}
		}
	}()
	p.proxy = linktest.New(t, ln.Addr().String())
	return p
}

// serve takes one connection: the worker opens the down channel on it,
// and the peer calls the worker's Host service there.
func (p *peer) serve(c net.Conn, cfg *ssh.ServerConfig) {
	sconn, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		_ = c.Close()
		return
	}
	go ssh.DiscardRequests(reqs)
	p.mu.Lock()
	p.conn, p.handshakes = sconn, p.handshakes+1
	p.mu.Unlock()
	for nc := range chans {
		if nc.ChannelType() != hostproto.ChannelDown {
			_ = nc.Reject(ssh.UnknownChannelType, "this peer takes the down channel alone")
			continue
		}
		ch, chReqs, acceptErr := nc.Accept()
		if acceptErr != nil {
			continue
		}
		go ssh.DiscardRequests(chReqs)
		client, clientErr := chanconn.Client(chanconn.New(ch, sconn.LocalAddr(), sconn.RemoteAddr()))
		if clientErr != nil {
			continue
		}
		go func() {
			_ = sconn.Wait()
			_ = client.Close()
		}()
		p.links <- hostpb.NewHostClient(client)
	}
}

// linked is the Host client of the next connection the worker made.
func (p *peer) linked() hostpb.HostClient {
	p.t.Helper()
	select {
	case calls := <-p.links:
		return calls
	case <-time.After(10 * time.Second):
		p.t.Fatal("the worker opened no down channel in 10s")
		return nil
	}
}

// shook is how many SSH handshakes the worker completed with the peer.
func (p *peer) shook() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.handshakes
}

// OpenHostGuest opens a guest channel on the worker's latest connection:
// hosttunnel.GuestOpener.
func (p *peer) OpenHostGuest(_ context.Context, _ domain.HostID, extra []byte) (ssh.Channel, error) {
	p.mu.Lock()
	conn := p.conn
	p.mu.Unlock()
	if conn == nil {
		return nil, errors.New("the worker has made no connection")
	}
	ch, reqs, err := conn.OpenChannel(hostproto.ChannelGuest, extra)
	if err != nil {
		return nil, err
	}
	go ssh.DiscardRequests(reqs)
	return ch, nil
}

// DialGuest reaches a port of the VM of run through the tunnel, once the
// test gave the peer's end a route for run: hosttunnel.Dialer.
func (p *peer) DialGuest(ctx context.Context, run string, _ int64, port uint32) (net.Conn, error) {
	return p.primary.DialGuest(ctx, run, port)
}

// statementHost is the Host service as the tests' worker serves it: a
// create goes to Residents.Create with the one statement its metadata
// carries, and is refused with none or more; every other call goes to
// Residents.Call. Nothing in the metadata says who calls.
type statementHost struct{ *Residents }

func (s statementHost) Call(ctx context.Context, req *hostpb.CallRequest) (*hostpb.CallReply, error) {
	if req.GetOp() != "create" {
		return s.Residents.Call(ctx, req)
	}
	statement, refusal := carriedStatement(ctx, req)
	if refusal != nil {
		return refusal, nil
	}
	return s.Create(ctx, statement, req)
}

// carriedStatement is the one statement the metadata of the create req
// carries, or the refusal of a create that carries none or more.
func carriedStatement(ctx context.Context, req *hostpb.CallRequest) (statement string, refusal *hostpb.CallReply) {
	md, _ := metadata.FromIncomingContext(ctx)
	statements := md.Get(statementHeader)
	if len(statements) != 1 {
		return "", &hostpb.CallReply{OpId: req.GetOpId(), Status: hostcall.StatusRefused, Error: "a create carries one statement"}
	}
	return statements[0], nil
}

// stating is ctx for a create that carries statement.
func stating(ctx context.Context, statement string) context.Context {
	return metadata.AppendToOutgoingContext(ctx, statementHeader, statement)
}

// dialedLink is one connection the worker made to a peer and the link the
// checks opened on it. ended closes once the connection has ended and its
// link is closed.
type dialedLink struct {
	link  *workercheck.Link
	ended chan struct{}
}

// loopback fails the test unless address is a port of this machine's
// loopback: no test dials anything else.
func loopback(t *testing.T, address string) {
	t.Helper()
	host, _, err := net.SplitHostPort(address)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		t.Fatalf("%q is no loopback address: %v", address, err)
	}
}

// assigned hands the worker a serve order that assigns team to it at
// epoch 3 with p's address as its controller's, numbered seq.
func (h *house) assigned(p *peer, team string, seq int64) {
	h.t.Helper()
	loopback(h.t, p.proxy.Addr())
	order := checktest.Sign(h.identity, signed.ServeOrder, workercheck.ServeOrder{
		Version: 1, Operator: testOperator, CellID: testCell, WorkerID: testWorker, TeamID: team, Epoch: 3,
		Action: workercheck.ActionAssign, Seq: seq, IssuedAt: signed.At(h.now), Address: p.proxy.Addr(),
	})
	err := h.s.Options(fleetlink.Options{}).ApplyAssignment(h.t.Context(), testOperator, testCell, string(signed.ServeOrder), order, keys(h.identity)(h.now), h.now)
	if err != nil {
		h.t.Fatalf("assign %s to %s: %v", team, p.proxy.Addr(), err)
	}
}

// wired makes the connection the worker makes under the order it holds
// for team, to the address that order gives: an SSH handshake whose host
// key Dialed keeps, a link the checks open for that key and certificate,
// and then the Host service on the down channel, every call on it bound
// to that link. With vsock it takes the guest channels its peer opens
// too. The link is closed when the connection ends.
//
// It dials with the tests' own worker key and opens the link at the
// house's fixed time.
func (h *house) wired(team, certificate string, vsock func(key string) (string, error)) (*dialedLink, error) {
	h.t.Helper()
	signer, err := ssh.NewSignerFromKey(workerKey)
	if err != nil {
		return nil, err
	}
	return h.wiredAs(signer, h.now, team, certificate, vsock)
}

// wiredJoined is wired for a worker that joined: it dials with worker, the
// signer of the key the join enrolled, which its caller holds in this
// process, and opens the link at the time it is now. certificate is the
// team certificate of the host key the handshake proves: Open refuses any
// other.
func (h *house) wiredJoined(worker ssh.Signer, team, certificate string, vsock func(key string) (string, error)) (*dialedLink, error) {
	h.t.Helper()
	return h.wiredAs(worker, time.Now().UTC(), team, certificate, vsock)
}

// wiredAs makes the one connection wired describes, dialing as worker and
// opening the link at now. It reads no key and makes none.
func (h *house) wiredAs(worker ssh.Signer, now time.Time, team, certificate string, vsock func(key string) (string, error)) (*dialedLink, error) {
	h.t.Helper()
	return h.wiredServing(worker, now, team, certificate, vsock, statementHost{h.service})
}

// wiredServing is wiredAs with host as the Host service on the down
// channel, where a test serves the session path through another stand-in
// than statementHost.
func (h *house) wiredServing(worker ssh.Signer, now time.Time, team, certificate string, vsock func(key string) (string, error), host hostpb.HostServer) (*dialedLink, error) {
	h.t.Helper()
	if worker == nil {
		return nil, errors.New("no signer for the worker's key")
	}
	held := target(h.t, h.s, team)
	loopback(h.t, held.Address)
	d := h.s.Dial(held)
	client, err := ssh.Dial("tcp", held.Address, &ssh.ClientConfig{
		User: hostproto.UserLink, Auth: []ssh.AuthMethod{ssh.PublicKeys(worker)}, HostKeyCallback: d.HostKey, Timeout: 5 * time.Second,
	})
	if err != nil {
		return nil, err
	}
	l, err := d.Open(certificate, now, func() { _ = client.Close() })
	if err != nil {
		_ = client.Close()
		return nil, err
	}
	w := &dialedLink{link: l, ended: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		_ = client.Wait()
		h.s.CloseLink(l)
		cancel()
		close(w.ended)
	}()
	h.t.Cleanup(func() {
		_ = client.Close()
		<-w.ended
	})
	ch, reqs, err := client.OpenChannel(hostproto.ChannelDown, nil)
	if err != nil {
		return nil, err
	}
	go ssh.DiscardRequests(reqs)
	g := grpc.NewServer(grpc.UnaryInterceptor(func(callCtx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		return handler(WithLink(callCtx, l), req)
	}))
	hostpb.RegisterHostServer(g, host)
	go func() { _ = g.Serve(chanconn.Listen(chanconn.New(ch, client.LocalAddr(), client.RemoteAddr()))) }()
	context.AfterFunc(ctx, g.Stop)
	if vsock != nil {
		guests := client.HandleChannelOpen(hostproto.ChannelGuest)
		tunnel := hosttunnel.NewHost(h.service.Guests(l, vsock))
		go func() {
			for nc := range guests {
				go tunnel.Guest(ctx, nc)
			}
		}()
	}
	return w, nil
}

// A link the worker dialed carries its own controller's calls, bound to
// it by the connection and nothing a call says, and ends with the
// connection: a call on the link that ended is refused, and after a new
// handshake the boot asked again is answered from the record and starts
// nothing. Another team's link, with the same session, generation and
// call IDs, is untouched throughout.
func TestADialedLinkCarriesItsControllersCallsUntilItsConnectionEnds(t *testing.T) {
	h := newCreateHouse(t)
	type side struct {
		team  string
		host  ed25519.PrivateKey
		peer  *peer
		calls hostpb.HostClient
		wire  *dialedLink
	}
	a, b := &side{team: teamA, host: firstOfA}, &side{team: teamB, host: onlyOfB}
	connect := func(s *side) {
		t.Helper()
		w, err := h.wired(s.team, h.certificate(h.identity, s.team, 3, s.host), nil)
		if err != nil {
			t.Fatalf("team %s: the worker's connection: %v", s.team, err)
		}
		s.wire, s.calls = w, s.peer.linked()
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	boot := func(calls hostpb.HostClient, id string, seq int64) (*hostpb.CallReply, error) {
		return calls.Call(ctx, &hostpb.CallRequest{OpId: id, RunId: "run-8", Generation: 1, Seq: seq, Op: "boot"})
	}

	var want []string
	for _, s := range []*side{a, b} {
		s.peer = newPeer(t, s.host)
		h.assigned(s.peer, s.team, 2)
		if s == a {
			// A certificate that names another key than the handshake
			// proved opens no link, and so no channel.
			w, err := h.wired(teamA, h.certificate(h.identity, teamA, 3, secondOfA), nil)
			if err == nil {
				t.Fatalf("a link opened for a key the handshake did not prove: %v", w.link)
			}
			select {
			case <-a.peer.links:
				t.Fatal("the worker opened a channel on a connection with no link")
			default:
			}
		}
		connect(s)
		statement := h.stated(s.host, s.team, "run-8", 1, 1, func(st *placementv1.Statement) { st.Seq = 2 })
		for name, carried := range map[string]context.Context{
			"no statement":   ctx,
			"two statements": stating(stating(ctx, statement), statement),
		} {
			if reply, err := s.calls.Call(carried, asks("run-8", 1)); err != nil || reply.GetStatus() != hostcall.StatusRefused {
				t.Fatalf("team %s: a create with %s: %v, %v", s.team, name, reply, err)
			}
		}
		if reply, err := s.calls.Call(stating(ctx, statement), asks("run-8", 1)); err != nil || reply.GetStatus() != hostcall.StatusDone {
			t.Fatalf("team %s: the create: %v, %v", s.team, reply, err)
		}
		if reply, err := boot(s.calls, "op-boot", 3); err != nil || reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() {
			t.Fatalf("team %s: the boot: %v, %v", s.team, reply, err)
		}
		want = append(want, "create "+s.team+"-run-8", "start "+s.team+"-run-8")
	}
	// A statement of another team's controller makes nothing on this link.
	if reply, err := a.calls.Call(stating(ctx, h.stated(onlyOfB, teamB, "run-9", 1, 2, nil)), asks("run-9", 1)); err != nil || reply.GetStatus() != hostcall.StatusRefused {
		t.Errorf("a create on team A's link under team B's statement: %v, %v", reply, err)
	}

	stale, old := a.wire.link, a.calls
	a.peer.proxy.Cut()
	select {
	case <-a.wire.ended:
	case <-time.After(10 * time.Second):
		t.Fatal("the worker's connection did not end 10s after it was cut")
	}
	if reply, err := h.service.Call(WithLink(ctx, stale), &hostpb.CallRequest{OpId: "op-boot", RunId: "run-8", Generation: 1, Seq: 3, Op: "boot"}); err == nil {
		t.Errorf("a call on the link whose connection ended: %v", reply)
	}
	if reply, err := boot(old, "op-boot", 3); err == nil {
		t.Errorf("a call on the connection that ended: %v", reply)
	}
	if reply, err := boot(b.calls, "op-boot", 3); err != nil || reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() {
		t.Errorf("team B's boot asked again while team A's connection is down: %v, %v", reply, err)
	}

	connect(a)
	// Team A's peer saw the handshake that opened no link, the first link's
	// and the redial's.
	if a.wire.link == stale || a.peer.shook() != 3 || b.peer.shook() != 1 {
		t.Errorf("the redial: the same link %t, %d handshakes with team A's peer and %d with team B's", a.wire.link == stale, a.peer.shook(), b.peer.shook())
	}
	if reply, err := boot(a.calls, "op-boot", 3); err != nil || reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() {
		t.Errorf("the boot asked again on the new link: %v, %v", reply, err)
	}
	if reply, err := boot(a.calls, "op-boot-2", 4); err != nil || reply.GetStatus() != hostcall.StatusRefused {
		t.Errorf("another boot on the new link: %v, %v", reply, err)
	}
	if got := h.did(); !slices.Equal(got, want) {
		t.Errorf("the machine's VMs were asked %v, want %v", got, want)
	}
}
