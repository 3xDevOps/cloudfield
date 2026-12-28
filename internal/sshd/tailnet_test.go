package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// fakeWhoIs is a switchable WhoIsResolver: tests point it at the identity
// (or error) the next connections should resolve to.
type fakeWhoIs struct {
	mu  sync.Mutex
	id  WhoIsIdentity
	err error
}

func (f *fakeWhoIs) set(id WhoIsIdentity, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.id, f.err = id, err
}

func (f *fakeWhoIs) WhoIs(context.Context, string) (WhoIsIdentity, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.id, f.err
}

// dialAs dials with an explicit SSH username and auth methods (none when
// empty - the pure tailnet client shape).
func (e *testEnv) dialAs(user string, banner *strings.Builder, auth ...ssh.AuthMethod) (*ssh.Client, error) {
	cfg := &ssh.ClientConfig{
		User:            user,
		Auth:            auth,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         5 * time.Second,
	}
	if banner != nil {
		cfg.BannerCallback = func(message string) error {
			banner.WriteString(message)
			return nil
		}
	}
	return ssh.Dial("tcp", e.addr, cfg)
}

func controlClientOn(t *testing.T, client *ssh.Client) *protocol.Client {
	t.Helper()
	pipe := openSubsystem(t, client, protocol.SubsystemControl, nil)
	return protocol.NewClient(pipe)
}

func serverInfoMember(t *testing.T, c *protocol.Client) protocol.Member {
	t.Helper()
	var info protocol.ServerInfoResult
	if err := c.Call(protocol.MethodServerInfo, struct{}{}, &info); err != nil {
		t.Fatalf("server.info: %v", err)
	}
	return info.Member
}

// lockedBuffer collects concurrent slog output from server goroutines.
type lockedBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func captureLogs(t *testing.T) *lockedBuffer {
	t.Helper()
	buf := &lockedBuffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return buf
}

// A tailnet login no member holds admits nobody, not even the first on a
// fresh server: the banner names the way in, and nothing is registered.
// On a server with no members and no edge, the way in is to claim it.
func TestTailnetUnknownLoginRefused(t *testing.T) {
	t.Parallel()
	join := []string{"the tailnet login eve@example.com is not a member of this server, and a tailnet login alone admits nobody: sign in with GitHub",
		"login`, then `", "link '<invite link>'` with the link an admin sends you"}
	claim := []string{"the tailnet login eve@example.com is not a member of this server, which has no members yet and no edge (edge-url is empty)",
		"config set edge-url https://edge.cloudfield.ai`", "edge claim-code`", "login` and `", "link --claim <code>`"}
	for name, tc := range map[string]struct {
		env  func(*testing.T, func(*Config)) *testEnv
		edge bool
		want []string
	}{
		"fresh server without an edge": {newFreshTestEnv, false, claim},
		"fresh server with an edge":    {newFreshTestEnv, true, join},
		"server with members":          {newTestEnv, false, join},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := tc.env(t, func(c *Config) { c.WhoIs = &fakeWhoIs{id: WhoIsIdentity{Login: "eve@example.com", NodeID: "node-9"}} })
			if tc.edge {
				e.srv.SetEdgeOwner(&fakeEdgeOwner{})
			}
			ctx := context.Background()
			before, err := e.store.ListMembers(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var banner strings.Builder
			if c, derr := e.dialAs("eve", &banner); derr == nil {
				_ = c.Close()
				t.Fatal("an unknown tailnet login signed in")
			}
			for _, want := range tc.want {
				if !strings.Contains(banner.String(), want) {
					t.Errorf("banner = %q, want %q", banner.String(), want)
				}
			}
			after, err := e.store.ListMembers(ctx)
			if err != nil || len(after) != len(before) {
				t.Fatalf("members after the refusal = %d, %v; want %d", len(after), err, len(before))
			}
		})
	}
}

