package push

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const ceiling = "the 2048-byte pack's check passed its 2h0m0s maximum: split it in the session with git repack -a -d --max-pack-size=64m, or close it and Discard its checkout"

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
// or after a pause; a diff not current while a check runs or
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
	h.refuse(run, run.ID, "file .git/objects/ab/cd is cut short")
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
	h.refuse(run, run.ID, "git fsck failed. git said: "+strings.Repeat("error in tree "+strings.Repeat("ab", 20)+": hasDotgit: contains '.git' ", 3))
	phone.expect(t, notification{Title: "Tidy the build", Body: refusedTooLong, Run: string(run.ID)})
}

// A refusal too long for one line of a grouped push, or of a digest, is
// that line as where the whole reason is, never cut.
func TestARefusalTooLongForASummaryLineSaysWhereItIs(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	asking, refused := h.run(h.ada, "Fix login test", domain.LaunchACP), h.run(h.ada, "Tidy the build", domain.LaunchACP)
	h.status(asking, domain.RunNeedsAttention, domain.ActivityNeedsYou, "needs input: run the migration?")
	phone.expect(t, notification{Title: "Fix login test", Body: "run the migration?", Run: string(asking.ID)})
	h.clock.advance(time.Minute)
	h.refuse(refused, refused.ID, ceiling)
	phone.expect(t, notification{Title: "2 things need you", Body: "Fix login test: run the migration?\nTidy the build: " + refusedTooLong, Quiet: true})

	quiet := newHarness(t)
	phone = quiet.subscribe(quiet.ada)
	now := quiet.clock.now().UTC()
	if err := quiet.db.PutNotifyPrefs(quiet.ctx, quiet.ada.ID, store.NotifyPrefs{
		Push: true, Level: protocol.NotifyBlockers, DigestAt: now.Add(6 * time.Hour).Format("15:04"),
		QuietStart: now.Add(-time.Hour).Format("15:04"), QuietEnd: now.Add(time.Hour).Format("15:04"), QuietTZ: "UTC",
	}); err != nil {
		t.Fatal(err)
	}
	refused = quiet.run(quiet.ada, "Tidy the build", domain.LaunchACP)
	quiet.refuse(refused, refused.ID, ceiling)
	quiet.eventuallyQueued(quiet.ada, 1)
	quiet.clock.advance(time.Hour + time.Minute)
	quiet.svc.sendDigests(quiet.ctx)
	phone.expect(t, notification{Title: "Cloudfield · 1 need you", Body: "Overnight: proj  Tidy the build: " + refusedTooLong + "  [Answer]", Notice: true})
}

// A session's refusals are pushed at most once an hour, across flips
// between refused and current, its repositories and a restart: one that
// begins within the hour of the last push is pushed when the hour ends if
// it still stands, with no other event, and one that ended by then is not.
func TestARefusedCheckoutIsPushedAtMostHourly(t *testing.T) {
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Tidy the build", domain.LaunchACP)
	want := notification{Title: "Tidy the build", Body: clip("Diff not current: "+ceiling, maxBodyRunes), Run: string(run.ID)}
	cleared := notification{Title: "Tidy the build", Body: clearedBody, Run: string(run.ID), Clear: true}

	// The first push goes out just under an hour ago, so the hour ends
	// within seconds of the clock's return to now.
	quiet := refusedEvery - 8*time.Second
	h.clock.advance(-quiet)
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

	h.clock.advance(quiet - 3*time.Minute)
	h.restart()
	phone.expectNone(t, testQuiet)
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

// The push of a refusal carries the time the store keeps, as its Needs you
// item does, for the device to show.
func TestARefusalIsPushedSinceItsStoredTime(t *testing.T) {
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Tidy the build", domain.LaunchACP)
	since := time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)
	if err := h.db.SetCheckoutRefused(h.ctx, run.ID, run.ID, since, ceiling, ""); err != nil {
		t.Fatal(err)
	}
	h.publish(run, events.RunDiffPayload{NotCurrent: &events.DiffNotCurrent{Since: since, Error: ceiling, Refused: true}})
	phone.expect(t, notification{Title: "Tidy the build", Body: clip("Diff not current: "+ceiling, maxBodyRunes), Run: string(run.ID)})
	if got := phone.since.Load(); got != since.UnixMilli() {
		t.Fatalf("the push carries since %d, want %d (%s)", got, since.UnixMilli(), since)
	}
}

