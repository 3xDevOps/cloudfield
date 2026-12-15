package push

import (
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
)

const ceiling = "the check of the 2048-byte pack passed its 2h0m0s limit, the longest a check gets: split it in the session with git repack -a -d --max-pack-size=64m, or close the session and Discard its checkout"

// restart runs a new Service on the harness's store in place of the last,
// as a server restart does.
func (h *harness) restart() {
	h.t.Helper()
	if err := h.svc.Close(); err != nil {
		h.t.Fatal(err)
	}
	h.start()
}

// ended is an ended session of ada's with a checkout.
func (h *harness) ended(task string) *domain.Run {
	h.t.Helper()
	run := &domain.Run{WorkspaceID: h.ws.ID, MemberID: h.ada.ID, Task: task, Harness: "claude",
		Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning, Worktree: "/data/checkouts/" + task}
	if err := h.db.CreateRun(h.ctx, run); err != nil {
		h.t.Fatal(err)
	}
	h.status(run, domain.RunInterrupted, "", "server restarted")
	return run
}

// keep records run's checkout of key kept, as the scheduler does: the row,
// then the timeline note.
func (h *harness) keep(run *domain.Run, key domain.RunID, failure string) {
	h.t.Helper()
	if err := h.db.SetPublishRefusal(h.ctx, domain.PublishRefusal{Run: run.ID, Key: key, Workspace: h.ws.ID, Branch: "cloudfield/ship",
		Outcome: domain.PublishCheckoutKept, Failure: failure, UpdatedAt: time.Now().UTC()}); err != nil {
		h.t.Fatal(err)
	}
	h.publish(run, events.TimelinePayload{Kind: events.TimelineNote, Message: "Cloudfield keeps this session's checkout"})
}

// refuse records a refusal of run's checkout of key, as the git engine
// does: the row, then the diff not current.
func (h *harness) refuse(run *domain.Run, key domain.RunID, reason string) {
	h.t.Helper()
	if err := h.db.SetCheckoutRefused(h.ctx, run.ID, key, h.clock.now().UTC(), reason, ""); err != nil {
		h.t.Fatal(err)
	}
	h.publish(run, events.RunDiffPayload{NotCurrent: &events.DiffNotCurrent{Since: h.clock.now().UTC(), Error: reason, Refused: true}})
}

// current records run's checkout of key current again.
func (h *harness) current(run *domain.Run, key domain.RunID) {
	h.t.Helper()
	if err := h.db.EndCheckoutRefusal(h.ctx, key); err != nil {
		h.t.Fatal(err)
	}
	h.publish(run, events.RunDiffPayload{Files: []events.FileDiffStat{}})
}

// The checkout the server keeps for an ended session is told to its owner
// once, when it is first kept: not again as the hourly pass records it
// anew, nor after a restart; discarding it clears the notification.
func TestAKeptCheckoutIsToldOnce(t *testing.T) {
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.ended("ship")
	phone.expectNone(t, testQuiet)
	want := notification{Title: "ship", Body: "Checkout kept for branch cloudfield/ship: Resume the session to work in it, or Discard it", Run: string(run.ID)}

	h.keep(run, run.ID, "scheduler: check session's checkout: the check of the 2048-byte pack passed its 15m0s limit")
	phone.expect(t, want)
	h.keep(run, run.ID, "scheduler: check session's checkout: the check of the 2048-byte pack passed its 30m0s limit")
	phone.expectNone(t, testQuiet)

	if err := h.db.DeletePublishRefusal(h.ctx, run.ID, run.ID); err != nil {
		t.Fatal(err)
	}
	h.publish(run, events.TimelinePayload{Kind: events.TimelineNote, Message: "Discarded the checkout Cloudfield kept for this session."})
	phone.expect(t, notification{Title: "ship", Body: clearedBody, Run: string(run.ID), Clear: true})

	h.keep(run, run.ID, "a stash holds work")
	phone.expect(t, want)
	h.restart()
	phone.expectNone(t, testQuiet)
	h.keep(run, run.ID, "a stash holds work")
	phone.expectNone(t, testQuiet)
}

// Kept checkouts of a session's repositories are told in one need that
// names how many are kept: a second repository's kept checkout is pushed
// with the count, also when the server restarted in between.
func TestEachKeptRepositoryIsTold(t *testing.T) {
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.ended("ship")
	h.keep(run, run.ID, "a stash holds work")
	phone.expect(t, notification{Title: "ship", Body: "Checkout kept for branch cloudfield/ship: Resume the session to work in it, or Discard it", Run: string(run.ID)})
	h.restart()
	h.keep(run, run.ID+"-extra", "a stash holds work")
	phone.expect(t, notification{Title: "ship", Body: "Checkouts kept in 2 repositories for branch cloudfield/ship: Resume the session to work in them, or Discard them", Run: string(run.ID)})
}

