package sshd

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/hostlink/chanconn"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func (e *testEnv) dialHost(user string, signer ssh.Signer) (*ssh.Client, string, error) {
	var banner strings.Builder
	client, err := ssh.Dial("tcp", e.addr, &ssh.ClientConfig{
		User:            user,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         5 * time.Second,
		BannerCallback: func(m string) error {
			banner.WriteString(m)
			return nil
		},
	})
	return client, banner.String(), err
}

// newJoinCode stores a join code good until expires and returns the SSH
// user name that presents it.
func (e *testEnv) newJoinCode(t *testing.T, expires time.Time) string {
	t.Helper()
	code, err := hostproto.NewJoinCode(edgeproto.ServerID(e.srv.hostKey.PublicKey()))
	if err != nil {
		t.Fatal(err)
	}
	user, _, err := hostproto.JoinUser(code)
	if err != nil {
		t.Fatal(err)
	}
	normalized, _, _ := hostproto.ParseJoinCode(code)
	if err := e.db.SetHostJoinCode(context.Background(), hostproto.HashJoinCode(normalized), expires, hostproto.JoinCodeAttempts, ""); err != nil {
		t.Fatal(err)
	}
	return user
}

// joinHost joins a new host and returns its key and row.
func (e *testEnv) joinHost(t *testing.T) (ssh.Signer, *domain.Host) {
	t.Helper()
	signer := newSigner(t)
	client, banner, err := e.dialHost(e.newJoinCode(t, time.Now().Add(time.Hour)), signer)
	if err != nil {
		t.Fatalf("join: %v, banner %q", err, banner)
	}
	_ = client.Close()
	h, err := e.db.GetHostByPublicKey(context.Background(), string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
	if err != nil {
		t.Fatalf("host after join: %v", err)
	}
	return signer, h
}

func (e *testEnv) linkHost(t *testing.T, signer ssh.Signer) *ssh.Client {
	t.Helper()
	client, banner, err := e.dialHost(hostproto.UserLink, signer)
	if err != nil {
		t.Fatalf("link: %v, banner %q", err, banner)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func openControl(t *testing.T, client *ssh.Client) (hostpb.PrimaryClient, error) {
	t.Helper()
	ch, reqs, err := client.OpenChannel(hostproto.ChannelControl, nil)
	if err != nil {
		return nil, err
	}
	go ssh.DiscardRequests(reqs)
	conn := chanconn.New(ch, client.LocalAddr(), client.RemoteAddr())
	var used atomic.Bool
	gc, err := grpc.NewClient("passthrough:///primary",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			if used.Swap(true) {
				return nil, errors.New("the control channel is gone")
			}
			return conn, nil
		}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gc.Close() })
	return hostpb.NewPrimaryClient(gc), nil
}

func hello(t *testing.T, pc hostpb.PrimaryClient) *hostpb.HelloReply {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	reply, err := pc.Hello(ctx, &hostpb.HelloRequest{Protocol: hostproto.Version, MinProtocol: hostproto.MinVersion, Release: "v9.9.9 (test)", Hostname: "box"})
	if err != nil {
		t.Fatalf("hello: %v", err)
	}
	return reply
}

func TestHostJoinsWithCodeAndLinks(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	signer, h := e.joinHost(t)
	if h.Name != "" || h.Mode != domain.HostJoined || h.RemovedAt != nil {
		t.Fatalf("joined host = %+v; want no name yet, in mode joined", h)
	}
	_, banner, err := e.dialHost(hostproto.UserLink+"-join:x", newSigner(t))
	if err == nil || !strings.Contains(banner, "not a join code") {
		t.Fatalf("malformed join user = %v, banner %q", err, banner)
	}

	pc, err := openControl(t, e.linkHost(t, signer))
	if err != nil {
		t.Fatal(err)
	}
	reply := hello(t, pc)
	if reply.GetHostId() != string(h.ID) || reply.GetServerId() != edgeproto.ServerID(e.srv.hostKey.PublicKey()) ||
		reply.GetMode() != "joined" || reply.GetGraceSeconds() != 30 || reply.GetProtocol() != hostproto.Version {
		t.Fatalf("hello reply = %+v", reply)
	}
	ctx := context.Background()
	if _, err = pc.Heartbeat(ctx, &hostpb.HeartbeatRequest{Seq: 7, LastRttMicros: 1500}); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if _, err = pc.Report(ctx, &hostpb.MachineReport{MemTotalBytes: 1 << 30, CpuCount: 4}); err != nil {
		t.Fatalf("report: %v", err)
	}
	link := e.srv.hosts.State(h.ID)
	if link.Link != protocol.HostLinkConnected || link.RoundTrip != 1500*time.Microsecond || link.Report == nil || link.Report.CPUCount != 4 || link.Refusal != "" {
		t.Fatalf("link = %+v", link)
	}
	if later := e.srv.hosts.stateAt(h.ID, time.Now().Add(hostproto.Grace+time.Second)); later.Link != protocol.HostLinkUnreachable || later.Report != nil {
		t.Fatalf("link past the grace period = %+v; want unreachable, no report", later)
	}
	stored, err := e.db.GetHost(ctx, h.ID)
	if err != nil || stored.Name != "box" || stored.Release != "v9.9.9 (test)" || stored.Protocol != hostproto.Version || stored.LastAddr == "" || stored.LastSeenAt == nil {
		t.Fatalf("stored host = %+v, %v; want the hello recorded", stored, err)
	}
}

func TestHostJoinCodeRefusals(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	join := func(user string) string {
		t.Helper()
		_, banner, err := e.dialHost(user, newSigner(t))
		if err == nil {
			t.Fatalf("join as %q was accepted", user)
		}
		return strings.TrimSpace(banner)
	}
	user := e.newJoinCode(t, time.Now().Add(time.Hour))
	other, _, _ := hostproto.JoinUser(mustCode(t, edgeproto.ServerID(e.srv.hostKey.PublicKey())))
	// An unsigned probe spends nothing: many of them leave all five tries.
	for range 10 {
		if _, err := e.srv.authenticate(fakeConnMeta{user: other}, newSigner(t).PublicKey()); err != nil {
			t.Fatalf("probe of a well-formed join = %v", err)
		}
	}
	for i := range hostproto.JoinCodeAttempts - 1 {
		if got := join(other); got != "wrong join code" {
			t.Fatalf("wrong try %d banner = %q", i+1, got)
		}
	}
	if got := join(other); got != "this join code has no attempts left: "+newJoinCode() {
		t.Fatalf("the wrong try that spends the last attempt: banner %q", got)
	}
	if got := join(user); got != "this join code has no attempts left: "+newJoinCode() {
		t.Fatalf("right code after five wrong ones: banner %q", got)
	}
	e.newJoinCode(t, time.Now().Add(-time.Second))
	if got := join(other); got != "this join code expired: "+newJoinCode() {
		t.Fatalf("expired code banner %q", got)
	}
	if got := join(other); got != "this server has no join code waiting: "+newJoinCode() {
		t.Fatalf("no code banner %q", got)
	}
	// A member's key cannot join as a host.
	_, banner, err := e.dialHost(e.newJoinCode(t, time.Now().Add(time.Hour)), e.signer)
	if err == nil || strings.TrimSpace(banner) != "this machine's key already signs in a member, a device or a host of this server" {
		t.Fatalf("member key joining = %v, banner %q", err, banner)
	}
	if hosts, _ := e.db.ListHosts(context.Background()); len(hosts) != 0 {
		t.Fatalf("refused joins left hosts %v", hosts)
	}
}

func mustCode(t *testing.T, serverID string) string {
	t.Helper()
	code, err := hostproto.NewJoinCode(serverID)
	if err != nil {
		t.Fatal(err)
	}
	return code
}

type fakeConnMeta struct {
	ssh.ConnMetadata
	user string
	addr net.Addr
}

func (m fakeConnMeta) User() string { return m.user }
func (m fakeConnMeta) RemoteAddr() net.Addr {
	if m.addr != nil {
		return m.addr
	}
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 50000}
}

