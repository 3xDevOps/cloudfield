package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// relayedConn stands in for a WebSocket-backed conn: its RemoteAddr is not
// host:port, and nothing on the relayed path may read it.
type relayedConn struct{ net.Conn }

type relayAddr struct{}

func (relayedConn) RemoteAddr() net.Addr { return relayAddr{} }
func (relayAddr) Network() string        { return "websocket" }
func (relayAddr) String() string         { return "edge relay" }

// octo's login was confirmed by GitHub as the tests start.
var octo = edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "1001", Login: "octo", Name: "Octo Cat",
	IdentityAt: time.Now()}

func grantFor(account edgeproto.Account, device ssh.Signer, label string) edgeproto.Grant {
	now := time.Now().UTC()
	return edgeproto.Grant{
		Issuer: "https://edge.example.test", ServerID: "wqc4lsjvzdzrwq3k5dabdtajwj", ConnID: edgeproto.NewConnID(), Kind: edgeproto.KindSSH,
		Account: account, DeviceID: "edge-" + label, DeviceKey: edgeproto.DeviceKeyLine(device.PublicKey()),
		DeviceLabel: label, IssuedAt: now, ExpiresAt: now.Add(edgeproto.GrantTTL),
	}
}

// tcpPair returns both ends of a loopback TCP connection. net.Pipe would
// deadlock: both SSH ends write their version line before reading.
func tcpPair(t *testing.T) (server, client net.Conn) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()
	accepted := make(chan net.Conn, 1)
	go func() {
		c, _ := ln.Accept()
		accepted <- c
	}()
	client, err = net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	server = <-accepted
	if server == nil {
		t.Fatal("accept failed")
	}
	return server, client
}

// dialEdge relays one SSH connection through ServeEdgeConn, as the edge
// agent does, and returns the client with the banner it was shown.
func (e *testEnv) dialEdge(t *testing.T, grant edgeproto.Grant, signer ssh.Signer, user string) (*ssh.Client, string, error) {
	t.Helper()
	return dialRelayed(t, func(nc net.Conn) { e.srv.ServeEdgeConn(context.Background(), nc, grant) }, signer, user)
}

// dialRelayed runs serve on the server end of a relayed connection and
// dials SSH on the client end.
func dialRelayed(t *testing.T, serve func(net.Conn), signer ssh.Signer, user string) (*ssh.Client, string, error) {
	t.Helper()
	server, client := tcpPair(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		serve(relayedConn{server})
	}()
	var banner strings.Builder
	cfg := &ssh.ClientConfig{
		User:            user,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		BannerCallback:  func(m string) error { banner.WriteString(m); return nil },
		Timeout:         5 * time.Second,
	}
	conn, chans, reqs, err := ssh.NewClientConn(client, "edge", cfg)
	if err != nil {
		_ = client.Close()
		<-done
		return nil, banner.String(), err
	}
	c := ssh.NewClient(conn, chans, reqs)
	t.Cleanup(func() {
		_ = c.Close()
		<-done
	})
	return c, banner.String(), nil
}

func (e *testEnv) mustDialEdge(t *testing.T, account edgeproto.Account, signer ssh.Signer, label string) *ssh.Client {
	t.Helper()
	c, banner, err := e.dialEdge(t, grantFor(account, signer, label), signer, e.edgeUser(t, account))
	if err != nil {
		t.Fatalf("edge dial: %v (banner %q)", err, banner)
	}
	return c
}

func (e *testEnv) mustRefuseEdge(t *testing.T, account edgeproto.Account, signer ssh.Signer, label, wantBanner string) {
	t.Helper()
	_, banner, err := e.dialEdge(t, grantFor(account, signer, label), signer, e.edgeUser(t, account))
	if err == nil {
		t.Fatalf("edge dial succeeded, want refusal %q", wantBanner)
	}
	if !strings.Contains(banner, wantBanner) {
		t.Fatalf("edge refusal banner = %q, want it to contain %q", banner, wantBanner)
	}
}

func identities(t *testing.T, e *testEnv) store.IdentityStore {
	t.Helper()
	ids, ok := e.store.(store.IdentityStore)
	if !ok {
		t.Fatal("test store does not hold identities")
	}
	return ids
}

// inviteAccount stores inv with a join secret the test env keeps, as if
// its link had been sent.
func inviteAccount(t *testing.T, e *testEnv, inv domain.Invitation) *domain.Invitation {
	t.Helper()
	if inv.CreatedBy == "" {
		inv.CreatedBy = e.member.ID
	}
	if inv.ExpiresAt.IsZero() {
		inv.ExpiresAt = time.Now().Add(edgeproto.InvitationTTL)
	}
	secret := edgeproto.NewJoinSecret()
	inv.SecretHash = edgeproto.HashToken(secret)
	if err := identities(t, e).CreateInvitation(context.Background(), &inv); err != nil {
		t.Fatalf("CreateInvitation: %v", err)
	}
	e.joinSecrets.Store(inv.ID, secret)
	return &inv
}

// invite calls method, member.invitation.create or member.identity.link,
// over c on a server with an edge, and keeps the secret of the link it
// returns.
func (e *testEnv) invite(t *testing.T, c *protocol.Client, method string, params any) protocol.MemberInvitationResult {
	t.Helper()
	if e.srv.currentEdgeOwner() == nil {
		e.srv.SetEdgeOwner(&fakeEdgeOwner{})
	}
	var out protocol.MemberInvitationResult
	if err := c.Call(method, params, &out); err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	_, _, id, secret, err := edgeproto.ParseJoinLink(out.Link)
	if err != nil || id != out.Invitation.ID {
		t.Fatalf("%s link %q names %q: %v", method, out.Link, id, err)
	}
	e.joinSecrets.Store(domain.InvitationID(id), secret)
	return out
}

