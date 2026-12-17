package sshd

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/dictation"
	"github.com/3xDevOps/cloudfield/internal/domain"
	edgeagent "github.com/3xDevOps/cloudfield/internal/edge/agent"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func mallory() edgeproto.Account {
	return edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "2002", Login: "mallory", IdentityAt: time.Now()}
}

func deviceStatus(t *testing.T, e *testEnv, key ssh.Signer) domain.DeviceStatus {
	t.Helper()
	dev, err := identities(t, e).GetDeviceByCredential(context.Background(), edgeproto.DeviceKeyLine(key.PublicKey()))
	if err != nil {
		t.Fatalf("device: %v", err)
	}
	return dev.Status
}

// Signing in admits a new device, recorded as registered, with no person
// approving it.
func TestSignInRegistersDevices(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
	laptop, phone := newSigner(t), newSigner(t)
	e.mustDialEdge(t, octo, laptop, "laptop")
	e.mustDialEdge(t, octo, phone, "phone")
	for _, key := range []ssh.Signer{laptop, phone} {
		if got := deviceStatus(t, e, key); got != domain.DeviceRegistered {
			t.Fatalf("device admitted by sign-in = %s, want registered", got)
		}
	}
}

// A connector's calls carry the device its pairing code was minted on, so
// a connector minted on a registered device passes no gate that device
// would not, and audit text names the connector.
func TestConnectorIsJudgedByItsDevice(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleAdmin})
	laptop := newSigner(t)
	e.mustDialEdge(t, octo, laptop, "laptop")
	dev, err := identities(t, e).GetDeviceByCredential(context.Background(), edgeproto.DeviceKeyLine(laptop.PublicKey()))
	if err != nil {
		t.Fatal(err)
	}
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: dev.Member, Device: dev.ID}, "con-test", "ChatGPT",
		[]string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	_, perr := connector.Call(context.Background(), protocol.MethodMemberInvitationCreate, json.RawMessage(`{"login":"eve","role":"collaborator"}`))
	if perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "ChatGPT connector con-test cannot call this method") {
		t.Fatalf("invitation from a connector minted on a registered device = %v, want CodeDenied", perr)
	}
	ctx := context.WithValue(context.Background(), connIdentityKey{}, *connector.id)
	if kind, description := e.srv.connDescription(ctx); kind != "connector" || description != "ChatGPT connector con-test of member "+string(dev.Member) {
		t.Fatalf("connDescription = %q, %q", kind, description)
	}
}

// A registered key names its member's identity: a grant naming another
// account with that key is refused (rule 2), even another identity of
// the same member.
func TestRegisteredKeyNamesItsIdentity(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "mallory", Role: domain.RoleCollaborator})
	laptop := newSigner(t)
	e.mustDialEdge(t, octo, laptop, "laptop")
	e.mustRefuseEdge(t, mallory(), laptop, "laptop", "registered to another account")

	second := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "5005", Login: "octo-alt", Email: "octo@example.com", IdentityAt: time.Now()}
	m, err := identities(t, e).GetMemberByIdentity(context.Background(), octo.Provider, octo.Subject)
	if err != nil {
		t.Fatal(err)
	}
	inviteAccount(t, e, domain.Invitation{Provider: "github", Email: "octo@example.com", Member: m.ID})
	e.mustRefuseEdge(t, second, laptop, "laptop", "registered to another account")
}

// A link to an existing member binds the account on its first sign-in,
// and the device that signed in connects as that member.
func TestLinkBindsOnSignIn(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ada := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "3003", Login: "ada", Name: "Ada", IdentityAt: time.Now()}
	e.invite(t, controlClient(t, e), protocol.MethodMemberIdentityLink, protocol.MemberIdentityLinkParams{Login: "ada"})
	laptop := newSigner(t)
	if m := serverInfoMember(t, controlClientOn(t, e.mustDialEdge(t, ada, laptop, "laptop"))); m.ID != string(e.member.ID) {
		t.Fatalf("linked device connects as %s, want %s", m.ID, e.member.ID)
	}
	if m, err := identities(t, e).GetMemberByIdentity(context.Background(), ada.Provider, ada.Subject); err != nil || m.ID != e.member.ID {
		t.Fatalf("link bound %+v, %v; want the admin", m, err)
	}
	if got := deviceStatus(t, e, laptop); got != domain.DeviceRegistered {
		t.Fatalf("linked device = %s, want registered", got)
	}
}

