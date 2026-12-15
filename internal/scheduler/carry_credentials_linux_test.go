package scheduler

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
	"github.com/3xDevOps/cloudfield/internal/guest/home"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/secretstore"
)

// forgeStores holds one made-up canary in each forge credential store a
// member home can hold; each canary names its store.
var forgeStores = []struct{ name, rel, content, canary string }{
	{"gh login", ".config/gh/hosts.yml", "github.com:\n    oauth_token: canary-gh\n", "canary-gh"},
	{"git credential store", ".git-credentials", "https://made-up:canary-store@github.com\n", "canary-store"},
	{"git XDG credential store", ".config/git/credentials", "https://made-up:canary-xdg@github.com\n", "canary-xdg"},
	{"credential helper in .gitconfig", ".gitconfig", "[user]\n\tname = Made Up\n[credential]\n\thelper = \"!f() { echo password=canary-helper; }; f\"\n[include]\n\tpath = .config/git/extra\n", "canary-helper"},
	{"URL with a password in an included config", ".config/git/extra", "[url \"https://made-up:canary-include@github.com/\"]\n\tinsteadOf = https://github.com/\n", "canary-include"},
	{"netrc", ".netrc", "machine github.com login made-up password canary-netrc\n", "canary-netrc"},
	{"netrc of the other name", "_netrc", "machine github.com login made-up password canary-netrc-other\n", "canary-netrc-other"},
	{"credential helper in git's XDG config", ".config/git/config", "[credential]\n\thelper = \"!f() { echo password=canary-xdg-helper; }; f\"\n", "canary-xdg-helper"},
	{"SSH key in a directory under .ssh", ".ssh/keys/deploy", "made-up key canary-ssh-nested\n", "canary-ssh-nested"},
	{"SSH key", ".ssh/id_ed25519", "-----BEGIN OPENSSH PRIVATE KEY-----\ncanary-ssh-id\n-----END OPENSSH PRIVATE KEY-----\n", "canary-ssh-id"},
	{"SSH key of another name", ".ssh/deploy", "-----BEGIN RSA PRIVATE KEY-----\ncanary-ssh-deploy\n-----END RSA PRIVATE KEY-----\n", "canary-ssh-deploy"},
	{"Copilot CLI login", ".copilot/config.json", "{\"token\": \"canary-copilot\"}\n", "canary-copilot"},
	{"GnuPG key", ".gnupg/private-keys-v1.d/made-up.key", "made-up key canary-gnupg\n", "canary-gnupg"},
	{"Cloudfield client login", ".config/cloudfield/device-key", "made-up key canary-cloudfield\n", "canary-cloudfield"},
	{"Cloudfield client login of the older name", ".config/aether/device-key", "made-up key canary-aether\n", "canary-aether"},
}

// forgeSockets are sockets a member home can hold that hand out a forge
// credential: a forwarded SSH agent and git's credential cache.
var forgeSockets = []string{".ssh/agent.sock", ".gnupg/S.gpg-agent.ssh", ".cache/git/credential/socket", ".git-credential-cache/socket"}

const (
	agentLogin        = ".claude/.credentials.json"
	agentLoginContent = "agent-login-made-up"
)

