package scheduler

import (
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// helperEnv is an env whose finished sessions are released after an hour
// and whose subsessions 15 minutes after their report was read.
func helperEnv(t *testing.T, p *proofs) *testEnv {
	t.Helper()
	e, _ := newACPEnv(t, func(cfg *Config) {
		cfg.RunSleepAfter, cfg.sleepAnyAgent = time.Nanosecond, true
		cfg.RunReleaseAfter = 0
		cfg.FinishedReleaseAfter, cfg.HelperReleaseAfter = time.Hour, 15*time.Minute
		cfg.WorkProof, cfg.ReturnProof = p, p
	})
	return e
}

// helperAsleep launches a subsession of parent, reserved under key, puts it
// to sleep, and makes it one whose agent reported activity ago and that
// nobody used since.
func (e *testEnv) helperAsleep(t *testing.T, parent *domain.Run, key string, activity domain.RunActivity, ago time.Duration) *supervised {
	t.Helper()
	reserved, _, err := e.db.ReserveChild(t.Context(), &domain.ChildReservation{
		ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID), WorkspaceID: e.ws.ID,
		OwnerID: e.member.ID, AccountID: e.member.ID, Harness: "fake", Mode: domain.LaunchACP,
		Purpose: "say pong", Task: "say pong", IdempotencyKey: key, RequestHash: key,
	})
	if err != nil {
		t.Fatal(err)
	}
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP,
		domain.LaunchOptions{ReservedRunID: reserved.RunID})
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, child.ID)
	waitItems(t, e.sched, child.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, child.ID)
	entry := e.entryOf(child.ID)
	entry.lifecycleMu.Lock()
	entry.lifecycleMu.Unlock() //nolint:staticcheck // only waits for the holder
	at := time.Now().UTC().Add(-ago)
	e.sched.mu.Lock()
	entry.activity = activity
	entry.timed = timedClock{Finished: at}
	entry.lastUsed = at
	if entry.agentSessionID == "" {
		entry.agentSessionID = "conversation-1"
	}
	e.sched.mu.Unlock()
	return entry
}

// reports appends the outcome report of the subsession from, with the mail
// that carries it to its parent to.
func (e *testEnv) reports(t *testing.T, from, to domain.RunID, outcome store.CoordOutcome) {
	t.Helper()
	entry := e.entryOf(from)
	e.sched.mu.Lock()
	at := entry.timed.Finished
	e.sched.mu.Unlock()
	report := &store.CoordReport{CreatedAt: at, WorkspaceID: e.ws.ID, RunID: from, Outcome: outcome, Summary: "done", IdempotencyKey: "report-" + string(from)}
	if err := e.db.AppendCoordReport(t.Context(), report); err != nil {
		t.Fatal(err)
	}
	mail := &store.RunMessage{WorkspaceID: e.ws.ID, FromRun: from, ToRun: to, Body: "done", CorrelationID: report.ID, IdempotencyKey: "mail-" + string(from)}
	if err := e.db.AppendRunMessage(t.Context(), mail, 16); err != nil {
		t.Fatal(err)
	}
}

// timedSweep judges entry's timed release as releaseIdle does at now, and
// reports whether its release started.
func (e *testEnv) timedSweep(t *testing.T, entry *supervised, now time.Time) bool {
	t.Helper()
	e.sched.mu.Lock()
	due := e.sched.timedDueLocked(entry, now)
	e.sched.mu.Unlock()
	return due && e.sched.tryTimedRelease(t.Context(), entry, now)
}

func (e *testEnv) timedDue(entry *supervised) time.Time {
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	return entry.timed.Due
}

