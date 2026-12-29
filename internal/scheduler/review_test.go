package scheduler

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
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
	pty := newFakePTY()
	s2 := e.newScheduler(t, e.rt, pty)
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

	pty.submit(run.ID)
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
	waitFor(t, "the end to remove the completed session's record", func() bool {
		_, err := s2.readSidecar(run.ID)
		return errors.Is(err, os.ErrNotExist)
	})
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
	spec.awaiting = []domain.RunReview{domain.ReviewReady}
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

// TestReviewFinishedCompletesASuccessPutOffForLater: Mark all complete
// takes a live success put off for later, which a reportedOnly complete
// refuses.
func TestReviewFinishedCompletesASuccessPutOffForLater(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, _ := e.launchFake(t, "put off for later")
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	if _, err := e.db.UpdateRunStatus(ctx, run.ID, domain.RunNeedsAttention, "agent reported success", domain.ActivityFinished, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.db.SetRunReview(ctx, run.ID, domain.ReviewLater, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sched.Review(ctx, run.ID, e.member.ID, protocol.RunReviewComplete, true); !errors.Is(err, ErrReviewNotReported) {
		t.Fatalf("reportedOnly complete of a put-off session = %v, want ErrReviewNotReported", err)
	}
	asked := 0
	if _, err := e.sched.ReviewFinished(ctx, run.ID, e.member.ID, finishedReviews, func(paused bool) error {
		asked++
		if paused {
			return errors.New("asked as paused")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if asked == 0 {
		t.Fatal("confirmed never asked")
	}
	// It answers before the end, which writes the status, then the
	// acceptance.
	waitFor(t, "the put-off session completed and accepted", func() bool {
		r, err := e.db.GetRun(ctx, run.ID)
		return err == nil && r.Status == domain.RunCompleted && r.Review == domain.ReviewAccepted
	})
}

// TestReviewFinishedConfirmsUnderTheLock: Mark all complete's check is
// asked only while s.mu is held, so a Review later that moves status_seq
// after the session was read is seen and refuses the close.
func TestReviewFinishedConfirmsUnderTheLock(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, _ := e.launchFake(t, "put off while closing")
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	if _, err := e.db.UpdateRunStatus(ctx, run.ID, domain.RunNeedsAttention, "agent reported success", domain.ActivityFinished, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.db.SetRunReview(ctx, run.ID, domain.ReviewReady, ""); err != nil {
		t.Fatal(err)
	}
	shown, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.sched.Review(ctx, run.ID, e.member.ID, protocol.RunReviewLater, false); err != nil {
		t.Fatal(err)
	}
	changed := errors.New("changed")
	_, err = e.sched.ReviewFinished(ctx, run.ID, e.member.ID, finishedReviews, func(bool) error {
		if e.sched.mu.TryLock() {
			e.sched.mu.Unlock()
			t.Error("confirmed asked without s.mu")
		}
		current, gerr := e.db.GetRun(ctx, run.ID)
		if gerr != nil {
			return gerr
		}
		if current.StatusSeq != shown.StatusSeq {
			return changed
		}
		return nil
	})
	if !errors.Is(err, changed) {
		t.Fatalf("Mark all complete after Review later = %v, want %v", err, changed)
	}
	if r, gerr := e.db.GetRun(ctx, run.ID); gerr != nil || !r.Status.Live() || r.Review != domain.ReviewLater {
		t.Fatalf("refused session = %+v, %v; want still open and later", r, gerr)
	}
}

// TestReviewFinishedAcceptsAHandedOffChild: a completed subsession handed
// off to another member is a session of its own, and Mark all complete accepts it.
func TestReviewFinishedAcceptsAHandedOffChild(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	child := attachedChild(t, e)
	if err := e.sched.closeRun(ctx, child, humanClose(domain.RunCompleted, e.member.ID)); err != nil {
		t.Fatal(err)
	}
	e.waitEnded(t, child)
	if _, _, err := e.db.SetRunReview(ctx, child, domain.ReviewReady, ""); err != nil {
		t.Fatal(err)
	}
	bea := newSteerer(t, e, "Bea", "Bea", "bea@example.com")
	if err := e.db.TransferRun(ctx, child, bea.ID); err != nil {
		t.Fatal(err)
	}
	if c, err := e.db.GetChild(ctx, child); err != nil || !c.Detached {
		t.Fatalf("child detached = %v, %v; want handed off", c != nil && c.Detached, err)
	}
	if _, err := e.sched.ReviewFinished(ctx, child, bea.ID, finishedReviews, func(bool) error { return nil }); err != nil {
		t.Fatalf("Mark all complete of a handed-off child = %v, want nil", err)
	}
	if r, err := e.db.GetRun(ctx, child); err != nil || r.Status != domain.RunCompleted || r.Review != domain.ReviewAccepted {
		t.Fatalf("handed-off child = %s review %q, %v; want completed and accepted", r.Status, r.Review, err)
	}
}

var finishedReviews = []domain.RunReview{domain.ReviewReady, domain.ReviewLater}

// TestReviewFinishedAsksWhetherPaused: Mark all complete's check under the
// lock sees a session paused after it was read, and its refusal keeps the
// session open.
func TestReviewFinishedAsksWhetherPaused(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, _ := e.launchFake(t, "paused while finished")
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	if _, err := e.db.UpdateRunStatus(ctx, run.ID, domain.RunNeedsAttention, "agent reported success", domain.ActivityFinished, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.db.SetRunReview(ctx, run.ID, domain.ReviewReady, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.Pause(ctx, run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	refused := errors.New("paused")
	_, err := e.sched.ReviewFinished(ctx, run.ID, e.member.ID, finishedReviews, func(paused bool) error {
		if paused {
			return refused
		}
		return nil
	})
	if !errors.Is(err, refused) {
		t.Fatalf("Mark all complete of a paused session = %v, want its refusal", err)
	}
	if r, gerr := e.db.GetRun(ctx, run.ID); gerr != nil || !r.Status.Live() || r.Review != domain.ReviewReady {
		t.Fatalf("refused session = %+v, %v; want still open and ready", r, gerr)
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
	if _, err := e.sched.ReviewFinished(ctx, run.ID, e.member.ID, finishedReviews, func(bool) error { return nil }); !errors.Is(err, ErrReviewNotReported) {
		t.Fatalf("Mark all complete of a reopened session = %v, want ErrReviewNotReported", err)
	}
	// So is one that passed Review's read and reached the close after the
	// run was completed and reopened: the close judges it again under the
	// run's lifecycle lock.
	spec := humanClose(domain.RunCompleted, e.member.ID)
	spec.awaiting = []domain.RunReview{domain.ReviewReady}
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

// A parent's close of a child handed off before the close's last check is
// refused with nothing done; one handed off after it stands, as the agent
// has stopped, and the child's status is written plainly.
func TestCloseForParentHandedOffWhileItCloses(t *testing.T) {
	t.Parallel()
	t.Run("before the last check", func(t *testing.T) {
		t.Parallel()
		e := newTestEnv(t, nil)
		child := attachedChild(t, e)
		if err := e.sched.CloseForParent(t.Context(), child, e.member.ID, domain.RunMerged, handedOffAt(t, e, child, 1)); !errors.Is(err, detachedMeanwhile) {
			t.Fatalf("close of a child handed off meanwhile = %v, want %v", err, detachedMeanwhile)
		}
		if row, err := e.db.GetRun(t.Context(), child); err != nil || row.Status != domain.RunRunning || len(e.git.commitsFor(child)) != 0 {
			t.Fatalf("child handed off meanwhile = %s, %v, commits %q; want still running and nothing committed", row.Status, err, e.git.commitsFor(child))
		}
	})
	t.Run("after the last check", func(t *testing.T) {
		t.Parallel()
		e := newTestEnv(t, nil)
		child := attachedChild(t, e)
		if err := e.sched.CloseForParent(t.Context(), child, e.member.ID, domain.RunMerged, handedOffAt(t, e, child, 2)); err != nil {
			t.Fatalf("close of a child handed off after its last check = %v, want nil", err)
		}
		e.waitEnded(t, child)
		if row, err := e.db.GetRun(t.Context(), child); err != nil || row.Status != domain.RunMerged || len(e.git.commitsFor(child)) != 1 {
			t.Fatalf("child = %s, %v, commits %q; want merged with its work committed", row.Status, err, e.git.commitsFor(child))
		}
	})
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

// A live child its parent's acceptance ended while attached, handed off
// after the end's last check, is completed and accepted: the acceptance
// rides with the end, which stands once the agent has stopped.
func TestAcceptanceForParentHandedOffAfterItsClose(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	child := attachedChild(t, e)
	if err := e.sched.CloseForParent(t.Context(), child, e.member.ID, domain.RunCompleted, handedOffAt(t, e, child, 2)); err != nil {
		t.Fatalf("acceptance whose close committed = %v, want nil", err)
	}
	e.waitEnded(t, child)
	row, err := e.db.GetRun(t.Context(), child)
	if err != nil || row.Status != domain.RunCompleted || row.Review != domain.ReviewAccepted {
		t.Fatalf("child = %s review %q, %v; want completed and accepted", row.Status, row.Review, err)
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