// A push for a session's refusal tells every refusal of it standing then,
// so one that began earlier in the hour is not pushed after it.
func TestAPushTellsEveryRefusalStandingThen(t *testing.T) {
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Tidy the build", domain.LaunchACP)
	want := notification{Title: "Tidy the build", Body: clip("Diff not current: "+ceiling, maxBodyRunes), Run: string(run.ID)}

	h.refuse(run, run.ID, ceiling)
	phone.expect(t, want)
	h.current(run, run.ID)
	phone.expect(t, notification{Title: "Tidy the build", Body: clearedBody, Run: string(run.ID), Clear: true})
	h.clock.advance(10 * time.Minute)
	h.refuse(run, run.ID+"-a", ceiling)
	h.clock.advance(10 * time.Minute)
	h.refuse(run, run.ID+"-b", ceiling)
	phone.expectNone(t, testQuiet)
	h.clock.advance(refusedEvery)
	h.refuse(run, run.ID+"-b", ceiling)
	phone.expect(t, want)
	if untold, err := h.db.UntoldCheckouts(h.ctx); err != nil || len(untold) != 0 {
		t.Fatalf("after the push the sessions with an untold refusal are %v, %v; want none", untold, err)
	}

	h.current(run, run.ID+"-b")
	h.clock.advance(refusedEvery)
	h.refuse(run, run.ID+"-a", ceiling)
	phone.expectNone(t, testQuiet)
}

// A session's reported outcome comes before a refusal of its checkout while
// it awaits its owner, as in Needs you: a success awaiting review and an
// unseen failure are pushed as themselves, and once the success is
// reviewed or the failure seen the refusal is pushed, since its stored time.
func TestAReportedOutcomeComesBeforeARefusal(t *testing.T) {
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	h.level(h.ada, protocol.NotifyAll)
	refusal := func(run *domain.Run) notification {
		return notification{Title: RunTitle(run), Body: clip("Diff not current: "+ceiling, maxBodyRunes), Run: string(run.ID)}
	}
	since := func(run *domain.Run) int64 {
		t.Helper()
		r, ok, err := h.db.CheckoutRefusal(h.ctx, run.ID)
		if err != nil || !ok {
			t.Fatalf("the refusal reads %+v, %v, %v", r, ok, err)
		}
		return r.Since.UnixMilli()
	}
	run := h.run(h.ada, "Tidy the build", domain.LaunchACP)
	h.finish(run)
	phone.expect(t, notification{Title: "Tidy the build", Body: finishedBody, Run: string(run.ID)})
	h.refuse(run, run.ID, ceiling)
	phone.expectNone(t, testQuiet)
	h.clock.advance(time.Hour)
	if _, _, err := h.db.SetRunReview(h.ctx, run.ID, domain.ReviewAccepted, domain.ReviewReady); err != nil {
		t.Fatal(err)
	}
	h.publish(run, events.RunReviewPayload{Review: domain.ReviewAccepted})
	phone.expect(t, refusal(run))
	if got, want := phone.since.Load(), since(run); got != want {
		t.Fatalf("the refusal pushed after the review carries since %d, want %d", got, want)
	}
	phone.expectNone(t, testQuiet)

	h.clock.advance(time.Hour)
	failed := h.run(h.ada, "Bump deps", domain.LaunchACP)
	if _, err := h.db.FinishRunReported(h.ctx, failed.ID, domain.RunNeedsAttention, "agent reported failure", domain.ActivityFailed, nil, nil); err != nil {
		t.Fatal(err)
	}
	h.publish(failed, events.RunStatusPayload{To: domain.RunNeedsAttention, Activity: domain.ActivityFailed, OutcomeUnseen: true})
	phone.expect(t, notification{Title: "Bump deps", Body: "Agent reported failure, review the result", Run: string(failed.ID)})
	h.refuse(failed, failed.ID, ceiling)
	phone.expectNone(t, testQuiet)
	if _, err := h.db.ClearRunOutcomeUnseen(h.ctx, failed.ID, h.ada.ID); err != nil {
		t.Fatal(err)
	}
	h.publish(failed, events.RunOutcomeSeenPayload{})
	phone.expect(t, refusal(failed))
	if got, want := phone.since.Load(), since(failed); got != want {
		t.Fatalf("the refusal pushed after the failure was seen carries since %d, want %d", got, want)
	}
	phone.expectNone(t, testQuiet)
}

