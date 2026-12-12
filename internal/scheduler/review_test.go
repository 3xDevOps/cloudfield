package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// nextReview is the next run.review event for run.
func nextReview(t *testing.T, sub events.Subscription, run domain.RunID) events.RunReviewPayload {
	t.Helper()
	deadline := time.After(waitTimeout)
	for {
		select {
		case ev := <-sub.Events():
			if p, ok := ev.Payload.(events.RunReviewPayload); ok && ev.RunID == run {
				return p
			}
		case <-deadline:
			t.Fatalf("timed out waiting for run.review on %s", run)
		}
	}
}

// TestReviewFollowsTheReportedSuccess: a success report asks the owner to
// review it; later puts it off and survives a restart; a new success report
// asks again; complete closes the live run as completed and records it.
func TestReviewFollowsTheReportedSuccess(t *testing.T) {
	t.Parallel()
	e := newReportingEnv(t, func(cfg *Config) { cfg.StallThreshold = time.Hour })
	ctx := t.Context()
	run, _ := e.launchReporting(t)
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	sub := e.subscribe(t)

	if err := e.sched.ReportAgentState(ctx, run.ID, waitingForInput); err != nil {
		t.Fatal(err)
	}
	parked := e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	if parked.Activity != domain.ActivityWaiting || parked.Reason != turnEndedReason || parked.Review != "" || parked.NeedsAttention(false) {
		t.Fatalf("turn end without a report = %s %q review %q, want waiting, no review and no need", parked.Activity, parked.Reason, parked.Review)
	}
	if _, err := e.sched.Review(ctx, run.ID, e.member.ID, protocol.RunReviewLater, false); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("later with no reported success = %v, want ErrInvalidTransition", err)
	}

	reportedAt := time.Now().UTC()
	reportSuccess := func(s *Scheduler, id string) *domain.Run {
		t.Helper()
		if err := s.ReportAgentState(ctx, run.ID, agentstatus.Report{State: agentstatus.Working}); err != nil {
			t.Fatal(err)
		}
		e.waitStoreStatus(t, run.ID, domain.RunRunning)
		reportedAt = time.Now().UTC()
		if err := s.FinishReported(ctx, run.ID, id, domain.RunCompleted, reportedAt); err != nil {
			t.Fatal(err)
		}
		if err := s.ReportAgentState(ctx, run.ID, waitingForInput); err != nil {
			t.Fatal(err)
		}
		var p events.RunStatusPayload
		for p.Activity != domain.ActivityFinished {
			p = waitStatusEvent(t, sub, run.ID, domain.RunNeedsAttention).Payload.(events.RunStatusPayload)
		}
		row := e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
		if p.Review != domain.ReviewReady || p.ReviewChangedAt == nil || row.Review != domain.ReviewReady ||
			row.Activity != domain.ActivityFinished || row.NeedsAttention(false) || !row.AwaitsReview(false) {
			t.Fatalf("success park = event %+v, row %s review %q, want finished, awaiting review and not needing anyone", p, row.Activity, row.Review)
		}
		return row
	}
	first := reportSuccess(e.sched, "report-1")

	later, err := e.sched.Review(ctx, run.ID, e.member.ID, protocol.RunReviewLater, false)
	if err != nil {
		t.Fatal(err)
	}
	if p := nextReview(t, sub, run.ID); p.Review != domain.ReviewLater || p.StatusSeq <= first.StatusSeq {
		t.Fatalf("later event = %+v, want later above status_seq %d", p, first.StatusSeq)
	}
	if later.Review != domain.ReviewLater || later.Status != domain.RunNeedsAttention || later.NeedsAttention(false) || !later.AwaitsReview(false) {
		t.Fatalf("after later = %s review %q, want still parked and not needing anyone", later.Status, later.Review)
	}
	// A reportedOnly complete closes a live run only while its success
	// awaits review; put off, it no longer does.
	if _, err = e.sched.Review(ctx, run.ID, e.member.ID, protocol.RunReviewComplete, true); !errors.Is(err, ErrReviewNotReported) {
		t.Fatalf("reportedOnly complete of a put-off live session = %v, want ErrReviewNotReported", err)
	}

	// A restart re-derives the activity and keeps the review; the outbox
	// replaying the same report does not ask again.
	if err = e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	startScheduler(t, s2)
	waitFor(t, "run recovered", func() bool {
		s2.mu.Lock()
		defer s2.mu.Unlock()
		return s2.runs[run.ID] != nil
	})
	if err = s2.FinishReported(ctx, run.ID, "report-1", domain.RunCompleted, reportedAt); err != nil {
		t.Fatal(err)
	}
	s2.refreshActivities(ctx)
	recovered, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if recovered.Activity != domain.ActivityFinished || recovered.Review != domain.ReviewLater || recovered.NeedsAttention(false) {
		t.Fatalf("recovered run = %s review %q, want finished and still later", recovered.Activity, recovered.Review)
	}

	second := reportSuccess(s2, "report-2")
	if second.NeedKey() == first.NeedKey() {
		t.Fatal("a new success report kept the first one's need key, so it would not be announced")
	}

	completed, err := s2.Review(ctx, run.ID, e.member.ID, protocol.RunReviewComplete, false)
	if err != nil {
		t.Fatal(err)
	}
	if p := waitStatusEvent(t, sub, run.ID, domain.RunCompleted).Payload.(events.RunStatusPayload); p.FinishUnopened {
		t.Fatalf("complete event = %+v, want the member's close to open the finish", p)
	}
	if p := nextReview(t, sub, run.ID); p.Review != domain.ReviewAccepted {
		t.Fatalf("complete review event = %+v, want accepted", p)
	}
	if completed.Status != domain.RunCompleted || completed.Review != domain.ReviewAccepted || completed.NeedsAttention(false) {
		t.Fatalf("completed session = %s review %q, want completed and accepted", completed.Status, completed.Review)
	}
	if sc, err := s2.readSidecar(run.ID); err != nil || !sc.Retained || !retainedReason(completed.Status, completed.Reason) {
		t.Fatalf("completed session retention = %+v, %v, reason %q; want the container retained as run.close retains it", sc, err, completed.Reason)
	}
	if again, err := s2.Review(ctx, run.ID, e.member.ID, protocol.RunReviewComplete, false); err != nil || again.Review != domain.ReviewAccepted {
		t.Fatalf("second complete = %+v, %v; want accepted again", again, err)
	}
	if _, err := s2.Review(ctx, run.ID, e.member.ID, protocol.RunReviewLater, false); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("later on an accepted run = %v, want ErrInvalidTransition", err)
	}
}