// With no host row and no join code a host connection is refused, and a
// host key never signs in a member.
func TestHostKeyRefusals(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	_, banner, err := e.dialHost(hostproto.UserLink, newSigner(t))
	if err == nil || strings.TrimSpace(banner) != BannerNotAHost {
		t.Fatalf("unknown host key = %v, banner %q", err, banner)
	}
	_, banner, err = e.dialHost(hostproto.UserLink, e.signer)
	if err == nil || strings.TrimSpace(banner) != BannerNotAHost {
		t.Fatalf("member key as host = %v, banner %q", err, banner)
	}
	signer, h := e.joinHost(t)
	_, banner, err = e.dialHost("cloudfield", signer)
	if err == nil || strings.TrimSpace(banner) != "this key is a host's: it signs in no member" {
		t.Fatalf("host key as a member = %v, banner %q", err, banner)
	}
	if err = e.db.RemoveHost(context.Background(), h.ID, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	_, banner, err = e.dialHost(hostproto.UserLink, signer)
	if err == nil || strings.TrimSpace(banner) != BannerNotAHost {
		t.Fatalf("removed host = %v, banner %q", err, banner)
	}
}

// A host key on a fresh server does not become its first admin.
func TestHostKeyNeverBootstraps(t *testing.T) {
	t.Parallel()
	e := newFreshTestEnv(t, nil)
	signer := newSigner(t)
	user := e.newJoinCode(t, time.Now().Add(time.Hour))
	client, banner, err := e.dialHost(user, signer)
	if err != nil {
		t.Fatalf("join on a fresh server: %v, %q", err, banner)
	}
	_ = client.Close()
	_, banner, err = e.dialHost("cloudfield", signer)
	if err == nil || !strings.Contains(banner, "this key is a host's") {
		t.Fatalf("host key on a fresh server = %v, banner %q", err, banner)
	}
	if members, _ := e.db.ListMembers(context.Background()); len(members) != 0 {
		t.Fatalf("members = %d; want none", len(members))
	}
}

func TestHostConnectionServesOnlyItsChannels(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	signer, _ := e.joinHost(t)
	client := e.linkHost(t, signer)
	for _, kind := range []string{"session", "direct-tcpip", hostproto.ChannelStream} {
		_, _, err := client.OpenChannel(kind, nil)
		var open *ssh.OpenChannelError
		if !errors.As(err, &open) || open.Reason != ssh.UnknownChannelType {
			t.Fatalf("channel %s = %v; want unknown channel type", kind, err)
		}
	}
	ok, _, err := client.SendRequest("tcpip-forward", true, nil)
	if err != nil || ok {
		t.Fatalf("global request = %v, %v; want refused", ok, err)
	}
	pc, err := openControl(t, client)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = client.OpenChannel(hostproto.ChannelDown, nil)
	var early *ssh.OpenChannelError
	if !errors.As(err, &early) || early.Reason != ssh.Prohibited || early.Message != errHostChannelEarly {
		t.Fatalf("down channel before hello = %v; want it refused", err)
	}
	// Nothing is answered before Hello, and a host older than the minimum
	// is refused with the text it shows.
	if _, err = pc.Heartbeat(context.Background(), &hostpb.HeartbeatRequest{}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("heartbeat before hello = %v", err)
	}
	_, err = pc.Hello(context.Background(), &hostpb.HelloRequest{Protocol: hostproto.MinVersion - 1})
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(status.Convert(err).Message(), "update it") {
		t.Fatalf("old protocol hello = %v", err)
	}
	other, _ := e.joinHost(t)
	newer, err := openControl(t, e.linkHost(t, other))
	if err != nil {
		t.Fatal(err)
	}
	_, err = newer.Hello(context.Background(), &hostpb.HelloRequest{Protocol: hostproto.Version, MinProtocol: hostproto.Version + 1})
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(status.Convert(err).Message(), "update the server") {
		t.Fatalf("hello needing a newer server = %v", err)
	}
	if _, _, err := client.OpenChannel(hostproto.ChannelBulk, nil); err == nil || !strings.Contains(err.Error(), "one channel") {
		t.Fatalf("second channel on one connection = %v", err)
	}
}

func TestSecondCopyOfHostKeyIsRefused(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	signer, h := e.joinHost(t)
	pc, err := openControl(t, e.linkHost(t, signer))
	if err != nil {
		t.Fatal(err)
	}
	hello(t, pc)
	bulk := e.linkHost(t, signer)
	if _, _, err = bulk.OpenChannel(hostproto.ChannelBulk, nil); err != nil {
		t.Fatalf("bulk: %v", err)
	}
	_, err = openControl(t, e.linkHost(t, signer))
	if err == nil || !strings.Contains(err.Error(), BannerSecondHostCopy) {
		t.Fatalf("second control connection = %v", err)
	}
	// The live bulk connection answers its probe, so a second one is
	// refused: at the channel, or at the handshake while the refused
	// control connection still counts against the cap.
	second, banner, err := e.dialHost(hostproto.UserLink, signer)
	if err == nil {
		defer second.Close() //nolint:errcheck // test cleanup
		_, _, err = second.OpenChannel(hostproto.ChannelBulk, nil)
	}
	if err == nil || !strings.Contains(err.Error()+banner, BannerSecondHostCopy) {
		t.Fatalf("second bulk connection = %v, banner %q", err, banner)
	}
	if e.srv.hosts.State(h.ID).SecondConnectionAt.IsZero() {
		t.Fatal("second connection not recorded")
	}
	// The first copy stays served.
	if _, err := pc.Heartbeat(context.Background(), &hostpb.HeartbeatRequest{Seq: 1}); err != nil {
		t.Fatalf("first copy after the second was refused: %v", err)
	}
}

func TestRemovedHostIsClosed(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.revalidateInterval = time.Hour })
	signer, h := e.joinHost(t)
	client := e.linkHost(t, signer)
	pc, err := openControl(t, client)
	if err != nil {
		t.Fatal(err)
	}
	hello(t, pc)
	if err = e.db.RemoveHost(context.Background(), h.ID, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	// The link's watcher reads the host once when the link starts; if that
	// read sees the removal, it closes the connection before the call is
	// answered.
	_, err = pc.Heartbeat(context.Background(), &hostpb.HeartbeatRequest{Seq: 1})
	msg := status.Convert(err).Message()
	refused := status.Code(err) == codes.PermissionDenied && msg == BannerNotAHost
	closed := status.Code(err) == codes.Unavailable && !strings.HasPrefix(msg, "read this host")
	if !refused && !closed {
		t.Fatalf("heartbeat of a removed host = %v", err)
	}
	waitClosed(t, client)

	// Once a channel is open the connection is the host's, and Close ends it.
	other, h2 := e.joinHost(t)
	client = e.linkHost(t, other)
	if _, _, err = client.OpenChannel(hostproto.ChannelBulk, nil); err != nil {
		t.Fatal(err)
	}
	e.srv.hosts.Close(h2.ID)
	waitClosed(t, client)
}