// A subsession whose report its parent's agent reads five minutes after it
// was made is released 15 minutes after that reading, not at the hour the
// check before the reading worked out.
func TestAHelperWhoseReportIsReadLaterIsReleasedOnTheHelperTime(t *testing.T) {
	t.Parallel()
	p := &proofs{}
	e := helperEnv(t, p)
	parent := e.launchACP(t, "parent")
	entry := e.helperAsleep(t, parent, "read-late", domain.ActivityFinished, 5*time.Minute)
	e.reports(t, entry.runID, parent.ID, store.CoordOutcomeFailure)
	e.sched.mu.Lock()
	reported := entry.timed.Finished
	e.sched.mu.Unlock()

	before := time.Now().UTC()
	if e.timedSweep(t, entry, before) {
		t.Fatal("a subsession was released five minutes after its report")
	}
	if due := e.timedDue(entry); !due.Equal(reported.Add(time.Hour)) {
		t.Fatalf("with its report unread it is due at %s, want an hour after the report, %s", due, reported.Add(time.Hour))
	}
	if _, _, _, err := e.db.DeliverRunMessages(t.Context(), parent.ID, "", 16); err != nil {
		t.Fatal(err)
	}
	read := time.Now().UTC()
	if e.timedSweep(t, entry, read.Add(2*time.Minute)) {
		t.Fatal("a subsession was released two minutes after its report was read")
	}
	due := e.timedDue(entry)
	if due.Before(before.Add(15*time.Minute)) || due.After(read.Add(15*time.Minute)) {
		t.Fatalf("after its report was read it is due at %s, want 15 minutes after the reading, between %s and %s",
			due, before.Add(15*time.Minute), read.Add(15*time.Minute))
	}
	if e.timedSweep(t, entry, due.Add(-time.Second)) {
		t.Fatal("a subsession was released before its 15 minutes")
	}
	waitFor(t, "the release at 15 minutes after the reading", func() bool { return e.timedSweep(t, entry, due.Add(time.Second)) })
	e.waitReleased(t, entry.runID)
	if p.asked() != 1 {
		t.Fatalf("asked for proof %d times, want once", p.asked())
	}
}

// A subsession whose report says it failed is released on the helper time
// as one that succeeded is. A session of its own that failed is not, nor a
// subsession that failed with no report or was sent a message since its
// report.
func TestAHelperThatReportedFailureIsReleasedOnTheHelperTime(t *testing.T) {
	t.Parallel()
	p := &proofs{}
	e := helperEnv(t, p)
	ctx := t.Context()
	parent := e.launchACP(t, "parent")
	late := time.Now().UTC().Add(3 * time.Hour)

	lead := e.entryOf(e.finishedAsleep(t, 2*time.Hour))
	e.sched.mu.Lock()
	lead.activity = domain.ActivityFailed
	e.sched.mu.Unlock()
	if e.timedSweep(t, lead, late) || !e.timedDue(lead).IsZero() {
		t.Fatalf("a failed session of its own is due at %s; want no timed release", e.timedDue(lead))
	}

	silent := e.helperAsleep(t, parent, "silent", domain.ActivityFailed, 2*time.Hour)
	if e.timedSweep(t, silent, late) || !e.timedDue(silent).IsZero() {
		t.Fatalf("a subsession that failed with no report is due at %s; want no timed release", e.timedDue(silent))
	}

	told := e.helperAsleep(t, parent, "told", domain.ActivityFailed, 2*time.Hour)
	e.reports(t, told.runID, parent.ID, store.CoordOutcomeFailure)
	_, token, _, err := e.db.DeliverRunMessages(ctx, parent.ID, "", 16)
	if err != nil {
		t.Fatal(err)
	}
	again := &store.RunMessage{WorkspaceID: e.ws.ID, FromRun: parent.ID, ToRun: told.runID, Body: "try once more", IdempotencyKey: "again"}
	if err = e.db.AppendRunMessage(ctx, again, 16); err != nil {
		t.Fatal(err)
	}
	if e.timedSweep(t, told, late) || !e.timedDue(told).IsZero() {
		t.Fatalf("a subsession sent a message since its report is due at %s; want no timed release", e.timedDue(told))
	}

	failed := e.helperAsleep(t, parent, "failed", domain.ActivityFailed, 2*time.Hour)
	e.reports(t, failed.runID, parent.ID, store.CoordOutcomeFailure)
	before := time.Now().UTC()
	batch, _, acked, err := e.db.DeliverRunMessages(ctx, parent.ID, token, 16)
	if err != nil || !acked || len(batch) != 1 || batch[0].FromRun != failed.runID {
		t.Fatalf("delivery of failure report: acked %v, messages %d, error %v", acked, len(batch), err)
	}
	read := time.Now().UTC()
	if e.timedSweep(t, failed, read.Add(14*time.Minute)) {
		t.Fatal("a subsession was released before its 15 minutes")
	}
	if due := e.timedDue(failed); due.Before(before.Add(15*time.Minute)) || due.After(read.Add(15*time.Minute)) {
		t.Fatalf("a subsession whose failure was read is due at %s, want 15 minutes after the reading", due)
	}
	waitFor(t, "the release of the subsession that failed", func() bool { return e.timedSweep(t, failed, read.Add(16*time.Minute)) })
	e.waitReleased(t, failed.runID)
}

