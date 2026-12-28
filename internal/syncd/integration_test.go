//go:build integration

// Integration tests against a real git binary: a file:// remote stands in
// for the server's SSH transport, proving the fetch/push plumbing is
// refs-only and correct.
package syncd

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitc(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newRepoPair returns a bare "server" repo with one commit on main and a
// local clone with the bare repo as remote "cloudfield".
func newRepoPair(t *testing.T) (bare, local string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("integration test needs git: %v", err)
	}
	root := t.TempDir()
	bare = filepath.Join(root, "server.git")
	seed := filepath.Join(root, "seed")
	local = filepath.Join(root, "local")
	gitc(t, root, "init", "--bare", bare)
	gitc(t, root, "init", "-b", "main", seed)
	if err := os.WriteFile(filepath.Join(seed, "f.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitc(t, seed, "add", ".")
	gitc(t, seed, "commit", "-m", "init")
	gitc(t, seed, "push", bare, "main:main")
	gitc(t, root, "clone", "-b", "main", bare, local)
	gitc(t, local, "remote", "rename", "origin", "cloudfield")
	return bare, local
}

// serverCommit adds a commit to branch in the bare repo via a throwaway
// worktree push, mimicking the server publishing a run branch.
func serverCommit(t *testing.T, bare, branch, file string) string {
	t.Helper()
	work := t.TempDir()
	gitc(t, filepath.Dir(work), "clone", bare, work)
	if err := os.WriteFile(filepath.Join(work, file), []byte(file+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitc(t, work, "checkout", "-b", branch)
	gitc(t, work, "add", ".")
	gitc(t, work, "commit", "-m", "agent work")
	gitc(t, work, "push", bare, branch+":"+branch)
	return gitc(t, work, "rev-parse", "HEAD")
}

func TestIntegrationFetchRunsIsRefsOnly(t *testing.T) {
	bare, local := newRepoPair(t)
	sha := serverCommit(t, bare, "cloudfield/run-r1-fix-auth", "agent.txt")

	d, err := New(Config{Server: "unused:1", RepoPath: local})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.fetchRuns(context.Background()); err != nil {
		t.Fatalf("fetchRuns: %v", err)
	}

	got := gitc(t, local, "rev-parse", "refs/remotes/cloudfield/cloudfield/run-r1-fix-auth")
	if got != sha {
		t.Errorf("remote-tracking ref = %s, want %s", got, sha)
	}
	// Refs only: no local branch, clean working tree, no agent file.
	if out := gitc(t, local, "status", "--porcelain"); out != "" {
		t.Errorf("working tree dirtied by fetch:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(local, "agent.txt")); !os.IsNotExist(err) {
		t.Error("fetch materialized an agent file in the working tree")
	}
	if out := gitc(t, local, "branch", "--list", "cloudfield/run-*"); out != "" {
		t.Errorf("fetch created local branches:\n%s", out)
	}

	// A run branch appearing after the first fetch still syncs.
	sha2 := serverCommit(t, bare, "cloudfield/run-r1-fix-auth-v2", "more.txt")
	if err := d.fetchRuns(context.Background()); err != nil {
		t.Fatalf("second fetchRuns: %v", err)
	}
	if got := gitc(t, local, "rev-parse", "refs/remotes/cloudfield/cloudfield/run-r1-fix-auth-v2"); got != sha2 {
		t.Errorf("second ref = %s, want %s", got, sha2)
	}

	sha3 := serverCommit(t, bare, "cloudfield/run-r2-fix-auth", "renamed.txt")
	if err := d.fetchRuns(context.Background()); err != nil {
		t.Fatalf("third fetchRuns: %v", err)
	}
	if got := gitc(t, local, "rev-parse", "refs/remotes/cloudfield/cloudfield/run-r2-fix-auth"); got != sha3 {
		t.Errorf("cloudfield ref = %s, want %s", got, sha3)
	}
	if out := gitc(t, local, "branch", "--list", "cloudfield/run-*"); out != "" {
		t.Errorf("fetch created local branches:\n%s", out)
	}
}

// A branch an agent named while no daemon ran syncs at the first fetch,
// and the name it had before a rename leaves no remote-tracking ref that
// keeps a branch named under it from syncing.
func TestIntegrationFetchRunsFetchesNamedBranches(t *testing.T) {
	bare, local := newRepoPair(t)
	sha := serverCommit(t, bare, "cloudfield/fix-login", "agent.txt")
	d, err := New(Config{Server: "unused:1", RepoPath: local})
	if err != nil {
		t.Fatal(err)
	}
	if err = d.fetchRuns(context.Background()); err != nil {
		t.Fatalf("fetchRuns: %v", err)
	}
	if got := gitc(t, local, "rev-parse", "refs/remotes/cloudfield/cloudfield/fix-login"); got != sha {
		t.Errorf("named branch's remote-tracking ref = %s, want %s", got, sha)
	}
	if out := gitc(t, local, "branch", "--list", "cloudfield/*"); out != "" {
		t.Errorf("fetch created local branches:\n%s", out)
	}

	gitc(t, bare, "update-ref", "-d", "refs/heads/cloudfield/fix-login")
	gitc(t, bare, "update-ref", "refs/heads/cloudfield/fix-login/redirect", sha)
	if err = d.fetchRuns(context.Background()); err != nil {
		t.Fatalf("fetchRuns after the rename: %v", err)
	}
	if got := gitc(t, local, "rev-parse", "refs/remotes/cloudfield/cloudfield/fix-login/redirect"); got != sha {
		t.Errorf("renamed branch's remote-tracking ref = %s, want %s", got, sha)
	}
}

// A session branch named outside cloudfield/ syncs too, and a rename away
// from such a name prunes its remote-tracking ref.
func TestIntegrationFetchRunsFetchesAnyName(t *testing.T) {
	bare, local := newRepoPair(t)
	nested := serverCommit(t, bare, "fix/login", "nested.txt")
	top := serverCommit(t, bare, "clo-147-names", "top.txt")
	gitc(t, local, "remote", "set-head", "cloudfield", "main")
	d, err := New(Config{Server: "unused:1", RepoPath: local})
	if err != nil {
		t.Fatal(err)
	}
	if err = d.fetchRuns(context.Background()); err != nil {
		t.Fatalf("fetchRuns: %v", err)
	}
	for ref, want := range map[string]string{"fix/login": nested, "clo-147-names": top} {
		if got := gitc(t, local, "rev-parse", "--verify", "--quiet", "refs/remotes/cloudfield/"+ref); got != want {
			t.Errorf("remote-tracking ref of %s = %q, want %s", ref, got, want)
		}
	}
	if out := gitc(t, local, "branch", "--list", "fix/*", "clo-147-*"); out != "" {
		t.Errorf("fetch created local branches:\n%s", out)
	}

	gitc(t, bare, "update-ref", "-d", "refs/heads/clo-147-names")
	gitc(t, bare, "update-ref", "refs/heads/clo-147-names-v2", top)
	if err = d.fetchRuns(context.Background()); err != nil {
		t.Fatalf("fetchRuns after the rename: %v", err)
	}
	if out := gitc(t, local, "for-each-ref", "refs/remotes/cloudfield/clo-147-names"); out != "" {
		t.Errorf("old name's remote-tracking ref survived the rename: %s", out)
	}
	if got := gitc(t, local, "rev-parse", "refs/remotes/cloudfield/clo-147-names-v2"); got != top {
		t.Errorf("renamed branch's remote-tracking ref = %s, want %s", got, top)
	}
	if out := gitc(t, local, "symbolic-ref", "refs/remotes/cloudfield/HEAD"); out != "refs/remotes/cloudfield/main" {
		t.Errorf("refs/remotes/cloudfield/HEAD = %q, want refs/remotes/cloudfield/main", out)
	}
}

// A remote whose own fetch mapping writes the base branch leaves the local
// base branch alone, checked out or not, and session branches still sync.
func TestIntegrationFetchRunsIgnoresRemoteFetchMapping(t *testing.T) {
	for _, checkedOut := range []bool{false, true} {
		bare, local := newRepoPair(t)
		gitc(t, local, "config", "remote.cloudfield.fetch", "+refs/heads/main:refs/heads/main")
		if err := os.WriteFile(filepath.Join(local, "f.txt"), []byte("unpushed\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitc(t, local, "commit", "-am", "unpushed base work")
		tip := gitc(t, local, "rev-parse", "HEAD")
		if !checkedOut {
			gitc(t, local, "checkout", "-b", "other")
		}
		sha := serverCommit(t, bare, "fix/login", "agent.txt")
		d, err := New(Config{Server: "unused:1", RepoPath: local})
		if err != nil {
			t.Fatal(err)
		}
		if err = d.fetchRuns(context.Background()); err != nil {
			t.Fatalf("checked out %v: fetchRuns: %v", checkedOut, err)
		}
		if got := gitc(t, local, "rev-parse", "refs/heads/main"); got != tip {
			t.Errorf("checked out %v: local main = %s, want the unpushed %s", checkedOut, got, tip)
		}
		if got := gitc(t, local, "rev-parse", "refs/remotes/cloudfield/fix/login"); got != sha {
			t.Errorf("checked out %v: session branch's remote-tracking ref = %s, want %s", checkedOut, got, sha)
		}
	}
}

func TestIntegrationPushBase(t *testing.T) {
	bare, local := newRepoPair(t)
	d, err := New(Config{Server: "unused:1", RepoPath: local})
	if err != nil {
		t.Fatal(err)
	}

	// Nothing new: push succeeds (up to date) and records the tip.
	if err := d.pushBase(context.Background()); err != nil {
		t.Fatalf("pushBase (up to date): %v", err)
	}

	if err := os.WriteFile(filepath.Join(local, "f.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitc(t, local, "add", ".")
	gitc(t, local, "commit", "-m", "local base update")
	tip := gitc(t, local, "rev-parse", "HEAD")

	if err := d.pushBase(context.Background()); err != nil {
		t.Fatalf("pushBase: %v", err)
	}
	if got := gitc(t, bare, "rev-parse", "refs/heads/main"); got != tip {
		t.Errorf("server main = %s, want %s", got, tip)
	}
	// Tip unchanged: the next poll is a no-op (lastPushed short-circuit).
	if err := d.pushBase(context.Background()); err != nil {
		t.Fatalf("pushBase (no-op): %v", err)
	}
	if d.lastPushed != tip {
		t.Errorf("lastPushed = %s, want %s", d.lastPushed, tip)
	}
}
