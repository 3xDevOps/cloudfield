package localops

import (
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/cli"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// git runs one git command in dir, failing the test on error.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(cmd.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.invalid",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.invalid",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// worktreePath is the path git prints for a worktree, asked of git
// itself. Rebuilding it from what Go was handed is not portable: on
// Windows git prints forward slashes and the long name of a temp
// directory Go names in its 8.3 short form (RUNNER~1), and on macOS it
// prints the path behind the /var symlink. Both sides of the comparison
// are then git's own spelling, whatever the platform.
func worktreePath(t *testing.T, dir string) string {
	t.Helper()
	return git(t, dir, "rev-parse", "--show-toplevel")
}

// requireGit skips when git is not installed.
func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
}

// scratchRepos builds a remote repo with one commit on branch and an
// empty local clone target, returning (local, remote).
func scratchRepos(t *testing.T, branch string) (string, string) {
	t.Helper()
	remote := t.TempDir()
	git(t, remote, "init", "-b", branch)
	if err := writeTestFile(filepath.Join(remote, "f.txt"), "hello\n"); err != nil {
		t.Fatal(err)
	}
	git(t, remote, "add", "f.txt")
	git(t, remote, "commit", "-m", "initial")

	local := t.TempDir()
	git(t, local, "init", "-b", branch)
	return local, remote
}

func TestPullFetchLandsTrackingRef(t *testing.T) {
	requireGit(t)
	local, remote := scratchRepos(t, "run-branch")

	ref, output, err := pullFetch(local, "cloudfield", remote, "run-branch")
	if err != nil {
		t.Fatalf("pullFetch: %v", err)
	}
	if ref != "refs/remotes/cloudfield/run-branch" {
		t.Fatalf("ref = %q", ref)
	}
	if !strings.Contains(output, "run-branch") {
		t.Fatalf("output does not mention the branch: %q", output)
	}
	want := git(t, remote, "rev-parse", "run-branch")
	got := git(t, local, "rev-parse", "refs/remotes/cloudfield/run-branch")
	if got != want {
		t.Fatalf("tracking ref = %s, want %s", got, want)
	}
}

func TestPullCreatesBranchWhenNotCurrent(t *testing.T) {
	requireGit(t)
	local, remote := scratchRepos(t, "run-branch")
	git(t, local, "switch", "-c", "main")

	result, err := pull(local, "cloudfield", remote, "run-branch")
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if result.Branch != "run-branch" || result.Ref != "refs/remotes/cloudfield/run-branch" {
		t.Fatalf("result = %+v", result)
	}
	if result.Current || result.Dirty {
		t.Fatalf("result = %+v, want non-current clean branch", result)
	}
	if got := git(t, local, "rev-parse", "refs/heads/run-branch"); got != git(t, remote, "rev-parse", "run-branch") {
		t.Fatalf("local branch did not point to fetched branch: %s", got)
	}
	if got := git(t, local, "for-each-ref", "--format=%(upstream:short)", "refs/heads/run-branch"); got != "" {
		t.Fatalf("local branch upstream = %q, want none without a remote", got)
	}
}

// A local branch of the session branch's name with commits the session
// does not have is the member's own, and a pull leaves it alone.
func TestPullRefusesToMoveALocalBranchWithOtherCommits(t *testing.T) {
	requireGit(t)
	local, remote := scratchRepos(t, "cloudfield/feature")
	git(t, local, "commit", "--allow-empty", "-m", "private work")
	mine := git(t, local, "rev-parse", "HEAD")
	git(t, local, "switch", "-c", "main")

	_, err := pull(local, "cloudfield", remote, "cloudfield/feature")
	if !errors.Is(err, ErrPushPrecondition) || !strings.Contains(err.Error(), "git branch -m cloudfield/feature <new-name>") {
		t.Fatalf("Pull = %v, want a refusal that says how to keep the local branch", err)
	}
	if got := git(t, local, "rev-parse", "refs/heads/cloudfield/feature"); got != mine {
		t.Fatalf("local branch moved to %s, want it left at %s", got, mine)
	}

	// One that is behind the session's is brought up to it.
	git(t, local, "branch", "--force", "cloudfield/feature", "cloudfield/cloudfield/feature")
	git(t, remote, "commit", "--allow-empty", "-m", "more agent work")
	if _, err = pull(local, "cloudfield", remote, "cloudfield/feature"); err != nil {
		t.Fatalf("Pull of a branch behind the session's: %v", err)
	}
	if got, want := git(t, local, "rev-parse", "refs/heads/cloudfield/feature"), git(t, remote, "rev-parse", "HEAD"); got != want {
		t.Fatalf("local branch at %s, want %s", got, want)
	}
}

func TestPullCreatesTrackingBranchWhenRemoteExists(t *testing.T) {
	requireGit(t)
	local, remote := scratchRepos(t, "run-branch")
	git(t, local, "switch", "-c", "main")
	git(t, local, "remote", "add", "cloudfield", remote)

	if _, err := pull(local, "cloudfield", remote, "run-branch"); err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if got := git(t, local, "for-each-ref", "--format=%(upstream:short)", "refs/heads/run-branch"); got != "cloudfield/run-branch" {
		t.Fatalf("local branch upstream = %q, want cloudfield/run-branch", got)
	}
}