// A member's tailnet login keeps signing them in, with no key, from any OS
// user on the node.
func TestTailnetBoundLoginSignsIn(t *testing.T) {
	t.Parallel()
	whois := &fakeWhoIs{id: WhoIsIdentity{Login: "alice@example.com", NodeID: "node-1"}}
	e := newFreshTestEnv(t, func(c *Config) { c.WhoIs = whois })
	alice := &domain.Member{DisplayName: "Alice", TailnetLogin: "alice@example.com", Color: "#3cb44b", Role: domain.RoleSuperAdmin}
	if err := e.store.CreateMember(context.Background(), alice); err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{"root", "deploy"} {
		client, err := e.dialAs(user, nil)
		if err != nil {
			t.Fatalf("dial as %s: %v", user, err)
		}
		t.Cleanup(func() { _ = client.Close() })
		if got := serverInfoMember(t, controlClientOn(t, client)).ID; got != string(alice.ID) {
			t.Errorf("OS user %s signed in as %q, want %q", user, got, alice.ID)
		}
	}
}

// A signed-in device dials as protocol.DeviceUser, so its key decides who
// it is from any tailnet node: one whose login is the member's own GitHub
// account, or another member's tailnet login. Nothing records the node's
// login on the member, so it signs nobody in without the key.
func TestTailnetDeviceSignsInByItsKeyAlone(t *testing.T) {
	t.Parallel()
	for name, heldBy := range map[string]string{"the member's own GitHub account": "", "another member's login": "Old Ada"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, func(c *Config) { c.WhoIs = &fakeWhoIs{id: WhoIsIdentity{Login: "ada@github", NodeID: "node-1"}} })
			ctx := context.Background()
			if heldBy != "" {
				if err := e.store.CreateMember(ctx, &domain.Member{DisplayName: heldBy, TailnetLogin: "ada@github", Color: "#3cb44b", Role: domain.RoleViewer}); err != nil {
					t.Fatal(err)
				}
			}
			client, err := e.dialAs(protocol.DeviceUser, nil, ssh.PublicKeys(e.signer))
			if err != nil {
				t.Fatalf("device over the tailnet: %v", err)
			}
			if got := serverInfoMember(t, controlClientOn(t, client)).ID; got != string(e.member.ID) {
				t.Errorf("signed in as %q, want %q", got, e.member.ID)
			}
			_ = client.Close()
			if m, err := e.store.GetMember(ctx, e.member.ID); err != nil || m.TailnetLogin != "" {
				t.Fatalf("member after its device's tailnet connection = %+v, %v; want no tailnet login", m, err)
			}
			if heldBy == "" {
				if c, err := e.dialAs("cloudfield", nil); err == nil {
					_ = c.Close()
					t.Fatal("the node's login signed in without a key")
				}
			}
		})
	}
}

