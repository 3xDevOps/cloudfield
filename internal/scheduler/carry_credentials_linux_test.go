package scheduler

import (
	"errors"
	"io/fs"
	"net"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
)

// forgeStores holds one made-up canary in each forge credential store a
// member home can hold; each canary names its store.
var forgeStores = []struct{ name, rel, content, canary string }{
	{"gh login", ".config/gh/hosts.yml", "github.com:\n    oauth_token: canary-gh\n", "canary-gh"},
	{"git credential store", ".git-credentials", "https://made-up:canary-store@github.com\n", "canary-store"},
	{"git XDG credential store", ".config/git/credentials", "https://made-up:canary-xdg@github.com\n", "canary-xdg"},
	{"credential helper in .gitconfig", ".gitconfig", "[user]\n\tname = Made Up\n[credential]\n\thelper = \"!f() { echo password=canary-helper; }; f\"\n", "canary-helper"},
	{"netrc", ".netrc", "machine github.com login made-up password canary-netrc\n", "canary-netrc"},
	{"SSH key", ".ssh/id_ed25519", "-----BEGIN OPENSSH PRIVATE KEY-----\ncanary-ssh-id\n-----END OPENSSH PRIVATE KEY-----\n", "canary-ssh-id"},
	{"Copilot CLI login", ".copilot/config.json", "{\"token\": \"canary-copilot\"}\n", "canary-copilot"},
	{"GnuPG key", ".gnupg/private-keys-v1.d/made-up.key", "made-up key canary-gnupg\n", "canary-gnupg"},
	{"Cloudfield client login", ".config/cloudfield/device-key", "made-up key canary-cloudfield\n", "canary-cloudfield"},
	{"token in a shell startup file", ".bashrc", "export GH_TOKEN=canary-bashrc\n", "canary-bashrc"},
	{"MCP server token in agent settings", ".claude/settings.json", "{\"env\": {\"GH_TOKEN\": \"canary-settings\"}}\n", "canary-settings"},
	{"MCP server token in the account settings", ".claude.json", "{\"mcpServers\": {\"gh\": {\"env\": {\"GH_TOKEN\": \"canary-claude-json\"}}}}\n", "canary-claude-json"},
	{"another session's conversation", ".claude/projects/other/made-up.jsonl", "canary-conversation\n", "canary-conversation"},
	{"a tool installed in the home", ".cargo/credentials.toml", "token = \"canary-cargo\"\n", "canary-cargo"},
	{"another npm package", ".local/lib/node_modules/made-up-tool/.npmrc", "//registry.example.invalid/:_authToken=canary-npm\n", "canary-npm"},
	{"another launcher", ".local/bin/made-up-tool", "#!/bin/sh\necho canary-launcher\n", "canary-launcher"},
}

const (
	agentLogin        = ".claude/.credentials.json"
	agentLoginContent = `{"claudeAiOauth":{"accessToken":"agent-login-made-up"}}`
	claudeVersion     = ".local/share/claude/versions/1.0.0"
	claudeAdapter     = ".local/lib/node_modules/@agentclientprotocol/claude-agent-acp"
)