// An open session's diff that a refusal stopped is told once, with the
// refusal's way out, and not again as its error changes, after a restart
// or after the session's sleep; a diff not current while a check runs or
// waits to run again is not told. One too long for a push says where the
// whole reason is, not a cut one.
func TestARefusedCheckoutIsToldOnce(t *testing.T) {
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Tidy the build", domain.LaunchACP)

	h.publish(run, events.RunDiffPayload{NotCurrent: &events.DiffNotCurrent{Since: time.Now().UTC(), Error: "the check of the 2048-byte pack passed its 15m0s limit; it is checked again later"}})
	phone.expectNone(t, testQuiet)

	h.refuse(run, run.ID, ceiling)
	phone.expect(t, notification{Title: "Tidy the build", Body: clip("Diff not current: "+ceiling, maxBodyRunes), Run: string(run.ID)})
	h.refuse(run, run.ID, "the checkout's object file .git/objects/ab/cd is cut short")
	phone.expectNone(t, testQuiet)
	h.clock.advance(refusedEvery)
	h.restart()
	h.refuse(run, run.ID, ceiling)
	phone.expectNone(t, testQuiet)
	h.runs.paused.Store(true)
	h.publish(run, events.TimelinePayload{Kind: events.TimelineNote, Message: "Paused"})
	h.runs.paused.Store(false)
	h.refuse(run, run.ID, ceiling)
	phone.expectNone(t, testQuiet)

	h.current(run, run.ID)
	h.clock.advance(refusedEvery)
	h.refuse(run, run.ID, "gitengine: "+ceiling+": git verify-pack: signal: killed")
	phone.expect(t, notification{Title: "Tidy the build", Body: refusedTooLong, Run: string(run.ID)})
}

// A session's refusals are pushed at most once an hour, across flips
// between refused and current, its repositories and a restart: one that
// begins within the hour of the last push is pushed when the hour ends if
// it still stands, and one that ended by then is not.
func TestARefusedCheckoutIsPushedAtMostHourly(t *testing.T) {
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Tidy the build", domain.LaunchACP)
	want := notification{Title: "Tidy the build", Body: clip("Diff not current: "+ceiling, maxBodyRunes), Run: string(run.ID)}
	cleared := notification{Title: "Tidy the build", Body: clearedBody, Run: string(run.ID), Clear: true}

	h.refuse(run, run.ID, ceiling)
	phone.expect(t, want)
	h.current(run, run.ID)
	phone.expect(t, cleared)
	for range 3 {
		h.clock.advance(time.Minute)
		h.refuse(run, run.ID, ceiling)
		phone.expectNone(t, testQuiet)
		h.current(run, run.ID)
	}
	h.refuse(run, run.ID+"-extra", ceiling)
	phone.expectNone(t, testQuiet)
	if _, n, _, err := h.svc.read(h.ctx, run.ID); err != nil || n == nil || n.body != want.Body {
		t.Fatalf("the refusal within the hour reads as %+v, %v; want it shown as %q", n, err, want.Body)
	}
	h.restart()
	phone.expectNone(t, testQuiet)
	h.current(run, run.ID+"-extra")
	h.refuse(run, run.ID, ceiling)
	phone.expectNone(t, testQuiet)

	h.clock.advance(refusedEvery)
	h.publish(run, events.RunDiffPayload{NotCurrent: &events.DiffNotCurrent{Since: h.clock.now().UTC(), Error: ceiling, Refused: true}})
	phone.expect(t, want)
}

// A refusal standing when the server starts, its owner never told of it,
// is pushed once with no event, and its two repositories' refusals as one;
// one told before the start is not, though the push was never sent.
func TestARefusalStandingAtStartIsPushedOnce(t *testing.T) {
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Tidy the build", domain.LaunchACP)
	told := h.run(h.ada, "Told before", domain.LaunchACP)
	if err := h.svc.Close(); err != nil {
		t.Fatal(err)
	}
	since := h.clock.now().UTC().Add(-time.Hour)
	for _, r := range []struct {
		run *domain.Run
		key domain.RunID
	}{{run, run.ID}, {run, run.ID + "-extra"}, {told, told.ID}} {
		if err := h.db.SetCheckoutRefused(h.ctx, r.run.ID, r.key, since, ceiling, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.db.TellCheckoutRefusal(h.ctx, told.ID, told.ID, since, since); err != nil {
		t.Fatal(err)
	}
	h.start()
	phone.expect(t, notification{Title: "Tidy the build", Body: clip("Diff not current: "+ceiling, maxBodyRunes), Run: string(run.ID)})
	phone.expectNone(t, testQuiet)
	h.publish(told, events.RunDiffPayload{NotCurrent: &events.DiffNotCurrent{Since: since, Error: ceiling, Refused: true}})
	phone.expectNone(t, testQuiet)
	h.restart()
	phone.expectNone(t, testQuiet)
}

// A refusal is recorded told before its push leaves, so a server that
// stops while it is sent does not send it again.
func TestARefusalIsRecordedToldBeforeItIsSent(t *testing.T) {
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	phone.slow.Store(true)
	t.Cleanup(func() { close(phone.release) })
	run := h.run(h.ada, "Tidy the build", domain.LaunchACP)
	h.refuse(run, run.ID, ceiling)
	phone.expect(t, notification{Title: "Tidy the build", Body: clip("Diff not current: "+ceiling, maxBodyRunes), Run: string(run.ID)})
	refused, ok, err := h.db.CheckoutRefusal(h.ctx, run.ID)
	if err != nil || !ok || !refused.Told || refused.LastPushed.IsZero() {
		t.Fatalf("while its push is sent the refusal reads %+v, %v, %v; want it told and pushed", refused, ok, err)
	}
}

// The push of a refusal is since the time the store keeps, as its Needs you
// item is.
func TestARefusalIsPushedSinceItsStoredTime(t *testing.T) {
	h := newHarness(t)
	run := h.run(h.ada, "Tidy the build", domain.LaunchACP)
	since := time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)
	if err := h.db.SetCheckoutRefused(h.ctx, run.ID, run.ID, since, ceiling, ""); err != nil {
		t.Fatal(err)
	}
	if _, n, _, err := h.svc.read(h.ctx, run.ID); err != nil || n == nil || !n.since.Equal(since) {
		t.Fatalf("the refusal's need = %+v, %v; want it since %s", n, err, since)
	}
}