// A member, or a super admin, removes a tailnet login with the sign-in
// removal call, which closes the connections it signed in, the
// server-hosted dashboard's open streams too. A member cannot remove their
// own only sign-in; a super admin can, to lock them out.
func TestTailnetLoginRemoval(t *testing.T) {
	t.Parallel()
	whois := &fakeWhoIs{err: errors.New("not on the tailnet")}
	e := newTestEnv(t, func(c *Config) { c.WhoIs = whois })
	asSuperAdmin(t, e)
	ctx := context.Background()
	ada, err := e.store.GetMember(ctx, e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	ada.TailnetLogin = "ada@example.com"
	if err = e.db.UpdateMember(ctx, ada); err != nil {
		t.Fatal(err)
	}
	whois.set(WhoIsIdentity{Login: "ada@example.com", NodeID: "node-1"}, nil)
	byLogin, err := e.dialAs("cloudfield", nil)
	if err != nil {
		t.Fatalf("tailnet login: %v", err)
	}
	t.Cleanup(func() { _ = byLogin.Close() })
	tailnetCall := controlClientOn(t, byLogin)
	whois.set(WhoIsIdentity{}, errors.New("not on the tailnet"))
	dashboard, err := e.srv.Local(e.member.ID).Events(ctx, protocol.SubscribeRequest{WorkspaceID: string(e.ws.ID)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dashboard.Close() })

	tia := &domain.Member{DisplayName: "Tia", TailnetLogin: "tia@example.com", Color: "#3cb44b", Role: domain.RoleViewer}
	if err = e.store.CreateMember(ctx, tia); err != nil {
		t.Fatal(err)
	}
	whois.set(WhoIsIdentity{Login: "tia@example.com", NodeID: "node-2"}, nil)
	asTia, err := e.dialAs("cloudfield", nil)
	if err != nil {
		t.Fatalf("Tia's tailnet login: %v", err)
	}
	t.Cleanup(func() { _ = asTia.Close() })
	tiaCall := controlClientOn(t, asTia)
	whois.set(WhoIsIdentity{}, errors.New("not on the tailnet"))
	var pe *protocol.Error
	remove := func(c *protocol.Client, m domain.MemberID, login string) error {
		return c.Call(protocol.MethodMemberIdentityRemove,
			protocol.MemberIdentityRemoveParams{MemberID: string(m), Provider: protocol.ProviderTailnet, Subject: login}, nil)
	}
	if err = remove(tiaCall, tia.ID, "tia@example.com"); !errors.As(err, &pe) || pe.Code != protocol.CodeInvalidState || !strings.Contains(pe.Message, "only sign-in") {
		t.Fatalf("Tia removing her only sign-in = %v, want CodeInvalidState", err)
	}
	if err = remove(controlClient(t, e), tia.ID, "tia@example.com"); err != nil {
		t.Fatalf("a super admin removing Tia's only sign-in: %v", err)
	}
	if err = tiaCall.Call(protocol.MethodServerInfo, struct{}{}, nil); err == nil {
		t.Fatal("Tia's connection still answers after a super admin removed her login")
	}
	if err = remove(controlClient(t, e), e.member.ID, "ada@example.com"); err != nil {
		t.Fatalf("remove own tailnet login: %v", err)
	}
	if m, err := e.store.GetMember(ctx, e.member.ID); err != nil || m.TailnetLogin != "" {
		t.Fatalf("member after removal = %+v, %v; want no tailnet login", m, err)
	}
	if err := tailnetCall.Call(protocol.MethodServerInfo, struct{}{}, nil); err == nil {
		t.Fatal("the removed login's connection still answers")
	}
	ended := make(chan struct{})
	go func() {
		_, _ = io.ReadAll(dashboard)
		close(ended)
	}()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the dashboard's event stream stayed open after its login was removed")
	}
	whois.set(WhoIsIdentity{Login: "ada@example.com", NodeID: "node-1"}, nil)
	if c, err := e.dialAs("cloudfield", nil); err == nil {
		_ = c.Close()
		t.Fatal("the removed login still signs in")
	}
}

type heldTailnetRemoval struct{ storetest.Unscoped }

func (s heldTailnetRemoval) ClearMemberTailnetLogin(ctx context.Context, id domain.MemberID, login string) error {
	err := s.Unscoped.ClearMemberTailnetLogin(ctx, id, login)
	// Hold the reply until the connection's limit fires. Even a one-nanosecond
	// timer can otherwise lose the race to a successful reply.
	select {
	case <-ctx.Done():
		return err
	case <-time.After(5 * time.Second):
		return errors.New("connection still open during tailnet login removal")
	}
}