// A super admin links a GitHub account to another member, as a member
// from before GitHub sign-in needs to keep its sessions; an admin and the
// member's teammates may not, and the link is audited. Signing in with the
// account named binds it to that member, and no other account accepts it.
func TestSuperAdminLinksAnotherMember(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	e.srv.SetEdgeOwner(&fakeEdgeOwner{})
	var info protocol.ServerInfoResult
	if err := controlClient(t, e).Call(protocol.MethodServerInfo, struct{}{}, &info); err != nil || !slices.Contains(info.Features, protocol.FeatureLinkMember) {
		t.Fatalf("server.info features = %v, %v; want %q, which the CLI checks before --member", info.Features, err, protocol.FeatureLinkMember)
	}
	_, kay := addKeyMember(t, e, "Kay", domain.RoleCollaborator, false)
	link := protocol.MemberIdentityLinkParams{Login: "kay", MemberID: string(kay.ID)}
	adminKey, _ := addMember(t, e, "Ada", domain.RoleAdmin, false)
	collabKey, _ := addMember(t, e, "Cy", domain.RoleCollaborator, false)
	for name, key := range map[string]ssh.Signer{"an admin": adminKey, "a collaborator": collabKey} {
		var pe *protocol.Error
		if err := controlAs(t, e, key).Call(protocol.MethodMemberIdentityLink, link, nil); !errors.As(err, &pe) || pe.Code != protocol.CodeDenied ||
			!strings.Contains(pe.Message, "only a super admin links an account to another member") {
			t.Fatalf("%s linking Kay = %v, want CodeDenied", name, err)
		}
	}
	// A member a tailnet login left pending is admitted by the account
	// linked to it.
	pending := &domain.Member{DisplayName: "Pat", TailnetLogin: "pat@example.com", Color: "#3cb44b", Role: domain.RoleViewer, Pending: true}
	if err := e.store.CreateMember(context.Background(), pending); err != nil {
		t.Fatal(err)
	}
	e.invite(t, controlClient(t, e), protocol.MethodMemberIdentityLink, protocol.MemberIdentityLinkParams{Login: "pat", MemberID: string(pending.ID)})
	pat := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "7008", Login: "pat", IdentityAt: time.Now()}
	if m := serverInfoMember(t, controlClientOn(t, e.mustDialEdge(t, pat, newSigner(t), "laptop"))); m.ID != string(pending.ID) || m.Pending {
		t.Fatalf("Pat's account signs in as %+v, want %s admitted", m, pending.ID)
	}

	res := e.invite(t, controlClient(t, e), protocol.MethodMemberIdentityLink, link)
	if res.Invitation.MemberID != string(kay.ID) || res.Invitation.CreatedBy != string(e.member.ID) {
		t.Fatalf("link = %+v, want one to Kay by the super admin", res.Invitation)
	}
	e.mustRefuseEdge(t, mallory(), newSigner(t), "laptop", "not a member of this server")
	account := edgeproto.Account{Provider: edgeproto.ProviderGitHub, Subject: "7007", Login: "kay", IdentityAt: time.Now()}
	if m := serverInfoMember(t, controlClientOn(t, e.mustDialEdge(t, account, newSigner(t), "laptop"))); m.ID != string(kay.ID) {
		t.Fatalf("Kay's account signs in as %s, want %s", m.ID, kay.ID)
	}
	entries, err := e.db.ListAudit(context.Background(), store.AuditQuery{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(entries, func(a *store.AuditEntry) bool {
		return a.Method == protocol.MethodMemberIdentityLink && a.Member == e.member.ID && a.Target == string(kay.ID) && a.Code == 0 && a.Security
	}) {
		t.Fatalf("audit = %+v, want the super admin's link of Kay", entries)
	}
}

// Members without a GitHub account are sorted: those approved who can no
// longer sign in, those who sign in by a tailnet login alone while tailnet
// sign-in is on, and those a tailnet login left pending.
func TestMemberSignInGaps(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	_, keyOnly := addKeyMember(t, e, "Kay", domain.RoleCollaborator, false)
	_, pending := addKeyMember(t, e, "Pat", domain.RoleViewer, true)
	tailnet := &domain.Member{DisplayName: "Tia", TailnetLogin: "tia@example.com", Color: "#3cb44b", Role: domain.RoleViewer}
	if err := e.store.CreateMember(ctx, tailnet); err != nil {
		t.Fatal(err)
	}
	ids := func(ms []*domain.Member) []domain.MemberID {
		var out []domain.MemberID
		for _, m := range ms {
			out = append(out, m.ID)
		}
		return out
	}
	for on, want := range map[bool][3][]domain.MemberID{
		true:  {{keyOnly.ID}, {tailnet.ID}, {pending.ID}},
		false: {{keyOnly.ID, tailnet.ID}, nil, {pending.ID}},
	} {
		gaps, err := MemberSignInGaps(ctx, e.db, e.db, on)
		if err != nil {
			t.Fatal(err)
		}
		got := [3][]domain.MemberID{ids(gaps.Locked), ids(gaps.TailnetOnly), ids(gaps.Pending)}
		for i, name := range []string{"locked", "tailnet only", "pending"} {
			if !slices.Equal(got[i], want[i]) {
				t.Errorf("tailnet sign-in %v: %s = %v, want %v", on, name, got[i], want[i])
			}
		}
	}
}

// withDevice is the context of a connection that signed in with dev.
func withDevice(member domain.MemberID, dev *domain.Device) context.Context {
	return context.WithValue(context.Background(), connIdentityKey{}, connIdentity{member: member, device: dev.ID})
}

// The methods that raise privilege or admit a credential take a device
// that signing in registered: none asks for a device a person approved.
func TestPrivilegedMethodsTakeASignedInDevice(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleSuperAdmin})
	laptop := newSigner(t)
	e.mustDialEdge(t, octo, laptop, "laptop")
	dev, err := identities(t, e).GetDeviceByCredential(context.Background(), edgeproto.DeviceKeyLine(laptop.PublicKey()))
	if err != nil {
		t.Fatal(err)
	}
	e.srv.SetEdgeOwner(&fakeEdgeOwner{})
	for method, params := range map[string]any{
		protocol.MethodMemberIdentityLink:  protocol.MemberIdentityLinkParams{Login: "octo-alt"},
		protocol.MethodServerEdgeClaimCode: struct{}{},
		protocol.MethodMemberMergeStart:    struct{}{},
	} {
		raw, _ := json.Marshal(params)
		if _, perr := e.srv.dispatch(withDevice(dev.Member, dev), dev.Member, method, raw); perr != nil {
			t.Errorf("%s from a signed-in device: %v", method, perr)
		}
	}
}