// edgeUser is the SSH user name account connects as: the join user of the
// first open invitation it matches whose link the test env holds, as a
// client that opened that link does, or else the account alone.
func (e *testEnv) edgeUser(t *testing.T, account edgeproto.Account) string {
	t.Helper()
	invs, err := matchingInvitations(context.Background(), identities(t, e), account)
	if err != nil {
		t.Fatal(err)
	}
	for _, inv := range invs {
		if secret, ok := e.joinSecrets.Load(inv.ID); ok {
			user, err := edgeproto.JoinUser(string(inv.ID), secret.(string), edgeproto.AccountPrincipal(account))
			if err != nil {
				t.Fatal(err)
			}
			return user
		}
	}
	return edgeproto.AccountUser(account)
}

// waitClosed waits for the server to close a relayed client connection.
func waitClosed(t *testing.T, c *ssh.Client) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		_ = c.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("connection still open 30s after revocation")
	}
}

func TestEdgeKeyMustBeTheGrantsDeviceKey(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleAdmin})
	granted, offered := newSigner(t), newSigner(t)
	_, banner, err := e.dialEdge(t, grantFor(octo, granted, "laptop"), offered, e.edgeUser(t, octo))
	if err == nil {
		t.Fatal("a key other than the grant's device key authenticated")
	}
	if !strings.Contains(banner, "not the device key") {
		t.Fatalf("banner = %q", banner)
	}
	if _, err := identities(t, e).GetMemberByIdentity(context.Background(), octo.Provider, octo.Subject); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("refused key consumed the invitation: %v", err)
	}
}

func TestEdgeNoBootstrapOnEmptyStore(t *testing.T) {
	t.Parallel()
	e := newFreshTestEnv(t, nil)
	e.mustRefuseEdge(t, octo, newSigner(t), "laptop", "github account octo is not a member of this server")
	members, err := e.store.ListMembers(context.Background())
	if err != nil || len(members) != 0 {
		t.Fatalf("members after relayed contact with an empty store = %d, %v; want none", len(members), err)
	}
}

func TestEdgeIgnoresInviteCodeUserAndTailnet(t *testing.T) {
	t.Parallel()
	whois := &fakeWhoIs{}
	whois.set(WhoIsIdentity{Login: "ada@example.com", NodeID: "n1"}, nil)
	e := newFreshTestEnv(t, func(c *Config) { c.WhoIs = whois })
	code := strings.Repeat("ab", 16)
	signer := newSigner(t)
	_, banner, err := e.dialEdge(t, grantFor(octo, signer, "laptop"), signer, "invite:"+code+":eve")
	if err == nil || !strings.Contains(banner, "nothing was recorded") {
		t.Fatalf("relayed invite-code user = %v, banner %q; want refused", err, banner)
	}
	if members, _ := e.store.ListMembers(context.Background()); len(members) != 0 {
		t.Fatalf("relayed dial registered %d members through tailnet or invite", len(members))
	}
	// A claim connection offers no tailnet or invite route either.
	codes := newFakeClaimCode()
	_, banner, err = e.dialClaim(t, codes, claimGrantFor(octo, signer), signer, "invite:"+code+":eve")
	if err == nil || !strings.Contains(banner, "must carry the claim code") || len(codes.attempts) != 0 {
		t.Fatalf("claim connection with an invite-code user = %v, banner %q", err, banner)
	}
	if members, _ := e.store.ListMembers(context.Background()); len(members) != 0 {
		t.Fatalf("claim connection registered %d members through tailnet or invite", len(members))
	}
}

// Signing in with the invitation's link is enough, so the invited
// account's first connection is admitted, and the server asks GitHub for
// their picture once.
func TestEdgeInvitationCreatesMemberOnce(t *testing.T) {
	t.Parallel()
	calls := &pictureCalls{}
	e := newTestEnv(t, func(c *Config) { c.Services.Pictures = calls })
	inv := inviteAccount(t, e, domain.Invitation{Email: "octo@example.com", Role: domain.RoleViewer})
	account := octo
	account.Email = "octo@example.com"
	signer := newSigner(t)

	user := e.edgeUser(t, account)
	var wg sync.WaitGroup
	clients := make([]*ssh.Client, 2)
	for i := range clients {
		wg.Go(func() {
			clients[i], _, _ = e.dialEdge(t, grantFor(account, signer, "laptop"), signer, user)
		})
	}
	wg.Wait()
	for i, c := range clients {
		if c == nil {
			t.Fatalf("concurrent accept %d refused", i)
		}
	}
	got := serverInfoMember(t, controlClientOn(t, clients[0]))
	if got.Role != string(domain.RoleViewer) || got.Pending {
		t.Fatalf("invited member = %+v, want an approved viewer", got)
	}
	if again := serverInfoMember(t, controlClientOn(t, clients[1])); again.ID != got.ID {
		t.Fatalf("concurrent accepts created members %s and %s", got.ID, again.ID)
	}
	members, _ := e.store.ListMembers(context.Background())
	if len(members) != 2 {
		t.Fatalf("members = %d, want the admin and one invitee", len(members))
	}
	if fetched := calls.fetched(); len(fetched) != 1 || string(fetched[0]) != got.ID {
		t.Fatalf("pictures asked for = %v, want the invitee %s's once, for their new device", fetched, got.ID)
	}
	if left, _ := identities(t, e).ListInvitations(context.Background()); len(left) != 0 {
		t.Fatalf("invitation %s not consumed: %+v", inv.ID, left)
	}
	// The connection that loses the race looks for its invitation after the
	// other one consumed it.
	late, err := e.srv.edgeInvitee(context.Background(), identities(t, e), account, "", "")
	if err != nil || string(late.ID) != got.ID {
		t.Fatalf("accept after the invitation was consumed = %+v, %v; want member %s", late, err, got.ID)
	}
	// Another account that now holds the verified email is another
	// member, and the consumed invitation admits nobody else.
	other := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "7007", Login: "someone", Email: "octo@example.com", IdentityAt: time.Now()}
	e.mustRefuseEdge(t, other, newSigner(t), "phone", "github account someone is not a member of this server")
}