func TestPullFastForwardsCurrentBranchAndReportsDirty(t *testing.T) {
	requireGit(t)
	local, remote := scratchRepos(t, "run-branch")
	git(t, local, "switch", "-c", "main")
	git(t, local, "remote", "add", "cloudfield", remote)
	first := git(t, remote, "rev-parse", "run-branch")
	git(t, local, "fetch", remote, "run-branch:refs/heads/run-branch")
	git(t, local, "switch", "run-branch")
	if err := writeTestFile(filepath.Join(remote, "second.txt"), "second\n"); err != nil {
		t.Fatal(err)
	}
	git(t, remote, "add", "second.txt")
	git(t, remote, "commit", "-m", "second")
	second := git(t, remote, "rev-parse", "run-branch")
	if first == second {
		t.Fatal("remote commit did not advance")
	}

	result, err := pull(local, "cloudfield", remote, "run-branch")
	if err != nil {
		t.Fatalf("Pull current branch: %v", err)
	}
	if !result.Current || result.Dirty {
		t.Fatalf("result = %+v, want current clean branch", result)
	}
	if got := git(t, local, "rev-parse", "HEAD"); got != second {
		t.Fatalf("current branch tip = %s, want %s", got, second)
	}

	if writeErr := writeTestFile(filepath.Join(local, "uncommitted.txt"), "dirty\n"); writeErr != nil {
		t.Fatal(writeErr)
	}
	result, err = pull(local, "cloudfield", remote, "run-branch")
	if err != nil {
		t.Fatalf("Pull dirty current branch: %v", err)
	}
	if !result.Current || !result.Dirty {
		t.Fatalf("result = %+v, want current dirty branch", result)
	}
}

func TestPullSwitchRefusesDirtyWorktree(t *testing.T) {
	requireGit(t)
	local, remote := scratchRepos(t, "run-branch")
	git(t, local, "switch", "-c", "main")
	git(t, local, "remote", "add", "cloudfield", remote)

	if err := writeTestFile(filepath.Join(local, "uncommitted.txt"), "dirty\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := pull(local, "cloudfield", remote, "run-branch"); err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if err := SwitchPull(local, "run-branch"); err == nil || !strings.Contains(err.Error(), "working tree has uncommitted changes; commit or stash them first") {
		t.Fatalf("SwitchPull error = %v, want dirty-worktree refusal", err)
	}
	if got := git(t, local, "branch", "--show-current"); got != "main" {
		t.Fatalf("branch after refused switch = %q, want main", got)
	}
}

func TestPullFetchFailureCarriesOutput(t *testing.T) {
	requireGit(t)
	local, _ := scratchRepos(t, "main")

	_, _, err := pullFetch(local, "cloudfield", filepath.Join(t.TempDir(), "missing"), "main")
	if err == nil {
		t.Fatal("pullFetch succeeded against a missing remote")
	}
	if !strings.Contains(err.Error(), "git fetch") {
		t.Fatalf("error lacks context: %v", err)
	}
}

func TestPullRequiresBranch(t *testing.T) {
	if _, err := Pull(cli.Config{Addr: "host:2222"}, t.TempDir(), protocol.RunPullResult{}); err == nil {
		t.Fatal("Pull accepted coordinates without a branch")
	}
}

func TestFetchCommandShapesFetch(t *testing.T) {
	cmd, err := fetchCommand("/repo", "cloudfield", cli.GitURL("alice", "host:2222", "ws_1"), "cloudfield/run_1")
	if err != nil {
		t.Fatalf("fetchCommand: %v", err)
	}
	want := []string{
		"git", "-C", "/repo", "fetch", "--no-tags",
		"ssh://alice@host:2222/ws_1.git",
		"+refs/heads/cloudfield/run_1:refs/remotes/cloudfield/cloudfield/run_1",
	}
	got := cmd.Args
	if len(got) != len(want) {
		t.Fatalf("argv = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("argv[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

// A run branch checked out in a second worktree. Git refuses to move it
// from here, and the double failure that used to produce said nothing a
// member could act on.
func TestPullRefusesARunBranchHeldByAnotherWorktree(t *testing.T) {
	requireGit(t)
	local, remote := scratchRepos(t, "run-branch")
	git(t, local, "switch", "-c", "main")
	git(t, local, "remote", "add", "cloudfield", remote)
	if _, err := pull(local, "cloudfield", remote, "run-branch"); err != nil {
		t.Fatalf("first pull: %v", err)
	}
	before := git(t, local, "rev-parse", "run-branch")
	other := filepath.Join(t.TempDir(), "held")
	git(t, local, "worktree", "add", other, "run-branch")
	if err := writeTestFile(filepath.Join(remote, "second.txt"), "second\n"); err != nil {
		t.Fatal(err)
	}
	git(t, remote, "add", "second.txt")
	git(t, remote, "commit", "-m", "second")

	_, err := pull(local, "cloudfield", remote, "run-branch")
	if err == nil {
		t.Fatal("pull moved a branch another worktree has checked out")
	}
	held := worktreePath(t, other)
	if !strings.Contains(err.Error(), held) || !strings.Contains(err.Error(), "merge --ff-only") {
		t.Fatalf("message does not name the worktree and the fix: %q", err)
	}
	// One refusal, not git's two failed attempts pasted together.
	if strings.Count(err.Error(), "cannot force update") > 1 {
		t.Fatalf("message repeats git's failure: %q", err)
	}
	if got := git(t, local, "rev-parse", "run-branch"); got != before {
		t.Fatalf("run-branch moved to %s, want %s", got, before)
	}
}
