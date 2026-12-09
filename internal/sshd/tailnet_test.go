package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/domain"
	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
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
func TestTailnetUnknownLoginRefused(t *testing.T) {
	t.Parallel()
	for name, env := range map[string]func(*testing.T, func(*Config)) *testEnv{"fresh server": newFreshTestEnv, "server with members": newTestEnv} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := env(t, func(c *Config) { c.WhoIs = &fakeWhoIs{id: WhoIsIdentity{Login: "eve@example.com", NodeID: "node-9"}} })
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
			for _, want := range []string{"the tailnet login eve@example.com is not a member of this server, and a tailnet login alone admits nobody: sign in with GitHub",
				"login`, then `", "link '<invite link>'` with the link an admin sends you"} {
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

// A signed-in device connecting over the tailnet from a node whose login is
// one of its member's GitHub accounts, as Tailscale names a GitHub user or
// as the account's verified email, binds that login to the member,
// audited, and the login then signs the member in on its own, as the
// server-hosted dashboard needs.
func TestTailnetLoginBindsToASignedInDevice(t *testing.T) {
	t.Parallel()
	for _, login := range []string{"Ada@github", "ada@example.com"} {
		t.Run(login, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, func(c *Config) { c.WhoIs = &fakeWhoIs{id: WhoIsIdentity{Login: login, NodeID: "node-1"}} })
			ctx := context.Background()
			if err := e.db.BindIdentity(ctx, &domain.Identity{Member: e.member.ID, Provider: "github", Subject: "4242",
				Login: "ada-work", Email: "ada@example.com"}); err != nil {
				t.Fatal(err)
			}
			client, err := e.dialAs(protocol.DeviceUser, nil, ssh.PublicKeys(e.signer))
			if err != nil {
				t.Fatalf("device over the tailnet: %v", err)
			}
			if got := serverInfoMember(t, controlClientOn(t, client)).ID; got != string(e.member.ID) {
				t.Fatalf("device signed in as %q, want %q", got, e.member.ID)
			}
			_ = client.Close()
			if m, gerr := e.store.GetMember(ctx, e.member.ID); gerr != nil || m.TailnetLogin != login {
				t.Fatalf("member after its device's tailnet connection = %+v, %v; want the login bound", m, gerr)
			}
			entries, err := e.db.ListAudit(ctx, store.AuditQuery{Limit: 50})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(entries, func(a *store.AuditEntry) bool {
				return a.Method == MethodTailnetLoginBound && a.Member == e.member.ID && a.Target == login && a.Security
			}) {
				t.Fatalf("audit = %+v, want the binding", entries)
			}
			keyless, err := e.dialAs("aether", nil)
			if err != nil {
				t.Fatalf("the bound login without a key: %v", err)
			}
			t.Cleanup(func() { _ = keyless.Close() })
			if got := serverInfoMember(t, controlClientOn(t, keyless)).ID; got != string(e.member.ID) {
				t.Errorf("the bound login signed in as %q, want %q", got, e.member.ID)
			}
		})
	}
}

// Nothing binds a tailnet login that is none of the member's GitHub
// accounts (a teammate's computer the member signed in on), that is no
// person's own, that another member holds, or over the member's own login,
// nor while tailnet sign-in is off. The device signs in as its own member
// throughout: its user name keeps a login bound to another member from
// signing it in before its key is tried.
func TestTailnetLoginBindGuards(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		id       WhoIsIdentity
		off      bool
		heldBy   string
		has      string
		wantMine string
	}{
		"another person's login":        {id: WhoIsIdentity{Login: "bob@example.com", NodeID: "node-5"}},
		"tagged node":                   {id: WhoIsIdentity{NodeID: "node-ci", Tagged: true}},
		"node shared in":                {id: WhoIsIdentity{Login: "ada@github", NodeID: "node-2", Shared: true}},
		"tailnet sign-in off":           {id: WhoIsIdentity{Login: "ada@github", NodeID: "node-1"}, off: true},
		"login bound to another member": {id: WhoIsIdentity{Login: "ada@github", NodeID: "node-3"}, heldBy: "ada@github"},
		"member already has a login":    {id: WhoIsIdentity{Login: "ada@github", NodeID: "node-4"}, has: "ada@example.com", wantMine: "ada@example.com"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, func(c *Config) {
				c.WhoIs = &fakeWhoIs{id: tc.id}
				c.NoTailnetSignIn = tc.off
			})
			ctx := context.Background()
			if tc.heldBy != "" {
				if err := e.store.CreateMember(ctx, &domain.Member{DisplayName: "Old Ada", TailnetLogin: tc.heldBy, Color: "#3cb44b", Role: domain.RoleViewer}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.has != "" {
				if err := e.store.SetMemberTailnetLogin(ctx, e.member.ID, "", tc.has); err != nil {
					t.Fatal(err)
				}
			}
			client, err := e.dialAs(protocol.DeviceUser, nil, ssh.PublicKeys(e.signer))
			if err != nil {
				t.Fatalf("device sign-in: %v", err)
			}
			if got := serverInfoMember(t, controlClientOn(t, client)).ID; got != string(e.member.ID) {
				t.Errorf("signed in as %q, want %q", got, e.member.ID)
			}
			_ = client.Close()
			if m, err := e.store.GetMember(ctx, e.member.ID); err != nil || m.TailnetLogin != tc.wantMine {
				t.Fatalf("member's tailnet login = %+v, %v; want %q", m, err, tc.wantMine)
			}
		})
	}
}

