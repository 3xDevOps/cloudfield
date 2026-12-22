package push

import (
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
)

// child is an ended subsession of parent with a checkout.
func (h *harness) child(parent *domain.Run, task string) *domain.Run {
	h.t.Helper()
	reserved, _, err := h.db.ReserveChild(h.ctx, &domain.ChildReservation{
		ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID), WorkspaceID: h.ws.ID,
		OwnerID: h.ada.ID, AccountID: h.ada.ID, Harness: "claude", Mode: domain.LaunchACP, Task: task,
		IdempotencyKey: task, RequestHash: task,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	run := &domain.Run{ID: reserved.RunID, WorkspaceID: h.ws.ID, MemberID: h.ada.ID, Task: task, Harness: "claude",
		Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning, Worktree: "/data/checkouts/" + task}
	if err = h.db.CreateRunWithID(h.ctx, run); err != nil {
		h.t.Fatal(err)
	}
	h.status(run, domain.RunInterrupted, "", "server restarted")
	return run
}

// A subsession's kept checkout is its open parent's to settle, so the
// person's devices hear nothing of it. A detached one's is theirs.
func TestAKeptCheckoutOfAnOpenParentsSubsessionIsNotPushed(t *testing.T) {
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	parent := h.run(h.ada, "lead", domain.LaunchACP)
	attached, detached := h.child(parent, "attached"), h.child(parent, "detached")
	// A handoff detaches a subsession, and handing it back leaves it so.
	for _, owner := range []*domain.Member{h.member("bob"), h.ada} {
		if err := h.db.TransferRun(h.ctx, detached.ID, owner.ID); err != nil {
			t.Fatal(err)
		}
	}
	h.keep(attached, attached.ID, "a stash holds work")
	phone.expectNone(t, testQuiet)
	h.keep(detached, detached.ID, "a stash holds work")
	phone.expect(t, notification{Title: "detached", Body: "Checkout kept for branch cloudfield/ship: Resume the session to work in it, or Discard it", Run: string(detached.ID)})
}

// drop discards run's kept checkout, as the scheduler does.
func (h *harness) drop(run *domain.Run) {
	h.t.Helper()
	if err := h.db.DeletePublishRefusal(h.ctx, run.ID, run.ID); err != nil {
		h.t.Fatal(err)
	}
	h.publish(run, events.TimelinePayload{Kind: events.TimelineNote, Message: "Discarded the checkout Cloudfield kept for this session."})
}

// When a parent ends, its subsessions' kept checkouts are one push, under
// the parent: a checkout kept after it is not a second one, nor is what is
// left once the first is discarded, also after a restart. Discarding the
// last clears the notification.
func TestAnEndedParentsKeptCheckoutsAreOnePush(t *testing.T) {
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	parent := h.run(h.ada, "lead", domain.LaunchACP)
	first, second, late := h.child(parent, "first"), h.child(parent, "second"), h.child(parent, "late")
	h.keep(first, first.ID, "a stash holds work")
	h.keep(second, second.ID, "a stash holds work")
	phone.expectNone(t, testQuiet)
	h.status(parent, domain.RunInterrupted, "", "server restarted")
	phone.expect(t, notification{Title: "lead", Body: "Checkouts kept for 2 subsessions: Resume or Discard each", Run: string(parent.ID)})
	h.keep(late, late.ID, "a stash holds work")
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		rows, err := h.db.ListPublishRefusals(h.ctx, late.ID)
		if err != nil || time.Now().After(deadline) {
			t.Fatalf("a checkout kept after its parent's push = %+v, %v; want it told with that push", rows, err)
		}
		if rows[0].Told {
			break
		}
	}
	h.drop(first)
	h.drop(second)
	phone.expectNone(t, testQuiet)
	h.restart()
	phone.expectNone(t, testQuiet)
	h.drop(late)
	phone.expectNone(t, testQuiet)
}

// The notification of a parent's kept checkouts is cleared once the last
// of its subsessions' is discarded, which moves the subsession alone.
func TestAnEndedParentsPushIsClearedByItsSubsessions(t *testing.T) {
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	parent := h.run(h.ada, "lead", domain.LaunchACP)
	child := h.child(parent, "child")
	h.status(parent, domain.RunInterrupted, "", "server restarted")
	h.keep(child, child.ID, "a stash holds work")
	phone.expect(t, notification{Title: "lead", Body: "Checkout kept for 1 subsession: Resume it to work in it, or Discard it", Run: string(parent.ID)})
	h.drop(child)
	phone.expect(t, notification{Title: "lead", Body: clearedBody, Run: string(parent.ID), Clear: true})
}

// A checkout kept while the server was down is told when it starts, also a
// subsession's, under its ended parent; a deleted parent's go under the
// oldest subsession.
func TestAnEndedParentsKeptCheckoutsAreToldAtStart(t *testing.T) {
	for _, deleted := range []bool{false, true} {
		h := newHarness(t)
		phone := h.subscribe(h.ada)
		parent := h.run(h.ada, "lead", domain.LaunchACP)
		first, second := h.child(parent, "first"), h.child(parent, "second")
		h.keep(first, first.ID, "a stash holds work")
		h.keep(second, second.ID, "a stash holds work")
		phone.expectNone(t, testQuiet)
		if err := h.svc.Close(); err != nil {
			t.Fatal(err)
		}
		h.status(parent, domain.RunInterrupted, "", "server restarted")
		under := parent
		if deleted {
			under = first
			if err := h.db.DeleteRun(h.ctx, parent.ID); err != nil {
				t.Fatal(err)
			}
		}
		h.start()
		phone.expect(t, notification{Title: under.Task, Body: "Checkouts kept for 2 subsessions: Resume or Discard each", Run: string(under.ID)})
		phone.expectNone(t, testQuiet)
	}
}