// An invitation's link joins only the account it names, and the join is
// the whole of it. A wrong secret, another invitation's, a closed or
// expired invitation's, or the right one from another account records
// nothing.
func TestJoinByLink(t *testing.T) {
	t.Parallel()
	someone := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "7007", Login: "someone", IdentityAt: time.Now()}
	joinUser := func(inv domain.InvitationID, secret string, account edgeproto.Account) string {
		u, _ := edgeproto.JoinUser(string(inv), secret, edgeproto.AccountPrincipal(account))
		return u
	}
	wrongSecret := func(_ *testing.T, _ *testEnv, inv domain.InvitationID, _ string) string {
		return joinUser(inv, edgeproto.NewJoinSecret(), octo)
	}
	for _, tc := range []struct {
		name    string
		account edgeproto.Account
		expires time.Time
		user    func(t *testing.T, e *testEnv, inv domain.InvitationID, secret string) string
		want    edgeproto.RefusedKind
	}{
		{name: "join"},
		{name: "wrong secret", want: edgeproto.RefusedJoinWrong, user: wrongSecret},
		{name: "expired invitation", expires: time.Now().Add(-time.Minute), want: edgeproto.RefusedJoinWrong,
			user: func(_ *testing.T, _ *testEnv, inv domain.InvitationID, secret string) string {
				return joinUser(inv, secret, octo)
			}},
		{name: "account the invitation does not name", account: someone, want: edgeproto.RefusedJoinWrong,
			user: func(_ *testing.T, _ *testEnv, inv domain.InvitationID, secret string) string {
				return joinUser(inv, secret, someone)
			}},
		{name: "another invitation's secret", want: edgeproto.RefusedJoinWrong,
			user: func(t *testing.T, e *testEnv, inv domain.InvitationID, _ string) string {
				other := inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleViewer})
				secret, _ := e.joinSecrets.Load(other.ID)
				return joinUser(inv, secret.(string), octo)
			}},
		{name: "consumed invitation", want: edgeproto.RefusedJoinWrong,
			user: func(t *testing.T, e *testEnv, inv domain.InvitationID, secret string) string {
				open, err := identities(t, e).GetInvitation(context.Background(), inv)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := e.srv.acceptInvitation(context.Background(), identities(t, e), open, someone); err != nil {
					t.Fatal(err)
				}
				return joinUser(inv, secret, octo)
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			inv := inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator, ExpiresAt: tc.expires})
			account := octo
			if tc.account.Subject != "" {
				account = tc.account
			}
			user := e.edgeUser(t, account)
			if tc.user != nil {
				secret, _ := e.joinSecrets.Load(inv.ID)
				user = tc.user(t, e, inv.ID, secret.(string))
			}
			ctx := context.Background()
			open, _ := identities(t, e).ListInvitations(ctx)
			signer := newSigner(t)
			c, banner, err := e.dialEdge(t, grantFor(account, signer, "laptop"), signer, user)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("join: %v (banner %q)", err, banner)
				}
				if m := serverInfoMember(t, controlClientOn(t, c)); m.Role != string(domain.RoleCollaborator) {
					t.Fatalf("joined as %+v", m)
				}
				return
			}
			if r, ok := edgeproto.ParseRefusedBanner(banner); err == nil || !ok || r.Kind != tc.want {
				t.Fatalf("join = %v, banner %q; want %s", err, banner, tc.want)
			}
			if _, err := identities(t, e).GetDeviceByCredential(ctx, edgeproto.DeviceKeyLine(signer.PublicKey())); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("device after %s: %v", tc.want, err)
			}
			if m, err := identities(t, e).GetMemberByIdentity(ctx, account.Provider, account.Subject); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("member after %s = %+v, %v; want none", tc.want, m, err)
			}
			if left, _ := identities(t, e).ListInvitations(ctx); len(left) != len(open) {
				t.Fatalf("invitations after %s = %+v; want %+v", tc.want, left, open)
			}
		})
	}
}

func TestEdgeExpiredInvitationRefused(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "OCTO", Role: domain.RoleAdmin,
		ExpiresAt: time.Now().Add(-time.Minute)})
	e.mustRefuseEdge(t, octo, newSigner(t), "laptop", "not a member of this server")
}

// The server checks the identity's age itself: a login the provider has
// not confirmed for a day may belong to someone else by now.
func TestEdgeStaleIdentityMatchesNoInvitation(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleAdmin})
	stale := octo
	stale.IdentityAt = time.Now().Add(-edgeproto.IdentityMaxAge - time.Minute)
	e.mustRefuseEdge(t, stale, newSigner(t), "laptop", "not a member of this server")
	e.mustDialEdge(t, octo, newSigner(t), "laptop")
}

func TestEdgeDeviceRevokeRefusesAndCloses(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
	laptop := newSigner(t)
	live := e.mustDialEdge(t, octo, laptop, "laptop")
	serverInfoMember(t, controlClientOn(t, live))

	dev, err := identities(t, e).GetDeviceByCredential(context.Background(), edgeproto.DeviceKeyLine(laptop.PublicKey()))
	if err != nil {
		t.Fatalf("device: %v", err)
	}
	if err := controlClient(t, e).Call(protocol.MethodMemberDeviceRevoke,
		protocol.MemberDeviceRevokeParams{DeviceID: string(dev.ID)}, nil); err != nil {
		t.Fatalf("admin revoke: %v", err)
	}
	waitClosed(t, live)
	e.mustRefuseEdge(t, octo, laptop, "laptop", `device "laptop" was revoked`)
}

