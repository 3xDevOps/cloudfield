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
	return fmt.Errorf("gitengine: keep the checkout of session %s, %w: its VM reported HEAD %s, which was never copied to the server", run, gitengine.ErrCheckoutKept, strings.Repeat("ab", 20))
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
