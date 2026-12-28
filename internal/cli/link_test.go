package cli

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	edgeproto "github.com/3xDevOps/cloudfield/internal/edge/proto"
	"github.com/3xDevOps/cloudfield/internal/testhome"
)

func TestNormalizeAddr(t *testing.T) {
	for input, want := range map[string]string{
		"host":       "host:2222",
		"host:2200":  "host:2200",
		"127.0.0.1":  "127.0.0.1:2222",
		"[::1]":      "[::1]:2222",
		"[::1]:2200": "[::1]:2200",
		"::1":        "[::1]:2222",
	} {
		if got := normalizeAddr(input); got != want {
			t.Errorf("normalizeAddr(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestLinkConfig(t *testing.T) {
	prev := Config{Addr: "old:2222", Links: []NamedLink{{Name: "prod", Addr: "old:2222"}}}
	fresh := Config{Addr: "new:2222", User: "cloudfield", Repo: "/src/repo"}
	got := linkConfig(fresh, prev, "")
	if got.Addr != "new:2222" || len(got.Links) != 1 || got.Links[0].Addr != "old:2222" {
		t.Fatalf("no-name linkConfig = %+v", got)
	}
	got = linkConfig(fresh, prev, "staging")
	want := NamedLink{Name: "staging", Addr: "new:2222", User: "cloudfield", Repo: "/src/repo"}
	if len(got.Links) != 2 || got.Links[1] != want {
		t.Fatalf("snapshot = %+v, want %+v", got.Links, want)
	}
	got = linkConfig(fresh, prev, "prod")
	if len(got.Links) != 1 || got.Links[0].Addr != "new:2222" {
		t.Fatalf("re-link prod links = %+v", got.Links)
	}
}

// A link keeps the tailnet address its server announced: linking the same
// server again takes what it announces now, and a named profile carries
// its own.
func TestLinkConfigKeepsTheAnnouncedTailnetAddress(t *testing.T) {
	id := edgeproto.ServerID(mustSigner(t).PublicKey())
	prev := Config{EdgeURL: "https://edge.example", ServerID: id, TailnetAddr: "box.tail1234.ts.net:2222", Repo: "/src/app"}
	if got := linkConfig(Config{EdgeURL: prev.EdgeURL, ServerID: id}, prev, ""); got.TailnetAddr != "" || got.Repo != "/src/app" {
		t.Fatalf("relink of a server that announces no tailnet address = %+v", got)
	}
	got := linkConfig(Config{EdgeURL: prev.EdgeURL, ServerID: id, TailnetAddr: "box.tail1234.ts.net:2300"}, Config{}, "work")
	if named, ok := got.Named("work"); !ok || named.TailnetAddr != "box.tail1234.ts.net:2300" {
		t.Fatalf("named profile = %+v, %v; want its tailnet address", named, ok)
	}
}

func TestLinkConfigKeepsLinkedClones(t *testing.T) {
	repos := []LinkedRepo{{WorkspaceID: "ws_1", Path: "/src/app"}}
	prev := Config{Addr: "host:2222", Repo: "/src/app", Repos: repos}
	if got := linkConfig(Config{Addr: "host:2222", User: "cloudfield"}, prev, ""); got.Repo != "/src/app" || !slices.Equal(got.Repos, repos) {
		t.Fatalf("relink = %+v, want every clone kept", got)
	}
	if got := linkConfig(Config{Addr: "other:2222", User: "cloudfield"}, prev, ""); got.Repo != "" || !slices.Equal(got.Repos, repos) {
		t.Fatalf("link to another server = %+v, want no dashboard clone and every clone kept", got)
	}
}

func TestLinkConfigKeepsReplacedAddressDefault(t *testing.T) {
	a := Config{Addr: "a:2222", User: "cloudfield", Repo: "/src/a"}
	for _, next := range []Config{
		{Addr: "b:2222", User: "cloudfield"},
		{User: "cloudfield", EdgeURL: "https://edge.example", ServerID: "bbbb"},
	} {
		got := linkConfig(next, a, "")
		if len(got.Links) != 1 || got.Links[0].Name != "a:2222" || got.Links[0].Addr != "a:2222" || got.Links[0].Repo != "/src/a" {
			t.Fatalf("linking %+v kept %+v, want the replaced a:2222", next, got.Links)
		}
		back, ok := got.Named("a:2222")
		if !ok || back.Addr != "a:2222" || back.ServerID != "" {
			t.Fatalf("the kept link resolves to %+v", back)
		}
	}
	if got := linkConfig(Config{Addr: "a:2222", User: "cloudfield"}, a, ""); len(got.Links) != 0 {
		t.Fatalf("re-linking the same address kept %+v", got.Links)
	}
	back := linkConfig(Config{Addr: "a:2222", User: "cloudfield"}, linkConfig(Config{Addr: "b:2222", User: "cloudfield"}, a, ""), "")
	if got, _ := linkConfig(Config{Addr: "b:2222", User: "cloudfield"}, back, "").Named("a:2222"); got.Repo != "/src/a" {
		t.Fatalf("linking back and forth left the kept link with clone %q, want /src/a", got.Repo)
	}
	named := Config{Addr: "a:2222", Links: []NamedLink{{Name: "home", Addr: "a:2222"}}}
	if got := linkConfig(Config{Addr: "b:2222"}, named, ""); len(got.Links) != 1 {
		t.Fatalf("a default already saved under a name was kept twice: %+v", got.Links)
	}
}

// A repo's edge remote names only its server id, so a link that replaces
// an edge default must keep that server reachable by id.
func TestLinkConfigKeepsReplacedEdgeDefault(t *testing.T) {
	a := Config{Addr: "a:2222", User: "cloudfield", Repo: "/src/a", EdgeURL: "https://edge.example", ServerID: "aaaa"}
	for _, next := range []struct {
		cfg  Config
		name string
	}{
		{Config{User: "cloudfield", EdgeURL: "https://edge.example", ServerID: "bbbb"}, "b"},
		{Config{User: "cloudfield", EdgeURL: "https://edge.example", ServerID: "bbbb"}, ""},
		{Config{Addr: "host:2222", User: "cloudfield"}, ""},
	} {
		got := linkConfig(next.cfg, a, next.name)
		kept, ok := got.ByServerID("aaaa")
		if !ok || kept.EdgeURL != a.EdgeURL || kept.Addr != a.Addr || kept.Repo != a.Repo {
			t.Fatalf("after linking %+v as %q, server aaaa = %+v, %v", next.cfg, next.name, kept, ok)
		}
		if again := linkConfig(next.cfg, got, next.name); len(again.Links) != len(got.Links) {
			t.Fatalf("linking %+v again grew links from %+v to %+v", next.cfg, got.Links, again.Links)
		}
	}
	if got := linkConfig(Config{User: "cloudfield", EdgeURL: "https://other.example", ServerID: "aaaa"}, a, ""); len(got.Links) != 0 {
		t.Fatalf("relinking the same server kept its old link: %+v", got.Links)
	}
}

// OpenSSH and the dial take a known_hosts line with a comment; a server
// linked at a new address must be recognized from such a file too.
func TestAcceptsAKeyKnownHostsHoldsForTheAddress(t *testing.T) {
	host := mustSigner(t)
	knownHosts := filepath.Join(t.TempDir(), "known_hosts")
	prev := Config{Addr: "srv:2222", KnownHosts: knownHosts}
	if prev.accepts(host.PublicKey()) {
		t.Fatal("accepts with no known_hosts file")
	}
	if err := os.WriteFile(knownHosts, []byte(knownhosts.Line([]string{"srv:2222"}, host.PublicKey())+" added by hand\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !prev.accepts(host.PublicKey()) {
		t.Fatal("the pinned key is not accepted for its address")
	}
	if prev.accepts(mustSigner(t).PublicKey()) || (Config{Addr: "other:2222", KnownHosts: knownHosts}).accepts(host.PublicKey()) {
		t.Fatal("accepts another server's key or another address")
	}
}

func TestClaimOfTheCurrentServerKeepsItsLink(t *testing.T) {
	host := mustSigner(t)
	id := edgeproto.ServerID(host.PublicKey())
	knownHosts := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(knownHosts, []byte(knownhosts.Line([]string{"srv:2222", "10.0.0.1:2222"}, host.PublicKey())+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	prev := Config{Addr: "srv:2222", User: "cloudfield", Repo: "/src/repo", KnownHosts: knownHosts}
	if other, err := prev.pins(edgeproto.ServerID(mustSigner(t).PublicKey())); err != nil || other {
		t.Fatalf("pins(another server) = %v, %v", other, err)
	}
	same, err := prev.pins(id)
	if err != nil || !same {
		t.Fatalf("pins(%s) = %v, %v", id, same, err)
	}
	line := knownhosts.Line([]string{knownhosts.HashHostname("[srv]:2222")}, host.PublicKey())
	for body, want := range map[string]bool{
		line + "\n":                        true,
		line + "\n@revoked " + line + "\n": false,
		knownhosts.Line([]string{knownhosts.HashHostname("[other]:2222")}, host.PublicKey()) + "\n": false,
	} {
		if err := os.WriteFile(knownHosts, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if same, err := prev.pins(id); err != nil || same != want {
			t.Fatalf("pins with known_hosts %q = %v, %v; want %v", body, same, err, want)
		}
	}
	prev.ServerID = id
	got := linkConfig(Config{User: "cloudfield", EdgeURL: "https://edge.example", ServerID: id}, prev, "")
	if got.Repo != "/src/repo" || got.Addr != "srv:2222" || got.KnownHosts != knownHosts || got.EdgeURL != "https://edge.example" || got.ServerID != id {
		t.Fatalf("claim of the current server saved %+v", got)
	}
}

func TestClaimFailsOnUnreadableKnownHostsBeforeTheCodeIsSpent(t *testing.T) {
	w := newEdgeWorld(t)
	r := w.relay(t, w.serverConfig(w.host))
	w.signIn(t, r.URL)
	code, _ := claimCode(t, w.serverID())
	knownHosts := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(knownHosts, []byte("srv:2222 ssh-ed25519 not-base64!\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	prev := Config{Addr: "srv:2222", User: "cloudfield", KnownHosts: knownHosts}

	res, err := Link(context.Background(), LinkOptions{Claim: code, EdgeURL: r.URL}, prev)
	if err == nil {
		_ = res.Conn.Close()
		t.Fatal("Link claimed past a known_hosts it could not read")
	}
	if !strings.Contains(err.Error(), "known_hosts "+knownHosts) {
		t.Fatalf("Link = %v, want the known_hosts error", err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.requests) != 0 || len(r.users) != 0 {
		t.Fatalf("the claim dialed before the check: requests %q, users %q", r.requests, r.users)
	}
}

func TestClaimOfTheCurrentServerMovesItsGitRemote(t *testing.T) {
	id := edgeproto.ServerID(mustSigner(t).PublicKey())
	prev := Config{Addr: "srv:2222", User: "cloudfield", Repo: "/src/repo"}
	claimed := prev
	claimed.ServerID = id
	got := linkConfig(Config{User: "cloudfield", EdgeURL: "https://edge.example", ServerID: id}, claimed, "")
	remote := GitURL(prev.User, prev.GitHost(), "ws_1")
	want := "ssh://cloudfield@" + EdgeHost(id) + "/ws_1.git"
	if moved, ok := got.MovedGitURL(prev, remote); !ok || moved != want {
		t.Fatalf("MovedGitURL(%s) = %q, %v; want %q", remote, moved, ok, want)
	}
	if moved, ok := got.MovedGitURL(prev, "ssh://cloudfield@elsewhere:2222/ws_1.git"); ok {
		t.Fatalf("a remote of another host moved to %q", moved)
	}
	if moved, ok := got.MovedGitURL(got, want); ok {
		t.Fatalf("a remote already on the edge host moved to %q", moved)
	}
	if moved, ok := got.MovedGitURL(prev, "ssh://cloudfield@srv:2222/ws_1.git"); !ok || moved != want {
		t.Fatalf("MovedGitURL of a cloudfield@ remote = %q, %v; want %q", moved, ok, want)
	}
}

// A remote is this link's whatever user it names, and an edge link's
// remote may name either edge domain.
func TestGitURLWorkspaceComparesHostAndWorkspace(t *testing.T) {
	id := edgeproto.ServerID(mustSigner(t).PublicKey())
	direct := Config{Addr: "srv:2222", User: "cloudfield"}
	edge := Config{ServerID: id, User: "cloudfield"}
	for _, tc := range []struct {
		cfg  Config
		url  string
		want string
	}{
		{direct, "ssh://cloudfield@srv:2222/ws_1.git", "ws_1"},
		{direct, "ssh://cloudfield@srv:2222/ws_1.git", "ws_1"},
		{direct, "ssh://alice@srv:2222/ws_1", "ws_1"},
		{direct, "ssh://cloudfield@srv:2223/ws_1.git", ""},
		{direct, "ssh://cloudfield@other:2222/ws_1.git", ""},
		{direct, "git@github.com:acme/app.git", ""},
		{direct, "ssh://cloudfield@srv:2222/", ""},
		{edge, "ssh://cloudfield@" + id + ".edge.cloudfield.invalid/ws_1.git", "ws_1"},
		{edge, "ssh://cloudfield@" + id + ".edge.cloudfield.invalid/ws_1.git", "ws_1"},
		{edge, "ssh://cloudfield@" + id + ".edge.example.invalid/ws_1.git", ""},
		{edge, "ssh://cloudfield@srv:2222/ws_1.git", ""},
	} {
		got, ok := tc.cfg.GitURLWorkspace(tc.url)
		if got != tc.want || ok != (tc.want != "") {
			t.Errorf("GitURLWorkspace(%s) = %q, %v; want %q", tc.url, got, ok, tc.want)
		}
	}
	if got, ok := ServerIDFromEdgeHost(id + ".edge.cloudfield.invalid"); !ok || got != id {
		t.Errorf("ServerIDFromEdgeHost of the cloudfield domain = %q, %v; want %q", got, ok, id)
	}
}

// A server that completes the handshake and never answers server.info,
// as one whose network went away just then does, must not hold the link
// past its context.
func TestLinkEndsWhenServerInfoIsNeverAnswered(t *testing.T) {
	testhome.Isolate(t)
	signer, err := ssh.NewSignerFromKey(testhome.Ed25519Key(t))
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	go func() {
		raw, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		t.Cleanup(func() { _ = raw.Close() })
		cfg := &ssh.ServerConfig{NoClientAuth: true}
		cfg.AddHostKey(signer)
		_, channels, requests, handshakeErr := ssh.NewServerConn(raw, cfg)
		if handshakeErr != nil {
			return
		}
		go ssh.DiscardRequests(requests)
		for incoming := range channels {
			channel, requests, acceptErr := incoming.Accept()
			if acceptErr != nil {
				return
			}
			t.Cleanup(func() { _ = channel.Close() })
			go func() {
				for request := range requests {
					_ = request.Reply(true, nil)
					if request.Type == "subsystem" {
						cancel()
					}
				}
			}()
		}
	}()

	addr := listener.Addr().String()
	_, err = Link(ctx, LinkOptions{Addr: addr}, Config{Addr: addr})
	if err == nil || !strings.Contains(err.Error(), "server.info: context canceled") {
		t.Fatalf("Link = %v, want server.info ended by the context", err)
	}
}

// A link by address alone signs in by a tailnet login, which admits nobody
// new: one this computer does not have yet is refused with the way in,
// before any dial, and one it has, default or named, links again.
func TestLinkByANewAddressIsRefused(t *testing.T) {
	testhome.Isolate(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()
	_, err = Link(context.Background(), LinkOptions{Addr: addr}, Config{Addr: "other:2222", Links: []NamedLink{{Name: "edge", ServerID: "srv", Addr: addr}}})
	if err == nil || !strings.Contains(err.Error(), "admits nobody new: sign in with GitHub, run ") ||
		!strings.Contains(err.Error(), " servers; to reach a server at this address, link it by its id: ") || strings.Contains(err.Error(), "dial") {
		t.Fatalf("Link to a new address = %v, want the way in and no dial", err)
	}
	for name, prev := range map[string]Config{
		"default": {Addr: addr},
		"named":   {Addr: "other:2222", Links: []NamedLink{{Name: "box", Addr: addr}}},
	} {
		if _, lerr := Link(context.Background(), LinkOptions{Addr: addr}, prev); lerr == nil || !strings.Contains(lerr.Error(), "cli: dial "+addr) {
			t.Errorf("%s: Link to an address already linked = %v, want it dialed", name, lerr)
		}
	}
}

func TestRelinkNamedAddressKeepsActiveProfile(t *testing.T) {
	saved := Config{Addr: "default:2222", GUIServer: "work", Links: []NamedLink{{Name: "work", Addr: "work:2222", Repo: "/src/app"}}}
	active, _ := saved.Named("work")
	got := linkConfig(Config{Addr: active.Addr, User: "cloudfield"}, active, "")
	if got.Active != "work" || got.GUIServer != "work" || got.Repo != active.Repo {
		t.Fatalf("named address relink = %+v, want work to stay active", got)
	}
}