func (h *harness) archive(run *domain.Run) {
	h.t.Helper()
	at := time.Now()
	if _, err := h.db.SetRunArchived(h.ctx, run.ID, &at); err != nil {
		h.t.Fatal(err)
	}
	h.publish(run, events.RunArchivedPayload{})
}

// A checkout kept once the ended parent is archived is told under the
// subsession, as a deleted parent's is.
func TestAnArchivedParentsSubsessionIsToldUnderItself(t *testing.T) {
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	parent := h.run(h.ada, "lead", domain.LaunchACP)
	child := h.child(parent, "child")
	h.status(parent, domain.RunInterrupted, "", "server restarted")
	h.archive(parent)
	h.keep(child, child.ID, "a stash holds work")
	phone.expect(t, notification{Title: "child", Body: "Checkout kept for 1 subsession: Resume it to work in it, or Discard it", Run: string(child.ID)})
}

// Archiving the parent clears the push of its subsessions' checkouts, and
// they are not told again, also after a restart.
func TestArchivingAParentTellsNothingAgain(t *testing.T) {
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	parent := h.run(h.ada, "lead", domain.LaunchACP)
	child := h.child(parent, "child")
	h.status(parent, domain.RunInterrupted, "", "server restarted")
	h.keep(child, child.ID, "a stash holds work")
	phone.expect(t, notification{Title: "lead", Body: "Checkout kept for 1 subsession: Resume it to work in it, or Discard it", Run: string(parent.ID)})
	h.archive(parent)
	phone.expect(t, notification{Title: "lead", Body: clearedBody, Run: string(parent.ID), Clear: true})
	h.restart()
	phone.expectNone(t, testQuiet)
}

// Resuming a subsession on its own detaches it, so its parent's push of its
// kept checkout is cleared though the parent itself did not move.
func TestAnEndedParentsPushIsClearedByADetachedResume(t *testing.T) {
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	parent := h.run(h.ada, "lead", domain.LaunchACP)
	child := h.child(parent, "child")
	h.status(parent, domain.RunInterrupted, "", "server restarted")
	h.keep(child, child.ID, "a stash holds work")
	phone.expect(t, notification{Title: "lead", Body: "Checkout kept for 1 subsession: Resume it to work in it, or Discard it", Run: string(parent.ID)})
	phone.expectNone(t, testQuiet)
	row, err := h.db.GetRun(h.ctx, child.ID)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	row.Status, row.Activity, row.Reason, row.StartedAt, row.FinishedAt, row.Detached = domain.RunNeedsAttention, "", "", &now, nil, true
	if err = h.db.ClaimRunSandbox(h.ctx, row); err != nil {
		t.Fatal(err)
	}
	h.publish(child, events.RunStatusPayload{From: domain.RunInterrupted, To: domain.RunNeedsAttention})
	phone.expect(t, notification{Title: "lead", Body: clearedBody, Run: string(parent.ID), Clear: true})
}

// Whoever asks for the kept checkouts of a parent's subsessions can go
// before the push does, while its owner is on the dashboard: the ended
// parent is archived or deleted, then so is the oldest subsession, or its
// checkout is discarded. The next oldest is told of, once.
func TestKeptCheckoutsAreToldAfterWhoeverAskedIsGone(t *testing.T) {
	remove := func(h *harness, run *domain.Run) {
		h.t.Helper()
		if err := h.db.DeleteRun(h.ctx, run.ID); err != nil {
			h.t.Fatal(err)
		}
		h.publish(run, events.RunDeletedPayload{})
	}
	type gone func(*harness, *domain.Run)
	for _, tc := range []struct {
		name          string
		parent, first gone
	}{
		{"parent archived", (*harness).archive, nil},
		{"parent deleted", remove, nil},
		{"oldest archived too", (*harness).archive, (*harness).archive},
		{"oldest deleted too", remove, remove},
		{"oldest discarded too", (*harness).archive, (*harness).drop},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			phone := h.subscribe(h.ada)
			parent := h.run(h.ada, "lead", domain.LaunchACP)
			first, second := h.child(parent, "first"), h.child(parent, "second")
			h.keep(first, first.ID, "a stash holds work")
			h.keep(second, second.ID, "a stash holds work")
			phone.expectNone(t, testQuiet)
			h.svc.Active(h.ada.ID)
			h.status(parent, domain.RunInterrupted, "", "server restarted")
			phone.expectNone(t, testQuiet/3)
			tc.parent(h, parent)
			want := notification{Title: "first", Body: "Checkouts kept for 2 subsessions: Resume or Discard each", Run: string(first.ID)}
			if tc.first != nil {
				phone.expectNone(t, testQuiet/3)
				tc.first(h, first)
				want = notification{Title: "second", Body: "Checkout kept for 1 subsession: Resume it to work in it, or Discard it", Run: string(second.ID)}
			}
			phone.expect(t, want)
			phone.expectNone(t, 2*testQuiet)
		})
	}
}
