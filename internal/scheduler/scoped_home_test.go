package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/ompbroker"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// scopedScheduler is a scheduler with scoped sessions on and a member home
// holding files, each with made-up content. A name ending in "/" is an
// empty directory.
func scopedScheduler(t *testing.T, files ...string) (s *Scheduler, member *domain.Member, homePath string) {
	t.Helper()
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), filepath.Join(t.TempDir(), "home-caches"), nil)
	if err != nil {
		t.Fatal(err)
	}
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	bus, err := events.NewInProc(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	s = &Scheduler{cfg: Config{StandardImage: "standard:latest", Homes: homes, Store: db, Bus: bus, StateDir: t.TempDir(), Runtime: vmRuntime{}, ScopedSessions: true, VMUnloadAfter: time.Hour,
		RemoveAll: func(_ context.Context, name string) error { return os.RemoveAll(name) }}}
	member = &domain.Member{ID: "member"}
	if homePath, err = homes.Path(member.ID); err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		full := filepath.Join(homePath, name)
		if strings.HasSuffix(name, "/") {
			err = os.MkdirAll(full, 0o700)
		} else if err = os.MkdirAll(filepath.Dir(full), 0o700); err == nil {
			err = os.WriteFile(full, []byte("made-up "+name+"\n"), 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return s, member, homePath
}

// fromHome maps each path of the member home a plan mounts to whether the
// mount is read-only.
func fromHome(t *testing.T, plan *EnvironmentPlan, homes string) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, m := range plan.Mounts {
		if strings.HasPrefix(m.HostPath, homes) {
			if m.ContainerPath != filepath.Join(plan.Home, m.Subpath) {
				t.Errorf("~/%s is mounted at %s", m.Subpath, m.ContainerPath)
			}
			if !m.NoSymlinks {
				t.Errorf("the mount of ~/%s follows symlinks", m.Subpath)
			}
			out[m.Subpath] = m.ReadOnly
		}
	}
	return out
}

func TestAScopedSessionSeesOnlyItsAgentOfTheHome(t *testing.T) {
	t.Parallel()
	s, member, homePath := scopedScheduler(t,
		".claude/.credentials.json", ".claude/settings.json", ".claude/skills/review/SKILL.md", ".claude/projects/p/c.jsonl",
		".claude/.config.json", ".claude.json", ".claude/backups/.claude.json.backup.1", ".codex/auth.json", ".codex/config.toml", ".ssh/id_ed25519", ".gnupg/key", ".config/gh/hosts.yml",
		".netrc", ".bashrc", ".local/bin/claude", ".local/bin/tool", ".local/share/claude/versions/1", ".local/share/opencode/auth.json")
	const gitConfig = "[user]\n\tname = Test Member\n"
	if err := os.WriteFile(filepath.Join(homePath, ".gitconfig"), []byte(gitConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(homePath, ".claude", ".config.json"), []byte(`{"oauthAccount":{"emailAddress":"member@example.com"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(homePath, ".ssh"), filepath.Join(homePath, ".claude", "keys")); err != nil {
		t.Fatal(err)
	}
	claude, _ := harness.Lookup("claude")
	run := &domain.Run{ID: "run-1", MemberID: member.ID}
	plan, err := s.BuildEnvironmentPlan(context.Background(), run, &domain.Workspace{ID: "ws"}, member, claude, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}
	layer := plan.Mounts[0]
	if layer.ContainerPath != "/root" || layer.Kind != "" || layer.Subpath != "" || layer.HostPath != filepath.Join(s.scratchRoot(), "run-1", "home") {
		t.Fatalf("the session's home is %+v, want a directory of its own", layer)
	}
	info, err := os.Stat(layer.HostPath)
	if err != nil {
		t.Fatal(err)
	}
	if owner := info.Sys().(*syscall.Stat_t); info.Mode().Perm() != 0o700 || fmt.Sprintf("%d:%d", owner.Uid, owner.Gid) != plan.User {
		t.Fatalf("the session's home is %s of %d:%d, want 0700 of the session's user %s", info.Mode().Perm(), owner.Uid, owner.Gid, plan.User)
	}
	got := fromHome(t, plan, s.cfg.Homes.Root())
	want := map[string]bool{
		".claude/.credentials.json": false, ".claude/projects": false, ".claude/file-history": false,
		".claude/settings.json": true, ".claude/skills": true,
		".local/bin": true, ".local/share/claude": true,
	}
	for rel, readOnly := range want {
		if ro, ok := got[rel]; !ok || ro != readOnly {
			t.Errorf("~/%s: mounted %v read-only %v, want read-only %v", rel, ok, ro, readOnly)
		}
	}
	for rel := range got {
		if _, ok := want[rel]; !ok {
			t.Errorf("~/%s is in the session, outside its scope", rel)
		}
	}
	if !slices.ContainsFunc(plan.Mounts, func(m runtime.Mount) bool {
		return m.Subpath == ".claude/.credentials.json" && m.Kind == runtime.MountPinned
	}) {
		t.Error("the agent's login file is not pinned")
	}
	// Its git configuration is a copy made at the plan: what the member's
	// file holds later does not reach it.
	copied := runtime.Mount{HostPath: filepath.Join(s.scratchRoot(), "run-1", scopedGitConfigName), ContainerPath: "/root/.gitconfig", ReadOnly: true}
	if !slices.Contains(plan.Mounts, copied) {
		t.Fatalf("the session has no copy of ~/.gitconfig at %s: %+v", copied.HostPath, plan.Mounts)
	}
	if err = os.WriteFile(filepath.Join(homePath, ".gitconfig"), []byte("[credential]\n\thelper = store\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if data, readErr := os.ReadFile(copied.HostPath); readErr != nil || string(data) != gitConfig {
		t.Fatalf("the session's git configuration reads %q, %v after the member's changed", data, readErr)
	}
	config := slices.IndexFunc(plan.Mounts, func(m runtime.Mount) bool { return m.ContainerPath == "/root/.claude/.claude.json" })
	if config < 0 || !strings.HasPrefix(plan.Mounts[config].HostPath, s.accountConfigRoot()) || plan.Env["CLAUDE_CONFIG_DIR"] != "/root/.claude" {
		t.Errorf("the session has no account file of its own: mount %d, CLAUDE_CONFIG_DIR %q", config, plan.Env["CLAUDE_CONFIG_DIR"])
	}
}

// A .gitconfig that could carry or lead to a credential is left out whole:
// what it includes or names is not in the session either.
func TestAScopedSessionLeavesOutAGitConfigThatCouldWidenIt(t *testing.T) {
	t.Parallel()
	claude, _ := harness.Lookup("claude")
	for name, config := range map[string]string{
		"a URL with a password":  "[url \"https://user:made-up-password@github.com/\"]\n\tinsteadOf = https://github.com/\n",
		"a helper of its own":    "[credential]\n\thelper = !cat ~/.config/gh/hosts.yml\n",
		"an extra header":        "[http]\n\textraheader = Authorization: Basic bWFkZS11cA==\n",
		"an include that has it": "[include]\n\tpath = ~/.gitconfig-more\n",
		"an unreadable include":  "[include]\n\tpath = /etc/gitconfig-elsewhere\n",
		"a quoted include":       "[include]\n\tpath = \"~/.gitconfig-more\" ; made up\n",
		"a symlink":              "",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, member, homePath := scopedScheduler(t, ".claude/.credentials.json", ".ssh/config")
			more := "[url \"https://user:made-up-password@github.com/\"]\n\tinsteadOf = https://github.com/\n"
			err := os.WriteFile(filepath.Join(homePath, ".gitconfig-more"), []byte(more), 0o600)
			if err == nil && config == "" {
				err = os.Symlink(filepath.Join(homePath, ".ssh", "config"), filepath.Join(homePath, ".gitconfig"))
			} else if err == nil {
				err = os.WriteFile(filepath.Join(homePath, ".gitconfig"), []byte(config), 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
			plan, err := s.BuildEnvironmentPlan(context.Background(), &domain.Run{ID: "run-1"}, &domain.Workspace{ID: "ws"}, member, claude, EnvironmentPurposeRun)
			if err != nil {
				t.Fatal(err)
			}
			for rel := range fromHome(t, plan, s.cfg.Homes.Root()) {
				if strings.Contains(rel, "gitconfig") || strings.Contains(rel, ".ssh") {
					t.Errorf("~/%s is in the session", rel)
				}
			}
			if slices.ContainsFunc(plan.Mounts, func(m runtime.Mount) bool { return m.ContainerPath == "/root/.gitconfig" }) {
				t.Error("the session has a git configuration")
			}
			// An earlier plan's copy does not outlive the file it copied.
			if _, statErr := os.Lstat(filepath.Join(s.scratchRoot(), "run-1", scopedGitConfigName)); !errors.Is(statErr, os.ErrNotExist) {
				t.Errorf("a copy of the git configuration is kept: %v", statErr)
			}
		})
	}
}

// Two agents may keep their logins under one folder, which is then one
// agent's settings folder: the other's login stays out, also where the
// other agent is one the server or the member defined.
func TestAScopedSessionNeverSeesAnotherAgentsLoginInItsSettings(t *testing.T) {
	t.Parallel()
	s, member, _ := scopedScheduler(t, ".agent/login.json", ".agent/settings.json", ".agent/other/token", ".agent/other/state.json", ".codex/auth.json")
	s.harnesses = map[string]HarnessSpec{"other": {CredentialPaths: []string{"/root/.agent/other/token"}}}
	profile := harness.Profile{Name: "agent", CredentialPaths: []string{".agent/login.json"}, LocalRoot: ".agent", Conversations: []string{".agent/sessions"}}
	plan, err := s.BuildEnvironmentPlan(context.Background(), &domain.Run{ID: "run-1"}, &domain.Workspace{ID: "ws"}, member, profile, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}
	got := fromHome(t, plan, s.cfg.Homes.Root())
	want := map[string]bool{".agent/login.json": false, ".agent/sessions": false, ".agent/settings.json": true, ".agent/other/state.json": true}
	if len(got) != len(want) {
		t.Fatalf("mounted %v, want %v", got, want)
	}
	for rel, readOnly := range want {
		if ro, ok := got[rel]; !ok || ro != readOnly {
			t.Errorf("~/%s: mounted %v read-only %v, want read-only %v", rel, ok, ro, readOnly)
		}
	}
	for name, paths := range map[string][]string{
		"a login folder that holds another agent's login": {".agent"},
		"another agent's login file":                      {".codex/auth.json"},
		"a folder inside another agent's login":           {".omp/agent/mine"},
		"a GitHub login":                                  {".config/gh/hosts.yml"},
		"the SSH keys":                                    {".ssh"},
	} {
		claims := harness.Profile{Name: "agent", CredentialPaths: paths}
		_, err = s.BuildEnvironmentPlan(context.Background(), &domain.Run{ID: "run-2"}, &domain.Workspace{ID: "ws"}, member, claims, EnvironmentPurposeRun)
		if !errors.Is(err, ErrScopedSessions) {
			t.Errorf("%s as an agent's login: %v, want a refusal", name, err)
		}
	}
}

// An agent a member defined keeps its login where the definition says: no
// other agent's session gets it, and the terminal hides it.
func TestAMemberDefinedAgentsLoginStaysItsOwn(t *testing.T) {
	t.Parallel()
	s, _, _ := scopedScheduler(t)
	db := s.cfg.Store.(*store.DB)
	member := &domain.Member{DisplayName: "Made Up", PublicKey: testPublicKey(t), Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := db.CreateMember(t.Context(), member); err != nil {
		t.Fatal(err)
	}
	homePath, err := s.cfg.Homes.Path(member.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".claude/.credentials.json", ".claude/tools/mine/token", ".claude/tools/mine/notes"} {
		if err = os.MkdirAll(filepath.Dir(filepath.Join(homePath, name)), 0o700); err == nil {
			err = os.WriteFile(filepath.Join(homePath, name), []byte("made-up "+name+"\n"), 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	blob, err := json.Marshal(harness.Definition{Name: "mine", TUIArgs: []string{"mine"}, CredentialPaths: []string{"/root/.claude/tools/mine/token"}})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.UpsertHarnessDefinition(t.Context(), &store.HarnessDefinition{MemberID: member.ID, Name: "mine", Definition: blob}); err != nil {
		t.Fatal(err)
	}
	claude, _ := harness.Lookup("claude")
	plan, err := s.BuildEnvironmentPlan(context.Background(), &domain.Run{ID: "run-1", MemberID: member.ID}, &domain.Workspace{ID: "ws"}, member, claude, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}
	got := fromHome(t, plan, s.cfg.Homes.Root())
	if _, notes := got[".claude/tools/mine/notes"]; !notes {
		t.Errorf("the Claude session lost its own files beside the other agent's login: %v", got)
	}
	for rel := range got {
		if rel == ".claude/tools/mine/token" || rel == ".claude/tools/mine" || rel == ".claude/tools" || rel == ".claude" {
			t.Errorf("the Claude session mounts ~/%s, which holds the login of an agent the member defined", rel)
		}
	}
	terminal, err := s.BuildEnvironmentPlan(context.Background(), nil, nil, member, harness.Profile{}, EnvironmentPurposeTerminal)
	if err != nil {
		t.Fatal(err)
	}
	if hidden := terminal.Mounts[0].HiddenPaths(); !slices.Contains(hidden, ".claude/tools/mine/token") {
		t.Errorf("the terminal does not hide the member-defined agent's login: %v", hidden)
	}
}

// A login another session does not get may have a second name in what this
// one mounts: the session does not start.
func TestAScopedSessionDoesNotStartBesideALoginWithAnotherName(t *testing.T) {
	t.Parallel()
	s, member, homePath := scopedScheduler(t, ".claude/.credentials.json", ".claude/skills/review/SKILL.md", ".codex/auth.json", ".ssh/id_ed25519")
	claude, _ := harness.Lookup("claude")
	start := func() error {
		_, err := s.BuildEnvironmentPlan(context.Background(), &domain.Run{ID: "run-1", MemberID: member.ID}, &domain.Workspace{ID: "ws"}, member, claude, EnvironmentPurposeRun)
		return err
	}
	if err := start(); err != nil {
		t.Fatalf("over a plain home: %v", err)
	}
	for _, login := range []string{".codex/auth.json", ".ssh/id_ed25519"} {
		second := filepath.Join(homePath, ".claude/skills/review/notes")
		if err := os.Link(filepath.Join(homePath, login), second); err != nil {
			t.Fatal(err)
		}
		if err := start(); !errors.Is(err, ErrScopedSessions) {
			t.Errorf("with a second name for ~/%s among the session's files: %v, want a refusal", login, err)
		}
		if err := os.Remove(second); err != nil {
			t.Fatal(err)
		}
	}
}

// A login another agent keeps may be a symlink to a file among what this
// agent's session or sign-in mounts, where no symlink is on the way to it:
// neither starts. A symlink that leads outside what they mount refuses
// nothing.
func TestAScopedSessionDoesNotStartBesideALoginLinkedIntoItsFiles(t *testing.T) {
	t.Parallel()
	s, member, homePath := scopedScheduler(t, ".claude/.credentials.json", ".claude/skills/review/SKILL.md", ".local/lib/codex-login.json", ".kept/codex-login.json", ".codex/")
	claude, _ := harness.Lookup("claude")
	plans := map[string]func() (*EnvironmentPlan, error){
		"session": func() (*EnvironmentPlan, error) {
			return s.BuildEnvironmentPlan(context.Background(), &domain.Run{ID: "run-1", MemberID: member.ID}, &domain.Workspace{ID: "ws"}, member, claude, EnvironmentPurposeRun)
		},
		"default sign-in": func() (*EnvironmentPlan, error) {
			run := &domain.Run{MemberID: member.ID, AccountMemberID: member.ID, Harness: "claude"}
			return s.BuildEnvironmentPlan(context.Background(), run, nil, member, claude, EnvironmentPurposeLogin)
		},
	}
	login := filepath.Join(homePath, ".codex/auth.json")
	for name, build := range plans {
		if err := os.Symlink("../.kept/codex-login.json", login); err != nil {
			t.Fatal(err)
		}
		plan, err := build()
		if err != nil {
			t.Fatalf("%s beside a login linked outside what it mounts: %v", name, err)
		}
		mounted := fromHome(t, plan, s.cfg.Homes.Root())
		if _, lib := mounted[".local/lib"]; !lib {
			t.Fatalf("the %s does not mount ~/.local/lib, which this test links the login into: %v", name, mounted)
		}
		if err = os.Remove(login); err != nil {
			t.Fatal(err)
		}
		if err = os.Symlink("../.local/lib/codex-login.json", login); err != nil {
			t.Fatal(err)
		}
		if _, err = build(); !errors.Is(err, ErrScopedSessions) {
			t.Errorf("%s beside a login linked into ~/.local/lib: %v, want a refusal", name, err)
		}
		if err = os.Remove(login); err != nil {
			t.Fatal(err)
		}
	}
}

// A login file that holds no token signs nothing in. Beside a Console
// sign-in, which a scoped home never holds, a Claude session on it would
// start signed out: it does not start. A file that signs in starts it.
func TestAScopedSessionRefusesASignedOutLoginFileBesideAConsoleSignIn(t *testing.T) {
	t.Parallel()
	for name, files := range consoleSignIns {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, member, homePath := scopedScheduler(t)
			for rel, body := range files {
				writeHomeFile(t, homePath, rel, body)
			}
			if own, ownErr := s.cfg.Homes.OwnerLogin(member.ID, "claude"); ownErr != nil || own == nil {
				t.Fatalf("the made-up Console sign-in does not read as one: %v, %v", own, ownErr)
			}
			claude, _ := harness.Lookup("claude")
			start := func() error {
				_, err := s.BuildEnvironmentPlan(context.Background(), &domain.Run{ID: "run-1", MemberID: member.ID}, &domain.Workspace{ID: "ws"}, member, claude, EnvironmentPurposeRun)
				return err
			}
			writeHomeFile(t, homePath, ".claude/.credentials.json", fixtureNoToken)
			if err := start(); !errors.Is(err, ErrScopedSessions) || !strings.Contains(err.Error(), "cloudfield agent login claude --as <name> --console") {
				t.Fatalf("on a login file with no token beside a Console sign-in: %v, want a refusal that names the way out", err)
			}
			writeHomeFile(t, homePath, ".claude/.credentials.json", signedIn())
			if err := start(); err != nil {
				t.Fatalf("on a login file that signs in: %v", err)
			}
		})
	}
}

// Copilot's login is a GitHub login, which no scoped session holds: it
// does not start, where it would start signed out or on the member's login.
func TestAScopedSessionRefusesAnAgentWhoseLoginIsAGitHubLogin(t *testing.T) {
	t.Parallel()
	s, member, _ := scopedScheduler(t, ".copilot/config.json")
	copilot, _ := harness.Lookup("copilot")
	_, err := s.BuildEnvironmentPlan(context.Background(), &domain.Run{ID: "run-1"}, &domain.Workspace{ID: "ws"}, member, copilot, EnvironmentPurposeRun)
	if !errors.Is(err, ErrScopedSessions) || !strings.Contains(err.Error(), "cannot run copilot: its login is a GitHub login, which a scoped session never holds") {
		t.Fatalf("a scoped Copilot session: %v, want a refusal that says why", err)
	}
}

// The omp broker serves a member's omp logins to whoever holds its socket:
// with scoped sessions only an omp session has one.
func TestOnlyAScopedOmpSessionReachesTheOmpBroker(t *testing.T) {
	t.Parallel()
	s, member, _ := scopedScheduler(t, ".claude/.credentials.json", ".omp/agent/agent.db")
	s.useOMPBroker(ompbroker.NewManager(ompbroker.Config{Dir: t.TempDir()}))
	if s.ompFront == nil {
		t.Fatal("no omp broker to keep from a session")
	}
	reaches := func(profile harness.Profile, purpose EnvironmentPurpose) bool {
		t.Helper()
		var run *domain.Run
		var ws *domain.Workspace
		if purpose == EnvironmentPurposeRun {
			run, ws = &domain.Run{ID: domain.RunID("run-" + profile.Name), MemberID: member.ID}, &domain.Workspace{ID: "ws"}
		}
		plan, err := s.BuildEnvironmentPlan(context.Background(), run, ws, member, profile, purpose)
		if err != nil {
			t.Fatal(err)
		}
		return plan.Env["OMP_AUTH_BROKER_URL"] != "" || slices.ContainsFunc(plan.Mounts, func(m runtime.Mount) bool { return m.ContainerPath == ompBrokerDir })
	}
	claude, _ := harness.Lookup("claude")
	omp, _ := harness.Lookup("omp")
	if reaches(claude, EnvironmentPurposeRun) {
		t.Error("a scoped Claude session reaches the omp broker")
	}
	if reaches(harness.Profile{}, EnvironmentPurposeTerminal) {
		t.Error("a scoped terminal reaches the omp broker")
	}
	if !reaches(omp, EnvironmentPurposeRun) {
		t.Error("a scoped omp session does not reach its broker")
	}
}

// Claude Code's Console sign-in is kept outside its login file. No other
// agent's session and no terminal sees it, and a Claude session that has
// only that sign-in does not start signed out.
func TestAScopedSessionNeverHoldsTheConsoleSignIn(t *testing.T) {
	t.Parallel()
	s, member, homePath := scopedScheduler(t, ".codex/auth.json", ".config/anthropic/configs/default.json", ".config/anthropic/credentials/default.json")
	for name, content := range map[string]string{
		"configs/default.json":     `{"authentication":{"type":"user_oauth"}}`,
		"credentials/default.json": `{"access_token":"made-up","refresh_token":"made-up"}`,
	} {
		if err := os.WriteFile(filepath.Join(homePath, ".config/anthropic", name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	codex, _ := harness.Lookup("codex")
	plan, err := s.BuildEnvironmentPlan(context.Background(), &domain.Run{ID: "run-1", MemberID: member.ID}, &domain.Workspace{ID: "ws"}, member, codex, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}
	for rel := range fromHome(t, plan, s.cfg.Homes.Root()) {
		if strings.HasPrefix(rel, ".config") {
			t.Errorf("a Codex session mounts ~/%s", rel)
		}
	}
	terminal, err := s.BuildEnvironmentPlan(context.Background(), nil, nil, member, harness.Profile{}, EnvironmentPurposeTerminal)
	if err != nil {
		t.Fatal(err)
	}
	if hidden := terminal.Mounts[0].HiddenPaths(); !slices.Contains(hidden, ".config/anthropic") {
		t.Errorf("the terminal does not hide the Console sign-in: %v", hidden)
	}
	if own, ownErr := s.cfg.Homes.OwnerLogin(member.ID, "claude"); ownErr != nil || own == nil {
		t.Fatalf("the made-up Console profile does not read as a sign-in: %v, %v", own, ownErr)
	}
	claude, _ := harness.Lookup("claude")
	_, err = s.BuildEnvironmentPlan(context.Background(), &domain.Run{ID: "run-2", MemberID: member.ID}, &domain.Workspace{ID: "ws"}, member, claude, EnvironmentPurposeRun)
	if !errors.Is(err, ErrScopedSessions) || !strings.Contains(err.Error(), "cloudfield agent login claude --as <name> --console") {
		t.Fatalf("a Claude session on a Console sign-in alone: %v, want a refusal that names the way out", err)
	}
}

// An Isolated session's conversations stay in its own home: nothing it
// writes reaches the member's, and a login kept as a folder is read-only.
func TestAnIsolatedScopedSessionWritesNoConversationToTheHome(t *testing.T) {
	t.Parallel()
	s, member, _ := scopedScheduler(t, ".claude/.credentials.json", ".claude/projects/p/c.jsonl", ".claude/settings.json", ".omp/agent/agent.db", ".omp/agent/sessions/s.jsonl")
	for agent, login := range map[string]string{"claude": ".claude/.credentials.json", "omp": ".omp/agent"} {
		profile, _ := harness.Lookup(agent)
		run := &domain.Run{ID: domain.RunID("run-" + agent), MemberID: member.ID, Permission: domain.PermissionIsolated}
		plan, err := s.BuildEnvironmentPlan(context.Background(), run, &domain.Workspace{ID: "ws"}, member, profile, EnvironmentPurposeRun)
		if err != nil {
			t.Fatal(err)
		}
		got := fromHome(t, plan, s.cfg.Homes.Root())
		for rel, readOnly := range got {
			if slices.ContainsFunc(profile.Conversations, func(c string) bool { return rel == c || strings.HasPrefix(rel, c+"/") }) {
				t.Errorf("the Isolated %s session mounts the member's conversations at ~/%s", agent, rel)
			}
			if !readOnly && rel != ".claude/.credentials.json" {
				t.Errorf("the Isolated %s session writes ~/%s of the member home", agent, rel)
			}
		}
		if agent == "claude" {
			if _, ok := got[login]; !ok {
				t.Errorf("the Isolated %s session has no login: %v", agent, got)
			}
		}
	}
}

func TestAScopedSignInGetsTheProgramAndTheLoginItMakes(t *testing.T) {
	t.Parallel()
	s, member, homePath := scopedScheduler(t, ".claude/.credentials.json", ".claude/settings.json", ".codex/auth.json", ".gitconfig", ".local/bin/claude", ".local/lib/node/x")
	logins, err := memberhome.NewLogins(filepath.Join(t.TempDir(), "logins"))
	if err != nil {
		t.Fatal(err)
	}
	s.cfg.Logins = logins
	if err = os.WriteFile(filepath.Join(homePath, ".claude.json"), []byte(`{"projects":{"/made-up/project":{}},"numStartups":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	const sign = domain.LoginID("lgn-sign000000")
	if _, err = logins.Add(member.ID, "claude", sign); err != nil {
		t.Fatal(err)
	}
	dir, err := logins.Path(member.ID, "claude", sign)
	if err != nil {
		t.Fatal(err)
	}
	claude, _ := harness.Lookup("claude")
	run := &domain.Run{MemberID: member.ID, AccountMemberID: member.ID, AccountLogin: sign, Harness: "claude"}
	plan, err := s.BuildEnvironmentPlan(context.Background(), run, nil, member, claude, EnvironmentPurposeLogin)
	if err != nil {
		t.Fatal(err)
	}
	layer := plan.Mounts[0]
	if layer.ContainerPath != "/root" || layer.Kind != "" || layer.HostPath != filepath.Join(s.scratchRoot(), "sign-in-"+string(sign)) {
		t.Fatalf("the sign-in's home is %+v, want a layer of its own", layer)
	}
	// The next sign-in of the login finds nothing this one left.
	if err = os.WriteFile(filepath.Join(layer.HostPath, "left-behind"), []byte("made-up\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = s.BuildEnvironmentPlan(context.Background(), run, nil, member, claude, EnvironmentPurposeLogin); err != nil {
		t.Fatal(err)
	}
	if left, readErr := os.ReadDir(layer.HostPath); readErr != nil || len(left) != 0 {
		t.Fatalf("a second sign-in's home holds %v, %v; want it empty", left, readErr)
	}
	got := fromHome(t, plan, s.cfg.Homes.Root())
	if want := map[string]bool{".local/bin": true, ".local/lib": true}; !maps.Equal(got, want) {
		t.Fatalf("a sign-in mounts %v of the home, want %v read-only", got, want)
	}
	if !slices.ContainsFunc(plan.Mounts, func(m runtime.Mount) bool {
		return m.HostPath == dir && m.Subpath == memberhome.LoginCredentials && m.ContainerPath == "/root/.claude/.credentials.json" && !m.ReadOnly
	}) {
		t.Errorf("the sign-in does not write the login it makes: %+v", plan.Mounts)
	}
	if plan.Env["GH_CONFIG_DIR"] != "" || plan.Env["GH_TOKEN"] != "" {
		t.Error("a sign-in has a GitHub token")
	}
	// Its account file starts with nothing of the member's.
	account, err := os.ReadFile(filepath.Join(dir, ".claude.json"))
	if err != nil || string(account) != `{"hasCompletedOnboarding":true}` {
		t.Fatalf("the sign-in's account file reads %q, %v", account, err)
	}
}

// A session moved to another login gets a new sandbox, whose plan holds
// the new login and no longer the first.
func TestAScopedSessionMovedToAnotherLoginLeavesTheFirstBehind(t *testing.T) {
	t.Parallel()
	s, member, _ := scopedScheduler(t, ".claude/.credentials.json", ".claude/skills/review/SKILL.md")
	logins, err := memberhome.NewLogins(filepath.Join(t.TempDir(), "logins"))
	if err != nil {
		t.Fatal(err)
	}
	s.cfg.Logins = logins
	const added = domain.LoginID("lgn-work000000")
	dir, err := logins.Add(member.ID, "claude", added)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, memberhome.LoginCredentials), []byte(workLogin), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = logins.Settle(member.ID, "claude", added, memberhome.LoginIdentity{Kind: memberhome.LoginSubscription, Plan: "max"}); err != nil {
		t.Fatal(err)
	}
	claude, _ := harness.Lookup("claude")
	run := &domain.Run{ID: "run-1", MemberID: member.ID, AccountMemberID: member.ID, Harness: "claude"}
	credentials := func() (fromHome, fromLogin bool) {
		t.Helper()
		plan, planErr := s.BuildEnvironmentPlan(context.Background(), run, &domain.Workspace{ID: "ws"}, member, claude, EnvironmentPurposeRun)
		if planErr != nil {
			t.Fatal(planErr)
		}
		for _, m := range plan.Mounts {
			if m.ContainerPath == "/root/.claude/.credentials.json" {
				fromHome, fromLogin = fromHome || strings.HasPrefix(m.HostPath, s.cfg.Homes.Root()), fromLogin || m.HostPath == dir
			}
		}
		return fromHome, fromLogin
	}
	if home, login := credentials(); !home || login {
		t.Fatalf("on the member's default login: from the home %v, from the added login %v", home, login)
	}
	run.AccountLogin = added
	if home, login := credentials(); home || !login {
		t.Fatalf("moved to the added login: from the home %v, from the added login %v", home, login)
	}
}

// Each agent a member runs has a sandbox of its own, and the login of the
// other is in neither.
func TestTwoScopedAgentsOfAMemberShareNoLogin(t *testing.T) {
	t.Parallel()
	s, member, _ := scopedScheduler(t, ".claude/.credentials.json", ".claude/settings.json", ".codex/auth.json", ".codex/config.toml")
	layers := map[string]bool{}
	for agent, login := range map[string]string{"claude": ".claude/.credentials.json", "codex": ".codex/auth.json"} {
		profile, _ := harness.Lookup(agent)
		run := &domain.Run{ID: domain.RunID("run-" + agent), MemberID: member.ID, ParentRunID: "run-parent", Harness: agent}
		plan, err := s.BuildEnvironmentPlan(context.Background(), run, &domain.Workspace{ID: "ws"}, member, profile, EnvironmentPurposeRun)
		if err != nil {
			t.Fatal(err)
		}
		layers[plan.Mounts[0].HostPath] = true
		for rel, readOnly := range fromHome(t, plan, s.cfg.Homes.Root()) {
			if own := strings.HasPrefix(rel, "."+agent+"/"); !own && !strings.HasPrefix(rel, ".local/") || rel == login && readOnly {
				t.Errorf("the %s session mounts ~/%s, read-only %v", agent, rel, readOnly)
			}
		}
	}
	if len(layers) != 2 {
		t.Fatalf("the two sessions have %d homes, want one each", len(layers))
	}
}

func TestAScopedTerminalHidesEveryCredential(t *testing.T) {
	t.Parallel()
	s, member, homePath := scopedScheduler(t, ".claude/.credentials.json", ".claude.json", ".claude/backups/.claude.json.backup.1",
		".codex/auth.json", ".ssh/id_ed25519", ".config/gh/hosts.yml", ".git-credentials", ".bashrc")
	plan, err := s.BuildEnvironmentPlan(context.Background(), nil, nil, member, harness.Profile{}, EnvironmentPurposeTerminal)
	if err != nil {
		t.Fatal(err)
	}
	home := plan.Mounts[0]
	if home.HostPath != homePath || home.Overlay != "" || home.ReadOnly {
		t.Fatalf("the terminal's home is %+v, want the member home, writable", home)
	}
	hidden := home.HiddenPaths()
	for _, rel := range []string{".claude/.credentials.json", ".claude.json", ".claude/.config.json", ".claude/backups", ".codex/auth.json", ".ssh", ".config/anthropic",
		".config/gh/hosts.yml", ".git-credentials", ".config/git/credentials", ".netrc", ".local/share/opencode/auth.json",
		".docker/config.json", ".npmrc", ".yarnrc.yml", ".pypirc", ".cargo/credentials.toml", ".gem/credentials", ".aws", ".azure",
		".config/gcloud", ".kube/config", ".terraform.d/credentials.tfrc.json", ".config/glab-cli", ".config/hub"} {
		if !slices.Contains(hidden, rel) {
			t.Errorf("~/%s is not hidden from the terminal", rel)
		}
	}
	for _, rel := range []string{".bashrc", ".docker", ".cargo", ".kube", ".config"} {
		if slices.Contains(hidden, rel) {
			t.Errorf("~/%s is hidden from the terminal", rel)
		}
	}
	for _, m := range plan.Mounts[1:] {
		if strings.HasPrefix(m.HostPath, s.cfg.Homes.Root()) {
			t.Errorf("the terminal mounts ~/%s over its hidden paths", m.Subpath)
		}
	}
	for name := range plan.Env {
		if slices.Contains(carry.ForgeTokenVariables, name) {
			t.Errorf("the terminal has %s set", name)
		}
	}
}

// A git configuration that could hold or name a credential is hidden from
// the terminal, and so is every file of the home it includes.
func TestAScopedTerminalHidesAGitConfigThatHoldsACredential(t *testing.T) {
	t.Parallel()
	s, member, homePath := scopedScheduler(t)
	hidden := func(config string) []string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(homePath, ".gitconfig"), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
		plan, err := s.BuildEnvironmentPlan(context.Background(), nil, nil, member, harness.Profile{}, EnvironmentPurposeTerminal)
		if err != nil {
			t.Fatal(err)
		}
		return plan.Mounts[0].HiddenPaths()
	}
	if got := hidden("[user]\n\tname = Made Up\n\temail = made-up@example.invalid\n"); slices.Contains(got, ".gitconfig") {
		t.Error("~/.gitconfig, which holds only a name, is hidden from the terminal")
	}
	for name, config := range map[string]string{
		"a URL with a password": "[url \"https://user:made-up-password@github.com/\"]\n\tinsteadOf = https://github.com/\n",
		"a credential helper":   "[credential]\n\thelper = store\n",
		"an HTTP header":        "[http \"https://example.invalid/\"]\n\textraheader = made-up\n",
		"an include elsewhere":  "[include]\n\tpath = /etc/gitconfig-elsewhere\n",
	} {
		if got := hidden(config); !slices.Contains(got, ".gitconfig") {
			t.Errorf("~/.gitconfig with %s is not hidden from the terminal", name)
		}
	}
	if err := os.MkdirAll(filepath.Join(homePath, "work"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(homePath, ".gitconfig.local"), []byte("[includeIf \"gitdir:~/work/\"]\n\tpath = work/gitconfig\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := hidden("[user]\n\tname = Made Up\n[include]\n\tpath = ~/.gitconfig.local\n\tpath = \"/root/.gitconfig.second\"\n" +
		"\tpath = \"~/.gitconfig.third\" # made up\n\tpath = ~/.gitconfig.fourth ; made up\n\tpath = \"~/.gitconfig \\\"fifth\\\"\"\n[include] path = ~/.gitconfig.sixth\n")
	for _, rel := range []string{".gitconfig", ".gitconfig.local", ".gitconfig.second", ".gitconfig.third", ".gitconfig.fourth", `.gitconfig "fifth"`, ".gitconfig.sixth", "work/gitconfig"} {
		if !slices.Contains(got, rel) {
			t.Errorf("~/%s, a git configuration with or by an include, is not hidden from the terminal: %v", rel, got)
		}
	}
}

// The file service hides a name: where what is behind a hidden name has
// another one the terminal could read it under, the terminal does not open.
func TestAScopedTerminalDoesNotOpenOverACredentialWithAnotherName(t *testing.T) {
	t.Parallel()
	for name, arrange := range map[string]func(t *testing.T, home string) error{
		"a second name for a login": func(_ *testing.T, home string) error {
			return os.Link(filepath.Join(home, ".aws/credentials"), filepath.Join(home, "notes.txt"))
		},
		"a second name for a file of a hidden directory": func(_ *testing.T, home string) error {
			return os.Link(filepath.Join(home, ".ssh/id_ed25519"), filepath.Join(home, "key-copy"))
		},
		"a symlink where a login is kept": func(_ *testing.T, home string) error {
			if err := os.Rename(filepath.Join(home, ".npmrc"), filepath.Join(home, "dotfiles-npmrc")); err != nil {
				return err
			}
			return os.Symlink("dotfiles-npmrc", filepath.Join(home, ".npmrc"))
		},
		"a symlink on the way to a login": func(_ *testing.T, home string) error {
			if err := os.Rename(filepath.Join(home, ".docker"), filepath.Join(home, "dotfiles-docker")); err != nil {
				return err
			}
			return os.Symlink("dotfiles-docker", filepath.Join(home, ".docker"))
		},
		"a symlinked git configuration that holds a password": func(_ *testing.T, home string) error {
			if err := os.WriteFile(filepath.Join(home, "dotfiles-gitconfig"), []byte("[credential]\n\thelper = store\n"), 0o600); err != nil {
				return err
			}
			return os.Symlink("dotfiles-gitconfig", filepath.Join(home, ".gitconfig"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, member, homePath := scopedScheduler(t, ".aws/credentials", ".ssh/id_ed25519", ".npmrc", ".docker/config.json", ".bashrc")
			if _, err := s.BuildEnvironmentPlan(context.Background(), nil, nil, member, harness.Profile{}, EnvironmentPurposeTerminal); err != nil {
				t.Fatalf("a terminal over a plain home: %v", err)
			}
			if err := arrange(t, homePath); err != nil {
				t.Fatal(err)
			}
			_, err := s.BuildEnvironmentPlan(context.Background(), nil, nil, member, harness.Profile{}, EnvironmentPurposeTerminal)
			if !errors.Is(err, ErrScopedSessions) {
				t.Fatalf("the terminal's plan = %v, want a refusal", err)
			}
		})
	}
}

// A carried start under scoped sessions keeps its carried home, which holds
// nothing of the member home but the agent's login, and counts as scoped.
func TestACarriedStartUnderScopedSessionsKeepsItsCarriedHome(t *testing.T) {
	t.Parallel()
	s, member, homePath := scopedScheduler(t, ".claude/.credentials.json", ".codex/auth.json", ".ssh/id_ed25519", ".bashrc", ".local/share/claude/versions/1")
	claude, _ := harness.Lookup("claude")
	s.runs = map[domain.RunID]*supervised{"run-1": {runID: "run-1", confined: carry.Confinement{Confined: true}}}
	plan, err := s.BuildEnvironmentPlan(context.Background(), &domain.Run{ID: "run-1", MemberID: member.ID}, &domain.Workspace{ID: "ws"}, member, claude, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Confined || !plan.Scoped {
		t.Fatalf("the plan is confined %v and scoped %v, want both", plan.Confined, plan.Scoped)
	}
	if home := plan.Mounts[0]; home.HostPath != filepath.Join(s.carriedDir("run-1"), carriedEmptyDirName) || home.Overlay == "" {
		t.Fatalf("the carried start's home is %+v, want the carried overlay over an empty directory", home)
	}
	for _, m := range plan.Mounts {
		if m.HostPath == homePath && m.Subpath == "" {
			t.Errorf("the carried start mounts the whole member home at %s", m.ContainerPath)
		}
		if strings.HasPrefix(m.HostPath, homePath) && m.Subpath != ".claude/.credentials.json" {
			t.Errorf("the carried start mounts ~/%s of the member home at %s", m.Subpath, m.ContainerPath)
		}
	}
	if _, err = s.BuildEnvironmentPlan(context.Background(), &domain.Run{ID: "run-1", MemberID: member.ID, AccountMemberID: "another"}, &domain.Workspace{ID: "ws"}, member, claude, EnvironmentPurposeRun); !errors.Is(err, errForeignAccount) {
		t.Errorf("a carried start on another member's account = %v, want the scoped refusal", err)
	}
}

func TestAScopedTerminalSaysWhatItReaches(t *testing.T) {
	t.Parallel()
	s := &Scheduler{}
	if got := s.terminalShell(); !slices.Equal(got, []string{"/bin/sh", "-c", terminalLogin}) {
		t.Fatalf("without scoped sessions the terminal's shell is %q", got)
	}
	s.cfg.ScopedSessions = true
	shell := s.terminalShell()
	script, rest, _ := strings.Cut(shell[2], "\n")
	if rest != terminalLogin {
		t.Fatalf("the shell after the notice is %q", rest)
	}
	out, err := exec.Command(shell[0], append([]string{shell[1], script}, shell[3:]...)...).Output()
	if err != nil {
		t.Fatal(err)
	}
	const want = "While this terminal is open, the machine it runs on can read and change your home files. Your agent logins and the credential files Cloudfield knows of are hidden from it. Other secrets in your home are not.\n"
	if string(out) != want {
		t.Fatalf("the terminal starts with %q, want %q", out, want)
	}
}

func TestScopedSessionsRefuseWhatTheyDoNotOffer(t *testing.T) {
	t.Parallel()
	s, member, _ := scopedScheduler(t, ".claude/.credentials.json")
	claude, _ := harness.Lookup("claude")
	ws := &domain.Workspace{ID: "ws"}
	other := &domain.Run{ID: "run-1", MemberID: member.ID, AccountMemberID: "owner"}
	if _, err := s.BuildEnvironmentPlan(context.Background(), other, ws, member, claude, EnvironmentPurposeRun); !errors.Is(err, errForeignAccount) {
		t.Errorf("another member's account: %v, want a refusal", err)
	}
	s.cfg.VMUnloadAfter = 0
	if _, err := s.BuildEnvironmentPlan(context.Background(), &domain.Run{ID: "run-3"}, ws, member, claude, EnvironmentPurposeRun); !errors.Is(err, ErrScopedSessions) {
		t.Errorf("without a stop mark: %v, want a refusal", err)
	}
	s.cfg.Runtime = nil
	if _, err := s.BuildEnvironmentPlan(context.Background(), &domain.Run{ID: "run-2"}, ws, member, claude, EnvironmentPurposeRun); !errors.Is(err, ErrScopedSessions) {
		t.Errorf("without the VM runtime: %v, want a refusal", err)
	}
}

func TestScopeCheckRefusesAStrayHomeMount(t *testing.T) {
	t.Parallel()
	claude, _ := harness.Lookup("claude")
	scope, err := scopeFor(claude, false, false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	homes, homePath := "/data/homes", "/data/homes/member"
	allowed := []runtime.Mount{
		{HostPath: "/data/scratch/run-1/home", ContainerPath: "/root"},
		{HostPath: homePath, Subpath: ".claude/.credentials.json", ContainerPath: "/root/.claude/.credentials.json"},
		{HostPath: homePath, Subpath: ".claude/settings.json", ContainerPath: "/root/.claude/settings.json", ReadOnly: true},
	}
	if err = scope.check(allowed, homes, homePath); err != nil {
		t.Fatal(err)
	}
	for _, stray := range []runtime.Mount{
		{HostPath: homePath, ContainerPath: "/root"},
		{HostPath: homePath, Subpath: ".codex/auth.json", ContainerPath: "/root/.codex/auth.json", ReadOnly: true},
		{HostPath: homePath, Subpath: ".codex", ContainerPath: "/root/.codex", ReadOnly: true},
		{HostPath: homePath, Subpath: ".claude/settings.json", ContainerPath: "/root/.claude/settings.json"},
		{HostPath: homePath, Subpath: ".ssh", ContainerPath: "/root/.ssh", ReadOnly: true},
		{HostPath: "/data/homes/other", Subpath: ".claude/.credentials.json", ContainerPath: "/root/.claude/.credentials.json"},
	} {
		if err = scope.check(append(slices.Clone(allowed), stray), homes, homePath); !errors.Is(err, ErrScopedSessions) {
			t.Errorf("%+v: %v, want a refusal", stray, err)
		}
	}
}

// A workspace variable that holds a GitHub login is set empty in a scoped
// session, which has its repository's token and no other.
func TestAScopedSessionStartsWithoutAWorkspacesGitHubLogin(t *testing.T) {
	t.Parallel()
	s, member, _ := scopedScheduler(t, ".claude/.credentials.json")
	claude, _ := harness.Lookup("claude")
	ws := &domain.Workspace{ID: "ws", Environment: domain.WorkspaceEnvironment{Variables: map[string]string{
		"GH_TOKEN": "made-up-login", "GITHUB_TOKEN": "made-up-login", "GH_HOST": "github.example.com", "KEPT": "1",
	}}}
	plan, err := s.BuildEnvironmentPlan(context.Background(), &domain.Run{ID: "run-1"}, ws, member, claude, EnvironmentPurposeRun)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"GH_HOST", "GH_TOKEN", "GITHUB_TOKEN"}; !slices.Equal(plan.Emptied, want) || !plan.Scoped {
		t.Fatalf("emptied %v in a plan scoped %v, want %v", plan.Emptied, plan.Scoped, want)
	}
	for _, name := range carry.ForgeTokenVariables {
		if value, set := plan.Env[name]; name != "GIT_CONFIG_GLOBAL" && (!set || value != "") {
			t.Errorf("%s is %q, set %v; want it set empty", name, value, set)
		}
	}
	if plan.Env["KEPT"] != "1" || plan.Env["GIT_CONFIG_GLOBAL"] != "/root/.gitconfig" {
		t.Fatalf("KEPT is %q and GIT_CONFIG_GLOBAL %q", plan.Env["KEPT"], plan.Env["GIT_CONFIG_GLOBAL"])
	}
}

// A terminal left running by a server without scoped sessions shows the
// whole home: the next server, with them on, removes it and starts another.
func TestATerminalBuiltBeforeScopedSessionsIsReplaced(t *testing.T) {
	t.Parallel()
	for name, scoped := range map[string]bool{"scoped sessions turned on": true, "scoped sessions still off": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, func(c *Config) { c.Runtime = vmFakeRuntime{c.Runtime.(*fakeRuntime)} })
			first, err := e.sched.EnsureTerminal(t.Context(), e.member.ID)
			if err != nil {
				t.Fatalf("EnsureTerminal: %v", err)
			}
			if err = e.sched.Close(); err != nil {
				t.Fatal(err)
			}
			e.cfg.ScopedSessions, e.cfg.VMUnloadAfter = scoped, time.Hour
			next := e.newScheduler(t, vmFakeRuntime{e.rt}, newFakePTY())
			startScheduler(t, next)
			terminal, err := next.EnsureTerminal(t.Context(), e.member.ID)
			if err != nil {
				t.Fatalf("EnsureTerminal on the next server: %v", err)
			}
			_, gone := e.rt.get(runtime.ID(first.ContainerID))
			if kept := terminal.ContainerID == first.ContainerID; kept == scoped || (gone != nil) != scoped {
				t.Fatalf("the next server kept the terminal %v, and the first one reads %v; with scoped sessions %v", kept, gone, scoped)
			}
			info, err := e.rt.Inspect(t.Context(), runtime.ID(terminal.ContainerID))
			if err != nil || strings.HasPrefix(info.Fingerprint, scopedTerminalMark) != scoped {
				t.Fatalf("the terminal's fingerprint is %q, %v; with scoped sessions %v", info.Fingerprint, err, scoped)
			}
		})
	}
}
