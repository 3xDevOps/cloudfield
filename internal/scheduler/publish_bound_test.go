package scheduler

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
)

// A checkout over the evidence limit is published, before its removal, as
// checkout cleanup publishes, never by the ordinary publish, which would
// move the branch over a member's push made after the session ended.
func TestAnUncapturedCheckoutIsPublishedAsCleanupDoes(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) {
		cfg.RunContainerTTL = -time.Second
		cfg.CheckoutTTL = time.Hour
	})
	capture := newSchedulerEvidenceCapture(e.ws.ID)
	capture.refusal = fmt.Errorf("evidence: retain git state: %w", gitengine.ErrEvidenceStorageLimit)
	e.sched.UseEvidence(capture)
	run, _ := e.launchFake(t, "oversized checkout")
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	row, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().UTC().Add(-2 * time.Hour)
	row.FinishedAt = &old
	if err = e.db.UpdateRun(t.Context(), row); err != nil {
		t.Fatal(err)
	}
	published := e.git.publishedCount(run.ID)
	e.sched.sweepCheckouts(t.Context(), time.Now().UTC().Add(-e.sched.cfg.CheckoutTTL))
	if _, statErr := os.Stat(row.Worktree); !os.IsNotExist(statErr) {
		t.Fatalf("the checkout over the evidence limit was kept: %v", statErr)
	}
	if got := e.git.publishedCount(run.ID); got != published || e.git.keptCount(run.ID) == 0 {
		t.Fatalf("cleanup ran the ordinary publish %d times and the cleanup publish %d times; want only the cleanup publish", got-published, e.git.keptCount(run.ID))
	}
}

// The post-exit work's one-minute budget starts once the diff watch has
// stopped, which waits for a publish it is making: the final commit gets
// the whole budget.
func TestTheFinalCommitsBudgetStartsAfterTheWatchStops(t *testing.T) {
	e := newTestEnv(t, nil)
	run, c := e.launchFake(t, "slow last publish")
	e.git.mu.Lock()
	e.git.stopWatchHook = func(domain.RunID) { time.Sleep(10 * time.Second) }
	e.git.mu.Unlock()
	c.exitNow(0)
	e.waitStoreStatus(t, run.ID, domain.RunCompleted)
	if left := e.git.lastCommitBudget(); left < finalizeTimeout-5*time.Second {
		t.Fatalf("the final commit had %s of its %s budget left, want nearly all of it", left, finalizeTimeout)
	}
}