// writeCarryHome writes every forge store, a socket node in each of the
// places another session's socket could be, an agent login and Claude
// Code's install with its ACP adapter into the home at h.
func writeCarryHome(t *testing.T, h string) {
	t.Helper()
	for _, s := range forgeStores {
		writeHomeFile(t, h, s.rel, s.content)
	}
	writeHomeFile(t, h, agentLogin, agentLoginContent)
	writeHomeFile(t, h, claudeVersion, "made-up claude\n")
	writeHomeFile(t, h, path.Join(claudeAdapter, "dist/index.js"), "made-up adapter\n")
	homeSymlink(t, h, "/root/"+claudeVersion, ".local/bin/claude")
	homeSymlink(t, h, "../lib/node_modules/@agentclientprotocol/claude-agent-acp/dist/index.js", ".local/bin/claude-agent-acp")
	for _, rel := range socketPlaces {
		mkdirHome(t, h, path.Dir(rel))
		// A socket node with no listener: a path in a test home can be
		// longer than a socket address holds.
		if err := unix.Mknod(filepath.Join(h, rel), unix.S_IFSOCK|0o600, 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := unix.Mkfifo(filepath.Join(h, ".claude/made-up.fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// socketPlaces are where another session of the member can hold a socket
// open in the home: at its top, beside the agent's login, and inside each
// directory of the agent's install.
var socketPlaces = []string{
	"agent.sock", ".ssh/agent.sock", ".claude/ide.sock",
	".local/share/claude/made-up.sock", path.Join(claudeAdapter, "made-up.sock"), ".local/bin/made-up.sock",
}

func mkdirHome(t *testing.T, h, rel string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(h, rel), 0o755); err != nil {
		t.Fatal(err)
	}
}

func homeSymlink(t *testing.T, h, target, rel string) {
	t.Helper()
	mkdirHome(t, h, path.Dir(rel))
	if err := os.Symlink(target, filepath.Join(h, rel)); err != nil {
		t.Fatal(err)
	}
}

// homeView is a sandbox's home as the session reads it: regular files by
// path, the targets of its symlinks and the paths of its sockets and other
// special files.
type homeView struct {
	files   map[string]string
	links   map[string]string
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

func (v homeView) paths() []string {
	var all []string
	for rel := range v.files {
		all = append(all, rel)
	}
	for rel := range v.links {
		all = append(all, rel)
	}
	return append(all, v.sockets...)
}

// add reads the tree at host into v under rel, without following a
// symlink.
func (v homeView) add(t *testing.T, rel, host string) homeView {
	t.Helper()
	err := filepath.WalkDir(host, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		sub, _ := filepath.Rel(host, p)
		at := path.Join(rel, filepath.ToSlash(sub))
		switch {
		case d.Type()&(fs.ModeSocket|fs.ModeNamedPipe|fs.ModeDevice|fs.ModeCharDevice) != 0:
			v.sockets = append(v.sockets, at)
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			v.links[at] = target
		case d.Type().IsRegular():
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			v.files[at] = string(data)
		}
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return v
}

// viewOf is the home plan's sandbox reads, as both runtimes mount it: the
// home mount, an overlay's lower layer under its upper one, then each
// mount below the home over it.
func viewOf(t *testing.T, plan *EnvironmentPlan) homeView {
	t.Helper()
	v := homeView{files: map[string]string{}, links: map[string]string{}}
	homeMount := plan.Mounts[0]
	v = v.add(t, ".", homeMount.HostPath)
	if homeMount.Overlay != "" {
		v = v.add(t, ".", filepath.Join(homeMount.Overlay, "upper"))
	}
	for _, m := range plan.Mounts[1:] {
		rel, ok := strings.CutPrefix(m.ContainerPath, plan.Home+"/")
		if !ok {
			continue
		}
		v = v.add(t, rel, filepath.Join(m.HostPath, m.Subpath))
	}
	return v
}

// hostPathOf is the host path a session of plan opens at the home-relative
// path rel: through the deepest mount that holds it, and for an overlay
// home its upper layer before its lower one.
func hostPathOf(plan *EnvironmentPlan, rel string) string {
	target := path.Join(plan.Home, rel)
	best := -1
	for i, m := range plan.Mounts {
		if (target == m.ContainerPath || strings.HasPrefix(target, m.ContainerPath+"/")) && (best < 0 || len(m.ContainerPath) > len(plan.Mounts[best].ContainerPath)) {
			best = i
		}
	}
	m := plan.Mounts[best]
	rest := strings.TrimPrefix(strings.TrimPrefix(target, m.ContainerPath), "/")
	if m.Overlay != "" {
		upper := filepath.Join(m.Overlay, "upper", rest)
		if _, err := os.Lstat(upper); err == nil {
			return upper
		}
	}
	return filepath.Join(m.HostPath, m.Subpath, rest)
}

// carriedClaudePlan starts a carried Claude Code sandbox of e's member and
// returns its plan.
func carriedClaudePlan(t *testing.T, e *testEnv) *EnvironmentPlan {
	t.Helper()
	claude, ok := harness.Lookup("claude")
	if !ok {
		t.Fatal("no claude profile")
	}
	run := &domain.Run{ID: "run-carried", MemberID: e.member.ID, Harness: "claude", Permission: domain.PermissionDefault}
	e.confine(run.ID, true)
	plan, err := e.sched.BuildEnvironmentPlan(t.Context(), run, e.ws, e.member, claude, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

// TestCarriedHomeViewIsAnAllowList walks every entry of a seeded home and
// holds that the carried view shows only the listed paths: the agent's
// login, its install, its own account settings and the git identity.
func TestCarriedHomeViewIsAnAllowList(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	h, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeCarryHome(t, h)
	plan := carriedClaudePlan(t, e)
	if plan.Mounts[0].Overlay == "" {
		t.Fatalf("home mount %+v is no overlay", plan.Mounts[0])
	}
	err = filepath.WalkDir(plan.Mounts[0].HostPath, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			t.Errorf("the lower layer holds %s", p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	v := viewOf(t, plan)
	listed := func(rel string) bool {
		switch rel {
		case agentLogin, ".claude/.claude.json", ".gitconfig", ".local/bin/claude", ".local/bin/claude-agent-acp":
			return true
		}
		return strings.HasPrefix(rel, ".local/share/claude/") || strings.HasPrefix(rel, claudeAdapter+"/")
	}
	member := homeView{files: map[string]string{}, links: map[string]string{}}.add(t, ".", h)
	for _, rel := range member.paths() {
		if slices.Contains(v.paths(), rel) && !listed(rel) {
			t.Errorf("~/%s of the member home is in the carried home, and not on the list", rel)
		}
	}
	for _, s := range forgeStores {
		if at := v.shows(s.canary); len(at) > 0 {
			t.Errorf("%s: the carried home shows %s at %v", s.name, s.canary, at)
		}
	}
	if len(v.sockets) > 0 {
		t.Errorf("the carried home holds sockets %v", v.sockets)
	}
	if v.files[agentLogin] != agentLoginContent || v.files[claudeVersion] != "made-up claude\n" || v.links[".local/bin/claude"] != "/root/"+claudeVersion {
		t.Errorf("login %q, install %q, launcher %q", v.files[agentLogin], v.files[claudeVersion], v.links[".local/bin/claude"])
	}
	if got := v.files[".claude/.claude.json"]; got != `{"hasCompletedOnboarding":true}` || plan.Env["CLAUDE_CONFIG_DIR"] != path.Join(plan.Home, ".claude") {
		t.Errorf("account settings %q, CLAUDE_CONFIG_DIR %q", got, plan.Env["CLAUDE_CONFIG_DIR"])
	}
	id := e.member.GitIdentity()
	if got := v.files[".gitconfig"]; !strings.Contains(got, "name = \""+id.Name+"\"") || !strings.Contains(got, "email = \""+id.Email+"\"") {
		t.Errorf(".gitconfig = %q, want the member's identity", got)
	}
	for _, m := range plan.Mounts[1:] {
		if (m.HostPath == h && m.Subpath != agentLogin) || strings.HasPrefix(m.HostPath, h+"/") {
			t.Errorf("mount %+v reaches into the member home", m)
		}
		if m.Subpath != "" && m.Subpath != agentLogin {
			t.Errorf("mount %+v takes a subpath other than the login's", m)
		}
		if m.Subpath != "" && !m.NoSymlinks {
			t.Errorf("mount %+v follows symlinks in its subpath", m)
		}
		if strings.Contains(m.HostPath, "/"+carriedInstallPrefix) && !m.ReadOnly {
			t.Errorf("install mount %+v is writable", m)
		}
	}
}

// expectedInstall is what p's launch needs from the home: each launcher a
// launch command names, its install directories, and the npm packages of
// it and of its ACP adapter.
func expectedInstall(p harness.Profile) []string {
	rels := slices.Clone(p.InstallPaths)
	for _, argv := range [][]string{p.TUIArgs, p.HeadlessArgs, p.ACPArgs, p.ResumeArgs} {
		if len(argv) > 0 && !strings.Contains(argv[0], "/") {
			rels = append(rels, path.Join(".local/bin", argv[0]))
		}
	}
	if p.NPMPackage != "" {
		rels = append(rels, path.Join(".local/lib/node_modules", p.NPMPackage))
	}
	if p.ACPInstall != nil {
		rels = append(rels, path.Join(".local/lib/node_modules", p.ACPInstall.Package))
	}
	slices.Sort(rels)
	return slices.Compact(rels)
}

// TestCarriedHomeAllowListNamesEveryAgentPath holds, for each shipped
// agent, that the carried home holds every path its launch needs: its
// login files, each launcher its launch commands name, its install and its
// account settings; or that the agent cannot be carried.
func TestCarriedHomeAllowListNamesEveryAgentPath(t *testing.T) {
	t.Parallel()
	for _, p := range harness.Profiles() {
		if p.Name == "custom" {
			continue
		}
		t.Run(p.Name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			h, err := e.cfg.Homes.Path(e.member.ID)
			if err != nil {
				t.Fatal(err)
			}
			logins, err := p.LoginPaths()
			if err != nil {
				t.Fatal(err)
			}
			for _, rel := range logins {
				writeHomeFile(t, h, rel, "made-up login\n")
			}
			install := expectedInstall(p)
			for _, rel := range install {
				if path.Dir(rel) == ".local/bin" {
					writeHomeFile(t, h, rel, "#!/bin/sh\n")
				} else {
					writeHomeFile(t, h, path.Join(rel, "made-up"), "made-up install\n")
				}
			}
			run := &domain.Run{ID: "run-carried", MemberID: e.member.ID, Harness: p.Name, Permission: domain.PermissionDefault}
			why, _, err := e.sched.agentReason(run, p)
			switch {
			case err != nil:
				t.Fatal(err)
			case p.ForgeLogin:
				if why != reason.AgentForgeLogin {
					t.Fatalf("reason = %q, want %q", why, reason.AgentForgeLogin)
				}
				return
			case why != "":
				t.Fatalf("reason = %q for logins that are files", why)
			}
			e.confine(run.ID, true)
			plan, err := e.sched.BuildEnvironmentPlan(t.Context(), run, e.ws, e.member, p, EnvironmentPurposeRun)
			if err != nil {
				t.Fatal(err)
			}
			v := viewOf(t, plan)
			for _, rel := range logins {
				if v.files[rel] != "made-up login\n" {
					t.Errorf("login ~/%s = %q", rel, v.files[rel])
				}
			}
			for _, rel := range install {
				if path.Dir(rel) != ".local/bin" {
					rel = path.Join(rel, "made-up")
				}
				if _, ok := v.files[rel]; !ok {
					t.Errorf("install ~/%s is not in the carried home", rel)
				}
			}
			if ac := p.AccountConfig; ac != nil {
				if _, ok := v.files[path.Join(ac.Dir, path.Base(ac.File))]; !ok || plan.Env[ac.Env] != path.Join(plan.Home, ac.Dir) {
					t.Errorf("account settings: %v, %s = %q", ok, ac.Env, plan.Env[ac.Env])
				}
			}
		})
	}
	t.Run("omp, whose login is a directory", func(t *testing.T) {
		t.Parallel()
		e := newTestEnv(t, nil)
		h, err := e.cfg.Homes.Path(e.member.ID)
		if err != nil {
			t.Fatal(err)
		}
		p, _ := harness.Lookup("omp")
		writeHomeFile(t, h, ".omp/agent/auth.json", "made-up login\n")
		run := &domain.Run{ID: "run-carried", MemberID: e.member.ID, Harness: p.Name}
		if why, _, err := e.sched.agentReason(run, p); why != reason.AccountDirLogin || err != nil {
			t.Errorf("reason = %q, %v; want %q", why, err, reason.AccountDirLogin)
		}
	})
	t.Run("named Codex login", func(t *testing.T) {
		t.Parallel()
		e := newTestEnv(t, nil)
		p, _ := harness.Lookup("codex")
		run := &domain.Run{ID: "run-carried", MemberID: e.member.ID, AccountMemberID: e.member.ID, AccountLogin: "lgn-work000000", Harness: p.Name}
		if why, _, err := e.sched.agentReason(run, p); why != reason.AccountDirLogin || err != nil {
			t.Errorf("reason = %q, %v; want %q", why, err, reason.AccountDirLogin)
		}
	})
}

// TestCarriedInstallAcrossFilesystems holds that an install the start
// cannot link gives the run its reason instead of failing the start.
func TestCarriedInstallAcrossFilesystems(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	e.sched.linkat = func(int, string, int, string, int) error { return unix.EXDEV }
	h, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeCarryHome(t, h)
	claude, _ := harness.Lookup("claude")
	run := &domain.Run{ID: "run-carried", MemberID: e.member.ID, Harness: "claude"}
	why, detail, err := e.sched.viewReason(t.Context(), run, claude)
	if why != reason.InstallLink || err != nil {
		t.Errorf("reason = %q, %v; want %q", why, err, reason.InstallLink)
	}
	if !strings.HasPrefix(detail, "Detail: ") || !strings.Contains(detail, unix.EXDEV.Error()) {
		t.Errorf("detail = %q, want the link error", detail)
	}
	entries, err := os.ReadDir(e.sched.carriedDir(run.ID))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), carriedInstallPrefix) {
			t.Errorf("the failed link left %s", entry.Name())
		}
	}
}

// TestCarriedSessionCannotReachAnotherSessionsSocket listens, in the home
// an ordinary session of the member mounts, on a socket in each place one
// could be held open, and connects to each path from a carried session of
// the same member: each connect fails, and the same connect from the
// ordinary session's home succeeds.
func TestCarriedSessionCannotReachAnotherSessionsSocket(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	h, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeCarryHome(t, h)
	for _, rel := range socketPlaces {
		if err = os.Remove(filepath.Join(h, rel)); err != nil {
			t.Fatal(err)
		}
	}
	claude, _ := harness.Lookup("claude")
	ordinary := &domain.Run{ID: "run-ordinary", Harness: "claude", Permission: domain.PermissionDefault}
	e.confine(ordinary.ID, false)
	ordinaryPlan, err := e.sched.BuildEnvironmentPlan(t.Context(), ordinary, e.ws, e.member, claude, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}
	short, err := os.MkdirTemp("", "s")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(short) })
	// at is a socket path short enough to bind or connect: a symlink in a
	// short directory to the directory of host.
	n := 0
	at := func(host string) string {
		n++
		link := filepath.Join(short, strconv.Itoa(n))
		if err := os.Symlink(filepath.Dir(host), link); err != nil {
			t.Fatal(err)
		}
		return filepath.Join(link, filepath.Base(host))
	}
	for _, rel := range socketPlaces {
		l, err := net.Listen("unix", at(hostPathOf(ordinaryPlan, rel)))
		if err != nil {
			t.Fatalf("listen at ~/%s in the ordinary session's home: %v", rel, err)
		}
		t.Cleanup(func() { _ = l.Close() })
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				_ = c.Close()
			}
		}()
	}
	carriedPlan := carriedClaudePlan(t, e)
	for _, rel := range socketPlaces {
		if c, err := net.Dial("unix", at(hostPathOf(ordinaryPlan, rel))); err != nil {
			t.Errorf("the ordinary session cannot reach its own ~/%s: %v", rel, err)
		} else {
			_ = c.Close()
		}
		host := hostPathOf(carriedPlan, rel)
		if c, err := net.Dial("unix", at(host)); err == nil {
			_ = c.Close()
			t.Errorf("the carried session reaches the socket at ~/%s through %s", rel, host)
		}
	}
	if v := viewOf(t, carriedPlan); len(v.sockets) > 0 {
		t.Errorf("the carried home holds sockets %v", v.sockets)
	}
}