// Revoking the device, removing the account or removing the member a
// connection signed in with answers on that connection before closing it. An hour's
// revalidateInterval leaves the close to the revoke itself.
func TestSelfRevokeRepliesThenCloses(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.revalidateInterval = time.Hour })
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
	laptop, phone := newSigner(t), newSigner(t)
	live := e.mustDialEdge(t, octo, laptop, "laptop")
	self := controlClientOn(t, live)
	m := serverInfoMember(t, self)
	other := e.mustDialEdge(t, octo, phone, "phone")
	serverInfoMember(t, controlClientOn(t, other))

	dev, err := identities(t, e).GetDeviceByCredential(context.Background(), edgeproto.DeviceKeyLine(phone.PublicKey()))
	if err != nil {
		t.Fatalf("device: %v", err)
	}
	var revoked protocol.MemberDeviceResult
	if err = controlClientOn(t, other).Call(protocol.MethodMemberDeviceRevoke,
		protocol.MemberDeviceRevokeParams{DeviceID: string(dev.ID)}, &revoked); err != nil {
		t.Fatalf("revoke the device of this connection: %v", err)
	}
	if revoked.Device.Status != string(domain.DeviceRevoked) {
		t.Fatalf("revoked device = %+v", revoked.Device)
	}
	waitClosed(t, other)
	serverInfoMember(t, self)
	tablet := newSigner(t)
	bystander := e.mustDialEdge(t, octo, tablet, "tablet")

	var removed protocol.MemberIdentityRemoveResult
	if err = self.Call(protocol.MethodMemberIdentityRemove,
		protocol.MemberIdentityRemoveParams{MemberID: m.ID, Provider: octo.Provider, Subject: octo.Subject}, &removed); err != nil {
		t.Fatalf("remove the account of this connection: %v", err)
	}
	if !slices.ContainsFunc(removed.Revoked, func(d protocol.Device) bool {
		return d.Label == "laptop" && d.Status == string(domain.DeviceRevoked)
	}) {
		t.Fatalf("revoked %+v, want the laptop among them", removed.Revoked)
	}
	waitClosed(t, bystander)
	waitClosed(t, live)

	asSuperAdmin(t, e)
	signer, admin := addMember(t, e, "Ada", domain.RoleSuperAdmin, false)
	conn, err := e.dialWith(signer, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err = controlClientOn(t, conn).Call(protocol.MethodMemberRemove, protocol.MemberRemoveParams{MemberID: string(admin.ID)}, nil); err != nil {
		t.Fatalf("remove the member of this connection: %v", err)
	}
	waitClosed(t, conn)
}

func TestEdgeMemberRemovalClosesLiveConnections(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
	live := e.mustDialEdge(t, octo, newSigner(t), "laptop")
	m := serverInfoMember(t, controlClientOn(t, live))
	changed := e.srv.EdgeDirectoryChanged()
	for len(changed) > 0 {
		<-changed
	}
	if err := controlClient(t, e).Call(protocol.MethodMemberRemove, protocol.MemberRemoveParams{MemberID: m.ID}, nil); err != nil {
		t.Fatalf("member.remove: %v", err)
	}
	waitClosed(t, live)
	select {
	case <-changed:
	default:
		t.Fatal("member removal did not signal a directory change")
	}
	if _, err := identities(t, e).GetMemberByIdentity(context.Background(), octo.Provider, octo.Subject); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("identity survived member removal: %v", err)
	}
}

func TestEdgeHandshakeFloodKeepsDirectPathOpen(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.maxHandshakes = 2 })
	grant := grantFor(octo, newSigner(t), "flood")
	for range 2 {
		server, client := tcpPair(t)
		t.Cleanup(func() { _ = client.Close() })
		go e.srv.ServeEdgeConn(context.Background(), relayedConn{server}, grant)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(e.srv.edgeHandshakes) < 2 {
		if time.Now().After(deadline) {
			t.Fatal("stalled relayed handshakes did not fill the relayed budget")
		}
		time.Sleep(5 * time.Millisecond)
	}
	server, client := tcpPair(t)
	defer func() { _ = client.Close() }()
	shed := make(chan struct{})
	go func() {
		e.srv.ServeEdgeConn(context.Background(), relayedConn{server}, grant)
		close(shed)
	}()
	select {
	case <-shed:
	case <-time.After(5 * time.Second):
		t.Fatal("relayed connection over budget was not shed")
	}
	// Claim connections share the relayed budget.
	server, client = tcpPair(t)
	defer func() { _ = client.Close() }()
	shed = make(chan struct{})
	claim := claimGrantFor(octo, newSigner(t))
	go func() {
		e.srv.ServeEdgeClaim(context.Background(), relayedConn{server}, claim, newFakeClaimCode().attempt)
		close(shed)
	}()
	select {
	case <-shed:
	case <-time.After(5 * time.Second):
		t.Fatal("claim connection over the relayed budget was not shed")
	}
	serverInfoMember(t, controlClient(t, e))
}

const testClaimCode = "wqc4lsjvzdzrwq3k5dabdtajwj-abcdefghijklmnop"

// fakeClaimCode stands in for the edge agent's claim code state: five
// attempts, the code destroyed once it claimed or, when it names an admin
// member, once the claim called admit, and that admin member and the
// device the code was issued from, if any.
type fakeClaimCode struct {
	mu       sync.Mutex
	left     int
	used     bool
	admin    string
	device   string
	attempts []string
}