// A connector authorized by signing in at the edge holds no device, so
// it takes no step that raises privilege or admits a credential.
func TestPrivilegedMethodsRefuseAnEdgeSignIn(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	e.srv.SetEdgeOwner(&fakeEdgeOwner{})
	signIn := context.WithValue(context.Background(), connIdentityKey{}, connIdentity{member: e.member.ID, connector: "con-x", connectorClient: "ChatGPT", edgeSignIn: true})
	for _, method := range []string{protocol.MethodMemberIdentityLink, protocol.MethodServerEdgeClaimCode,
		protocol.MethodMemberReviewerLink, protocol.MethodMemberMergeStart, protocol.MethodHostSet} {
		if _, perr := e.srv.dispatch(signIn, e.member.ID, method, json.RawMessage(`{}`)); perr == nil || perr.Code != protocol.CodeDenied {
			t.Errorf("%s from a connector authorized by signing in = %v, want CodeDenied", method, perr)
		}
	}
}

// connector.code gives the universal connector URL only to a member the
// edge can offer the server to, one with a GitHub account bound, and
// mints nothing for a connector authorized by signing in at the edge.
func TestConnectorCodeURLAndEdgeSignIn(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	e.srv.SetEdgeOwner(&fakeEdgeOwner{})
	ctx := context.Background()
	_, lee := addKeyMember(t, e, "Lee", domain.RoleCollaborator, false)
	code := func() protocol.ConnectorCodeResult {
		t.Helper()
		raw, perr := e.srv.dispatch(ctx, lee.ID, protocol.MethodConnectorCode, json.RawMessage(`{}`))
		if perr != nil {
			t.Fatal(perr)
		}
		var out protocol.ConnectorCodeResult
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got, want := code().URL, "https://edge.example"+edgeproto.MCPPath(edgeproto.ServerID(e.srv.hostKey.PublicKey())); got != want {
		t.Fatalf("connector.code url for a member with no GitHub account = %s, want %s", got, want)
	}
	if err := identities(t, e).BindIdentity(ctx, &domain.Identity{Member: lee.ID, Provider: octo.Provider, Subject: octo.Subject, Login: octo.Login}); err != nil {
		t.Fatal(err)
	}
	if got, want := code().URL, "https://edge.example"+edgeproto.PathUniversalMCP; got != want {
		t.Fatalf("connector.code url for a member with a GitHub account = %s, want %s", got, want)
	}
	signIn := context.WithValue(ctx, connIdentityKey{}, connIdentity{member: e.member.ID, connector: "con-x", connectorClient: "ChatGPT", edgeSignIn: true})
	for _, method := range []string{protocol.MethodConnectorCode, protocol.MethodSlackLink} {
		_, perr := e.srv.dispatch(signIn, e.member.ID, method, json.RawMessage(`{}`))
		if want := method + ": ChatGPT connector con-x cannot call this method; no connector can, so use the Cloudfield app or the cloudfield CLI"; perr == nil || perr.Message != want {
			t.Errorf("%s from a connector authorized by signing in = %v, want %q", method, perr, want)
		}
	}
}

// The edge's account-deleted notice only takes access away: the identity
// and its devices go, their connections close, and the member, its role
// and its SSH key stay. Unlinking the identity first deletes the connector
// its sign-in authorized and the notice the one minted on its device, each
// recorded once.
func TestEdgeAccountDeletedOnlyRemovesAccess(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleAdmin})
	laptop := newSigner(t)
	live := e.mustDialEdge(t, octo, laptop, "laptop")
	m := serverInfoMember(t, controlClientOn(t, live))
	devs, err := identities(t, e).ListDevices(context.Background(), domain.MemberID(m.ID))
	if err != nil || len(devs) != 1 {
		t.Fatalf("devices = %+v, %v", devs, err)
	}
	now := time.Now()
	conn := &store.Connector{Member: domain.MemberID(m.ID), Device: devs[0].ID, ClientID: "client", ClientName: "Claude", RedirectHost: "claude.ai",
		Resource: "https://aether.test/mcp", Scopes: []string{ConnectorScopeRead}, CreatedAt: now}
	signedIn := &store.Connector{Member: domain.MemberID(m.ID), Provider: octo.Provider, Subject: octo.Subject, ClientID: "client", ClientName: "ChatGPT",
		RedirectHost: "chatgpt.com", Resource: "https://aether.test/mcp", Scopes: []string{ConnectorScopeRead}, CreatedAt: now}
	for i, c := range []*store.Connector{conn, signedIn} {
		if err = e.store.(store.ConnectorStore).CreateConnector(context.Background(), c, store.ConnectorTokens{Access: "a" + strconv.Itoa(i),
			AccessExpiresAt: now.Add(time.Hour), Refresh: "r" + strconv.Itoa(i), RefreshExpiresAt: now.Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = identities(t, e).UnlinkIdentity(context.Background(), domain.MemberID(m.ID), octo.Provider, octo.Subject); err != nil {
		t.Fatal(err)
	}

	if err = e.srv.EdgeAccountDeleted(context.Background(), octo.Provider, octo.Subject); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, live)
	asSuperAdmin(t, e)
	for _, c := range []*store.Connector{conn, signedIn} {
		var audit protocol.AuditListResult
		if err = controlClient(t, e).Call(protocol.MethodAuditList, protocol.AuditListParams{ConnectorID: c.ID}, &audit); err != nil ||
			len(audit.Entries) != 1 || audit.Entries[0].Method != MethodConnectorRemoved || audit.Entries[0].MemberID != m.ID {
			t.Fatalf("audit for connector %s = %+v, %v; want its one removal", c.ID, audit.Entries, err)
		}
	}
	setRole(t, e, domain.RoleAdmin)
	after, err := e.store.GetMember(context.Background(), domain.MemberID(m.ID))
	if err != nil || after.Role != domain.RoleAdmin {
		t.Fatalf("member after the notice = %+v, %v; want kept as admin", after, err)
	}
	if devs, _ := identities(t, e).ListDevices(context.Background(), after.ID); len(devs) != 0 {
		t.Fatalf("devices after the notice = %+v", devs)
	}
	e.mustRefuseEdge(t, octo, laptop, "laptop", "not a member of this server")
	serverInfoMember(t, controlClient(t, e))
	if err := e.srv.EdgeAccountDeleted(context.Background(), edgeproto.ProviderGitHub, "999999"); err != nil {
		t.Fatalf("notice for an unknown account: %v", err)
	}
	if members, _ := e.store.ListMembers(context.Background()); len(members) != 2 {
		t.Fatalf("members after the notices = %d, want 2", len(members))
	}
	// The member kept no credential, and a super admin still changes its role.
	asSuperAdmin(t, e)
	if err := controlClient(t, e).Call(protocol.MethodMemberRole, protocol.MemberRoleParams{MemberID: m.ID, Role: "viewer"}, nil); err != nil {
		t.Fatalf("demote the member left without a credential: %v", err)
	}
}

// A device revoked by another process, such as `aether-server device
// review`, loses its live connection at the next revalidation.
func TestDeviceRevokedElsewhereClosesItsConnections(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.revalidateInterval = 20 * time.Millisecond })
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
	laptop := newSigner(t)
	live := e.mustDialEdge(t, octo, laptop, "laptop")
	dev, err := identities(t, e).GetDeviceByCredential(context.Background(), edgeproto.DeviceKeyLine(laptop.PublicKey()))
	if err != nil {
		t.Fatal(err)
	}
	if err := identities(t, e).RevokeDevice(context.Background(), dev.ID, ""); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, live)
}