// writeCanaryHome writes every forge store, socket, an agent login and two
// plain files into the home at h.
func writeCanaryHome(t *testing.T, h string) {
	t.Helper()
	mkdir := func(rel string) string {
		p := filepath.Join(h, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	write := func(rel, content string) {
		if err := os.WriteFile(mkdir(rel), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range forgeStores {
		write(s.rel, s.content)
	}
	write(agentLogin, agentLoginContent)
	write("notes.txt", "kept\n")
	write(".ssh/known_hosts", "example.invalid ssh-ed25519 made-up\n")
	for _, rel := range forgeSockets {
		// A socket node with no listener: a path in a test home can be
		// longer than a socket address holds.
		if err := unix.Mknod(mkdir(rel), unix.S_IFSOCK|0o600, 0); err != nil {
			t.Fatal(err)
		}
	}
}

// homeView is a sandbox's home as the session reads it: regular files by
// path and the paths of its sockets.
type homeView struct {
	files   map[string]string
	sockets []string
}

func (v homeView) shows(canary string) []string {
	var at []string
	for rel, content := range v.files {
		if strings.Contains(content, canary) {
			at = append(at, rel)
		}
	}
	return at
}

// dockerView is what the overlay over m shows once runtime.WriteHidden has
// written m's upper layer: a regular file in upper replaces the lower
// entry at its path.
func dockerView(t *testing.T, m runtime.Mount) homeView {
	t.Helper()
	if err := runtime.WriteHidden(m); err != nil {
		t.Fatal(err)
	}
	upper := walkDir(t, filepath.Join(m.Overlay, "upper"))
	lower := walkDir(t, m.HostPath)
	// A file in upper hides the lower entry at its path and all beneath it.
	shadowed := func(rel string) bool {
		for p := rel; p != "."; p = filepath.Dir(p) {
			if _, ok := upper.files[p]; ok {
				return true
			}
		}
		return false
	}
	v := homeView{files: maps.Clone(upper.files)}
	for rel, content := range lower.files {
		if !shadowed(rel) {
			v.files[rel] = content
		}
	}
	for _, rel := range lower.sockets {
		if !shadowed(rel) {
			v.sockets = append(v.sockets, rel)
		}
	}
	return v
}

func walkDir(t *testing.T, root string) homeView {
	t.Helper()
	v := homeView{files: map[string]string{}}
	if _, err := os.Stat(root); os.IsNotExist(err) {
		return v
	}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		switch {
		case d.Type()&fs.ModeSocket != 0:
			v.sockets = append(v.sockets, rel)
		case d.Type().IsRegular():
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			v.files[rel] = string(data)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// vmView reads m through the host's file service as a VM's guest does,
// with the share the VM runtime makes of an overlay home.
func vmView(t *testing.T, m runtime.Mount) homeView {
	t.Helper()
	l, err := net.Listen("unix", filepath.Join(t.TempDir(), "home.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	share := home.Share{Source: m.HostPath, Subpath: m.Subpath, ReadOnly: true, Hidden: m.HiddenPaths()}
	go func() {
		_ = home.Serve(l, home.Config{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Shares: []home.Share{share}}, home.Reserve{MinFree: -1}, "")
	}()
	conn, err := grpc.NewClient("unix://"+l.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	client := guestpb.NewHomeClient(conn)
	ctx := t.Context()
	v := homeView{files: map[string]string{}}
	var handle uint64
	var walk func(dir string)
	walk = func(dir string) {
		r, err := client.Readdir(ctx, &guestpb.HomeNodeRequest{Path: dir})
		if err != nil || r.GetErrno() != 0 {
			t.Fatalf("readdir %s: %v, errno %d", dir, err, r.GetErrno())
		}
		for _, e := range r.GetEntries() {
			p := path.Join(dir, e.GetName())
			rel := strings.TrimPrefix(p, "0/")
			switch e.GetMode() {
			case unix.S_IFDIR:
				walk(p)
			case unix.S_IFSOCK:
				v.sockets = append(v.sockets, rel)
			case unix.S_IFREG:
				handle++
				h := &guestpb.HomeHandle{Id: handle, Flags: unix.O_RDONLY}
				if o, err := client.Open(ctx, &guestpb.HomeOpenRequest{Path: p, Handle: h}); err != nil || o.GetErrno() != 0 {
					t.Fatalf("open %s: %v, errno %d", p, err, o.GetErrno())
				}
				data, err := client.Read(ctx, &guestpb.HomeReadRequest{Path: p, Handle: h, Size: 1 << 16})
				if err != nil || data.GetErrno() != 0 {
					t.Fatalf("read %s: %v, errno %d", p, err, data.GetErrno())
				}
				v.files[rel] = string(data.GetData())
				_, _ = client.Release(ctx, &guestpb.HomeHandleRequest{Path: p, Handle: h})
			}
		}
	}
	walk("0")
	for _, s := range forgeStores {
		if r, _ := client.Lookup(ctx, &guestpb.HomeNodeRequest{Path: "0/" + s.rel}); r.GetErrno() != int32(unix.ENOENT) {
			t.Errorf("%s: lookup of %s = errno %d, want ENOENT", s.name, s.rel, r.GetErrno())
		}
	}
	return v
}

// TestCarryHasNoForgeCredentialInTheView starts a confined sandbox on a
// home holding a canary in every forge credential store, with forge
// tokens among the workspace variables and secrets, and reads its home as
// each runtime shows it.
func TestCarryHasNoForgeCredentialInTheView(t *testing.T) {
	t.Parallel()
	secrets := secretstore.New(t.TempDir())
	e := newTestEnv(t, func(cfg *Config) { cfg.Secrets = secrets })
	ctx := t.Context()
	githubToken := "ghp_" + fmt.Sprintf("%x", sha256.Sum256([]byte("made-up-github")))[:36]
	gitlabToken := "glpat-" + fmt.Sprintf("%x", sha256.Sum256([]byte("made-up-gitlab")))[:20]
	e.ws.Environment.Variables = map[string]string{"GH_TOKEN": "made-up", "DEPLOY": githubToken, "PLAIN": "kept"}
	if err := e.db.UpdateWorkspace(ctx, e.ws); err != nil {
		t.Fatal(err)
	}
	if err := secrets.Put(e.ws.ID, map[string]string{"CI_TOKEN": gitlabToken, "API_KEY": "made-up-other-shape"}); err != nil {
		t.Fatal(err)
	}
	h, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeCanaryHome(t, h)
	run := &domain.Run{ID: "run-carried", Harness: "claude", Permission: domain.PermissionDefault}
	e.confine(run.ID, true)
	claude, ok := harness.Lookup("claude")
	if !ok {
		t.Fatal("no claude profile")
	}
	logins, err := claude.LoginPaths()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := e.sched.BuildEnvironmentPlan(ctx, run, e.ws, e.member, claude, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("variables and secrets", func(t *testing.T) {
		for _, name := range []string{"GH_TOKEN", "DEPLOY", "CI_TOKEN"} {
			if value, set := plan.Env[name]; !set || value != "" {
				t.Errorf("%s = %q, set %v; want set empty", name, value, set)
			}
		}
		if plan.Env["PLAIN"] != "kept" || plan.Env["API_KEY"] != "made-up-other-shape" {
			t.Errorf("PLAIN = %q, API_KEY = %q; want both kept", plan.Env["PLAIN"], plan.Env["API_KEY"])
		}
	})

	homeMount := plan.Mounts[0]
	if homeMount.HostPath != h || homeMount.Overlay == "" {
		t.Fatalf("home mount = %+v, want an overlay over %s", homeMount, h)
	}
	wantHidden := []string{
		".config/gh/hosts.yml", ".git-credentials", ".config/git/credentials",
		".git-credential-cache/socket", ".cache/git/credential/socket",
		".netrc", "_netrc", ".copilot/config.json",
		".ssh", ".gnupg", ".config/cloudfield", ".config/aether", ".gitconfig", ".config/git/config", ".config/git/extra",
	}
	if !slices.Equal(homeMount.HiddenPaths(), wantHidden) {
		t.Errorf("hidden = %v, want %v", homeMount.HiddenPaths(), wantHidden)
	}
	for _, m := range plan.Mounts[1:] {
		if (m.HostPath == h && !slices.Contains(logins, m.Subpath)) || strings.HasPrefix(m.HostPath, h+"/") {
			t.Errorf("mount %+v reaches into the member home beside its overlay", m)
		}
	}
	for _, rt := range []struct {
		name string
		view func(*testing.T, runtime.Mount) homeView
	}{{"docker", dockerView}, {"vm", vmView}} {
		t.Run(rt.name, func(t *testing.T) {
			v := rt.view(t, homeMount)
			for _, s := range forgeStores {
				t.Run(s.name, func(t *testing.T) {
					if at := v.shows(s.canary); len(at) > 0 {
						t.Errorf("the view shows %s at %v", s.canary, at)
					}
				})
			}
			t.Run("sockets", func(t *testing.T) {
				if len(v.sockets) > 0 {
					t.Errorf("the view holds sockets %v", v.sockets)
				}
			})
			t.Run("what stays visible", func(t *testing.T) {
				if v.files[agentLogin] != agentLoginContent || v.files["notes.txt"] != "kept\n" {
					t.Errorf("agent login %q, notes %q", v.files[agentLogin], v.files["notes.txt"])
				}
			})
		})
	}
}

// TestConfinedNestedKeyAndOversizeConfig hides a key in a directory under
// .ssh and a git configuration whose credential helper lies past the first
// 64 KiB, as each runtime shows the home.
func TestConfinedNestedKeyAndOversizeConfig(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	h, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		".ssh/keys/deploy": "made-up key canary-nested\n",
		".gitconfig":       strings.Repeat("# made-up padding\n", 5000) + "[credential]\n\thelper = \"!f() { echo password=canary-late; }; f\"\n",
		"notes.txt":        "kept\n",
	}
	for rel, content := range files {
		if err = os.MkdirAll(filepath.Dir(filepath.Join(h, rel)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(h, rel), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run := &domain.Run{ID: "run-carried", Permission: domain.PermissionDefault}
	e.confine(run.ID, true)
	plan, err := e.sched.BuildEnvironmentPlan(t.Context(), run, e.ws, e.member, harness.Profile{}, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}
	for _, rt := range []struct {
		name string
		view func(*testing.T, runtime.Mount) homeView
	}{{"docker", dockerView}, {"vm", vmView}} {
		t.Run(rt.name, func(t *testing.T) {
			v := rt.view(t, plan.Mounts[0])
			for _, canary := range []string{"canary-nested", "canary-late"} {
				if at := v.shows(canary); len(at) > 0 {
					t.Errorf("the view shows %s at %v", canary, at)
				}
			}
			if v.files["notes.txt"] != "kept\n" {
				t.Errorf("notes.txt = %q", v.files["notes.txt"])
			}
		})
	}
}
