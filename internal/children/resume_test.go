package children

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// reopen writes run's row as a resume does: open again, started now.
func (h *harness) reopen(run domain.RunID) {
	h.t.Helper()
	row, err := h.db.GetRun(h.ctx, run)
	if err != nil {
		h.t.Fatal(err)
	}
	now := time.Now()
	row.Status, row.Reason, row.StartedAt, row.FinishedAt = domain.RunNeedsAttention, "", &now, nil
	if err = h.db.UpdateRun(h.ctx, row); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) end(run domain.RunID, status domain.RunStatus, reason string) {
	h.t.Helper()
	now := time.Now()
	if _, err := h.db.UpdateRunStatus(h.ctx, run, status, reason, "", nil, &now); err != nil {
		h.t.Fatal(err)
	}
}

// A subsession resumed while its parent is open stays its subsession: the
// parent hears of its next end as it heard of the first.
func TestAResumedSubsessionTellsItsParentOfItsNextEnd(t *testing.T) {
	h := newHarness(t)
	h.mail.db = h.db
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	child := domain.RunID(h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex"}).RunID)
	h.settle()
	ended := func() (n int) {
		for _, m := range h.mail.sent {
			if m.from == child && strings.Contains(m.body, "without a final report") {
				n++
			}
		}
		return n
	}
	h.end(child, domain.RunFailed, "agent exited 1")
	h.settle()
	if ended() != 1 {
		t.Fatalf("notices of the first end = %+v, want one", h.mail.sent)
	}
	if err := h.svc.Resume(h.ctx, child, false); err != nil {
		t.Fatalf("resume of a subsession whose parent is open: %v", err)
	}
	h.reopen(child)
	h.settle()
	if c, err := h.db.GetChild(h.ctx, child); err != nil || c.Detached || c.EndNotified {
		t.Fatalf("the resumed subsession = %+v, %v; want it attached, its end not told yet", c, err)
	}
	h.end(child, domain.RunFailed, "agent exited 2")
	h.settle()
	if ended() != 2 {
		t.Fatalf("notices after the second end = %+v, want the parent told again", h.mail.sent)
	}
}

// A subsession of an ended parent is stopped with it, so a resume says so
// and names both ways on. Resumed on its own it reports to no parent, and
// nothing stops it again.
func TestASubsessionOfAnEndedParentResumesOnlyOnItsOwn(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	child := domain.RunID(h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex"}).RunID)
	h.settle()
	if err := h.svc.Resume(h.ctx, parent.ID, false); err != nil {
		t.Fatalf("resume of a session that is no subsession: %v", err)
	}
	h.end(child, domain.RunAbandoned, "stopped by its parent session")
	h.end(parent.ID, domain.RunAbandoned, "killed")
	h.settle()

	err := h.svc.Resume(h.ctx, child, false)
	if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "on its own") || !strings.Contains(err.Error(), "resume "+string(parent.ID)+" first") {
		t.Fatalf("resume under an ended parent = %v; want it refused, naming both ways", err)
	}
	if c, getErr := h.db.GetChild(h.ctx, child); getErr != nil || c.Detached {
		t.Fatalf("a refused resume left the subsession %+v, %v; want it attached", c, getErr)
	}
	if err = h.svc.Resume(h.ctx, child, true); err != nil {
		t.Fatalf("resume on its own: %v", err)
	}
	h.reopen(child)
	h.settle()
	c, err := h.db.GetChild(h.ctx, child)
	row, rowErr := h.db.GetRun(h.ctx, child)
	if err != nil || rowErr != nil || !c.Detached || row.Status.Terminal() {
		t.Fatalf("after the resume on its own: %+v, %v; row %+v, %v; want it detached and still open", c, err, row, rowErr)
	}
}

// The notices the server sends on its own clock go out as ones that start
// no sandbox.
func TestAPeriodicNoticeIsSentAsOneThatStartsNothing(t *testing.T) {
	h := newHarness(t)
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	waiter := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Purpose: "watch ci", Task: "w"})
	h.settle()
	h.mail.db = h.db
	if _, err := h.db.UpdateRunStatus(h.ctx, domain.RunID(waiter.RunID), domain.RunNeedsAttention, "checks pending", domain.ActivityWaitingCI, nil, nil); err != nil {
		t.Fatal(err)
	}
	h.now = h.now.Add(61 * time.Minute)
	h.settle()
	if len(h.mail.sent) != 1 || h.mail.stored != 1 {
		t.Fatalf("idle notices = %+v, %d of them stored; want one, stored", h.mail.sent, h.mail.stored)
	}
}