// A member, or a super admin, removes a tailnet login with the sign-in
// removal call, which closes the connections it signed in. A member cannot
// remove their own only sign-in; a super admin can, to lock them out.
func TestTailnetLoginRemoval(t *testing.T) {
	t.Parallel()
	whois := &fakeWhoIs{err: errors.New("not on the tailnet")}
	e := newTestEnv(t, func(c *Config) { c.WhoIs = whois })
	asSuperAdmin(t, e)
	ctx := context.Background()
	if err := e.store.SetMemberTailnetLogin(ctx, e.member.ID, "", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	whois.set(WhoIsIdentity{Login: "ada@example.com", NodeID: "node-1"}, nil)
	byLogin, err := e.dialAs("aether", nil)
	if err != nil {
		t.Fatalf("tailnet login: %v", err)
	}
	t.Cleanup(func() { _ = byLogin.Close() })
	tailnetCall := controlClientOn(t, byLogin)
	whois.set(WhoIsIdentity{}, errors.New("not on the tailnet"))

	tia := &domain.Member{DisplayName: "Tia", TailnetLogin: "tia@example.com", Color: "#3cb44b", Role: domain.RoleViewer}
	if err = e.store.CreateMember(ctx, tia); err != nil {
		t.Fatal(err)
	}
	whois.set(WhoIsIdentity{Login: "tia@example.com", NodeID: "node-2"}, nil)
	asTia, err := e.dialAs("aether", nil)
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
	whois.set(WhoIsIdentity{Login: "ada@example.com", NodeID: "node-1"}, nil)
	if c, err := e.dialAs("aether", nil); err == nil {
		_ = c.Close()
		t.Fatal("the removed login still signs in")
	}
}

// A login a device bound goes with the device's revocation and with the
// GitHub account's unlinking, and the connections it signed in close: the
// computer, still a node of that login, no longer signs in.
func TestTailnetLoginUnboundWithItsDeviceOrAccount(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"device revoked", "account unlinked"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			whois := &fakeWhoIs{err: errors.New("not on the tailnet")}
			e := newTestEnv(t, func(c *Config) { c.WhoIs = whois })
			asSuperAdmin(t, e)
			ctx := context.Background()
			bea, beaMember := addMember(t, e, "Bea", domain.RoleCollaborator, false)
			admin := controlClient(t, e)
			whois.set(WhoIsIdentity{Login: "bea@github", NodeID: "node-7"}, nil)
			laptop, err := e.dialAs(protocol.DeviceUser, nil, ssh.PublicKeys(bea))
			if err != nil {
				t.Fatalf("Bea's device over the tailnet: %v", err)
			}
			serverInfoMember(t, controlClientOn(t, laptop))
			_ = laptop.Close()
			byLogin, err := e.dialAs("aether", nil)
			if err != nil {
				t.Fatalf("Bea's bound login: %v", err)
			}
			t.Cleanup(func() { _ = byLogin.Close() })
			loginCall := controlClientOn(t, byLogin)
			if got := serverInfoMember(t, loginCall).ID; got != string(beaMember.ID) {
				t.Fatalf("the bound login signed in as %q, want Bea", got)
			}

			devs, err := e.db.ListDevices(ctx, beaMember.ID)
			if err != nil || len(devs) != 1 {
				t.Fatalf("Bea's devices = %v, %v", devs, err)
			}
			if how == "device revoked" {
				err = admin.Call(protocol.MethodMemberDeviceRevoke, protocol.MemberDeviceRevokeParams{DeviceID: string(devs[0].ID)}, nil)
			} else {
				err = admin.Call(protocol.MethodMemberIdentityRemove, protocol.MemberIdentityRemoveParams{
					MemberID: string(beaMember.ID), Provider: devs[0].Provider, Subject: devs[0].Subject}, nil)
			}
			if err != nil {
				t.Fatalf("%s: %v", how, err)
			}
			if m, gerr := e.store.GetMember(ctx, beaMember.ID); gerr != nil || m.TailnetLogin != "" {
				t.Fatalf("Bea after %s = %+v, %v; want her tailnet login unbound", how, m, gerr)
			}
			if err = loginCall.Call(protocol.MethodServerInfo, struct{}{}, nil); err == nil {
				t.Fatal("the connection the login signed in still answers")
			}
			for user, auth := range map[string][]ssh.AuthMethod{"aether": nil, protocol.DeviceUser: {ssh.PublicKeys(bea)}} {
				if c, derr := e.dialAs(user, nil, auth...); derr == nil {
					_ = c.Close()
					t.Errorf("the computer still signs in as user %s", user)
				}
			}
		})
	}
}