func TestHelperMessageDuringProofKeepsTheSandbox(t *testing.T) {
	t.Parallel()
	p := &proofs{}
	e := helperEnv(t, p)
	ctx := t.Context()
	parent := e.launchACP(t, "parent")
	entry := e.helperAsleep(t, parent, "during-proof", domain.ActivityFinished, 2*time.Hour)
	e.reports(t, entry.runID, parent.ID, store.CoordOutcomeFailure)
	if _, _, _, err := e.db.DeliverRunMessages(ctx, parent.ID, "", 16); err != nil {
		t.Fatal(err)
	}
	sent := make(chan error, 1)
	p.during = func() {
		sent <- e.db.AppendRunMessage(ctx, &store.RunMessage{WorkspaceID: e.ws.ID, FromRun: parent.ID, ToRun: entry.runID, Body: "one more task", IdempotencyKey: "during"}, 16)
	}
	waitFor(t, "the helper release to start", func() bool { return e.timedSweep(t, entry, time.Now().UTC().Add(16*time.Minute)) })
	select {
	case err := <-sent:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(waitTimeout):
		t.Fatal("proof did not start")
	}
	waitFor(t, "the helper release to stop", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return entry.end == nil && entry.endDone == nil && !entry.finalizing
	})
	if hold := e.timedHold(entry.runID); e.rt.byName(string(entry.runID)) == nil || !strings.HasPrefix(hold, "F2:") {
		t.Fatalf("new helper message during proof: sandbox kept %v, hold %q, want kept at F2", e.rt.byName(string(entry.runID)) != nil, hold)
	}
}

func TestHelperDeliveryDuringProofStartsTheShorterWait(t *testing.T) {
	t.Parallel()
	p := &proofs{}
	e := helperEnv(t, p)
	ctx := t.Context()
	parent := e.launchACP(t, "parent")
	entry := e.helperAsleep(t, parent, "read-during-proof", domain.ActivityFinished, 2*time.Hour)
	e.reports(t, entry.runID, parent.ID, store.CoordOutcomeFailure)
	p.during = func() {
		p.during = nil // Prove holds p.mu.
		batch, _, _, err := e.db.DeliverRunMessages(ctx, parent.ID, "", 16)
		if err != nil || len(batch) != 1 || batch[0].FromRun != entry.runID {
			t.Errorf("delivery during proof: messages %d, error %v", len(batch), err)
		}
	}
	waitFor(t, "the one-hour release to start", func() bool { return e.timedSweep(t, entry, time.Now().UTC()) })
	waitFor(t, "the one-hour release to stop", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return entry.end == nil && entry.endDone == nil && !entry.finalizing
	})
	if p.asked() != 1 || e.rt.byName(string(entry.runID)) == nil {
		t.Fatal("the first proof should keep the helper's sandbox")
	}
	delivery, err := e.db.ReportDelivery(ctx, entry.runID, parent.ID)
	if err != nil || delivery.HandedAt.IsZero() {
		t.Fatalf("delivery: %+v, error %v", delivery, err)
	}
	sc, err := e.sched.readSidecar(entry.runID)
	if err != nil {
		t.Fatal(err)
	}
	due := delivery.HandedAt.Add(15 * time.Minute)
	row := &domain.Run{Status: domain.RunRunning, Activity: domain.ActivityFinished}
	if clock := seedTimed(true, row, sc, delivery.HandedAt, 30*time.Second); clock.Retry.After(due) {
		t.Errorf("a restart would defer the helper until %v, due %v", clock.Retry, due)
	}
	if e.timedSweep(t, entry, due.Add(-time.Second)) {
		t.Fatal("the helper was released before the delivery wait elapsed")
	}
	if !e.timedSweep(t, entry, due.Add(time.Minute)) {
		t.Fatal("the helper is still held 16 minutes after delivery")
	}
	e.waitReleased(t, entry.runID)
}

// A subsession whose success is on its way back to its parent, or kept open
// for it, is no timer's to release: a release commits and publishes.
func TestATimerLeavesASubsessionThatReportedSuccess(t *testing.T) {
	t.Parallel()
	p := &proofs{}
	e := helperEnv(t, p)
	parent := e.launchACP(t, "parent")
	entry := e.helperAsleep(t, parent, "reported", domain.ActivityFinished, 2*time.Hour)
	e.reports(t, entry.runID, parent.ID, store.CoordOutcomeSuccess)
	if e.timedSweep(t, entry, time.Now().UTC().Add(48*time.Hour)) || p.asked() != 0 {
		t.Fatal("a timed release took the sandbox of a subsession that reported success")
	}
}
