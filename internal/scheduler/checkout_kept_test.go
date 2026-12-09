package scheduler

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
)

// endedForCleanup is a closed session past its checkout's retention, with
// a sweep that removes it once advance passes each retry's wait.
func endedForCleanup(t *testing.T) (e *testEnv, row *domain.Run, sweep func(), advance func(time.Duration)) {
	t.Helper()
	clock, advance := movableClock()
	e = newTestEnv(t, func(cfg *Config) {
		cfg.RunContainerTTL = -time.Second
		cfg.CheckoutTTL = time.Hour
		cfg.Now = clock
	})
	e.sched.UseEvidence(newSchedulerEvidenceCapture(e.ws.ID))
	run, _ := e.launchFake(t, "unpublished commits")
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
	sweep = func() {
		e.sched.sweepCheckouts(t.Context(), time.Now().UTC().Add(-e.sched.cfg.CheckoutTTL))
	}
	return e, row, sweep, advance
}

func (e *testEnv) failRemoval(err error) {
	e.git.mu.Lock()
	e.git.removeErr = err
	e.git.mu.Unlock()
}

func keptError(run domain.RunID) error {
	f := &gitengine.FinalFailure{Err: fmt.Errorf("gitengine: keep the checkout of session %s, %w: its VM reported HEAD %s, which was never copied to the server", run, gitengine.ErrCheckoutKept, strings.Repeat("ab", 20))}
	f.Key, f.Outcome = run, domain.PublishCheckoutKept
	return f
}

func TestACheckoutKeptForItsUnpublishedCommitsIsOneRowUntilItIsRemoved(t *testing.T) {
	e, row, sweep, advance := endedForCleanup(t)
	kept := keptError(row.ID)
	e.failRemoval(kept)
	sweep()
	advance(cleanupRetryBase)
	sweep()

	rows, err := e.db.ListPublishRefusals(t.Context(), row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Key != row.ID || rows[0].Outcome != domain.PublishCheckoutKept ||
		rows[0].Failure != kept.Error() || rows[0].Branch != row.Branch || rows[0].Workspace != row.WorkspaceID {
		t.Fatalf("rows after two cleanups of a kept checkout = %+v, want one %s row for branch %s with %q", rows, domain.PublishCheckoutKept, row.Branch, kept.Error())
	}
	if shown := e.sched.PublishRefusals(t.Context(), row); len(shown) != 1 || shown[0].Outcome != string(domain.PublishCheckoutKept) ||
		shown[0].Branch != row.Branch || shown[0].Error != kept.Error() || shown[0].Retry || shown[0].RetryReason == "" {
		t.Fatalf("the session shows %+v, want its kept checkout with the error and why Publish again does not try it", shown)
	}
	e.sched.retryRefusedPublish(t.Context(), row.ID, rows)
	if again, _ := e.db.ListPublishRefusals(t.Context(), row.ID); len(again) != 1 {
		t.Fatalf("rows after a retry pass = %+v, want the kept checkout's row untouched", again)
	}

	sub := e.subscribe(t)
	e.failRemoval(nil)
	advance(2 * cleanupRetryBase)
	sweep()
	if rows, err = e.db.ListPublishRefusals(t.Context(), row.ID); err != nil || len(rows) != 0 {
		t.Fatalf("rows after the checkout was published and removed = %+v, %v; want none", rows, err)
	}
	if note := timelineNote(t, sub, row.ID, "Cloudfield removed the checkout it kept"); !strings.Contains(note, row.Branch) {
		t.Fatalf("the removal noted %q, want it to name branch %s", note, row.Branch)
	}
}

// noNoteSince fails if sub got a timeline note for run before one the test
// publishes now.
func noNoteSince(t *testing.T, e *testEnv, sub events.Subscription, run domain.RunID) {
	t.Helper()
	e.sched.publishTimeline(t.Context(), e.ws.ID, run, "", events.TimelineNote, "end of the sweep")
	if note := timelineNote(t, sub, run, ""); note != "end of the sweep" {
		t.Fatalf("a failed cleanup noted %q, want no note", note)
	}
}

func TestACheckoutKeptForItsUnpublishedCommitsIsSaidOnceOnTheSession(t *testing.T) {
	e, row, sweep, advance := endedForCleanup(t)
	kept := keptError(row.ID)
	e.failRemoval(kept)

	sub := e.subscribe(t)
	sweep()
	if note := timelineNote(t, sub, row.ID, "keeps this session's checkout"); !strings.Contains(note, kept.Error()) {
		t.Fatalf("timeline note %q does not give the reason %q", note, kept.Error())
	}
	if _, statErr := os.Stat(row.Worktree); statErr != nil {
		t.Fatalf("checkout removed: %v", statErr)
	}

	again := e.subscribe(t)
	advance(cleanupRetryBase)
	sweep()
	noNoteSince(t, e, again, row.ID)
}

func TestACheckoutKeptAfterAnotherCleanupFailureIsSaidOnTheSession(t *testing.T) {
	e, row, sweep, advance := endedForCleanup(t)
	e.failRemoval(errors.New("gitengine: publish session branch: context deadline exceeded"))
	sub := e.subscribe(t)
	sweep()
	noNoteSince(t, e, sub, row.ID)

	kept := keptError(row.ID)
	e.failRemoval(kept)
	advance(cleanupRetryBase)
	sweep()
	if note := timelineNote(t, sub, row.ID, "keeps this session's checkout"); !strings.Contains(note, kept.Error()) {
		t.Fatalf("timeline note %q does not give the reason %q", note, kept.Error())
	}

	advance(2 * cleanupRetryBase)
	sweep()
	noNoteSince(t, e, sub, row.ID)
}

func TestAReasonStoredWithTheOlderUncapturedWorkNoteStillReadsAsNoted(t *testing.T) {
	if base, note := withoutCleanupNote("agent exited 1; " + workLostReason); base != "agent exited 1" || note != workLostReason {
		t.Fatalf("withoutCleanupNote = %q, %q", base, note)
	}
}