func TestHostTailnetRules(t *testing.T) {
	t.Parallel()
	whois := &fakeWhoIs{err: errors.New("not on the tailnet")}
	e := newTestEnv(t, func(c *Config) { c.WhoIs = whois })
	signer, h := e.joinHost(t)

	whois.set(WhoIsIdentity{Login: "ada@example.com", NodeID: "n1"}, nil)
	_, banner, err := e.dialHost(hostproto.UserLink, signer)
	if err == nil || !strings.Contains(banner, BannerHostUntagged) {
		t.Fatalf("host on an untagged node = %v, banner %q", err, banner)
	}
	_, banner, err = e.dialHost(e.newJoinCode(t, time.Now().Add(time.Hour)), newSigner(t))
	if err == nil || !strings.Contains(banner, BannerHostUntagged) {
		t.Fatalf("join from an untagged node = %v, banner %q", err, banner)
	}
	// The none method never signs a host user in by its tailnet login.
	if _, err := e.srv.authenticateTailnet(fakeConnMeta{user: hostproto.UserLink}); err == nil {
		t.Fatal("tailnet sign-in as host accepted")
	}
	whois.set(WhoIsIdentity{NodeID: "n2", Tagged: true}, nil)
	e.linkHost(t, signer)

	// A host's address gets no tailnet identity.
	whois.set(WhoIsIdentity{Login: "ada@example.com", NodeID: "n1"}, nil)
	addr := &net.TCPAddr{IP: net.IPv4(100, 64, 0, 9), Port: 41000}
	if err := e.db.SetHostHello(context.Background(), h.ID, "", "v1", 1, addr.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.srv.TailnetMember(context.Background(), "100.64.0.9:5555"); !errors.Is(err, ErrTaggedNode) {
		t.Fatalf("tailnet member at a host's address = %v", err)
	}
	if _, err := e.srv.authenticateTailnet(fakeConnMeta{user: "cloudfield", addr: addr}); err == nil {
		t.Fatal("tailnet sign-in from a host's address accepted")
	}
}

// The edge path takes neither host user name: each is an account mismatch.
func TestEdgeRefusesHostUsers(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	signer := newSigner(t)
	for _, user := range []string{hostproto.UserLink, e.newJoinCode(t, time.Now().Add(time.Hour))} {
		_, banner, err := e.dialEdge(t, grantFor(octo, signer, "laptop"), signer, user)
		if err == nil || banner == "" {
			t.Fatalf("relayed %s = %v, banner %q; want refused", strings.SplitN(user, ":", 2)[0], err, banner)
		}
		if i := strings.LastIndex(user, "-"); strings.HasPrefix(user, "host-join:") && strings.Contains(banner, user[i+1:]) {
			t.Fatalf("relayed join's refusal repeats the code's secret: %q", banner)
		}
	}
	if hosts, _ := e.db.ListHosts(context.Background()); len(hosts) != 0 {
		t.Fatalf("relayed join created hosts %v", hosts)
	}
	if err := e.db.JoinHost(context.Background(), "x", &domain.Host{Name: "n", PublicKey: string(ssh.MarshalAuthorizedKey(signer.PublicKey()))}, time.Now()); !errors.Is(err, store.ErrJoinCodeWrong) {
		t.Fatalf("join code after relayed attempts = %v; want it still waiting", err)
	}
}

// A Hello without a release is answered, not a crash of the server.
func TestHelloWithoutRelease(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	signer, h := e.joinHost(t)
	pc, err := openControl(t, e.linkHost(t, signer))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pc.Hello(context.Background(), &hostpb.HelloRequest{Protocol: hostproto.Version}); err != nil {
		t.Fatalf("hello without a release: %v", err)
	}
	if _, err = pc.Hello(context.Background(), &hostpb.HelloRequest{Protocol: hostproto.Version}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("a second hello on one connection = %v; want refused", err)
	}
	if st := e.srv.hosts.State(h.ID); st.Link != protocol.HostLinkConnected || st.NeedsUpdate {
		t.Fatalf("state = %+v", st)
	}
}

// A host removed before its connection is registered, where Close cannot
// find it, is still closed, and so is one removed by another process.
func TestHostRemovedBeforeItsChannelIsClosed(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	signer, h := e.joinHost(t)
	client := e.linkHost(t, signer)
	if err := e.db.RemoveHost(context.Background(), h.ID, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, client)
}

// A key holder cannot pile up connections past the cap while no control
// connection answers.
func TestHostConnectionCap(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	signer, _ := e.joinHost(t)
	for range maxHostConns {
		e.linkHost(t, signer)
	}
	waitClosed(t, e.linkHost(t, signer))
}

// A control connection that has not said Hello does not show the link up
// on the last one's heartbeat.
func TestReconnectIsNotConnectedBeforeHello(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	signer, h := e.joinHost(t)
	first := e.linkHost(t, signer)
	pc, err := openControl(t, first)
	if err != nil {
		t.Fatal(err)
	}
	hello(t, pc)
	_ = first.Close()
	deadline := time.Now().Add(5 * time.Second)
	for e.srv.hosts.State(h.ID).Link == protocol.HostLinkConnected {
		if time.Now().After(deadline) {
			t.Fatal("still connected after the control connection closed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err = openControl(t, e.linkHost(t, signer)); err != nil {
		t.Fatal(err)
	}
	if st := e.srv.hosts.State(h.ID); st.Link != protocol.HostLinkUnreachable {
		t.Fatalf("state before the new Hello = %+v; want unreachable", st)
	}
}

// When tailscaled cannot answer for a tailnet address, a host is refused.
func TestHostTailnetOutageFailsClosed(t *testing.T) {
	t.Parallel()
	whois := &fakeWhoIs{err: errors.New("tailscaled is down")}
	e := newTestEnv(t, func(c *Config) { c.WhoIs = whois })
	tailnet := fakeConnMeta{addr: &net.TCPAddr{IP: net.IPv4(100, 101, 1, 2), Port: 4000}}
	if err := e.srv.checkHostTailnet(context.Background(), tailnet); err == nil || !strings.Contains(err.Error(), "whois") {
		t.Fatalf("tailnet address with tailscaled down = %v; want refused", err)
	}
	lan := fakeConnMeta{addr: &net.TCPAddr{IP: net.IPv4(192, 168, 1, 2), Port: 4000}}
	if err := e.srv.checkHostTailnet(context.Background(), lan); err != nil {
		t.Fatalf("LAN address = %v; want admitted", err)
	}
	_, h := e.joinHost(t)
	if err := e.srv.admitHost(context.Background(), tailnet, h.ID); err == nil {
		t.Fatal("host admitted from a tailnet address tailscaled could not resolve")
	}
	if got := e.srv.hosts.State(h.ID).Refusal; !strings.Contains(got, "tailscaled could not say") {
		t.Fatalf("recorded refusal = %q; want the lookup failure", got)
	}

	// A server with no resolver admits any address while there is no
	// tailscaled, as on a network that uses 100.64.0.0/10 without
	// Tailscale, and refuses tailnet addresses once tailscaled started
	// after it.
	bare := newTestEnv(t, nil)
	bare.srv.tailscaledSocket = filepath.Join(t.TempDir(), "tailscaled.sock")
	if err := bare.srv.checkHostTailnet(context.Background(), tailnet); err != nil {
		t.Fatalf("100.64 address with no resolver and no tailscaled = %v; want admitted", err)
	}
	if err := os.WriteFile(bare.srv.tailscaledSocket, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := bare.srv.checkHostTailnet(context.Background(), tailnet); err == nil || !strings.Contains(err.Error(), "tailscaled started after this server") {
		t.Fatalf("tailnet address once tailscaled started = %v; want refused", err)
	}
	if err := bare.srv.checkHostTailnet(context.Background(), lan); err != nil {
		t.Fatalf("LAN address with no resolver = %v; want admitted", err)
	}
}

// The primary calls a host unreachable once grace has passed since the
// last heartbeat it answered, and closes that control connection, without
// waiting for TCP to notice a cut.
func TestSilentHostIsUnreachableAfterGrace(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	signer, h := e.joinHost(t)
	pc, err := openControl(t, e.linkHost(t, signer))
	if err != nil {
		t.Fatal(err)
	}
	hello(t, pc)
	if _, err = pc.Heartbeat(context.Background(), &hostpb.HeartbeatRequest{Seq: 1}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if st := e.srv.hosts.stateAt(h.ID, now); st.Link != protocol.HostLinkConnected {
		t.Fatalf("state after a heartbeat = %+v", st)
	}
	later := now.Add(hostproto.Grace + time.Second)
	if st := e.srv.hosts.stateAt(h.ID, later); st.Link != protocol.HostLinkUnreachable {
		t.Fatalf("state %s after the last heartbeat = %+v; want unreachable", hostproto.Grace+time.Second, st)
	}
	e.srv.hosts.mu.Lock()
	control := e.srv.hosts.hosts[h.ID].control
	e.srv.hosts.mu.Unlock()
	if e.srv.hosts.silent(h.ID, control, now) || !e.srv.hosts.silent(h.ID, control, later) {
		t.Fatal("silent: want false within grace and true after it")
	}
}
