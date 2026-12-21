package push

import (
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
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