func newFakeClaimCode() *fakeClaimCode { return &fakeClaimCode{left: edgeproto.ClaimCodeAttempts} }

func (f *fakeClaimCode) attempt(code string, claim func(admin, device string, admit func() error) error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.attempts = append(f.attempts, code)
	switch {
	case f.used || f.left == 0:
		return edgeproto.RefusalClaimExhausted
	case code != testClaimCode:
		f.left--
		return edgeproto.RefusalClaimWrong
	}
	f.left--
	if err := claim(f.admin, f.device, func() error { f.used = f.admin != ""; return nil }); err != nil {
		return err
	}
	f.used = true
	return nil
}

func claimGrantFor(account edgeproto.Account, device ssh.Signer) edgeproto.Grant {
	g := grantFor(account, device, "laptop")
	g.Kind = edgeproto.KindClaim
	return g
}

// claimUser is the user name a client signed in as a claims with code.
func claimUser(t *testing.T, code string, a edgeproto.Account) string {
	t.Helper()
	user, _, err := edgeproto.ClaimUser(code, edgeproto.AccountPrincipal(a))
	if err != nil {
		t.Fatal(err)
	}
	return user
}

func (e *testEnv) dialClaim(t *testing.T, codes *fakeClaimCode, grant edgeproto.Grant, signer ssh.Signer, user string) (*ssh.Client, string, error) {
	t.Helper()
	return dialRelayed(t, func(nc net.Conn) {
		e.srv.ServeEdgeClaim(context.Background(), nc, grant, codes.attempt)
	}, signer, user)
}

// The claim code travels inside SSH as the user name. It makes the
// grant's account the admin and approves the claiming device key, under
// approved-devices too: the code came from the machine's console. The
// server asks GitHub for the admin's picture once.
func TestClaimInsideSSH(t *testing.T) {
	t.Parallel()
	calls := &pictureCalls{}
	e := newFreshTestEnv(t, func(c *Config) { c.Services.Pictures = calls })
	codes := newFakeClaimCode()
	laptop := newSigner(t)

	_, banner, err := e.dialClaim(t, codes, claimGrantFor(octo, laptop), laptop, "cloudfield")
	if err == nil || !strings.Contains(banner, "must carry the claim code") || len(codes.attempts) != 0 {
		t.Fatalf("claim without a claim user = %v, banner %q, attempts %d", err, banner, len(codes.attempts))
	}
	wrong := testClaimCode[:len(testClaimCode)-1] + "q"
	_, banner, err = e.dialClaim(t, codes, claimGrantFor(octo, laptop), laptop, claimUser(t, wrong, octo))
	if err == nil || !strings.Contains(banner, string(edgeproto.RefusalClaimWrong)) {
		t.Fatalf("wrong claim code = %v, banner %q", err, banner)
	}
	// Only the grant's device key reaches the code.
	other := newSigner(t)
	before := len(codes.attempts)
	if _, _, err = e.dialClaim(t, codes, claimGrantFor(octo, laptop), other, claimUser(t, testClaimCode, octo)); err == nil || len(codes.attempts) != before {
		t.Fatalf("claim with another key = %v, attempts %d -> %d", err, before, len(codes.attempts))
	}

	c, banner, err := e.dialClaim(t, codes, claimGrantFor(octo, laptop), laptop, claimUser(t, strings.ToUpper(testClaimCode), octo))
	if err != nil {
		t.Fatalf("claim: %v (banner %q)", err, banner)
	}
	owner := serverInfoMember(t, controlClientOn(t, c))
	if owner.Role != string(domain.RoleSuperAdmin) || owner.DisplayName != "Octo Cat" {
		t.Fatalf("claimed member = %+v, want the account as super admin", owner)
	}
	dev, err := identities(t, e).GetDeviceByCredential(context.Background(), edgeproto.DeviceKeyLine(laptop.PublicKey()))
	if err != nil || dev.Status != domain.DeviceApproved || dev.ApprovedBy != "" {
		t.Fatalf("claiming device = %+v, %v; want approved by the machine", dev, err)
	}
	if got := serverInfoMember(t, controlClientOn(t, e.mustDialEdge(t, octo, laptop, "laptop"))); got.ID != owner.ID {
		t.Fatalf("the claiming device connects as %s, want %s", got.ID, owner.ID)
	}
	if fetched := calls.fetched(); len(fetched) != 1 || string(fetched[0]) != owner.ID {
		t.Fatalf("pictures asked for = %v, want the owner %s's once, for the claiming device", fetched, owner.ID)
	}
	if _, _, err = e.dialClaim(t, codes, claimGrantFor(octo, laptop), laptop, claimUser(t, testClaimCode, octo)); err == nil {
		t.Fatal("a used claim code claimed again")
	}
}

// Another account's claim of a server with members is refused even with
// the right code: only an admin who linked that account claims there.
func TestClaimOfAClaimedServerIsRefused(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	mallory := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "2002", Login: "mallory", IdentityAt: time.Now()}
	key := newSigner(t)
	_, banner, err := e.dialClaim(t, newFakeClaimCode(), claimGrantFor(mallory, key), key, claimUser(t, testClaimCode, mallory))
	if err == nil || !strings.Contains(banner, string(edgeproto.RefusalClaimed)) {
		t.Fatalf("claim of a claimed server = %v, banner %q", err, banner)
	}
	if _, err := identities(t, e).GetMemberByIdentity(context.Background(), mallory.Provider, mallory.Subject); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("refused claim bound the account: %v", err)
	}
}