func TestOwnTailnetLoginRemoveIsHeldToTheLimit(t *testing.T) {
	t.Parallel()
	whois := &fakeWhoIs{err: errors.New("not on the tailnet")}
	e := newTestEnv(t, func(c *Config) {
		c.WhoIs = whois
		c.Store = heldTailnetRemoval{c.Store.(storetest.Unscoped)}
		c.ownCloseLimit = time.Nanosecond
	})
	ctx := context.Background()
	ada, err := e.store.GetMember(ctx, e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	ada.TailnetLogin = "ada@example.com"
	if err = e.db.UpdateMember(ctx, ada); err != nil {
		t.Fatal(err)
	}
	whois.set(WhoIsIdentity{Login: "ada@example.com", NodeID: "node-1"}, nil)
	byLogin, err := e.dialAs("cloudfield", nil)
	whois.set(WhoIsIdentity{}, errors.New("not on the tailnet"))
	if err != nil {
		t.Fatalf("tailnet login: %v", err)
	}
	t.Cleanup(func() { _ = byLogin.Close() })
	err = controlClientOn(t, byLogin).Call(protocol.MethodMemberIdentityRemove,
		protocol.MemberIdentityRemoveParams{MemberID: string(ada.ID), Provider: protocol.ProviderTailnet, Subject: "ada@example.com"}, nil)
	if err == nil || errors.As(err, new(*protocol.Error)) {
		t.Fatalf("removing the login of this connection = %v, want the connection closed by its limit", err)
	}
	waitClosed(t, byLogin)
}

// Acceptance 3: with tailscaled down (resolver errors) signed-in devices
// still connect; tailnet-only members are refused with a clear banner.
func TestTailnetResolverErrorFallsBackToKeys(t *testing.T) {
	t.Parallel()
	whois := &fakeWhoIs{err: errors.New("tailscaled unreachable")}
	e := newTestEnv(t, func(c *Config) { c.WhoIs = whois })

	client, err := e.dialAs("ada", nil, ssh.PublicKeys(e.signer))
	if err != nil {
		t.Fatalf("key fallback dial: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	if got := serverInfoMember(t, controlClientOn(t, client)).ID; got != string(e.member.ID) {
		t.Errorf("fallback identity = %q, want the key member %q", got, e.member.ID)
	}

	tailnetOnly := &domain.Member{
		DisplayName: "Bob", TailnetLogin: "bob@example.com",
		Color: "#3cb44b", Role: domain.RoleCollaborator,
	}
	if err := e.store.CreateMember(context.Background(), tailnetOnly); err != nil {
		t.Fatalf("create tailnet-only member: %v", err)
	}
	var banner strings.Builder
	if c, err := e.dialAs("bob", &banner); err == nil {
		_ = c.Close()
		t.Fatal("tailnet-only member connected while the resolver is down")
	}
	if !strings.Contains(banner.String(), "tailnet identity unavailable; sign in with GitHub instead: run `cloudfield login`\n") {
		t.Errorf("banner = %q, want the whois failure and the way in", banner.String())
	}
}

// Acceptance 4: a tagged node is never mapped through WhoIs - a signed-in
// device's key authenticates it, no key produces the clear banner.
func TestTailnetTaggedNodeRequiresKey(t *testing.T) {
	t.Parallel()
	whois := &fakeWhoIs{id: WhoIsIdentity{NodeID: "node-ci", Tagged: true}}
	e := newTestEnv(t, func(c *Config) { c.WhoIs = whois })

	client, err := e.dialAs("ci", nil, ssh.PublicKeys(e.signer))
	if err != nil {
		t.Fatalf("tagged node with registered key: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	if got := serverInfoMember(t, controlClientOn(t, client)).ID; got != string(e.member.ID) {
		t.Errorf("tagged-node identity = %q, want the key member %q", got, e.member.ID)
	}

	var banner strings.Builder
	if c, err := e.dialAs("ci", &banner); err == nil {
		_ = c.Close()
		t.Fatal("tagged node connected without a key")
	}
	if !strings.Contains(banner.String(), "tagged tailnet node; sign in with GitHub instead: run `cloudfield login`\n") {
		t.Errorf("banner = %q, want the tagged-node refusal and the way in", banner.String())
	}

	banner.Reset()
	if c, err := e.dialAs("ci", &banner, ssh.PublicKeys(newSigner(t))); err == nil {
		_ = c.Close()
		t.Fatal("tagged node connected with an unregistered key")
	}
	if !strings.Contains(banner.String(), "this server signs people in with GitHub") {
		t.Errorf("banner = %q, want the unknown-key rejection", banner.String())
	}
}

// With tailnet sign-in off, as tailnet-require-key = true now reads, no
// tailnet login signs anyone in, not even a member's own. A signed-in
// device still connects directly, at the tailnet address server.info still
// announces.
func TestTailnetSignInOff(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) {
		c.WhoIs = &fakeWhoIs{id: WhoIsIdentity{Login: "tia@example.com", NodeID: "node-1"}}
		c.NoTailnetSignIn = true
		c.TailnetAddr = "box.tail1234.ts.net:2222"
	})
	tia := &domain.Member{DisplayName: "Tia", TailnetLogin: "tia@example.com", Color: "#3cb44b", Role: domain.RoleViewer}
	if err := e.store.CreateMember(context.Background(), tia); err != nil {
		t.Fatal(err)
	}
	if c, err := e.dialAs("tia", nil); err == nil {
		_ = c.Close()
		t.Fatal("a member's tailnet login signed in with tailnet sign-in off")
	}
	client, err := e.dialAs(protocol.DeviceUser, nil, ssh.PublicKeys(e.signer))
	if err != nil {
		t.Fatalf("signed-in device with tailnet sign-in off: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	var info protocol.ServerInfoResult
	if err = controlClientOn(t, client).Call(protocol.MethodServerInfo, struct{}{}, &info); err != nil {
		t.Fatal(err)
	}
	if info.Member.ID != string(e.member.ID) || info.TailnetAddr != "box.tail1234.ts.net:2222" || info.TailnetIdentityAuth {
		t.Errorf("server.info with tailnet sign-in off = %+v; want the device's member, the tailnet address and no tailnet sign-in", info)
	}
}

// No key makes a fresh server's first admin, even from the server itself:
// the claim code from server setup does.
func TestFreshServerTakesNoFirstAdminByKey(t *testing.T) {
	t.Parallel()
	e := newFreshTestEnv(t, nil)
	var banner strings.Builder
	if c, err := e.dialAs("ada", &banner, ssh.PublicKeys(e.signer)); err == nil {
		_ = c.Close()
		t.Fatal("the first key on a fresh server signed in")
	}
	if !strings.Contains(banner.String(), "this server signs people in with GitHub") {
		t.Errorf("banner = %q, want the way in", banner.String())
	}
	if members, err := e.store.ListMembers(context.Background()); err != nil || len(members) != 0 {
		t.Fatalf("members after a key on a fresh server = %d, %v; want none", len(members), err)
	}
}

// LocalWhoIs speaks the LocalAPI whois endpoint over a unix socket and
// maps person, tagged-node and failure responses.
func TestLocalWhoIs(t *testing.T) {
	t.Parallel()
	sock := filepath.Join(t.TempDir(), "ts.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("unix sockets unavailable: %v", err)
	}
	responses := map[string]string{
		"100.1.1.1:22": `{"Node":{"StableID":"n1","Tags":null},"UserProfile":{"LoginName":"alice@example.com"}}`,
		"100.2.2.2:22": `{"Node":{"StableID":"n2","Tags":["tag:ci"]},"UserProfile":{"LoginName":"tagged-devices"}}`,
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/localapi/v0/whois" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("proto") != "tcp" {
			http.Error(w, "missing proto=tcp", http.StatusBadRequest)
			return
		}
		body, ok := responses[r.URL.Query().Get("addr")]
		if !ok {
			http.Error(w, "no match for IP:port", http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(body))
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	w := NewLocalWhoIs(sock)

	id, err := w.WhoIs(ctx, "100.1.1.1:22")
	if err != nil {
		t.Fatalf("whois person: %v", err)
	}
	if id.Login != "alice@example.com" || id.NodeID != "n1" || id.Tagged {
		t.Errorf("person identity = %+v", id)
	}

	id, err = w.WhoIs(ctx, "100.2.2.2:22")
	if err != nil {
		t.Fatalf("whois tagged: %v", err)
	}
	if !id.Tagged || id.Login != "" || id.NodeID != "n2" {
		t.Errorf("tagged identity = %+v", id)
	}

	if _, err = w.WhoIs(ctx, "192.168.0.1:9"); err == nil {
		t.Error("off-tailnet address did not error")
	}

	dead := NewLocalWhoIs(filepath.Join(t.TempDir(), "missing.sock"))
	if _, err = dead.WhoIs(ctx, "100.1.1.1:22"); err == nil {
		t.Error("missing socket did not error")
	}
}

// The wire Member shape stays pinned for approved members: pending only
// appears while it is true.
func TestMemberWireShapePendingOmitted(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal(protocol.MemberFromDomain(&domain.Member{
		ID: "m_1", DisplayName: "Ada", Color: "#e6194b", Role: domain.RoleAdmin,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "pending") {
		t.Errorf("approved member leaks pending onto the wire: %s", raw)
	}
	raw, _ = json.Marshal(protocol.MemberFromDomain(&domain.Member{
		ID: "m_2", DisplayName: "Bob", TailnetLogin: "bob@ts.net",
		Color: "#3cb44b", Role: domain.RoleCollaborator, Pending: true,
	}))
	if !strings.Contains(string(raw), `"pending":true`) {
		t.Errorf("pending member does not surface pending: %s", raw)
	}
}
