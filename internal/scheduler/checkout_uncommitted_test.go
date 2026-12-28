package scheduler

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// closeEnded closes run and waits for its end to finish.
func closeEnded(t *testing.T, e *testEnv, run *domain.Run) *domain.Run {
	t.Helper()
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
	return endFinished(t, e, run.ID)
}

func branchLock(t *testing.T, checkout, branch string) string {
	t.Helper()
	return filepath.Join(runGit(t, checkout, "rev-parse", "--absolute-git-dir"), "refs", "heads", branch+".lock")
}

func TestCheckoutRemovalKeepsWorkWhoseFinalCommitFailed(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	bare := seed(e.ws.ID)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "work", "fake", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(run.Worktree, "work.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	unlock := holdLock(t, branchLock(t, run.Worktree, run.Branch))
	run = closeEnded(t, e, run)
	e.sched.sweepKept(t, t.Context())
	if _, err = os.Stat(filepath.Join(run.Worktree, "work.txt")); err != nil {
		t.Fatalf("the uncommitted work is gone: %v", err)
	}
	if rows := e.refusals(t, run.ID); len(rows) != 1 || rows[0].Outcome != domain.PublishCommitFailed {
		t.Fatalf("rows after a pass while the commit still fails %+v, want the failed commit alone", rows)
	}

	unlock()
	e.sched.sweepKept(t, t.Context())
	if got := runGit(t, bare, "ls-tree", "--name-only", run.Branch, "work.txt"); got != "work.txt" {
		t.Fatalf("%s lacks the work after the pass", run.Branch)
	}
	if _, err = os.Stat(run.Worktree); !os.IsNotExist(err) {
		t.Fatalf("the checkout, committed and published, is still there: %v", err)
	}
	if rows := e.refusals(t, run.ID); len(rows) != 0 {
		t.Fatalf("rows once the checkout went %+v, want none", rows)
	}
}

// An extra repository whose final commit failed keeps its checkout until a
// pass commits and publishes its work.
func TestCheckoutRemovalKeepsAnExtrasFailedCommitUntilAPassCommitsIt(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	run, apiBare := launchTwoRepos(t, e, seed, "extra commit fails")
	extra := run.Extras[0]
	unlock := holdLock(t, branchLock(t, extra.Worktree, extra.Branch))
	run = closeEnded(t, e, run)
	if rows := e.refusals(t, run.ID); len(rows) != 1 || rows[0].Key != domain.RepoKey(run.ID, 1) || rows[0].Outcome != domain.PublishCommitFailed {
		t.Fatalf("rows %+v, want the extra's failed commit", rows)
	}
	if _, err := os.Stat(filepath.Join(extra.Worktree, "work.txt")); err != nil {
		t.Fatalf("the extra's uncommitted work is gone: %v", err)
	}
	unlock()
	e.sched.sweepKept(t, t.Context())
	if got := runGit(t, apiBare, "ls-tree", "--name-only", extra.Branch, "work.txt"); got != "work.txt" {
		t.Fatalf("%s lacks the extra's work after the pass", extra.Branch)
	}
	if _, err := os.Stat(extra.Worktree); !os.IsNotExist(err) {
		t.Fatalf("the extra's checkout, committed and published, is still there: %v", err)
	}
}

// A failed commit of an extra repository whose workspace was deleted does
// not keep the session's checkouts once the rest is published.
func TestCheckoutRemovalLetsGoOfAnExtraWhoseWorkspaceWasDeleted(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	run, apiBare := launchTwoRepos(t, e, seed, "both commits fail")
	extra := run.Extras[0]
	unlockPrimary := holdLock(t, branchLock(t, run.Worktree, run.Branch))
	unlockExtra := holdLock(t, branchLock(t, extra.Worktree, extra.Branch))
	run = closeEnded(t, e, run)
	if err := e.db.DeleteWorkspace(t.Context(), extra.WorkspaceID); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(apiBare); err != nil {
		t.Fatal(err)
	}
	unlockPrimary()
	unlockExtra()
	e.sched.sweepKept(t, t.Context())
	if _, err := os.Stat(run.Worktree); !os.IsNotExist(err) {
		t.Fatalf("the published checkout is still there: %v", err)
	}
}