func TestClaimLinksAnExistingAdmin(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ada := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "3003", Login: "ada", IdentityAt: time.Now()}
	key := newSigner(t)
	if _, _, err := e.dialClaim(t, newFakeClaimCode(), claimGrantFor(ada, key), key, claimUser(t, testClaimCode, ada)); err == nil {
		t.Fatal("claim before the admin linked the account succeeded")
	}
	e.invite(t, controlClient(t, e), protocol.MethodMemberIdentityLink, protocol.MemberIdentityLinkParams{Login: "ada"})
	c, banner, err := e.dialClaim(t, newFakeClaimCode(), claimGrantFor(ada, key), key, claimUser(t, testClaimCode, ada))
	if err != nil {
		t.Fatalf("claim through the admin's link: %v (banner %q)", err, banner)
	}
	if m := serverInfoMember(t, controlClientOn(t, c)); m.ID != string(e.member.ID) {
		t.Fatalf("claim through the admin's link bound %s, want %s", m.ID, e.member.ID)
	}
}

// An edge that puts its own account in a claim grant is refused before
// the code is tried: the client names its account in the user name it
// signs. No member is created and no attempt is spent.
func TestClaimThroughAnEdgeThatSubstitutesTheAccount(t *testing.T) {
	t.Parallel()
	e := newFreshTestEnv(t, nil)
	mallory := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "2002", Login: "mallory", IdentityAt: time.Now()}
	victim := newSigner(t)
	codes := newFakeClaimCode()
	_, banner, err := e.dialClaim(t, codes, claimGrantFor(mallory, victim), victim, claimUser(t, testClaimCode, octo))
	if err == nil || !strings.Contains(banner, "the edge signed the connection in as github account mallory") {
		t.Fatalf("claim with a substituted account = %v, banner %q", err, banner)
	}
	if len(codes.attempts) != 0 {
		t.Fatalf("substituted claim spent %d attempts", len(codes.attempts))
	}
	members, err := e.store.ListMembers(context.Background())
	if err != nil || len(members) != 0 {
		t.Fatalf("members after a substituted claim = %+v, %v; want none", members, err)
	}
	// The real account still claims with the same code.
	if _, banner, err := e.dialClaim(t, codes, claimGrantFor(octo, victim), victim, claimUser(t, testClaimCode, octo)); err != nil {
		t.Fatalf("claim: %v (banner %q)", err, banner)
	}
}

// An edge that relays a person's device key with a grant for another
// account is refused before any device is recorded, so the code the
// person hands an approver can bind only the account they signed in as:
// on an invitation, and on a member's identity.
func TestRelayedConnectionThroughAnEdgeThatSubstitutesTheAccount(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleAdmin})
	forged := octo
	forged.Subject = "6666"
	victim := newSigner(t)
	_, banner, err := e.dialEdge(t, grantFor(forged, victim, "laptop"), victim, edgeproto.AccountUser(octo))
	if err == nil || !strings.Contains(banner, "the edge signed the connection in as github account octo (github:6666)") {
		t.Fatalf("relayed connection with a substituted account = %v, banner %q", err, banner)
	}
	if _, err = identities(t, e).GetDeviceByCredential(context.Background(), edgeproto.DeviceKeyLine(victim.PublicKey())); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a substituted grant recorded the device: %v", err)
	}
	e.mustDialEdge(t, octo, victim, "laptop")
	if m, merr := identities(t, e).GetMemberByIdentity(context.Background(), octo.Provider, octo.Subject); merr != nil || m.Role != domain.RoleAdmin {
		t.Fatalf("the invitation bound %+v, %v; want octo's own account", m, merr)
	}
	phone := newSigner(t)
	_, banner, err = e.dialEdge(t, grantFor(octo, phone, "phone"), phone, edgeproto.AccountUser(mallory()))
	if err == nil || !strings.Contains(banner, "nothing was recorded") {
		t.Fatalf("relayed connection with a grant for a member's account = %v, banner %q", err, banner)
	}
	if devs, _ := identities(t, e).ListDevices(context.Background(), ""); len(withoutTestDevices(devs)) != 1 {
		t.Fatalf("devices = %+v, want only the laptop", devs)
	}
}

// A grant of one kind is never served as the other.
func TestGrantKindIsServedOnlyAsItself(t *testing.T) {
	t.Parallel()
	e := newFreshTestEnv(t, nil)
	key := newSigner(t)
	codes := newFakeClaimCode()
	if _, _, err := e.dialEdge(t, claimGrantFor(octo, key), key, claimUser(t, testClaimCode, octo)); err == nil {
		t.Fatal("a claim grant was served as a member connection")
	}
	if _, _, err := e.dialClaim(t, codes, grantFor(octo, key, "laptop"), key, claimUser(t, testClaimCode, octo)); err == nil || len(codes.attempts) != 0 {
		t.Fatalf("an ssh grant reached the claim code: %v, %d attempts", err, len(codes.attempts))
	}
}

// A link binds an account only through its join link, so a member who
// is not an admin can name another person's account but not take it: that
// person, joining with an admin's invitation, becomes a member of their
// own.
func TestMemberCannotLinkAnotherAccount(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	carolKey, carol := addMember(t, e, "Carol", domain.RoleViewer, false)
	e.srv.SetEdgeOwner(&fakeEdgeOwner{})
	if err := controlAs(t, e, carolKey).Call(protocol.MethodMemberIdentityLink,
		protocol.MemberIdentityLinkParams{Login: "octo"}, nil); err != nil {
		t.Fatalf("viewer linking an account to themself: %v", err)
	}
	e.invite(t, controlClient(t, e), protocol.MethodMemberInvitationCreate,
		protocol.MemberInvitationCreateParams{Login: "octo", Role: "collaborator"})
	got := serverInfoMember(t, controlClientOn(t, e.mustDialEdge(t, octo, newSigner(t), "laptop")))
	if got.ID == string(carol.ID) || got.DisplayName != "Octo Cat" || got.Role != string(domain.RoleCollaborator) {
		t.Fatalf("octo joined as %+v, want a new collaborator from the admin's invitation", got)
	}
}