// TestNotYetWithdrawsTheReportedSuccess: not-yet takes a ready or put-off
// success out of review and leaves the run live and needing nobody; with no
// success awaiting review it is refused, and a new success report asks again.
func TestNotYetWithdrawsTheReportedSuccess(t *testing.T) {
	t.Parallel()
	e := newReportingEnv(t, func(cfg *Config) { cfg.StallThreshold = time.Hour })
	ctx := t.Context()
	run, _ := e.launchReporting(t)
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	sub := e.subscribe(t)
	if _, err := e.sched.Review(ctx, run.ID, e.member.ID, protocol.RunReviewNotYet, false); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("not-yet with no reported success = %v, want ErrInvalidTransition", err)
	}

	reportSuccess := func(id string) {
		t.Helper()
		if err := e.sched.ReportAgentState(ctx, run.ID, agentstatus.Report{State: agentstatus.Working}); err != nil {
			t.Fatal(err)
		}
		e.waitStoreStatus(t, run.ID, domain.RunRunning)
		if err := e.sched.FinishReported(ctx, run.ID, id, domain.RunCompleted, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		if err := e.sched.ReportAgentState(ctx, run.ID, waitingForInput); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "success ready for review", func() bool {
			row, err := e.db.GetRun(ctx, run.ID)
			return err == nil && row.Activity == domain.ActivityFinished && row.Review == domain.ReviewReady
		})
	}
	notYet := func(from domain.RunReview) {
		t.Helper()
		row, err := e.sched.Review(ctx, run.ID, e.member.ID, protocol.RunReviewNotYet, false)
		if err != nil {
			t.Fatalf("not-yet from %q = %v", from, err)
		}
		if p := nextReview(t, sub, run.ID); p.Review != "" {
			t.Fatalf("not-yet event from %q = %+v, want no review", from, p)
		}
		if row.Review != "" || !row.Status.Live() || row.Activity != domain.ActivityFinished || row.NeedsAttention(false) {
			t.Fatalf("after not-yet from %q = %s %s review %q, want live, finished, no review and no need", from, row.Status, row.Activity, row.Review)
		}
	}

	reportSuccess("report-1")
	notYet(domain.ReviewReady)
	for _, action := range []string{protocol.RunReviewNotYet, protocol.RunReviewLater} {
		if _, err := e.sched.Review(ctx, run.ID, e.member.ID, action, false); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("%s after not-yet = %v, want ErrInvalidTransition", action, err)
		}
	}

	reportSuccess("report-2")
	if _, err := e.sched.Review(ctx, run.ID, e.member.ID, protocol.RunReviewLater, false); err != nil {
		t.Fatal(err)
	}
	if p := nextReview(t, sub, run.ID); p.Review != domain.ReviewLater {
		t.Fatalf("later event = %+v, want later", p)
	}
	notYet(domain.ReviewLater)

	reportSuccess("report-3")
}

