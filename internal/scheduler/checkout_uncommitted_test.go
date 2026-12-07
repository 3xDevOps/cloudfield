package scheduler

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// endedSession is a real checkout of a session that ended past its
// checkout's retention after writing work.txt, with its branch holding its
// HEAD. With failCommit its final commit failed, leaving work.txt
// uncommitted, until unlock lets a commit through.
func endedSession(t *testing.T, failCommit bool) (e *testEnv, run *domain.Run, bare string, advance func(time.Duration), unlock func()) {
	t.Helper()
	clock, advance := movableClock()
	e, seed := realGitEnv(t, func(cfg *Config) {
		cfg.RunContainerTTL = -time.Second
		cfg.CheckoutTTL = time.Hour
		cfg.Now = clock
	})
	bare = seed(e.ws.ID)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "work", "fake", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(run.Worktree, "work.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	unlock = func() {}
	if failCommit {
		unlock = holdLock(t, filepath.Join(runGit(t, run.Worktree, "rev-parse", "--absolute-git-dir"), "refs", "heads", run.Branch+".lock"))
	}
	if err = e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	run = e.waitStoreStatus(t, run.ID, domain.RunAbandoned)
	if rows := e.refusals(t, run.ID); failCommit != (len(rows) == 1 && rows[0].Outcome == domain.PublishCommitFailed) || !failCommit && len(rows) != 0 {
		t.Fatalf("rows %+v, want the failed commit alone when it failed, else none", rows)
	}
	if head := runGit(t, run.Worktree, "rev-parse", "HEAD"); runGit(t, bare, "rev-parse", run.Branch) != head {
		t.Fatalf("branch %s does not hold the checkout's HEAD %s", run.Branch, head)
	}
	old := time.Now().UTC().Add(-2 * time.Hour)
	run.FinishedAt = &old
	if err = e.db.UpdateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	return e, run, bare, advance, unlock
}

// checkoutSweeps are the two removals of a finished checkout: the hourly
// sweep past --checkout-ttl and disk reclaim.
var checkoutSweeps = map[string]func(*testEnv){
	"hourly": func(e *testEnv) {
		e.sched.trySweepCheckouts(e.t.Context(), e.sched.cfg.Now().Add(-e.sched.cfg.CheckoutTTL))
	},
	"disk reclaim": func(e *testEnv) {
		e.sched.reclaimSessions(e.t.Context(), "", func(string) bool { return false })
	},
}

const keptNote = "Cloudfield keeps this session's checkout and tries again later: scheduler: checkout gc: its final commit failed, so its changes are not committed: "

func TestCheckoutRemovalKeepsWorkWhoseFinalCommitFailed(t *testing.T) {
	for name, sweep := range checkoutSweeps {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, run, bare, advance, unlock := endedSession(t, true)
			sub := e.subscribe(t)
			sweep(e)
			if _, err := os.Stat(filepath.Join(run.Worktree, "work.txt")); err != nil {
				t.Fatalf("the uncommitted work is gone: %v", err)
			}
			waitTimelineNote(t, sub, run.ID, keptNote)
			if rows := e.refusals(t, run.ID); len(rows) != 1 || rows[0].Outcome != domain.PublishCommitFailed {
				t.Fatalf("rows after the sweep %+v, want the failed commit alone", rows)
			}

			unlock()
			e.retryNow(t, run.ID)
			if got := runGit(t, bare, "ls-tree", "--name-only", run.Branch, "work.txt"); got != "work.txt" {
				t.Fatalf("%s lacks the work after the retry", run.Branch)
			}
			advance(cleanupRetryBase)
			sweep(e)
			if _, err := os.Stat(run.Worktree); !os.IsNotExist(err) {
				t.Fatalf("the checkout, committed and published, is still there: %v", err)
			}
		})
	}
}

func TestCheckoutRemovalKeepsACheckoutWhileItsFinalCommitIsFailed(t *testing.T) {
	for name, sweep := range checkoutSweeps {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, run, _, _, _ := endedSession(t, false)
			failed := domain.PublishRefusal{Run: run.ID, Key: run.ID, Workspace: e.ws.ID, Branch: run.Branch, Outcome: domain.PublishCommitFailed, Failure: "error: a hook failed", UpdatedAt: time.Now().UTC()}
			if err := e.db.SetPublishRefusal(t.Context(), failed); err != nil {
				t.Fatal(err)
			}
			sub := e.subscribe(t)
			sweep(e)
			if _, err := os.Stat(run.Worktree); err != nil {
				t.Fatalf("the checkout is gone: %v", err)
			}
			waitTimelineNote(t, sub, run.ID, keptNote)
		})
	}
}

func TestCheckoutRemovalRemovesACommittedPublishedCheckout(t *testing.T) {
	for name, sweep := range checkoutSweeps {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, run, _, _, _ := endedSession(t, false)
			sweep(e)
			if _, err := os.Stat(run.Worktree); !os.IsNotExist(err) {
				t.Fatalf("the checkout, committed and published, is still there: %v", err)
			}
		})
	}
}