// An invitation grants its role when accepted, so it goes when its creator
// is demoted.
func TestDemotedAdminsInvitationsAreRevoked(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	carolKey, carol := addMember(t, e, "Carol", domain.RoleSuperAdmin, false)
	e.invite(t, controlAs(t, e, carolKey), protocol.MethodMemberInvitationCreate,
		protocol.MemberInvitationCreateParams{Login: "octo", Role: "admin"})
	if err := controlClient(t, e).Call(protocol.MethodMemberRole,
		protocol.MemberRoleParams{MemberID: string(carol.ID), Role: string(domain.RoleViewer)}, nil); err != nil {
		t.Fatalf("member.role: %v", err)
	}
	if invs := directoryInvitations(t, e); len(invs) != 0 {
		t.Fatalf("directory after demotion = %+v; want no invitation", invs)
	}
	e.mustRefuseEdge(t, octo, newSigner(t), "laptop", "github account octo is not a member of this server")
}

// The edge accepts a bounded directory; an invitation past it is refused
// when created instead of stopping every later directory push.
func TestInvitationBeyondTheEdgeDirectoryIsRefused(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	// The seeded member's GitHub account is the directory's first entry.
	for i := range edgeproto.MaxDirectoryEntries - 1 {
		inviteAccount(t, e, domain.Invitation{Email: fmt.Sprintf("person%d@example.com", i), Role: domain.RoleViewer})
	}
	e.srv.SetEdgeOwner(&fakeEdgeOwner{})
	var pe *protocol.Error
	err := controlClient(t, e).Call(protocol.MethodMemberInvitationCreate,
		protocol.MemberInvitationCreateParams{Login: "octo", Role: "collaborator"}, nil)
	if !errors.As(err, &pe) || pe.Code != protocol.CodeInvalidState || !strings.Contains(pe.Message, "the most an edge accepts") {
		t.Fatalf("invitation past the directory limit = %v, want refused", err)
	}
	if entries, err := e.srv.EdgeDirectory(context.Background()); err != nil || len(entries) != edgeproto.MaxDirectoryEntries {
		t.Fatalf("directory = %d entries, %v; want the full directory", len(entries), err)
	}
}

// withoutTestDevices leaves out the devices the test members sign in with.
func withoutTestDevices(devs []*domain.Device) []*domain.Device {
	return slices.DeleteFunc(devs, func(d *domain.Device) bool { return d.Label == storetest.DeviceLabel })
}

// directoryInvitations is the invitations in the edge directory, whose
// other entries are the test members' GitHub accounts.
func directoryInvitations(t *testing.T, e *testEnv) []edgeproto.DirectoryEntry {
	t.Helper()
	entries, err := e.srv.EdgeDirectory(context.Background())
	if err != nil {
		t.Fatalf("edge directory: %v", err)
	}
	return slices.DeleteFunc(entries, func(en edgeproto.DirectoryEntry) bool { return en.Kind != edgeproto.EntryInvitation })
}