// TestReviewOfABackgroundSuccess: a Background run its success finished asks
// for review; complete records the acceptance and leaves it completed.
func TestReviewOfABackgroundSuccess(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "write docs", "fake", domain.LaunchHeadless)
	if err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	if err = e.sched.FinishReported(ctx, run.ID, "report-1", domain.RunCompleted, time.Now()); err != nil {
		t.Fatal(err)
	}
	e.rt.byName(string(run.ID)).exitNow(0)
	row := e.waitStoreStatus(t, run.ID, domain.RunCompleted)
	if row.Review != domain.ReviewReady || row.NeedsAttention(false) || !row.AwaitsReview(false) {
		t.Fatalf("background success = review %q, want ready, awaiting review and not needing its owner", row.Review)
	}
	if _, err = e.sched.Review(ctx, run.ID, e.member.ID, protocol.RunReviewNotYet, false); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("not-yet on a completed session = %v, want ErrInvalidTransition", err)
	}
	if row, err = e.db.GetRun(ctx, run.ID); err != nil || row.Review != domain.ReviewReady {
		t.Fatalf("completed session after a refused not-yet = review %q, %v; want still ready", row.Review, err)
	}
	// A reportedOnly complete that reaches the close after a concurrent one
	// completed the run is not refused: its acceptance is setReview's.
	spec := humanClose(domain.RunCompleted, e.member.ID)
	spec.reportedOnly = true
	if err = e.sched.closeRun(ctx, run.ID, spec); err != nil {
		t.Fatalf("reportedOnly close of a completed session = %v, want nil", err)
	}
	accepted, err := e.sched.Review(ctx, run.ID, e.member.ID, protocol.RunReviewComplete, true)
	if err != nil {
		t.Fatal(err)
	}
	if accepted.Status != domain.RunCompleted || accepted.Review != domain.ReviewAccepted || accepted.NeedsAttention(false) {
		t.Fatalf("accepted background session = %s review %q", accepted.Status, accepted.Review)
	}

	failed, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "write more docs", "fake", domain.LaunchHeadless)
	if err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, failed.ID, domain.RunRunning)
	e.rt.byName(string(failed.ID)).exitNow(1)
	if row := e.waitStoreStatus(t, failed.ID, domain.RunFailed); row.Review != "" {
		t.Fatalf("exit without a success report = review %q, want none", row.Review)
	}
	if _, err := e.sched.Review(ctx, failed.ID, e.member.ID, protocol.RunReviewComplete, false); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("complete on a failed session = %v, want ErrInvalidTransition", err)
	}
}

