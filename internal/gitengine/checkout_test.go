package gitengine

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

func runCheckoutGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0",
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, output)
	}
	return strings.TrimSpace(string(output))
}

// hostileCheckout builds a run checkout whose .git/config, .gitattributes
// and .git/info/attributes all try to make the server run a program of the
// agent's choosing during CommitAll. Each planted program writes a marker
// file; CommitAll must leave every marker unwritten.
type hostileCheckout struct {
	path    string
	markers map[string]string
}

func newHostileCheckout(t *testing.T, e *Engine, run domain.RunID) hostileCheckout {
	t.Helper()
	checkout := filepath.Join(e.cfg.CheckoutsDir, string(run))
	if err := os.MkdirAll(checkout, 0o755); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "init", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(checkout, "payload"), []byte("before\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "add", "-A")
	runCheckoutGit(t, checkout, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", "initial")

	markerDir := t.TempDir()
	markers := map[string]string{
		"hook":   filepath.Join(markerDir, "hook-ran"),
		"filter": filepath.Join(markerDir, "filter-ran"),
		"gpg":    filepath.Join(markerDir, "gpg-ran"),
	}
	hooks := filepath.Join(markerDir, "hooks")
	if err := os.Mkdir(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(hooks, "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nprintf hook > "+markers["hook"]+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	clean := filepath.Join(markerDir, "clean-filter")
	if err := os.WriteFile(clean, []byte("#!/bin/sh\nprintf filter > "+markers["filter"]+"\ncat\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A signing program the agent chose: git would run it as the server
	// unless CommitAll pins gpg.format, gpg.ssh.program and commit.gpgsign
	// itself. Each planted value is the opposite of the pin, so dropping
	// any one of the three shows up here.
	signer := filepath.Join(markerDir, "signer")
	if err := os.WriteFile(signer, []byte("#!/bin/sh\nprintf gpg > "+markers["gpg"]+"\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "config", "core.hooksPath", hooks)
	runCheckoutGit(t, checkout, "config", "filter.hostile.clean", clean)
	runCheckoutGit(t, checkout, "config", "filter.hostile.required", "true")
	runCheckoutGit(t, checkout, "config", "commit.gpgsign", "false")
	runCheckoutGit(t, checkout, "config", "gpg.format", "openpgp")
	runCheckoutGit(t, checkout, "config", "gpg.program", signer)
	runCheckoutGit(t, checkout, "config", "gpg.ssh.program", signer)
	if err := os.WriteFile(filepath.Join(checkout, ".gitattributes"), []byte("payload filter=hostile\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// GIT_ATTR_SOURCE does not cover .git/info/attributes; CommitAll must
	// drop it rather than let it select the filter.
	if err := os.MkdirAll(filepath.Join(checkout, ".git", "info"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(checkout, ".git", "info", "attributes"), []byte("payload filter=hostile\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(checkout, "payload"), []byte("after\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return hostileCheckout{path: checkout, markers: markers}
}

func (h hostileCheckout) assertNothingRan(t *testing.T) {
	t.Helper()
	for name, marker := range h.markers {
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Errorf("planted %s program ran, marker stat = %v", name, err)
		}
	}
}

func TestCommitAllIgnoresCheckoutHooksAndFilters(t *testing.T) {
	e := newUnitEngine(t)
	hostile := newHostileCheckout(t, e, "run-hostile")
	// The keyless path pins commit.gpgsign=false, so this checkout asks
	// for the opposite: dropping the pin makes the commit fail here.
	runCheckoutGit(t, hostile.path, "config", "commit.gpgsign", "true")

	commit, err := e.CommitAll(t.Context(), domain.RunID("run-hostile"), "server commit", domain.GitIdentity{}, nil)
	if err != nil {
		t.Fatalf("CommitAll: %v", err)
	}
	if commit == "" {
		t.Fatal("CommitAll returned an empty commit")
	}
	hostile.assertNothingRan(t)
	if got := runCheckoutGit(t, hostile.path, "show", "--format=", "--no-ext-diff", "HEAD:payload"); got != "after" {
		t.Fatalf("committed payload = %q, want after", got)
	}
	if got := runCheckoutGit(t, hostile.path, "show", "--format=", "--no-ext-diff", "HEAD:.gitattributes"); got != "payload filter=hostile" {
		t.Fatalf("committed attributes = %q, want hostile attribute", got)
	}
	// Without a key the commit is unsigned, whatever the checkout's own
	// config asked for.
	if got := runCheckoutGit(t, hostile.path, "log", "-1", "--format=%G?"); got != "N" {
		t.Fatalf("signature status = %q, want N (unsigned)", got)
	}
}

// The member's key signs the commit, the checkout's planted signing
// program still never runs, and nothing of the key is left on disk.
func TestCommitAllSignsWithTheMemberKey(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen is not on PATH")
	}
	e := newUnitEngine(t)
	hostile := newHostileCheckout(t, e, "run-signed")

	keyDir := t.TempDir()
	keyPath := filepath.Join(keyDir, "signing")
	sign := exec.CommandContext(t.Context(), "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "cloudfield member-1", "-f", keyPath)
	if out, err := sign.CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v: %s", err, out)
	}
	key, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := os.ReadFile(keyPath + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	author := domain.GitIdentity{Name: "Ada Lovelace", Email: "ada@example.com"}
	t.Setenv("TMPDIR", t.TempDir())
	before := tempSigningKeyFiles(t)

	commit, err := e.CommitAll(t.Context(), domain.RunID("run-signed"), "server commit", author, key)
	if err != nil {
		t.Fatalf("CommitAll: %v", err)
	}
	if commit == "" {
		t.Fatal("CommitAll returned an empty commit")
	}
	hostile.assertNothingRan(t)

	allowed := filepath.Join(keyDir, "allowed_signers")
	if err := os.WriteFile(allowed, []byte(author.Email+" "+string(pub)), 0o600); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, hostile.path, "-c", "gpg.format=ssh", "-c", "gpg.ssh.program=ssh-keygen",
		"-c", "gpg.ssh.allowedSignersFile="+allowed, "verify-commit", commit)

	if after := tempSigningKeyFiles(t); len(after) != len(before) {
		t.Errorf("staged signing keys left behind: %v, want %v", after, before)
	}
}

// A member home is agent-writable, so the key CommitAll is handed can be
// one that needs a passphrase. ssh-keygen then asks for it, and with a
// controlling terminal on the server it asks on /dev/tty and waits there
// forever; gitEnv's askpass pair is what turns that into an error. The
// commit fails either way, and leaves no copy of the key behind.
func TestCommitAllFailsFastOnAPassphraseProtectedKey(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen is not on PATH")
	}
	e := newUnitEngine(t)
	hostile := newHostileCheckout(t, e, "run-locked")
	keyPath := filepath.Join(t.TempDir(), "signing")
	gen := exec.CommandContext(t.Context(), "ssh-keygen", "-q", "-t", "ed25519",
		"-N", "secret", "-C", "cloudfield member-1", "-f", keyPath)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v: %s", err, out)
	}
	key, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", t.TempDir())
	before := tempSigningKeyFiles(t)

	type outcome struct {
		commit string
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		commit, commitErr := e.CommitAll(t.Context(), domain.RunID("run-locked"), "server commit", domain.GitIdentity{}, key)
		done <- outcome{commit, commitErr}
	}()
	select {
	case got := <-done:
		if got.err == nil {
			t.Fatalf("CommitAll with a passphrase-protected key = %q, want git's error", got.commit)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("CommitAll blocked on a passphrase prompt")
	}
	hostile.assertNothingRan(t)
	if after := tempSigningKeyFiles(t); len(after) != len(before) {
		t.Errorf("staged signing keys left behind: %v, want %v", after, before)
	}
}

// tempSigningKeyFiles lists the signing key files CommitAll stages in the
// server's temp directory, so a test can see one is not left behind. A
// caller sets TMPDIR to a directory of its own first: CI runs this
// package's tests in several processes at once, and another one's commit
// stages a key too.
func tempSigningKeyFiles(t *testing.T) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(os.TempDir(), "cloudfield-signing-*"))
	if err != nil {
		t.Fatal(err)
	}
	return matches
}

// A run checkout's `origin` remote is where a push or a pull request from
// inside the run goes. The clone points it at the server-side bare repo
// path, which does not exist in the run container, so a workspace origin
// has to replace it - and no workspace origin has to leave it alone.
func TestCreateRunCheckoutPointsOriginAtTheWorkspaceUpstream(t *testing.T) {
	e := newUnitEngine(t)
	ctx := t.Context()
	repo, err := e.InitWorkspaceRepo(ctx, "ws1")
	if err != nil {
		t.Fatalf("InitWorkspaceRepo: %v", err)
	}
	seedBareMain(t, e, "ws1")

	const upstream = "https://github.com/acme/app.git"
	withOrigin, _, err := e.CreateRunCheckout(ctx, "ws1", "run-origin", "main", "push me", upstream)
	if err != nil {
		t.Fatalf("CreateRunCheckout with an origin: %v", err)
	}
	if got := runCheckoutGit(t, withOrigin, "remote", "get-url", "origin"); got != upstream {
		t.Errorf("origin = %q, want %q", got, upstream)
	}

	bare, _, err := e.CreateRunCheckout(ctx, "ws1", "run-bare", "main", "no upstream", "")
	if err != nil {
		t.Fatalf("CreateRunCheckout without an origin: %v", err)
	}
	if got := runCheckoutGit(t, bare, "remote", "get-url", "origin"); got != repo {
		t.Errorf("origin = %q, want the clone's own %q", got, repo)
	}
}

// CreateRunCheckoutAt pins the captured commit even if the workspace branch
// moves before provisioning reaches the checkout.
// A failure to set the origin remote becomes the session's failure reason,
// which every reader of the workspace sees: it must keep git's own error and
// leave out the origin, which git repeats and which may hold a credential.
func TestCreateRunCheckoutLeavesTheOriginOutOfItsError(t *testing.T) {
	e := newUnitEngine(t)
	ctx := t.Context()
	if _, err := e.InitWorkspaceRepo(ctx, "ws1"); err != nil {
		t.Fatalf("InitWorkspaceRepo: %v", err)
	}
	seedBareMain(t, e, "ws1")
	useGitWrapper(t, e, filepath.Join(t.TempDir(), "git-wrapper"),
		"case \"$*\" in *'remote set-url'*) for last; do :; done; echo \"fatal: could not set 'remote.origin.url' to '$last'\" >&2; exit 128;; esac")

	const origin = "https://ada:not-a-real-value@git.example.test/acme/app.git"
	_, _, err := e.CreateRunCheckout(ctx, "ws1", "run-origin", "main", "push me", origin)
	if err == nil {
		t.Fatal("CreateRunCheckout succeeded with a failing remote set-url")
	}
	if strings.Contains(err.Error(), "not-a-real-value") || strings.Contains(err.Error(), "git.example.test") {
		t.Fatalf("error names the origin: %v", err)
	}
	if !strings.Contains(err.Error(), "could not set 'remote.origin.url' to '<origin>'") || !strings.Contains(err.Error(), "exit status 128") {
		t.Fatalf("error lost git's own message: %v", err)
	}
}

func TestSourceComparisonDoesNotUseWorkspaceNamesake(t *testing.T) {
	e := newUnitEngine(t)
	ctx := t.Context()
	repo, err := e.InitWorkspaceRepo(ctx, "ws1")
	if err != nil {
		t.Fatal(err)
	}
	seedBareMain(t, e, "ws1")
	local := commitOn(t, repo, "main", "release", "workspace.txt")
	source := commitOn(t, repo, "main", "incoming", "source.txt")
	upstream := filepath.Join(t.TempDir(), "upstream.git")
	runCheckoutGit(t, repo, "clone", "--bare", repo, upstream)
	runCheckoutGit(t, upstream, "update-ref", "refs/heads/release", source)
	checkout, backup, err := e.CreateRunCheckoutAt(ctx, "ws1", "run-source", source, "release", domain.DefaultBranchPrefix, "backport", upstream, false)
	if err != nil {
		t.Fatal(err)
	}
	r := &domain.Run{ID: "run-source", WorkspaceID: "ws1", Branch: backup, BaseBranch: "release", BaseCommit: source}
	for _, how := range []string{"fresh", "recreated"} {
		if how == "recreated" {
			if err = e.RemoveRunCheckout(ctx, r.ID); err != nil {
				t.Fatal(err)
			}
			if _, err = e.ReopenRunCheckout(ctx, r, map[domain.WorkspaceID]string{"ws1": upstream}, false, false, ""); err != nil {
				t.Fatal(err)
			}
		}
		if got := e.upstreamTip(checkout, "release"); got != "" && got != source {
			t.Fatalf("%s checkout compares with %s, want %s or the fork point", how, got, source)
		}
		runCheckoutGit(t, checkout, "fetch", "origin", "release")
		if got := e.upstreamTip(checkout, "release"); got != source {
			t.Fatalf("%s checkout after fetch compares with %s, want %s", how, got, source)
		}
	}
	if got := runCheckoutGit(t, repo, "rev-parse", "release"); got != local {
		t.Fatalf("workspace release moved to %s", got)
	}
}

func TestCreateRunCheckoutAtPinsCapturedCommit(t *testing.T) {
	e := newUnitEngine(t)
	ctx := t.Context()
	repo, err := e.InitWorkspaceRepo(ctx, "ws1")
	if err != nil {
		t.Fatalf("InitWorkspaceRepo: %v", err)
	}
	seedBareMain(t, e, "ws1")
	first := runCheckoutGit(t, repo, "rev-parse", "--verify", "refs/heads/main")

	source := filepath.Join(t.TempDir(), "source")
	runCheckoutGit(t, t.TempDir(), "clone", repo, source)
	if writeErr := os.WriteFile(filepath.Join(source, "second.txt"), []byte("two\n"), 0o644); writeErr != nil {
		t.Fatal(writeErr)
	}
	runCheckoutGit(t, source, "add", "-A")
	runCheckoutGit(t, source, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", "second")
	runCheckoutGit(t, source, "push", "origin", "HEAD:refs/heads/main")
	second := runCheckoutGit(t, repo, "rev-parse", "--verify", "refs/heads/main")
	if second == first {
		t.Fatal("workspace branch did not move")
	}

	checkout, _, err := e.CreateRunCheckoutAt(ctx, "ws1", "run-at", first, "main", domain.DefaultBranchPrefix, "captured base", "", false)
	if err != nil {
		t.Fatalf("CreateRunCheckoutAt: %v", err)
	}
	if got := runCheckoutGit(t, checkout, "rev-parse", "--verify", "HEAD"); got != first {
		t.Fatalf("checkout HEAD = %q, want captured commit %q", got, first)
	}
	if got, _ := e.git(ctx, checkout, "config", cfgBase); got != first {
		t.Fatalf("%s = %q, want captured commit %q", cfgBase, got, first)
	}
	if old, oldErr := e.git(ctx, checkout, "config", "--get-regexp", `^cloudfield\.`); oldErr == nil {
		t.Errorf("a new checkout carries the keys of earlier releases: %s", old)
	}
	meta, err := e.readRunMeta("run-at")
	if err != nil {
		t.Fatalf("readRunMeta: %v", err)
	}
	if meta.Base != first {
		t.Fatalf("session metadata base = %q, want captured commit %q", meta.Base, first)
	}

	for _, invalid := range []string{first[:7], strings.Repeat("a", 40)} {
		if _, _, err := e.CreateRunCheckoutAt(ctx, "ws1", domain.RunID("invalid-"+invalid[:4]), invalid, "main", domain.DefaultBranchPrefix, "invalid", "", false); err == nil {
			t.Errorf("CreateRunCheckoutAt(%q) succeeded, want invalid commit error", invalid)
		}
	}
}

// HostCheckout decides whether a sandbox may go without its capture, so it
// is true only for a checkout the server can see is its own directory.
func TestHostCheckoutIsFalseUnlessTheServerHoldsTheCheckout(t *testing.T) {
	e := newUnitEngine(t)
	ctx := t.Context()
	repo, err := e.InitWorkspaceRepo(ctx, "ws1")
	if err != nil {
		t.Fatal(err)
	}
	seedBareMain(t, e, "ws1")
	base := runCheckoutGit(t, repo, "rev-parse", "--verify", "refs/heads/main")
	if _, _, err = e.CreateRunCheckoutAt(ctx, "ws1", "run-host", base, "main", domain.DefaultBranchPrefix, "a task", "", false); err != nil {
		t.Fatal(err)
	}
	if !e.HostCheckout("run-host") {
		t.Fatal("a checkout directory on the server is not reported as one")
	}
	meta, err := e.readRunMeta("run-host")
	if err != nil {
		t.Fatal(err)
	}
	meta.VM = true
	if err = e.writeRunMeta("run-host", meta); err != nil {
		t.Fatal(err)
	}
	if e.HostCheckout("run-host") {
		t.Fatal("a checkout on its VM's disk is reported as on the server")
	}
	path, err := e.runMetaPath("run-host")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if e.HostCheckout("run-host") || e.HostCheckout("run-unknown") {
		t.Fatal("a checkout whose record cannot be read, or an unknown one, is reported as on the server")
	}
}

// seedBareMain gives the workspace bare repo one commit on main, which is
// the base branch CreateRunCheckout cuts from.
func seedBareMain(t *testing.T, e *Engine, ws domain.WorkspaceID) {
	t.Helper()
	repo, err := e.repoPath(ws)
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	runCheckoutGit(t, work, "init", "--initial-branch=main", work)
	if err := os.WriteFile(filepath.Join(work, "file.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, work, "add", "-A")
	runCheckoutGit(t, work, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", "initial")
	runCheckoutGit(t, work, "push", repo, "main")
}

func TestNewSessionBranchesStartWithCloudfield(t *testing.T) {
	e := newUnitEngine(t)
	ctx := t.Context()
	if _, err := e.InitWorkspaceRepo(ctx, "ws1"); err != nil {
		t.Fatalf("InitWorkspaceRepo: %v", err)
	}
	seedBareMain(t, e, "ws1")

	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run-7k2m9q4xbd", "main", "Fix the bug", "")
	if err != nil {
		t.Fatalf("CreateRunCheckout: %v", err)
	}
	if want := "cloudfield/fix-the-bug"; branch != want {
		t.Errorf("branch = %q, want %q", branch, want)
	}
	if got := runCheckoutGit(t, checkout, "symbolic-ref", "--short", "HEAD"); got != branch {
		t.Errorf("checkout is on %q, want %q", got, branch)
	}
}

// A branch named cloudfield takes the path git would need for the
// refs/heads/cloudfield/ directory, so sessions there fall back to cloudfield/run-
// rather than failing to start.
func TestWorkspaceWithACloudfieldBranchKeepsTheCloudfieldPrefix(t *testing.T) {
	e := newUnitEngine(t)
	ctx := t.Context()
	repo, err := e.InitWorkspaceRepo(ctx, "forked")
	if err != nil {
		t.Fatalf("InitWorkspaceRepo: %v", err)
	}
	seedBareMain(t, e, "forked")
	runCheckoutGit(t, repo, "branch", "cloudfield", "main")

	_, branch, err := e.CreateRunCheckout(ctx, "forked", "run-7k2m9q4xbd", "main", "Fix the bug", "")
	if err != nil {
		t.Fatalf("CreateRunCheckout: %v", err)
	}
	if want := "cloudfield/run-fix-the-bug"; branch != want {
		t.Errorf("branch = %q, want %q", branch, want)
	}
	if _, err := e.WorkspaceBranchCommit(ctx, "forked", branch); err != nil {
		t.Errorf("WorkspaceBranchCommit(%q): %v; want the branch reserved", branch, err)
	}
}

// raceGit points e at a git that counts its clones and fails the first one
// with stderr, exiting 128 as git's die() does, then runs the real git. An
// empty stderr fails none.
func raceGit(t *testing.T, e *Engine, stderr string) (clones func() int) {
	t.Helper()
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	count, failed := filepath.Join(dir, "clones"), filepath.Join(dir, "failed")
	script := "#!/bin/sh\n" +
		"case \" $* \" in *\" clone \"*)\n" +
		"  echo clone >> '" + count + "'\n" +
		"  if [ ! -e '" + failed + "' ]; then : > '" + failed + "'; echo \"" + stderr + "\" >&2; exit 128; fi;;\n" +
		"esac\n" +
		"exec '" + gitBin + "' \"$@\"\n"
	wrapper := filepath.Join(dir, "git")
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if stderr == "" {
		if err := os.WriteFile(failed, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e.cfg.GitPath = wrapper
	return func() int {
		data, err := os.ReadFile(count)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(data), "clone\n")
	}
}

func TestLaunchCloneRetriesAWalkLostToAConcurrentWrite(t *testing.T) {
	for _, c := range []struct {
		lost     string
		prepared bool
	}{
		{"fatal: hardlink different from source at '/checkouts/run/.git/objects/pack/tmp_pack_X'", false},
		{"fatal: hardlink different from source at '/checkouts/run/.git/objects/pack/tmp_pack_X'", true},
		{"fatal: Invalid path '/repos/ws1.git/objects/tmp_objdir-incoming-X': No such file or directory", false},
	} {
		lost, prepared := c.lost, c.prepared
		e := newUnitEngine(t)
		seedEvidenceWorkspace(t, e, "ws1")
		repo, err := e.repoPath("ws1")
		if err != nil {
			t.Fatal(err)
		}
		base, err := e.git(t.Context(), repo, "rev-parse", "main")
		if err != nil {
			t.Fatal(err)
		}
		clones := raceGit(t, e, lost)
		if prepared {
			err = e.fillPreparedCheckout(t.Context(), "ws1", repo, base, filepath.Join(t.TempDir(), "prepared"), os.Getuid(), os.Getgid())
		} else {
			_, _, err = e.CreateRunCheckout(t.Context(), "ws1", "run1", "main", "launch", "")
		}
		if err != nil {
			t.Fatalf("prepared %v: a clone that lost its walk once failed the launch: %v", prepared, err)
		}
		if n := clones(); n != 2 {
			t.Fatalf("prepared %v, %q: %d clones, want 2", prepared, lost, n)
		}
	}
}

func TestLaunchCloneDoesNotRetryOtherErrors(t *testing.T) {
	for _, stderr := range []string{
		"fatal: repository '/repos/ws1.git' does not exist",
		"fatal: failed to create link '/checkouts/run/.git/objects/pack/pack-X.pack': Invalid cross-device link",
		"fatal: Invalid path '/repos/ws1.git/refs/heads/x': No such file or directory",
	} {
		e := newUnitEngine(t)
		seedEvidenceWorkspace(t, e, "ws1")
		clones := raceGit(t, e, stderr)
		_, _, err := e.CreateRunCheckout(t.Context(), "ws1", "run1", "main", "launch", "")
		if err == nil || !strings.Contains(err.Error(), stderr) {
			t.Fatalf("CreateRunCheckout = %v, want git's own %q", err, stderr)
		}
		if n := clones(); n != 1 {
			t.Fatalf("%q: %d clones, want 1", stderr, n)
		}
	}
	e := newUnitEngine(t)
	clones := raceGit(t, e, "")
	missing := filepath.Join(t.TempDir(), "missing.git")
	err := e.fillPreparedCheckout(t.Context(), "ws1", missing, strings.Repeat("0", 40), filepath.Join(t.TempDir(), "prepared"), os.Getuid(), os.Getgid())
	if err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("clone of a missing repository = %v, want git's error", err)
	}
	if n := clones(); n != 1 {
		t.Fatalf("clone of a missing repository ran %d times, want 1", n)
	}
}

// TestPublishRefusesABranchTheWorkspaceCannotRead commits a new file in a
// checkout whose fork-point tree object was rewritten to list that file:
// the branch is not published, and the workspace repository stays whole and
// gets no object file, however often the publish is tried.
func TestPublishRefusesABranchTheWorkspaceCannotRead(t *testing.T) {
	e := newUnitEngine(t)
	ctx := t.Context()
	seedEvidenceWorkspace(t, e, "ws1")
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "publish", "")
	if err != nil {
		t.Fatal(err)
	}
	base := runCheckoutGit(t, checkout, "rev-parse", "HEAD^{tree}")
	putFile(t, filepath.Join(checkout, "y.txt"), "new\n")
	runCheckoutGit(t, checkout, "add", "y.txt")
	runCheckoutGit(t, checkout, "-c", "user.name=In", "-c", "user.email=in@example.test", "commit", "-q", "-m", "y")
	commit := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	tree, err := exec.Command("git", "-C", checkout, "cat-file", "tree", "HEAD^{tree}").Output()
	if err != nil {
		t.Fatal(err)
	}
	var loose bytes.Buffer
	z := zlib.NewWriter(&loose)
	_, err = fmt.Fprintf(z, "tree %d\x00%s", len(tree), tree)
	if err = errors.Join(err, z.Close()); err != nil {
		t.Fatal(err)
	}
	object := filepath.Join(checkout, ".git", "objects", base[:2], base[2:])
	if _, err = os.Stat(object); err != nil {
		t.Fatalf("the fork-point tree is not a loose object of the checkout: %v", err)
	}
	if err = errors.Join(os.WriteFile(object+".tmp", loose.Bytes(), 0o444), os.Rename(object+".tmp", object)); err != nil {
		t.Fatal(err)
	}
	repo, err := e.existingRepoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	files := func() string {
		var paths []string
		walkErr := filepath.WalkDir(filepath.Join(repo, "objects"), func(path string, _ fs.DirEntry, err error) error {
			paths = append(paths, path)
			return err
		})
		if walkErr != nil {
			t.Fatal(walkErr)
		}
		return strings.Join(paths, "\n")
	}
	before := files()
	for range 2 {
		tip, publishErr := e.PublishRunBranch(ctx, "run1")
		if publishErr == nil {
			t.Errorf("published %s, which names an object the workspace repository lacks", tip)
		}
	}
	if after := files(); after != before {
		t.Errorf("the refused publishes left files in the workspace repository:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if _, err = e.git(ctx, repo, "rev-list", "--objects", "--all"); err != nil {
		t.Fatalf("the workspace repository is incomplete: %v", err)
	}
	if got, _ := e.git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); got == commit {
		t.Fatal("the session branch names the new commit")
	}
}
