package push

import (
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
)

// The checkout the server keeps for an ended session is told to its owner
// once, when it is first kept, and not again as the hourly pass records it
// anew; discarding it clears the notification.
func TestAKeptCheckoutIsToldOnce(t *testing.T) {
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := &domain.Run{WorkspaceID: h.ws.ID, MemberID: h.ada.ID, Task: "Ship the release", Harness: "claude",
		Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning, Worktree: "/data/checkouts/ship"}
	if err := h.db.CreateRun(h.ctx, run); err != nil {
		t.Fatal(err)
	}
	h.status(run, domain.RunInterrupted, "", "server restarted")
	phone.expectNone(t, testQuiet)

	keep := func(failure string) {
		t.Helper()
		if err := h.db.SetPublishRefusal(h.ctx, domain.PublishRefusal{Run: run.ID, Key: run.ID, Workspace: h.ws.ID, Branch: "cloudfield/ship",
			Outcome: domain.PublishCheckoutKept, Failure: failure, UpdatedAt: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
		h.publish(run, events.TimelinePayload{Kind: events.TimelineNote, Message: "Cloudfield keeps this session's checkout"})
	}
	keep("scheduler: check session's checkout: the check of the 2048-byte pack passed its 15m0s limit; it is checked again from 2026-12-15T04:00:00Z with a 30m0s limit")
	phone.expect(t, notification{Title: "Ship the release", Body: "Checkout kept for branch cloudfield/ship: Resume the session to work in it, or Discard it", Run: string(run.ID)})
	keep("scheduler: check session's checkout: the check of the 2048-byte pack passed its 30m0s limit; it is checked again from 2026-12-15T05:00:00Z with a 1h0m0s limit")
	phone.expectNone(t, testQuiet)

	if err := h.db.DeletePublishRefusal(h.ctx, run.ID, run.ID); err != nil {
		t.Fatal(err)
	}
	h.publish(run, events.TimelinePayload{Kind: events.TimelineNote, Message: "Discarded the checkout Cloudfield kept for this session."})
	phone.expect(t, notification{Title: "Ship the release", Body: clearedBody, Run: string(run.ID), Clear: true})
}

type refusedState struct {
	mu    sync.Mutex
	state *events.DiffNotCurrent
}

func (r *refusedState) set(state *events.DiffNotCurrent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.state = state
}

func (r *refusedState) get(domain.RunID) (domain.WorkspaceID, events.DiffNotCurrent, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state == nil {
		return "", events.DiffNotCurrent{}, false
	}
	return "", *r.state, true
}

// An open session's diff that a refusal stopped is told once, with the
// refusal's way out; a diff not current while a check runs or waits to run
// again is not told, and one current again clears the notification.
func TestARefusedCheckoutIsToldOnce(t *testing.T) {
	h := newHarness(t)
	refused := &refusedState{}
	h.svc.refused = refused.get
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Tidy the build", domain.LaunchACP)

	since := time.Now().UTC()
	waits := &events.DiffNotCurrent{Since: since, Error: "the check of the 2048-byte pack passed its 15m0s limit; it is checked again from 2026-12-15T04:00:00Z with a 30m0s limit"}
	h.publish(run, events.RunDiffPayload{NotCurrent: waits})
	phone.expectNone(t, testQuiet)

	ceiling := "the check of the 2048-byte pack passed its 2h0m0s limit, the longest a check gets: split it in the session with git repack -a -d --max-pack-size=64m, or close the session and Discard its checkout"
	refused.set(&events.DiffNotCurrent{Since: since, Error: ceiling})
	h.publish(run, events.RunDiffPayload{NotCurrent: &events.DiffNotCurrent{Since: since, Error: ceiling}})
	want := notification{Title: "Tidy the build", Body: clip("Diff not current: "+ceiling, maxBodyRunes), Run: string(run.ID)}
	phone.expect(t, want)
	h.publish(run, events.RunDiffPayload{NotCurrent: &events.DiffNotCurrent{Since: since, Error: ceiling}})
	phone.expectNone(t, testQuiet)

	refused.set(nil)
	h.publish(run, events.RunDiffPayload{Files: []events.FileDiffStat{}})
	phone.expect(t, notification{Title: "Tidy the build", Body: clearedBody, Run: string(run.ID), Clear: true})

	// One too long for a push says where the whole reason is, not a cut one.
	h.clock.advance(refusedEvery)
	again := h.clock.now().UTC()
	long := "gitengine: " + ceiling + ": git verify-pack: signal: killed"
	refused.set(&events.DiffNotCurrent{Since: again, Error: long})
	h.publish(run, events.RunDiffPayload{NotCurrent: &events.DiffNotCurrent{Since: again, Error: long}})
	phone.expect(t, notification{Title: "Tidy the build", Body: "Diff not current: open the session's Changes tab to see what to do.", Run: string(run.ID)})
}

// A session's refused checkout of one repository is pushed at most once an
// hour: a refusal again within the hour of the last push is shown without a
// push, and one later is pushed.
func TestARefusedCheckoutIsPushedAtMostHourly(t *testing.T) {
	h := newHarness(t)
	refused := &refusedState{}
	h.svc.refused = refused.get
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Tidy the build", domain.LaunchACP)

	ceiling := "the check of the 2048-byte pack passed its 2h0m0s limit, the longest a check gets: split it in the session with git repack -a -d --max-pack-size=64m, or close the session and Discard its checkout"
	refuse := func() {
		state := &events.DiffNotCurrent{Since: h.clock.now().UTC(), Error: ceiling}
		refused.set(state)
		h.publish(run, events.RunDiffPayload{NotCurrent: state})
	}
	current := func() {
		refused.set(nil)
		h.publish(run, events.RunDiffPayload{Files: []events.FileDiffStat{}})
	}
	want := notification{Title: "Tidy the build", Body: clip("Diff not current: "+ceiling, maxBodyRunes), Run: string(run.ID)}

	refuse()
	phone.expect(t, want)
	current()
	phone.expect(t, notification{Title: "Tidy the build", Body: clearedBody, Run: string(run.ID), Clear: true})

	h.clock.advance(time.Minute)
	refuse()
	phone.expectNone(t, testQuiet)
	if _, n, _, err := h.svc.read(h.ctx, run.ID); err != nil || n == nil || n.body != want.Body {
		t.Fatalf("the refusal within the hour reads as %+v, %v; want it shown as %q", n, err, want.Body)
	}
	current()
	phone.expectNone(t, testQuiet)

	h.clock.advance(refusedEvery)
	refuse()
	phone.expect(t, want)
}

// A refusal is told from when it became one: a diff not current since
// before the server started, refused after, is pushed.
func TestARefusalAfterARestartIsPushed(t *testing.T) {
	h := newHarness(t)
	refused := &refusedState{}
	h.svc.refused = refused.get
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Tidy the build", domain.LaunchACP)

	ceiling := "the check of the 2048-byte pack passed its 2h0m0s limit, the longest a check gets"
	state := &events.DiffNotCurrent{Since: h.svc.startedAt().Add(-time.Minute), Error: ceiling, Refused: true, RefusedSince: time.Now().UTC()}
	refused.set(state)
	h.publish(run, events.RunDiffPayload{NotCurrent: state})
	phone.expect(t, notification{Title: "Tidy the build", Body: "Diff not current: " + ceiling, Run: string(run.ID)})
}

// Kept checkouts of a session's repositories are told in one need that
// names how many are kept: a second repository's kept checkout is pushed
// again with the count.
func TestEachKeptRepositoryIsTold(t *testing.T) {
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := &domain.Run{WorkspaceID: h.ws.ID, MemberID: h.ada.ID, Task: "Ship the release", Harness: "claude",
		Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning, Worktree: "/data/checkouts/ship"}
	if err := h.db.CreateRun(h.ctx, run); err != nil {
		t.Fatal(err)
	}
	h.status(run, domain.RunInterrupted, "", "server restarted")
	phone.expectNone(t, testQuiet)

	keep := func(key domain.RunID) {
		t.Helper()
		if err := h.db.SetPublishRefusal(h.ctx, domain.PublishRefusal{Run: run.ID, Key: key, Workspace: h.ws.ID, Branch: "cloudfield/ship",
			Outcome: domain.PublishCheckoutKept, Failure: "a stash holds work", UpdatedAt: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
		h.publish(run, events.TimelinePayload{Kind: events.TimelineNote, Message: "Cloudfield keeps this session's checkout"})
	}
	keep(run.ID)
	phone.expect(t, notification{Title: "Ship the release", Body: "Checkout kept for branch cloudfield/ship: Resume the session to work in it, or Discard it", Run: string(run.ID)})
	keep(run.ID + "-extra")
	phone.expect(t, notification{Title: "Ship the release", Body: "Checkouts kept in 2 repositories for branch cloudfield/ship: Resume the session to work in them, or Discard them", Run: string(run.ID)})
}
