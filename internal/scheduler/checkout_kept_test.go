package scheduler

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
)

// endedKeeping is a closed session whose checkout removal fails with
// removeErr's error, and a subscription taken before the close.
func endedKeeping(t *testing.T, removeErr func(domain.RunID) error) (e *testEnv, row *domain.Run, sub events.Subscription) {
	t.Helper()
	e = newTestEnv(t, nil)
	e.sched.UseEvidence(newSchedulerEvidenceCapture(e.ws.ID))
	run, _ := e.launchFake(t, "unpublished commits")
	e.failRemoval(removeErr(run.ID))
	sub = e.subscribe(t)
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	return e, endFinished(t, e, run.ID), sub
}

// endFinished waits for the end of run to let go of its record, and returns
// its row.
func endFinished(t *testing.T, e *testEnv, run domain.RunID) *domain.Run {
	t.Helper()
	e.waitEnded(t, run)
	row, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func (e *testEnv) failRemoval(err error) {
	e.git.mu.Lock()
	e.git.removeErr = err
	e.git.mu.Unlock()
}

func keptError(run domain.RunID) error {
	reason := fmt.Sprintf("its VM reported HEAD %s, which was never copied to the server", strings.Repeat("ab", 20))
	f := &gitengine.FinalFailure{Err: fmt.Errorf("gitengine: keep the checkout of session %s, %w: %s", run, gitengine.ErrCheckoutKept, reason)}
	f.Key, f.Outcome, f.Failure = run, domain.PublishCheckoutKept, reason
	return f
}

// A kept checkout's row holds why in a person's words, not the server's
// error.
func TestACheckoutKeptForItsUnpublishedCommitsIsOneRowUntilItIsRemoved(t *testing.T) {
	t.Parallel()
	e, row, _ := endedKeeping(t, keptError)
	kept := keptError(row.ID).(*gitengine.FinalFailure)
	e.sched.sweepKept(t, t.Context())
	e.sched.sweepKept(t, t.Context())

	rows, err := e.db.ListPublishRefusals(t.Context(), row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Key != row.ID || rows[0].Outcome != domain.PublishCheckoutKept ||
		rows[0].Failure != kept.Failure || rows[0].Branch != row.Branch || rows[0].Workspace != row.WorkspaceID {
		t.Fatalf("rows after two passes over a kept checkout = %+v, want one %s row for branch %s with %q", rows, domain.PublishCheckoutKept, row.Branch, kept.Failure)
	}
	if shown := e.sched.PublishRefusals(t.Context(), row); len(shown) != 1 || shown[0].Outcome != string(domain.PublishCheckoutKept) ||
		shown[0].Branch != row.Branch || shown[0].Error != kept.Failure || shown[0].Retry || shown[0].RetryReason == "" || !shown[0].Kept {
		t.Fatalf("the session shows %+v, want its kept checkout with the error, why Publish again does not try it, and that it is kept", shown)
	}
	e.sched.retryRefusedPublish(t.Context(), row.ID, rows)
	if again, _ := e.db.ListPublishRefusals(t.Context(), row.ID); len(again) != 1 {
		t.Fatalf("rows after a retry pass = %+v, want the kept checkout's row untouched", again)
	}

	sub := e.subscribe(t)
	e.failRemoval(nil)
	e.sched.sweepKept(t, t.Context())
	if rows, err = e.db.ListPublishRefusals(t.Context(), row.ID); err != nil || len(rows) != 0 {
		t.Fatalf("rows after the checkout was published and removed = %+v, %v; want none", rows, err)
	}
	if note := agentNote(t, sub, row.ID, "Cloudfield removed the checkout it kept"); !strings.Contains(note, row.Branch) {
		t.Fatalf("the removal noted %q, want it to name branch %s", note, row.Branch)
	}
	if after, err := e.db.GetRun(t.Context(), row.ID); err != nil || after.Worktree != "" {
		t.Fatalf("session after its checkout went = %+v, %v; want no checkout recorded", after, err)
	}
}

// A kept checkout whose owner was told stays told through the hourly pass:
// a publish of the session's other repository, whose final commit it
// retries, leaves the kept checkout's row to the removal that follows, so
// no reader finds it gone in between.
func TestAKeptCheckoutStaysToldThroughTheHourlyPass(t *testing.T) {
	t.Parallel()
	e, row, _ := endedKeeping(t, keptError)
	ctx := t.Context()
	e.sched.sweepKept(t, ctx)
	if err := e.db.TellKeptCheckouts(ctx, []domain.PublishRefusal{{Run: row.ID, Key: row.ID}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := e.db.SetPublishRefusal(ctx, domain.PublishRefusal{Run: row.ID, Key: row.ID + "-x", Workspace: row.WorkspaceID, Branch: row.Branch,
		Outcome: domain.PublishCommitFailed, Failure: "cannot lock ref", UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	var gone atomic.Bool
	e.git.mu.Lock()
	e.git.removeHook = func(domain.RunID) {
		if _, ok := keptRow(t, e, row.ID); !ok {
			gone.Store(true)
		}
	}
	e.git.mu.Unlock()
	e.sched.sweepKept(t, ctx)
	if gone.Load() {
		t.Fatal("the kept checkout's row was gone when the pass came to remove the checkout")
	}
	rows, err := e.db.ListPublishRefusals(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(rows, func(r domain.PublishRefusal) bool { return r.Outcome == domain.PublishCheckoutKept }); i < 0 || !rows[i].Told {
		t.Fatalf("rows after the hourly pass = %+v; want the kept checkout still told", rows)
	}
}

// keptRow is run's checkout-kept row, if any.
func keptRow(t *testing.T, e *testEnv, run domain.RunID) (domain.PublishRefusal, bool) {
	t.Helper()
	rows, err := e.db.ListPublishRefusals(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(rows, func(r domain.PublishRefusal) bool { return r.Outcome == domain.PublishCheckoutKept })
	if i < 0 {
		return domain.PublishRefusal{}, false
	}
	return rows[i], true
}

// A session resumed from a kept checkout and kept again at its next end is
// a new keeping, untold, so its owner is told again.
func TestAKeptCheckoutKeptAgainAfterAResumeIsUntold(t *testing.T) {
	t.Parallel()
	e, row, _ := endedKeeping(t, keptError)
	ctx := t.Context()
	e.sched.sweepKept(t, ctx)
	if err := e.db.TellKeptCheckouts(ctx, []domain.PublishRefusal{{Run: row.ID, Key: row.ID}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sched.ResumeSession(ctx, row.ID, e.member.ID, ResumeOptions{}); err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	waitAwake(t, e.sched, row.ID)
	closeEnded(t, e, row)
	if kept, ok := keptRow(t, e, row.ID); !ok || kept.Told {
		t.Fatalf("the checkout kept again at the next end = %+v, %v; want it kept and untold", kept, ok)
	}
}

// A person's Publish again that publishes drops the kept checkout's row at
// once, with the published note, as the session's end does.
func TestAPersonsPublishDropsTheKeptCheckoutsRow(t *testing.T) {
	t.Parallel()
	e, row, _ := endedKeeping(t, keptError)
	ctx := t.Context()
	e.sched.sweepKept(t, ctx)
	if err := e.db.SetPublishRefusal(ctx, domain.PublishRefusal{Run: row.ID, Key: row.ID + "-x", Workspace: row.WorkspaceID, Branch: row.Branch,
		Outcome: domain.PublishCommitFailed, Failure: "cannot lock ref", UpdatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	sub := e.subscribe(t)
	if _, err := e.sched.RetryPublish(ctx, row); err != nil {
		t.Fatalf("RetryPublish: %v", err)
	}
	if kept, ok := keptRow(t, e, row.ID); ok {
		t.Fatalf("after a person's publish the kept checkout's row = %+v; want it dropped", kept)
	}
	if note := agentNote(t, sub, row.ID, "Cloudfield published branch"); !strings.Contains(note, row.Branch) {
		t.Fatalf("the publish noted %q, want it to name branch %s", note, row.Branch)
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
	t.Parallel()
	e, row, sub := endedKeeping(t, keptError)
	e.sched.sweepKept(t, t.Context())
	want := e.git.PublishRefusalNote(domain.PublishRefusal{Branch: row.Branch, Outcome: domain.PublishCheckoutKept})
	if note := agentNote(t, sub, row.ID, "checkout-kept"); note != want {
		t.Fatalf("timeline note %q, want %q", note, want)
	}
	if _, statErr := os.Stat(row.Worktree); statErr != nil {
		t.Fatalf("checkout removed: %v", statErr)
	}

	again := e.subscribe(t)
	e.sched.sweepKept(t, t.Context())
	noNoteSince(t, e, again, row.ID)
}

func TestACheckoutKeptAfterAnotherCleanupFailureIsSaidOnTheSession(t *testing.T) {
	t.Parallel()
	e, row, _ := endedKeeping(t, func(domain.RunID) error {
		return errors.New("gitengine: publish session branch: context deadline exceeded")
	})
	sub := e.subscribe(t)
	e.sched.sweepKept(t, t.Context())
	noNoteSince(t, e, sub, row.ID)
	if rows, err := e.db.ListPublishRefusals(t.Context(), row.ID); err != nil || len(rows) != 0 {
		t.Fatalf("rows after a removal that failed without keeping the checkout = %+v, %v; want none", rows, err)
	}

	e.failRemoval(keptError(row.ID))
	e.sched.sweepKept(t, t.Context())
	agentNote(t, sub, row.ID, "checkout-kept")

	e.sched.sweepKept(t, t.Context())
	noNoteSince(t, e, sub, row.ID)
}

func TestAReasonStoredWithTheOlderUncapturedWorkNoteStillReadsAsNoted(t *testing.T) {
	if base, note := withoutCleanupNote("agent exited 1; " + workLostReason); base != "agent exited 1" || note != workLostReason {
		t.Fatalf("withoutCleanupNote = %q, %q", base, note)
	}
}
