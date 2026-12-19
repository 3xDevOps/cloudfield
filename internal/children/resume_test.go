package children

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// resume asks whether run's tie to its parent lets a person resume it.
func (h *harness) resume(run domain.RunID, detach bool, account *domain.Account) error {
	h.t.Helper()
	row, err := h.db.GetRun(h.ctx, run)
	if err != nil {
		h.t.Fatal(err)
	}
	return h.svc.Resume(h.ctx, row, detach, account)
}

// reopen claims run's row as a resume does: open again, started now, and
// on its own when detach asks.
func (h *harness) reopen(run domain.RunID, detach bool) error {
	h.t.Helper()
	row, err := h.db.GetRun(h.ctx, run)
	if err != nil {
		h.t.Fatal(err)
	}
	now := time.Now()
	row.Status, row.Reason, row.StartedAt, row.FinishedAt = domain.RunNeedsAttention, "", &now, nil
	row.Detached = row.Detached || detach
	return h.db.ClaimRunSandbox(h.ctx, row)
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
	if err := h.resume(child, false, nil); err != nil {
		t.Fatalf("resume of a subsession whose parent is open: %v", err)
	}
	if err := h.reopen(child, false); err != nil {
		t.Fatal(err)
	}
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
// nothing stops it again; a resume refused after the check, as by the live
// session limit, leaves it attached.
func TestASubsessionOfAnEndedParentResumesOnlyOnItsOwn(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	child := domain.RunID(h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex"}).RunID)
	h.settle()
	if err := h.resume(parent.ID, false, nil); err != nil {
		t.Fatalf("resume of a session that is no subsession: %v", err)
	}
	h.end(child, domain.RunAbandoned, "stopped by its parent session")
	h.end(parent.ID, domain.RunAbandoned, "killed")
	h.settle()

	err := h.resume(child, false, nil)
	if !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "on its own") || !strings.Contains(err.Error(), "resume "+string(parent.ID)+" first") {
		t.Fatalf("resume under an ended parent = %v; want it refused, naming both ways", err)
	}
	if c, getErr := h.db.GetChild(h.ctx, child); getErr != nil || c.Detached {
		t.Fatalf("a refused resume left the subsession %+v, %v; want it attached", c, getErr)
	}
	if err = h.resume(child, true, nil); err != nil {
		t.Fatalf("resume on its own: %v", err)
	}
	h.run(h.ada.ID, domain.LaunchACP, "another")
	if err = h.db.SetMaxLiveSessionsPerMember(h.ctx, "", 1); err != nil {
		t.Fatal(err)
	}
	var limit *store.LiveSessionLimitError
	if err = h.reopen(child, true); !errors.As(err, &limit) {
		t.Fatalf("reopen at the live session limit = %v; want the limit", err)
	}
	if c, getErr := h.db.GetChild(h.ctx, child); getErr != nil || c.Detached {
		t.Fatalf("a resume the limit refused left the subsession %+v, %v; want it attached", c, getErr)
	}
	if err = h.db.SetMaxLiveSessionsPerMember(h.ctx, "", 0); err != nil {
		t.Fatal(err)
	}
	if err = h.reopen(child, true); err != nil {
		t.Fatal(err)
	}
	h.settle()
	c, err := h.db.GetChild(h.ctx, child)
	row, rowErr := h.db.GetRun(h.ctx, child)
	if err != nil || rowErr != nil || !c.Detached || row.Status.Terminal() {
		t.Fatalf("after the resume on its own: %+v, %v; row %+v, %v; want it detached and still open", c, err, row, rowErr)
	}
}

// A subsession that stays with its open parent moves to no account its
// owner turned off for subsessions; one resumed where it was is not moved.
func TestAResumedSubsessionKeepsOffTheAccountsItsOwnerTurnedOff(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	child := domain.RunID(h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex"}).RunID)
	h.settle()
	h.end(child, domain.RunFailed, "agent exited 1")
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Choice: &protocol.ChildChoiceSetting{Harness: "codex"}})
	row, err := h.db.GetRun(h.ctx, child)
	if err != nil {
		t.Fatal(err)
	}

	err = h.resume(child, false, &domain.Account{Member: h.bob.ID})
	if !errors.Is(err, permissions.ErrDenied) || !strings.Contains(err.Error(), "off for subsessions") {
		t.Fatalf("resume on an account turned off for subsessions = %v; want it denied", err)
	}
	recorded := row.Account()
	if err = h.resume(child, false, &recorded); err != nil {
		t.Fatalf("resume on the account it records: %v", err)
	}
	if err = h.resume(child, false, nil); err != nil {
		t.Fatalf("resume with no account chosen: %v", err)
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

// Nothing runs under a lead in Finished: review: no subsession starts, and
// an ended one resumes only on its own, which detaches it. Once the lead
// works again a subsession starts.
func TestNothingRunsUnderALeadInFinishedReview(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	lead := h.run(h.ada.ID, domain.LaunchACP, "lead")
	child := domain.RunID(h.mustStart(lead.ID, protocol.ChildStartParams{Harness: "codex"}).RunID)
	h.settle()
	h.end(child, domain.RunCompleted, "stopped by parent session "+string(lead.ID))
	if _, err := h.db.UpdateRunStatus(h.ctx, lead.ID, domain.RunNeedsAttention, domain.ReportedSuccessReason, domain.ActivityFinished, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.db.SetRunReview(h.ctx, lead.ID, domain.ReviewReady, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.start(lead.ID, protocol.ChildStartParams{Harness: "codex"}); code(err) != protocol.CodeInvalidState || !strings.Contains(err.Error(), "Finished: review") {
		t.Fatalf("start under a lead in Finished: review = %v; want it refused", err)
	}
	if err := h.resume(child, false, nil); !errors.Is(err, store.ErrConflict) || !strings.Contains(err.Error(), "Finished: review") || !strings.Contains(err.Error(), "--on-its-own") {
		t.Fatalf("resume with a lead in Finished: review = %v; want it refused, naming --on-its-own", err)
	}
	if err := h.resume(child, true, nil); err != nil {
		t.Fatalf("resume on its own: %v", err)
	}
	if err := h.reopen(child, true); err != nil {
		t.Fatal(err)
	}
	if c, err := h.db.GetChild(h.ctx, child); err != nil || !c.Detached {
		t.Fatalf("subsession resumed on its own = %+v, %v; want it detached from its open lead", c, err)
	}
	if _, err := h.db.UpdateRunStatus(h.ctx, lead.ID, domain.RunRunning, "", domain.ActivityWorking, nil, nil); err != nil {
		t.Fatal(err)
	}
	h.mustStart(lead.ID, protocol.ChildStartParams{Harness: "codex"})
}

// A start right after the lead's success, in the same turn, is refused
// though the lead's row still reads working; one in a later turn starts.
func TestNoSubsessionStartsInTheTurnThatReportedSuccess(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	lead := h.run(h.ada.ID, domain.LaunchACP, "lead")
	h.runs.mu.Lock()
	h.runs.turnSucceeded = map[domain.RunID]bool{lead.ID: true}
	h.runs.mu.Unlock()
	if _, err := h.start(lead.ID, protocol.ChildStartParams{Harness: "codex"}); code(err) != protocol.CodeInvalidState || !strings.Contains(err.Error(), "reported success") {
		t.Fatalf("start in the turn that reported success = %v; want it refused", err)
	}
	h.runs.mu.Lock()
	h.runs.turnSucceeded[lead.ID] = false
	h.runs.mu.Unlock()
	h.mustStart(lead.ID, protocol.ChildStartParams{Harness: "codex"})
}