// TestAcceptRefusesAReopenedRun: a run reopened between complete's close and
// its acceptance stays unaccepted, so complete can close it again.
func TestAcceptRefusesAReopenedRun(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, _ := e.launchFake(t, "reopened before acceptance")
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	if _, err := e.sched.setReview(ctx, run.ID, e.member.ID, nil, domain.ReviewAccepted, "", domain.ReviewReady, domain.ReviewLater); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("accept on a running session = %v, want ErrInvalidTransition", err)
	}
	if row, err := e.db.GetRun(ctx, run.ID); err != nil || row.Review != "" {
		t.Fatalf("running session review = %q, %v; want none", row.Review, err)
	}
	// A reportedOnly complete judged before the run reopened is judged
	// again here, on the running run, and closes nothing.
	if _, err := e.sched.Review(ctx, run.ID, e.member.ID, protocol.RunReviewComplete, true); !errors.Is(err, ErrReviewNotReported) {
		t.Fatalf("reportedOnly complete of a reopened session = %v, want ErrReviewNotReported", err)
	}
	// So is one that passed Review's read and reached the close after the
	// run was completed and reopened: the close judges it again under the
	// run's lifecycle lock.
	spec := humanClose(domain.RunCompleted, e.member.ID)
	spec.reportedOnly = true
	if err := e.sched.closeRun(ctx, run.ID, spec); !errors.Is(err, ErrReviewNotReported) {
		t.Fatalf("reportedOnly close of a reopened session = %v, want ErrReviewNotReported", err)
	}
	if row, err := e.db.GetRun(ctx, run.ID); err != nil || row.Status != domain.RunRunning {
		t.Fatalf("reopened session after a refused complete = %s, %v; want still running", row.Status, err)
	}
}

// A child its parent's close would close or accept is asked once more
// where that commits: one handed off by then is left as it is.
func TestCloseForParentRefusedWhereItCommits(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, _ := e.launchFake(t, "child")
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	detached := errors.New("handed off meanwhile")
	refuse := func() error { return detached }
	for _, outcome := range []domain.RunStatus{domain.RunMerged, domain.RunCompleted} {
		if err := e.sched.CloseForParent(ctx, run.ID, e.member.ID, outcome, refuse); !errors.Is(err, detached) {
			t.Fatalf("%s close of a handed-off child = %v, want %v", outcome, err, detached)
		}
	}
	if row, err := e.db.GetRun(ctx, run.ID); err != nil || row.Status != domain.RunRunning {
		t.Fatalf("handed-off child = %s, %v; want still running", row.Status, err)
	}
	if err := e.sched.closeRun(ctx, run.ID, humanClose(domain.RunCompleted, e.member.ID)); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.CloseForParent(ctx, run.ID, e.member.ID, domain.RunCompleted, refuse); !errors.Is(err, detached) {
		t.Fatalf("acceptance of a handed-off child = %v, want %v", err, detached)
	}
	if row, err := e.db.GetRun(ctx, run.ID); err != nil || row.Review == domain.ReviewAccepted {
		t.Fatalf("handed-off child review = %q, %v; want not accepted", row.Review, err)
	}
}

// attachedChild launches a running child attached to a running parent.
func attachedChild(t *testing.T, e *testEnv) domain.RunID {
	t.Helper()
	return attachedChildIn(t, e, domain.LaunchTUI)
}

func attachedChildIn(t *testing.T, e *testEnv, mode domain.LaunchMode) domain.RunID {
	t.Helper()
	parent, _ := e.launchFake(t, "parent")
	reserved, _, err := e.db.ReserveChild(t.Context(), &domain.ChildReservation{
		ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID), WorkspaceID: e.ws.ID,
		OwnerID: e.member.ID, AccountID: e.member.ID, Harness: "fake", Mode: mode,
		Purpose: "child", Task: "child", IdempotencyKey: "child", RequestHash: "child",
	})
	if err != nil {
		t.Fatal(err)
	}
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "child", "fake", mode,
		domain.LaunchOptions{ReservedRunID: reserved.RunID})
	if err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, child.ID, domain.RunRunning)
	return child.ID
}

// handedOffAt is a parent's check that child is attached, which reads the
// relation and, after passing the nth time it is asked, hands the child to
// another member, as a handoff landing right after that check.
func handedOffAt(t *testing.T, e *testEnv, child domain.RunID, n int) func() error {
	other := newSteerer(t, e, "Bea", "Bea", "bea@example.com")
	asked := 0
	return func() error {
		asked++
		c, err := e.db.GetChild(t.Context(), child)
		if err != nil {
			return err
		}
		if c.Detached {
			return detachedMeanwhile
		}
		if asked == n {
			if err := e.db.TransferRun(t.Context(), child, other.ID); err != nil {
				t.Error(err)
			}
		}
		return nil
	}
}