// A login from a release that let tailnet logins join, which no GitHub
// account of the member names, stays when one of their devices is revoked.
func TestTailnetLoginFromBeforeStaysWithARevokedDevice(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.WhoIs = &fakeWhoIs{err: errors.New("not on the tailnet")} })
	ctx := context.Background()
	if err := e.store.SetMemberTailnetLogin(ctx, e.member.ID, "", "ada@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := e.db.RegisterDevice(ctx, &domain.Device{Member: e.member.ID, Provider: "github", Subject: string(e.member.ID), Login: "ada",
		Credential: edgeproto.DeviceKeyLine(newSigner(t).PublicKey()), Status: domain.DeviceApproved, ApprovedBy: e.member.ID}); err != nil {
		t.Fatal(err)
	}
	devs, err := e.db.ListDevices(ctx, e.member.ID)
	if err != nil || len(devs) != 2 {
		t.Fatalf("devices = %v, %v", devs, err)
	}
	if err = controlClient(t, e).Call(protocol.MethodMemberDeviceRevoke, protocol.MemberDeviceRevokeParams{DeviceID: string(devs[1].ID)}, nil); err != nil {
		t.Fatal(err)
	}
	if m, err := e.store.GetMember(ctx, e.member.ID); err != nil || m.TailnetLogin != "ada@example.com" {
		t.Fatalf("member after a device revoke = %+v, %v; want the login from before kept", m, err)
	}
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

// With tailnet sign-in off, as tailnet-require-key = true now reads, a
// tailnet login signs nobody in and registers nothing; a signed-in device
// still connects.
func TestTailnetSignInOff(t *testing.T) {
	t.Parallel()
	whois := &fakeWhoIs{id: WhoIsIdentity{Login: "ada@example.com", NodeID: "node-1"}}
	e := newTestEnv(t, func(c *Config) {
		c.WhoIs = whois
		c.NoTailnetSignIn = true
	})
	if c, err := e.dialAs("ada", nil); err == nil {
		_ = c.Close()
		t.Fatal("a tailnet login signed in with tailnet sign-in off")
	}
	if m, err := e.store.GetMemberByTailnetLogin(context.Background(), "ada@example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("tailnet login with sign-in off registered %+v, %v", m, err)
	}
	client, err := e.dialAs("ada", nil, ssh.PublicKeys(e.signer))
	if err != nil {
		t.Fatalf("signed-in device with tailnet sign-in off: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	if got := serverInfoMember(t, controlClientOn(t, client)).ID; got != string(e.member.ID) {
		t.Errorf("device identity = %q, want %q", got, e.member.ID)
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
// maps person, tagged-node, shared-in-node and failure responses.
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
		"100.3.3.3:22": `{"Node":{"StableID":"n3","Sharer":42},"UserProfile":{"LoginName":"guest@other.example"}}`,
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
	if id.Login != "alice@example.com" || id.NodeID != "n1" || id.Tagged || id.Shared {
		t.Errorf("person identity = %+v", id)
	}

	id, err = w.WhoIs(ctx, "100.3.3.3:22")
	if err != nil {
		t.Fatalf("whois shared-in node: %v", err)
	}
	if !id.Shared || id.Login != "guest@other.example" {
		t.Errorf("shared-in identity = %+v", id)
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