// Revoking a connection's own device answers on that connection, though its
// sign-in is checked every millisecond.
func TestOwnDeviceRevokeRepliesWhileTheSignInIsChecked(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.revalidateInterval = time.Millisecond })
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
	laptop := newSigner(t)
	live := e.mustDialEdge(t, octo, laptop, "laptop")
	dev, err := identities(t, e).GetDeviceByCredential(context.Background(), edgeproto.DeviceKeyLine(laptop.PublicKey()))
	if err != nil {
		t.Fatal(err)
	}
	if err := controlClientOn(t, live).Call(protocol.MethodMemberDeviceRevoke,
		protocol.MemberDeviceRevokeParams{DeviceID: string(dev.ID)}, nil); err != nil {
		t.Fatalf("revoke the device of this connection: %v", err)
	}
	waitClosed(t, live)
}

// dictatingDevice is a connection signed in with an edge device, checked
// every millisecond, whose dictation requests wait on the returned engine,
// and that device's id.
func dictatingDevice(t *testing.T, grace time.Duration) (*testEnv, *ssh.Client, *blockingEngine, domain.DeviceID) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "install.json"), []byte(`{"provider":"cpu","precision":"int8"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	engine := &blockingEngine{started: make(chan struct{}, 8), release: make(chan struct{})}
	e := newTestEnv(t, func(c *Config) {
		c.revalidateInterval = time.Millisecond
		c.endedSignInGrace = grace
		c.Services.Dictation = dictation.New(dictation.NewLocal(dir, engine))
	})
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
	laptop := newSigner(t)
	live := e.mustDialEdge(t, octo, laptop, "laptop")
	dev, err := identities(t, e).GetDeviceByCredential(context.Background(), edgeproto.DeviceKeyLine(laptop.PublicKey()))
	if err != nil {
		t.Fatal(err)
	}
	return e, live, engine, dev.ID
}

// A connection whose sign-in ended accepts nothing new: no control
// request, no channel and no subsystem on a channel opened before the end.
// It answers the request it was answering, then closes.
func TestEndedSignInAcceptsNothingNew(t *testing.T) {
	t.Parallel()
	e, live, engine, dev := dictatingDevice(t, time.Minute)
	busy, idle := controlClientOn(t, live), controlClientOn(t, live)
	serverInfoMember(t, idle)
	spare, err := live.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 1)
	go func() {
		results <- busy.Call(protocol.MethodDictationTranscribe, protocol.DictationTranscribeParams{AudioBase64: testWAV(16000, 1, 32000)}, nil)
	}()
	<-engine.started
	if err := identities(t, e).RevokeDevice(context.Background(), dev, ""); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for idle.Call(protocol.MethodServerInfo, struct{}{}, nil) == nil {
		if time.Now().After(deadline) {
			t.Fatal("server.info still answered 5s after the device was revoked")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := spare.RequestSubsystem(protocol.SubsystemEvents); err == nil {
		t.Fatal("a subsystem started after the sign-in ended")
	}
	if ch, _, err := live.OpenChannel("session", nil); err == nil {
		_ = ch.Close()
		t.Fatal("a channel opened after the sign-in ended")
	}
	close(engine.release)
	if err := <-results; err != nil {
		t.Fatalf("the request in flight when the sign-in ended: %v", err)
	}
	waitClosed(t, live)
}

// A request that never finishes keeps a connection whose sign-in ended no
// longer than the grace.
func TestEndedSignInClosesAfterTheGrace(t *testing.T) {
	t.Parallel()
	e, live, engine, dev := dictatingDevice(t, 100*time.Millisecond)
	results := make(chan error, 1)
	go func() {
		results <- controlClientOn(t, live).Call(protocol.MethodDictationTranscribe, protocol.DictationTranscribeParams{AudioBase64: testWAV(16000, 1, 32000)}, nil)
	}()
	<-engine.started
	if err := identities(t, e).RevokeDevice(context.Background(), dev, ""); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, live)
	if err := <-results; err == nil {
		t.Fatal("a request that never finished was answered")
	}
}

type fakeEdgeOwner struct {
	mu     sync.Mutex
	owners []edgeproto.Account
	err    error
	// owner is what Owner returns; nil is a server without one.
	owner *edgeproto.Account
	// state is what EdgeState returns; empty is an edge that has not
	// answered.
	state string
	// issuedFor and issuedFrom are the admin and device of the last
	// IssueClaimCode.
	issuedFor  domain.MemberID
	issuedFrom domain.DeviceID
	// notices and noticesErr are what Notices returns.
	notices    edgeagent.StoredNotices
	noticesErr error
}

func (f *fakeEdgeOwner) Notices() (edgeagent.StoredNotices, error) { return f.notices, f.noticesErr }

func (f *fakeEdgeOwner) ConnectorOrigins() []string { return nil }

func (f *fakeEdgeOwner) IssueClaimCode(admin domain.MemberID, device domain.DeviceID) (string, time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.issuedFor, f.issuedFrom = admin, device
	return testClaimCode, time.Now().Add(edgeproto.ClaimCodeTTL), nil
}

func (f *fakeEdgeOwner) Owner() (*edgeproto.Account, error) { return f.owner, nil }
func (f *fakeEdgeOwner) Origin() string                     { return "https://edge.example" }
func (f *fakeEdgeOwner) Connected() bool                    { return true }
func (f *fakeEdgeOwner) EdgeVersion() int                   { return edgeproto.Version }
func (f *fakeEdgeOwner) RelayOrigins() []string             { return []string{f.Origin()} }
func (f *fakeEdgeOwner) EdgeState() string                  { return f.state }
func (f *fakeEdgeOwner) EdgeKey() ed25519.PublicKey         { return nil }

func (f *fakeEdgeOwner) TransferOwner(owner edgeproto.Account) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.owners = append(f.owners, owner)
	return nil
}

func TestServerOwnerTransfer(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	admin := controlClient(t, e)
	transfer := func(member string) error {
		return admin.Call(protocol.MethodServerOwnerTransfer, protocol.ServerOwnerTransferParams{MemberID: member}, nil)
	}
	var pe *protocol.Error
	if err := transfer(string(e.member.ID)); !errors.As(err, &pe) || pe.Code != protocol.CodeUnavailable {
		t.Fatalf("transfer without an edge = %v, want CodeUnavailable", err)
	}
	owner := &fakeEdgeOwner{}
	e.srv.SetEdgeOwner(owner)

	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleCollaborator})
	m := serverInfoMember(t, controlClientOn(t, e.mustDialEdge(t, octo, newSigner(t), "laptop")))
	if err := transfer(m.ID); !errors.As(err, &pe) || pe.Code != protocol.CodeInvalidState {
		t.Fatalf("transfer to a collaborator = %v, want CodeInvalidState", err)
	}
	if got, _ := e.store.GetMember(context.Background(), domain.MemberID(m.ID)); got.Role != domain.RoleCollaborator {
		t.Fatalf("a refused transfer changed the role to %s", got.Role)
	}
	_, lee := addKeyMember(t, e, "Lee", domain.RoleAdmin, false)
	if err := transfer(string(lee.ID)); !errors.As(err, &pe) || pe.Code != protocol.CodeInvalidState {
		t.Fatalf("transfer to an admin without an edge identity = %v, want CodeInvalidState", err)
	}
	if err := admin.Call(protocol.MethodMemberRole, protocol.MemberRoleParams{MemberID: m.ID, Role: "admin"}, nil); err != nil {
		t.Fatal(err)
	}
	var res protocol.ServerOwnerTransferResult
	if err := admin.Call(protocol.MethodServerOwnerTransfer, protocol.ServerOwnerTransferParams{MemberID: m.ID}, &res); err != nil {
		t.Fatal(err)
	}
	if res.Subject != octo.Subject || len(owner.owners) != 1 || owner.owners[0].Subject != octo.Subject {
		t.Fatalf("transfer = %+v, edge told %+v", res, owner.owners)
	}
	owner.err = errors.New("not connected")
	if err := transfer(m.ID); !errors.As(err, &pe) || !strings.Contains(pe.Message, "not connected") {
		t.Fatalf("transfer the edge refused = %v, want its error", err)
	}
	// With two GitHub identities, the admin removes the one ownership
	// should not go to.
	owner.err = nil
	if err := identities(t, e).BindIdentity(context.Background(), &domain.Identity{Member: domain.MemberID(m.ID),
		Provider: edgeproto.ProviderGitHub, Subject: "8008", Login: "octo-alt"}); err != nil {
		t.Fatal(err)
	}
	if err := transfer(m.ID); !errors.As(err, &pe) || pe.Code != protocol.CodeInvalidParams ||
		!strings.Contains(pe.Message, "has the GitHub identities github:"+octo.Subject+", github:8008 and ownership goes to one") {
		t.Fatalf("transfer to a member with two GitHub identities = %v, want refused", err)
	}
}

// lockedEdgeOwner is an edge agent whose state lock a claim holds: the
// transfer waits for claim, which needs registerMu, to finish.
type lockedEdgeOwner struct {
	*fakeEdgeOwner
	claim func() error
}

func (o lockedEdgeOwner) TransferOwner(edgeproto.Account) error {
	done := make(chan error, 1)
	go func() { done <- o.claim() }()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		return errors.New("the claim holding the edge state lock is still waiting")
	}
}

// A transfer and a claim through the edge at the same moment both finish.
func TestOwnerTransferDuringAClaim(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	asSuperAdmin(t, e)
	inviteAccount(t, e, domain.Invitation{Provider: "github", Login: "octo", Role: domain.RoleAdmin})
	m := serverInfoMember(t, controlClientOn(t, e.mustDialEdge(t, octo, newSigner(t), "laptop")))
	key := newSigner(t)
	e.srv.SetEdgeOwner(lockedEdgeOwner{fakeEdgeOwner: &fakeEdgeOwner{}, claim: func() error {
		_, err := e.srv.claimServer(context.Background(), claimGrantFor(octo, key), key.PublicKey(), "", "", func() error { return nil })
		return err
	}})
	if err := controlClient(t, e).Call(protocol.MethodServerOwnerTransfer, protocol.ServerOwnerTransferParams{MemberID: m.ID}, nil); err != nil {
		t.Fatalf("transfer while a claim waits: %v", err)
	}
}