// A live child handed off after its parent's close passed its checks is
// not closed: before its commit the close is refused with nothing
// committed, and during it the close's row write is refused. The child is
// put back as it was.
func TestCloseForParentHandedOffWhileItCloses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		at      int
		commits bool
	}{{"before the commit", 2, false}, {"during the commit", 3, true}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			child := attachedChild(t, e)
			if err := e.sched.CloseForParent(t.Context(), child, e.member.ID, domain.RunMerged, handedOffAt(t, e, child, tc.at)); !errors.Is(err, detachedMeanwhile) {
				t.Fatalf("close of a child handed off meanwhile = %v, want %v", err, detachedMeanwhile)
			}
			if row, err := e.db.GetRun(t.Context(), child); err != nil || row.Status != domain.RunRunning {
				t.Fatalf("child handed off meanwhile = %s, %v; want still running", row.Status, err)
			}
			if got := e.git.commitsFor(child); (len(got) != 0) != tc.commits {
				t.Fatalf("commits = %v, want some: %v", got, tc.commits)
			}
		})
	}
}

// A live child whose pause fails as its parent closes it, handed off before
// the close's row write, is put back: its driver and diff watch run again.
func TestCloseForParentRefusedAfterAFailedPause(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	child := attachedChild(t, e)
	e.rt.mu.Lock()
	e.rt.pauseErr = errors.New("pause unavailable")
	e.rt.mu.Unlock()
	attaches := e.rt.attachCount()
	if err := e.sched.CloseForParent(t.Context(), child, e.member.ID, domain.RunMerged, handedOffAt(t, e, child, 2)); !errors.Is(err, detachedMeanwhile) {
		t.Fatalf("close of a child handed off meanwhile = %v, want %v", err, detachedMeanwhile)
	}
	if row, err := e.db.GetRun(t.Context(), child); err != nil || row.Status != domain.RunRunning {
		t.Fatalf("child handed off meanwhile = %s, %v; want still running", row.Status, err)
	}
	e.git.mu.Lock()
	_, watching := e.git.watching[child]
	e.git.mu.Unlock()
	if got := e.rt.attachCount(); got == attaches || !watching {
		t.Fatalf("attaches %d -> %d, diff watch %v; want the session reattached and watched", attaches, got, watching)
	}
}

