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
// subsession's, under its ended parent; a deleted parent's are not.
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
		if deleted {
			h.remove(parent)
		}
		h.start()
		if !deleted {
			phone.expect(t, notification{Title: "lead", Body: "Checkouts kept for 2 subsessions: Resume or Discard each", Run: string(parent.ID)})
		}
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

func (h *harness) remove(run *domain.Run) {
	h.t.Helper()
	if err := h.db.DeleteRun(h.ctx, run.ID); err != nil {
		h.t.Fatal(err)
	}
	h.publish(run, events.RunDeletedPayload{})
}

// watchers waits until the service watches n sessions.
func (h *harness) watchers(n int) {
	h.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		h.svc.mu.Lock()
		got := len(h.svc.watched)
		h.svc.mu.Unlock()
		if got == n {
			return
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("the service watches %d sessions, want %d", got, n)
		}
	}
}

// Once an ended parent is archived or deleted, nobody is pushed its
// subsessions' kept checkouts: not a push that waited for its owner to
// leave the dashboard, nor one of a checkout kept later, also after a
// restart. Nothing is recorded told, and no session stays watched.
func TestAGoneParentsKeptCheckoutsAreNotPushed(t *testing.T) {
	for name, gone := range map[string]func(*harness, *domain.Run){"archived": (*harness).archive, "deleted": (*harness).remove} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			phone := h.subscribe(h.ada)
			parent := h.run(h.ada, "lead", domain.LaunchACP)
			first, late := h.child(parent, "first"), h.child(parent, "late")
			h.keep(first, first.ID, "a stash holds work")
			h.watchers(0)
			h.clock.freeze()
			h.svc.Active(h.ada.ID)
			h.status(parent, domain.RunInterrupted, "", "server restarted")
			h.watchers(1)
			gone(h, parent)
			h.watchers(0)
			h.keep(late, late.ID, "a stash holds work")
			h.clock.resume(testQuiet)
			phone.expectNone(t, testQuiet)
			h.watchers(0)
			h.restart()
			phone.expectNone(t, testQuiet)
			h.watchers(0)
			for _, run := range []*domain.Run{first, late} {
				if rows, err := h.db.ListPublishRefusals(h.ctx, run.ID); err != nil || len(rows) != 1 || rows[0].Told {
					t.Errorf("rows of %s = %+v, %v; want its checkout kept and not recorded told", run.Task, rows, err)
				}
			}
		})
	}
}

// Archiving or deleting the parent clears the push of its subsessions'
// checkouts once, and they are not told again, also after a restart. A
// deleted session has no title left to give.
func TestAGoneParentsPushIsClearedOnce(t *testing.T) {
	for title, gone := range map[string]func(*harness, *domain.Run){"lead": (*harness).archive, "": (*harness).remove} {
		h := newHarness(t)
		phone := h.subscribe(h.ada)
		parent := h.run(h.ada, "lead", domain.LaunchACP)
		child := h.child(parent, "child")
		h.status(parent, domain.RunInterrupted, "", "server restarted")
		h.keep(child, child.ID, "a stash holds work")
		phone.expect(t, notification{Title: "lead", Body: "Checkout kept for 1 subsession: Resume it to work in it, or Discard it", Run: string(parent.ID)})
		gone(h, parent)
		phone.expect(t, notification{Title: title, Body: clearedBody, Run: string(parent.ID), Clear: true})
		h.watchers(0)
		h.restart()
		phone.expectNone(t, testQuiet)
	}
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