func TestEdgeInvitationRPCs(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	admin := controlClient(t, e)
	bobKey, _ := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	bob := controlAs(t, e, bobKey)
	params := protocol.MemberInvitationCreateParams{Login: "octo", Role: "collaborator"}

	var pe *protocol.Error
	if err := admin.Call(protocol.MethodMemberInvitationCreate, params, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeInvalidState ||
		pe.Message != protocol.MethodMemberInvitationCreate+": this server is not enrolled with an edge (edge-url is empty)" {
		t.Fatalf("invitation.create without an edge = %v, want CodeInvalidState", err)
	}
	e.srv.SetEdgeOwner(&fakeEdgeOwner{})
	if err := bob.Call(protocol.MethodMemberInvitationCreate, params, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeDenied {
		t.Fatalf("collaborator invitation.create = %v, want CodeDenied", err)
	}
	bad := protocol.MemberInvitationCreateParams{Login: "octo", Email: "octo@example.com", Role: "viewer"}
	if err := admin.Call(protocol.MethodMemberInvitationCreate, bad, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeInvalidParams ||
		!strings.Contains(pe.Message, "give a GitHub login or the verified primary email of a GitHub account") {
		t.Fatalf("invitation naming a login and an email = %v, want CodeInvalidParams", err)
	}
	changed := e.srv.EdgeDirectoryChanged()
	for len(changed) > 0 {
		<-changed
	}
	created := e.invite(t, admin, protocol.MethodMemberInvitationCreate, params)
	<-changed
	edgeURL, serverID, _, secret, _ := edgeproto.ParseJoinLink(created.Link)
	if edgeURL != "https://edge.example" || serverID != edgeproto.ServerID(e.srv.hostKey.PublicKey()) || created.ServerID != serverID {
		t.Fatalf("invitation.create = %+v; want a link to this server through its edge", created)
	}
	if stored, err := identities(t, e).GetInvitation(context.Background(), domain.InvitationID(created.Invitation.ID)); err != nil ||
		stored.SecretHash != edgeproto.HashToken(secret) {
		t.Fatalf("stored invitation = %+v, %v; want only the secret's hash", stored, err)
	}
	var raw json.RawMessage
	if err := admin.Call(protocol.MethodMemberInvitationList, struct{}{}, &raw); err != nil || strings.Contains(string(raw), secret) {
		t.Fatalf("invitation.list = %s, %v; want no secret", raw, err)
	}
	if invs := directoryInvitations(t, e); len(invs) != 1 || invs[0].Login != "octo" || invs[0].Role != "collaborator" {
		t.Fatalf("directory invitations = %+v", invs)
	}
	if err := bob.Call(protocol.MethodMemberInvitationRevoke,
		protocol.MemberInvitationRevokeParams{InvitationID: created.Invitation.ID}, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeNotFound {
		t.Fatalf("collaborator revoking an admin's invitation = %v, want it answered as a missing one", err)
	}
	var list protocol.MemberInvitationListResult
	if err := bob.Call(protocol.MethodMemberInvitationList, struct{}{}, &list); err != nil || len(list.Invitations) != 0 {
		t.Fatalf("collaborator invitation.list = %+v, %v; want only their own", list, err)
	}
	if err := admin.Call(protocol.MethodMemberInvitationRevoke,
		protocol.MemberInvitationRevokeParams{InvitationID: created.Invitation.ID}, nil); err != nil {
		t.Fatalf("invitation.revoke: %v", err)
	}
	if invs := directoryInvitations(t, e); len(invs) != 0 {
		t.Fatalf("directory invitations after revoke = %+v", invs)
	}
	e.mustRefuseEdge(t, octo, newSigner(t), "laptop", "not a member")
}

// Any member reads the server's edge, and it carries only what `cloudfield
// servers` shows: no claim code, token or key, and of the owner only the
// provider and login.
func TestServerEdge(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	bobKey, _ := addMember(t, e, "Bob", domain.RoleViewer, false)
	bob := controlAs(t, e, bobKey)
	id := edgeproto.ServerID(e.srv.hostKey.PublicKey())

	var off protocol.ServerEdgeResult
	if err := bob.Call(protocol.MethodServerEdge, struct{}{}, &off); err != nil ||
		off != (protocol.ServerEdgeResult{ServerID: id, AccessPolicy: string(edgeproto.PolicyAccount)}) {
		t.Fatalf("server.edge with the edge off = %+v, %v", off, err)
	}
	e.srv.SetEdgeOwner(&fakeEdgeOwner{owner: &octo, state: edgeproto.StateClaimed})
	var raw map[string]any
	if err := bob.Call(protocol.MethodServerEdge, struct{}{}, &raw); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"edge_url": "https://edge.example", "server_id": id, "access_policy": "account", "connected": true,
		"claimed": true, "owner": map[string]any{"provider": "github", "login": "octo"}}
	if fmt.Sprint(raw) != fmt.Sprint(want) {
		t.Fatalf("server.edge = %v, want %v", raw, want)
	}
}

// While the edge reports the server unclaimed, invitations and links are
// refused before anything is stored. A claimed server without an owner
// keeps relaying for its members, so they are made there.
func TestUnclaimedServerRefusesInvitationsAndOwnerlessOneDoesNot(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	admin := controlClient(t, e)
	e.srv.SetEdgeOwner(&fakeEdgeOwner{state: edgeproto.StateUnclaimed})
	calls := map[string]any{
		protocol.MethodMemberInvitationCreate: protocol.MemberInvitationCreateParams{Login: "octo", Role: "collaborator"},
		protocol.MethodMemberIdentityLink:     protocol.MemberIdentityLinkParams{Login: "octo-alt"},
	}
	var pe *protocol.Error
	for method, params := range calls {
		if err := admin.Call(method, params, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeInvalidState ||
			!strings.HasPrefix(pe.Message, method+": the edge has not recorded this server yet") || !strings.Contains(pe.Message, "cloudfield edge connect") {
			t.Fatalf("%s on an unclaimed server = %v, want CodeInvalidState", method, err)
		}
	}
	if invs, _ := identities(t, e).ListInvitations(context.Background()); len(invs) != 0 {
		t.Fatalf("refused calls stored %+v", invs)
	}
	e.srv.SetEdgeOwner(&fakeEdgeOwner{state: edgeproto.StateClaimed})
	for method, params := range calls {
		if err := admin.Call(method, params, nil); err != nil {
			t.Fatalf("%s on an ownerless claimed server: %v", method, err)
		}
	}
}

// A device key the edge registered authenticates its member on the
// direct path too, until it is revoked: the edge vouched for its account
// when it signed in, and the direct path never asks the edge again.
func TestEdgeDeviceKeyOnTheDirectPath(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
	laptop := newSigner(t)
	if _, err := e.dialWith(laptop, nil); err == nil {
		t.Fatal("a device key authenticated directly before the server registered it")
	}
	e.mustDialEdge(t, octo, laptop, "laptop")
	direct, err := e.dialWith(laptop, nil)
	if err != nil {
		t.Fatalf("direct dial with a registered device key: %v", err)
	}
	if m := serverInfoMember(t, controlClientOn(t, direct)); m.DisplayName != octo.Name {
		t.Fatalf("direct dial authenticated as %+v, want octo's member", m)
	}

	dev, err := identities(t, e).GetDeviceByCredential(context.Background(), edgeproto.DeviceKeyLine(laptop.PublicKey()))
	if err != nil {
		t.Fatalf("device: %v", err)
	}
	if err := controlClient(t, e).Call(protocol.MethodMemberDeviceRevoke,
		protocol.MemberDeviceRevokeParams{DeviceID: string(dev.ID)}, nil); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	waitClosed(t, direct)
	var banner strings.Builder
	if _, err := e.dialWith(laptop, &banner); err == nil || !strings.Contains(banner.String(), "was revoked") {
		t.Fatalf("direct dial with a revoked device key: %v, banner %q", err, banner.String())
	}
}