// The sink hears of a refusal once: when it is foremost again after an
// agent's request, the request's message is cleared and the refusal is not
// shown again.
func TestTheSinkHearsOfARefusalOnce(t *testing.T) {
	h := newHarness(t)
	if err := h.svc.Close(); err != nil {
		t.Fatal(err)
	}
	heard := &sink{heard: make(chan string, 64)}
	h.sink = heard
	h.start()
	run := h.run(h.ada, "Tidy the build", domain.LaunchACP)
	refusal := fmt.Sprintf("%s needs %q, answered by %q", run.ID, clip("Diff not current: "+ceiling, maxBodyRunes), "")

	h.refuse(run, run.ID, ceiling)
	heard.expect(t, refusal)
	h.runs.set(run.ID, domain.RunInputRequest{ID: "p1", SessionID: "s1", Kind: "permission"})
	h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	heard.expect(t, fmt.Sprintf("%s needs %q, answered by %q", run.ID, "Permission requested", "p1"))
	h.runs.set(run.ID)
	h.publish(run, events.RunInputPayload{})
	heard.cleared(t, run.ID)
}

// cleared expects the sink's next word of run to clear its need, and no
// other need of it after.
func (s *sink) cleared(t *testing.T, run domain.RunID) {
	t.Helper()
	select {
	case got := <-s.heard:
		if got != string(run)+" needs nothing" {
			t.Fatalf("sink heard %q, want the need cleared", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the sink's need was not cleared")
	}
	select {
	case got := <-s.heard:
		t.Fatalf("after the clear the sink heard %q, want nothing", got)
	case <-time.After(testQuiet):
	}
}

// What was shown in place of a refusal its owner was told of goes when it
// ends, as it would if the session needed nothing: the refusal is not
// pushed or shown again.
func TestAToldRefusalClearsWhatWasShownInItsPlace(t *testing.T) {
	told := func(t *testing.T, task string) (*harness, *device, *sink, *domain.Run) {
		t.Helper()
		h := newHarness(t)
		if err := h.svc.Close(); err != nil {
			t.Fatal(err)
		}
		heard := &sink{heard: make(chan string, 64)}
		h.sink = heard
		h.start()
		phone := h.subscribe(h.ada)
		h.level(h.ada, protocol.NotifyAll)
		run := h.run(h.ada, task, domain.LaunchACP)
		h.refuse(run, run.ID, ceiling)
		phone.expect(t, notification{Title: task, Body: clip("Diff not current: "+ceiling, maxBodyRunes), Run: string(run.ID)})
		heard.expect(t, fmt.Sprintf("%s needs %q, answered by %q", run.ID, clip("Diff not current: "+ceiling, maxBodyRunes), ""))
		h.clock.advance(time.Hour)
		return h, phone, heard, run
	}
	t.Run("an answered request", func(t *testing.T) {
		h, phone, heard, run := told(t, "Tidy the build")
		h.runs.set(run.ID, domain.RunInputRequest{ID: "p1", SessionID: "s1", Kind: "permission"})
		h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
		phone.expect(t, notification{Title: "Tidy the build", Body: "Permission requested", Run: string(run.ID)})
		heard.expect(t, fmt.Sprintf("%s needs %q, answered by %q", run.ID, "Permission requested", "p1"))
		h.runs.set(run.ID)
		h.publish(run, events.RunInputPayload{})
		phone.expect(t, notification{Title: "Tidy the build", Body: clearedBody, Run: string(run.ID), Clear: true})
		heard.cleared(t, run.ID)
		phone.expectNone(t, testQuiet)
	})
	t.Run("a review accepted", func(t *testing.T) {
		h, phone, heard, run := told(t, "Bump deps")
		h.finish(run)
		phone.expect(t, notification{Title: "Bump deps", Body: finishedBody, Run: string(run.ID)})
		heard.expect(t, fmt.Sprintf("%s needs %q, answered by %q", run.ID, finishedBody, ""))
		if _, _, err := h.db.SetRunReview(h.ctx, run.ID, domain.ReviewAccepted, domain.ReviewReady); err != nil {
			t.Fatal(err)
		}
		h.publish(run, events.RunReviewPayload{Review: domain.ReviewAccepted})
		phone.expect(t, notification{Title: "Bump deps", Body: clearedFinishedBody, Run: string(run.ID), Clear: true})
		heard.cleared(t, run.ID)
		phone.expectNone(t, testQuiet)
	})
	t.Run("a failure seen", func(t *testing.T) {
		h, phone, heard, run := told(t, "Fix the docs")
		if _, err := h.db.FinishRunReported(h.ctx, run.ID, domain.RunNeedsAttention, "agent reported failure", domain.ActivityFailed, nil, nil); err != nil {
			t.Fatal(err)
		}
		h.publish(run, events.RunStatusPayload{To: domain.RunNeedsAttention, Activity: domain.ActivityFailed, OutcomeUnseen: true})
		phone.expect(t, notification{Title: "Fix the docs", Body: "Agent reported failure, review the result", Run: string(run.ID)})
		heard.expect(t, fmt.Sprintf("%s needs %q, answered by %q", run.ID, "Agent reported failure, review the result", ""))
		if _, err := h.db.ClearRunOutcomeUnseen(h.ctx, run.ID, h.ada.ID); err != nil {
			t.Fatal(err)
		}
		h.publish(run, events.RunOutcomeSeenPayload{})
		phone.expect(t, notification{Title: "Fix the docs", Body: clearedBody, Run: string(run.ID), Clear: true})
		heard.cleared(t, run.ID)
		phone.expectNone(t, testQuiet)
	})
}

// A request joined into a summary over a told refusal leaves the summary
// when it is answered, as it does when nothing else stands.
func TestAToldRefusalLetsAnAnsweredRequestLeaveItsSummary(t *testing.T) {
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run, other, later := h.run(h.ada, "Tidy the build", domain.LaunchACP), h.run(h.ada, "Fix login test", domain.LaunchACP), h.run(h.ada, "Bump deps", domain.LaunchACP)
	h.refuse(run, run.ID, ceiling)
	phone.expect(t, notification{Title: "Tidy the build", Body: clip("Diff not current: "+ceiling, maxBodyRunes), Run: string(run.ID)})
	h.clock.advance(time.Hour)

	h.status(other, domain.RunNeedsAttention, domain.ActivityNeedsYou, "needs input: run the migration?")
	phone.expect(t, notification{Title: "Fix login test", Body: "run the migration?", Run: string(other.ID)})
	h.clock.advance(time.Minute)
	h.runs.set(run.ID, domain.RunInputRequest{ID: "p1", SessionID: "s1", Kind: "permission"})
	h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	phone.expect(t, notification{Title: "2 things need you", Body: "Fix login test: run the migration?\nTidy the build: Permission requested", Quiet: true})
	h.runs.set(run.ID)
	h.publish(run, events.RunInputPayload{})
	phone.expect(t, notification{Title: "1 thing needs you", Body: "Fix login test: run the migration?", Quiet: true})

	h.status(other, domain.RunRunning, domain.ActivityWorking, "")
	phone.expect(t, notification{Title: "Fix login test", Body: clearedBody, Run: string(other.ID), Clear: true})
	phone.expect(t, notification{Body: clearedBody, Clear: true})
	h.clock.advance(burstWindow)
	h.status(later, domain.RunNeedsAttention, domain.ActivityNeedsYou, "blocked: lockfile conflict")
	phone.expect(t, notification{Title: "Bump deps", Body: "Blocked: lockfile conflict", Run: string(later.ID)})
	phone.expectNone(t, testQuiet)
}

// A request that overtakes a refusal's push before the sink has it is
// cleared when answered, and the refusal reaches the sink then, once.
func TestARequestOvertakingARefusalsPushIsCleared(t *testing.T) {
	h := newHarness(t)
	if err := h.svc.Close(); err != nil {
		t.Fatal(err)
	}
	heard := &sink{heard: make(chan string, 64)}
	h.sink = heard
	h.start()
	phone := h.subscribe(h.ada)
	h.level(h.ada, protocol.NotifyAll)
	run := h.run(h.ada, "Tidy the build", domain.LaunchACP)
	want := notification{Title: "Tidy the build", Body: clip("Diff not current: "+ceiling, maxBodyRunes), Run: string(run.ID)}
	refusal := fmt.Sprintf("%s needs %q, answered by %q", run.ID, want.Body, "")

	phone.slow.Store(true)
	h.refuse(run, run.ID, ceiling)
	phone.expect(t, want)
	h.runs.set(run.ID, domain.RunInputRequest{ID: "p1", SessionID: "s1", Kind: "permission"})
	h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	phone.slow.Store(false)
	close(phone.release)
	phone.expect(t, notification{Title: "Tidy the build", Body: "Permission requested", Run: string(run.ID)})
	heard.expect(t, fmt.Sprintf("%s needs %q, answered by %q", run.ID, "Permission requested", "p1"))

	h.runs.set(run.ID)
	h.publish(run, events.RunInputPayload{})
	phone.expect(t, notification{Title: "Tidy the build", Body: clearedBody, Run: string(run.ID), Clear: true})
	heard.expect(t, refusal)
	phone.expectNone(t, testQuiet)
	select {
	case got := <-heard.heard:
		t.Fatalf("after the refusal the sink heard %q, want nothing more", got)
	case <-time.After(testQuiet):
	}
}

// A request joined into a summary over a told refusal leaves it when
// answered though the sink refused the request.
func TestAToldRefusalLetsARequestTheSinkRefusedLeaveItsSummary(t *testing.T) {
	h := newHarness(t)
	if err := h.svc.Close(); err != nil {
		t.Fatal(err)
	}
	heard := &sink{heard: make(chan string, 64)}
	h.sink = heard
	h.start()
	phone := h.subscribe(h.ada)
	run, other := h.run(h.ada, "Tidy the build", domain.LaunchACP), h.run(h.ada, "Fix login test", domain.LaunchACP)
	h.refuse(run, run.ID, ceiling)
	phone.expect(t, notification{Title: "Tidy the build", Body: clip("Diff not current: "+ceiling, maxBodyRunes), Run: string(run.ID)})
	heard.expect(t, fmt.Sprintf("%s needs %q, answered by %q", run.ID, clip("Diff not current: "+ceiling, maxBodyRunes), ""))
	h.clock.advance(time.Hour)

	h.status(other, domain.RunNeedsAttention, domain.ActivityNeedsYou, "needs input: run the migration?")
	phone.expect(t, notification{Title: "Fix login test", Body: "run the migration?", Run: string(other.ID)})
	heard.expect(t, fmt.Sprintf("%s needs %q, answered by %q", other.ID, "run the migration?", ""))
	h.clock.advance(time.Minute)
	heard.fail.Store(1)
	h.runs.set(run.ID, domain.RunInputRequest{ID: "p1", SessionID: "s1", Kind: "permission"})
	h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	phone.expect(t, notification{Title: "2 things need you", Body: "Fix login test: run the migration?\nTidy the build: Permission requested", Quiet: true})
	heard.expect(t, fmt.Sprintf("%s needs %q, answered by %q", run.ID, "Permission requested", "p1"))
	h.runs.set(run.ID)
	h.publish(run, events.RunInputPayload{})
	phone.expect(t, notification{Title: "1 thing needs you", Body: "Fix login test: run the migration?", Quiet: true})

	h.status(other, domain.RunRunning, domain.ActivityWorking, "")
	phone.expect(t, notification{Title: "Fix login test", Body: clearedBody, Run: string(other.ID), Clear: true})
	phone.expect(t, notification{Body: clearedBody, Clear: true})
	phone.expectNone(t, testQuiet)
}

// A request shown over a told refusal before a restart is cleared from the
// sink when it is answered after it, as it is when nothing else stands.
func TestAToldRefusalLetsTheSinkClearAfterARestart(t *testing.T) {
	h := newHarness(t)
	if err := h.svc.Close(); err != nil {
		t.Fatal(err)
	}
	heard := &sink{heard: make(chan string, 64)}
	h.sink = heard
	h.start()
	run := h.run(h.ada, "Tidy the build", domain.LaunchACP)
	h.refuse(run, run.ID, ceiling)
	heard.expect(t, fmt.Sprintf("%s needs %q, answered by %q", run.ID, clip("Diff not current: "+ceiling, maxBodyRunes), ""))
	h.runs.set(run.ID, domain.RunInputRequest{ID: "p1", SessionID: "s1", Kind: "permission"})
	h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	heard.expect(t, fmt.Sprintf("%s needs %q, answered by %q", run.ID, "Permission requested", "p1"))

	h.restart()
	h.runs.set(run.ID)
	h.publish(run, events.RunInputPayload{})
	heard.cleared(t, run.ID)
	if got, want := heard.stays.Load(), string(h.ada.ID)+"|refused:"; got != want {
		t.Fatalf("the clear left shown %v, want the refusal's %q", got, want)
	}
}

// A request shown while a refusal waits for its hour is cleared when it is
// answered, at once; the refusal is pushed once when the hour ends.
func TestARefusalWaitingForItsHourLetsAnAnsweredRequestClear(t *testing.T) {
	h := newHarness(t)
	if err := h.svc.Close(); err != nil {
		t.Fatal(err)
	}
	heard := &sink{heard: make(chan string, 64)}
	h.sink = heard
	h.start()
	phone := h.subscribe(h.ada)
	h.level(h.ada, protocol.NotifyAll)
	run := h.run(h.ada, "Tidy the build", domain.LaunchACP)
	want := notification{Title: "Tidy the build", Body: clip("Diff not current: "+ceiling, maxBodyRunes), Run: string(run.ID)}
	h.refuse(run, run.ID, ceiling)
	phone.expect(t, want)
	heard.expect(t, fmt.Sprintf("%s needs %q, answered by %q", run.ID, want.Body, ""))
	h.current(run, run.ID)
	phone.expect(t, notification{Title: "Tidy the build", Body: clearedBody, Run: string(run.ID), Clear: true})
	heard.expect(t, string(run.ID)+" needs nothing")

	// The hour of the last push ends in a few seconds.
	h.clock.advance(refusedEvery - 6*time.Second)
	h.refuse(run, run.ID+"-extra", ceiling)
	h.runs.set(run.ID, domain.RunInputRequest{ID: "p1", SessionID: "s1", Kind: "permission"})
	h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	phone.expect(t, notification{Title: "Tidy the build", Body: "Permission requested", Run: string(run.ID)})
	heard.expect(t, fmt.Sprintf("%s needs %q, answered by %q", run.ID, "Permission requested", "p1"))
	h.runs.set(run.ID)
	h.publish(run, events.RunInputPayload{})
	phone.expect(t, notification{Title: "Tidy the build", Body: clearedBody, Run: string(run.ID), Clear: true})
	heard.expect(t, string(run.ID)+" needs nothing")

	phone.expect(t, want)
	heard.expect(t, fmt.Sprintf("%s needs %q, answered by %q", run.ID, want.Body, ""))
	h.publish(run, events.TimelinePayload{Kind: events.TimelineNote, Message: "Paused"})
	phone.expectNone(t, testQuiet)
}

// At most one refusal push an hour for a session, on every device.
func TestNoDeviceGetsASecondRefusalPushWithinTheHour(t *testing.T) {
	h := newHarness(t)
	first, second := h.subscribe(h.ada), h.subscribe(h.ada)
	first.slow.Store(true)
	second.slow.Store(true)
	run := h.run(h.ada, "Tidy the build", domain.LaunchACP)
	want := notification{Title: "Tidy the build", Body: clip("Diff not current: "+ceiling, maxBodyRunes), Run: string(run.ID)}

	// The first push goes out just under an hour ago, so the hour ends
	// within seconds.
	h.clock.advance(-(refusedEvery - 2*time.Second))
	h.refuse(run, run.ID, ceiling)
	held, other := first, second
	select {
	case got := <-first.received:
		if got != want {
			t.Fatalf("notification = %+v, want %+v", got, want)
		}
	case got := <-second.received:
		if got != want {
			t.Fatalf("notification = %+v, want %+v", got, want)
		}
		held, other = second, first
	case <-time.After(10 * time.Second):
		t.Fatal("no notification arrived")
	}
	other.slow.Store(false)
	h.refuse(run, run.ID+"-extra", ceiling)
	h.clock.advance(refusedEvery - 2*time.Second)
	held.slow.Store(false)
	close(held.release)

	// The newer refusal goes to both devices when the hour ends.
	held.expect(t, want)
	other.expect(t, want)
	h.current(run, run.ID+"-extra")
	held.expectNone(t, testQuiet)
	other.expectNone(t, testQuiet)
}