// A completed child handed off after its parent's acceptance passed its
// check is not accepted.
func TestAcceptanceForParentHandedOffBeforeItIsWritten(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	child := attachedChild(t, e)
	if err := e.sched.closeRun(t.Context(), child, humanClose(domain.RunCompleted, e.member.ID)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.db.SetRunReview(t.Context(), child, domain.ReviewReady, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.CloseForParent(t.Context(), child, e.member.ID, domain.RunCompleted, handedOffAt(t, e, child, 1)); !errors.Is(err, detachedMeanwhile) {
		t.Fatalf("acceptance of a child handed off meanwhile = %v, want %v", err, detachedMeanwhile)
	}
	if row, err := e.db.GetRun(t.Context(), child); err != nil || row.Review == domain.ReviewAccepted {
		t.Fatalf("child handed off meanwhile review = %q, %v; want not accepted", row.Review, err)
	}
}

// A live child its parent's acceptance closed while attached, then handed
// off before the acceptance is written, stays closed and unaccepted, and
// the parent is not told the close was refused.
func TestAcceptanceForParentHandedOffAfterItsClose(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	child := attachedChild(t, e)
	if err := e.sched.CloseForParent(t.Context(), child, e.member.ID, domain.RunCompleted, handedOffAt(t, e, child, 4)); err != nil {
		t.Fatalf("acceptance whose close committed = %v, want nil", err)
	}
	row, err := e.db.GetRun(t.Context(), child)
	if err != nil || row.Status != domain.RunCompleted || row.Review == domain.ReviewAccepted {
		t.Fatalf("child = %s review %q, %v; want completed, not accepted", row.Status, row.Review, err)
	}
	if c, err := e.db.GetChild(t.Context(), child); err != nil || !c.Detached {
		t.Fatalf("child detached = %v, %v; want handed off after the close", c != nil && c.Detached, err)
	}
}

// A live child that completes on its own as its parent accepts it, and is
// handed off before the acceptance is written, was neither closed nor
// accepted by the parent, which gets the refusal.
func TestAcceptanceForParentOfAChildThatCompletedOnItsOwn(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	child := attachedChildIn(t, e, domain.LaunchHeadless)
	handOff := handedOffAt(t, e, child, 2)
	asked := 0
	attached := func() error {
		asked++
		if asked == 1 {
			e.container(t, child).exitNow(0)
			e.waitStoreStatus(t, child, domain.RunCompleted)
			deadline := time.Now().Add(waitTimeout)
			for e.entryOf(child) != nil && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
		}
		return handOff()
	}
	if err := e.sched.CloseForParent(t.Context(), child, e.member.ID, domain.RunCompleted, attached); !errors.Is(err, detachedMeanwhile) {
		t.Fatalf("acceptance of a child that completed on its own, then handed off = %v, want %v", err, detachedMeanwhile)
	}
	if row, err := e.db.GetRun(t.Context(), child); err != nil || row.Review == domain.ReviewAccepted {
		t.Fatalf("child review = %q, %v; want not accepted", row.Review, err)
	}
}

// TestFailedRelaunchKeepsTheReview:a relaunch that fails puts the retained
// row back with the review it had, so a success still awaits its owner.
func TestFailedRelaunchKeepsTheReview(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(cfg *Config) { cfg.RunContainerTTL = time.Hour })
	ctx := t.Context()
	run, _ := e.launchFake(t, "relaunch a reviewed success")
	e.retainLegacyReportedRun(t, run.ID)
	ready, err := e.db.GetRun(ctx, run.ID)
	if err != nil || ready.Review != domain.ReviewReady || ready.ReviewChangedAt == nil {
		t.Fatalf("retained success = %+v, %v; want review ready", ready, err)
	}
	if err = e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	resumeErr := errors.New("runtime resume unavailable")
	s2 := e.newScheduler(t, &resumeFailureRuntime{Runtime: e.rt, resumeErr: resumeErr}, newFakePTY())
	t.Cleanup(func() { _ = s2.Close() })
	if err = s2.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = s2.Relaunch(ctx, run.ID, e.member.ID); !errors.Is(err, resumeErr) {
		t.Fatalf("Relaunch error = %v, want resume error", err)
	}
	if err = s2.CloseRun(ctx, run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatalf("CloseRun after the failed relaunch: %v", err)
	}
	row, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != domain.RunCompleted || row.Review != domain.ReviewReady || row.ReviewChangedAt == nil ||
		!row.ReviewChangedAt.Equal(*ready.ReviewChangedAt) || row.NeedKey() != ready.NeedKey() {
		t.Fatalf("row after the failed relaunch and a close = %s review %q at %v, want completed and ready at %v", row.Status, row.Review, row.ReviewChangedAt, ready.ReviewChangedAt)
	}
}

func TestCloseMergedReviewRechecksTheCheckoutAndReview(t *testing.T) {
	e := newReportingEnv(t, func(cfg *Config) { cfg.StallThreshold = time.Hour })
	ctx := t.Context()
	run, _ := e.launchReporting(t)
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	if err := e.sched.FinishReported(ctx, run.ID, "report-merged", domain.RunCompleted, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.ReportAgentState(ctx, run.ID, waitingForInput); err != nil {
		t.Fatal(err)
	}
	var ready *domain.Run
	waitFor(t, "success ready for review", func() bool {
		var err error
		ready, err = e.db.GetRun(ctx, run.ID)
		return err == nil && ready.Review == domain.ReviewReady && ready.AwaitsReview(false)
	})
	dirty := func(context.Context, domain.RunID, string) (bool, error) { return false, nil }
	if err := e.sched.CloseMergedReview(ctx, ready, e.member.ID, dirty); !errors.Is(err, ErrInvalidTransition) {
		t.Fatal(err)
	}
	if got, err := e.db.GetRun(ctx, run.ID); err != nil || !got.AwaitsReview(false) {
		t.Fatalf("dirty session = %+v, %v; want still ready for review", got, err)
	}
	stale := *ready
	stale.LastCommit = "old commit"
	if err := e.sched.CloseMergedReview(ctx, &stale, e.member.ID, func(context.Context, domain.RunID, string) (bool, error) {
		t.Fatal("checked a stale review's checkout")
		return false, nil
	}); !errors.Is(err, ErrReviewNotReported) {
		t.Fatal(err)
	}
	clean := func(context.Context, domain.RunID, string) (bool, error) { return true, nil }
	if err := e.sched.CloseMergedReview(ctx, ready, e.member.ID, clean); err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunMerged)
}

func TestCloseMergedReviewStopsTerminalsInARunningContainer(t *testing.T) {
	e := newTerminalTestEnv(t, func(cfg *Config) {
		cfg.ServerBinary = fakeServerBinary(t, "#!/bin/sh\necho aether\n")
		cfg.StallThreshold = time.Hour
	})
	withCoordination(t, e)
	ctx := t.Context()
	run, primary := e.launchReporting(t)
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	terminal := startTestTerminal(t, e, run.ID, "server")
	execution := terminalTestProcess(t, e, run.ID, terminal)
	rt := e.sched.cfg.Runtime.(*terminalTestRuntime)
	execution.stopGate = func(context.Context) error { return rt.refusePaused(primary.id) }
	if err := e.sched.FinishReported(ctx, run.ID, "report-merged", domain.RunCompleted, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.ReportAgentState(ctx, run.ID, waitingForInput); err != nil {
		t.Fatal(err)
	}
	var ready *domain.Run
	waitFor(t, "success ready for review", func() bool {
		var err error
		ready, err = e.db.GetRun(ctx, run.ID)
		return err == nil && ready.Review == domain.ReviewReady && ready.AwaitsReview(false)
	})
	clean := func(context.Context, domain.RunID, string) (bool, error) { return true, nil }
	if err := e.sched.CloseMergedReview(ctx, ready, e.member.ID, clean); err != nil {
		t.Fatalf("close a merged review with a running terminal: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunMerged)
	if state := execution.process.currentState(); state != "stopped" {
		t.Fatalf("terminal process after close = %s, want stopped", state)
	}
	if state := primary.currentState(); state != "paused" {
		t.Fatalf("session container after close = %s, want paused", state)
	}
}

// A merged review's close is asked the subsession check as any close is:
// where its locks are taken, before the merge check pauses the session,
// and again after the pause, which a refusal there undoes.
func TestCloseMergedReviewRefusedByItsParentCheck(t *testing.T) {
	for _, tc := range []struct {
		name    string
		at      int
		checked bool
	}{{"under the close's locks", 2, false}, {"after the merge check", 3, true}} {
		t.Run(tc.name, func(t *testing.T) {
			e := newReportingEnv(t, func(cfg *Config) { cfg.StallThreshold = time.Hour })
			ctx := t.Context()
			run, _ := e.launchReporting(t)
			e.waitStoreStatus(t, run.ID, domain.RunRunning)
			if err := e.sched.FinishReported(ctx, run.ID, "report-merged", domain.RunCompleted, time.Now()); err != nil {
				t.Fatal(err)
			}
			if err := e.sched.ReportAgentState(ctx, run.ID, waitingForInput); err != nil {
				t.Fatal(err)
			}
			var ready *domain.Run
			waitFor(t, "success ready for review", func() bool {
				var err error
				ready, err = e.db.GetRun(ctx, run.ID)
				return err == nil && ready.Review == domain.ReviewReady && ready.AwaitsReview(false)
			})
			checked := false
			spec := humanClose(domain.RunMerged, e.member.ID)
			spec.mergedReview = ready
			spec.cleanCheckout = func(context.Context, domain.RunID, string) (bool, error) {
				checked = true
				return true, nil
			}
			asked := 0
			spec.allowed = func() error {
				if asked++; asked >= tc.at {
					return detachedMeanwhile
				}
				return nil
			}
			if err := e.sched.closeByMember(ctx, run.ID, spec); !errors.Is(err, detachedMeanwhile) {
				t.Fatalf("merge close refused at ask %d = %v, want %v", tc.at, err, detachedMeanwhile)
			}
			if checked != tc.checked {
				t.Fatalf("checkout checked = %v, want %v", checked, tc.checked)
			}
			if row, err := e.db.GetRun(ctx, run.ID); err != nil || !row.AwaitsReview(false) {
				t.Fatalf("refused merge close left %+v, %v; want still ready for review", row, err)
			}
			e.sched.mu.Lock()
			paused := e.sched.runs[run.ID].paused
			e.sched.mu.Unlock()
			if paused {
				t.Fatal("refused merge close left the session paused")
			}
		})
	}
}
