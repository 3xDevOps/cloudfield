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

func TestSubsessionCheckoutsStayQuietEvenAfterDetaching(t *testing.T) {
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	parent := h.run(h.ada, "lead", domain.LaunchACP)
	attached, detached := h.child(parent, "attached"), h.child(parent, "detached")
	// A handoff detaches a subsession, and handing it back leaves it so.
	for _, owner := range []*domain.Member{h.bob, h.ada} {
		if err := h.db.TransferRun(h.ctx, detached.ID, owner.ID); err != nil {
			t.Fatal(err)
		}
	}
	h.keep(attached, attached.ID, "a stash holds work")
	h.keep(detached, detached.ID, "a stash holds work")
	phone.expectNone(t, testQuiet)
	if err := h.db.SetRunCheckout(h.ctx, parent.ID, "/data/checkouts/lead", "cloudfield/ship"); err != nil {
		t.Fatal(err)
	}
	h.status(parent, domain.RunInterrupted, "", "server restarted")
	h.keep(parent, parent.ID, "a stash holds work")
	h.restart()
	phone.expectNone(t, testQuiet)
	if rows, err := h.db.ListPublishRefusals(h.ctx, attached.ID); err != nil || len(rows) != 1 || rows[0].Outcome != domain.PublishCheckoutKept {
		t.Errorf("the attached subsession's rows = %+v, %v; want its checkout kept", rows, err)
	}
}
