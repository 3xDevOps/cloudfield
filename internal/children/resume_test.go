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

// A subsession that failed under a lead whose success stands tells the
// lead with mail that wakes no one, so the lead keeps that success; under
// a lead still at work the same end wakes it.
func TestAFailedSubsessionTellsAFinishedLeadWithoutWakingIt(t *testing.T) {
	for _, standing := range []bool{true, false} {
		t.Run(map[bool]string{true: "success stands", false: "lead at work"}[standing], func(t *testing.T) {
			h := newHarness(t)
			h.mail.db = h.db
			h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
			lead := h.run(h.ada.ID, domain.LaunchACP, "lead")
			child := domain.RunID(h.mustStart(lead.ID, protocol.ChildStartParams{Harness: "codex"}).RunID)
			h.settle()
			if standing {
				if _, err := h.db.FinishRunReported(h.ctx, lead.ID, domain.RunNeedsAttention, domain.ReportedSuccessReason, domain.ActivityFinished, nil, nil); err != nil {
					t.Fatal(err)
				}
			}
			h.end(child, domain.RunFailed, "agent exited 1")
			h.settle()
			told := 0
			for _, m := range h.mail.sent {
				if m.from == child && m.to == lead.ID && strings.Contains(m.body, "ended failed without a final report: agent exited 1") {
					told++
				}
			}
			want := 0
			if standing {
				want = 1
			}
			if told != 1 || h.mail.quiet != want {
				t.Fatalf("notices %+v, %d sent quietly; want the lead told once, %d quietly", h.mail.sent, h.mail.quiet, want)
			}
		})
	}
}

// A subsession reopened after its final report and then closed with no
// new one says so, and carries the report the reopen set aside.
func TestAReopenedSubsessionClosedWithoutANewReportSaysItWasReopened(t *testing.T) {
	h := newHarness(t)
	h.mail.db = h.db
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	lead := h.run(h.ada.ID, domain.LaunchACP, "lead")
	child := domain.RunID(h.mustStart(lead.ID, protocol.ChildStartParams{Harness: "codex", Purpose: "Rewrite the cart reducer"}).RunID)
	h.settle()
	if err := h.db.AppendCoordReport(h.ctx, &store.CoordReport{WorkspaceID: lead.WorkspaceID, RunID: child, Outcome: store.CoordOutcomeSuccess,
		Summary: "reducer rewritten", IdempotencyKey: "done"}); err != nil {
		t.Fatal(err)
	}
	h.end(child, domain.RunCompleted, domain.ReportedSuccessReason)
	h.settle()
	if len(h.mail.sent) != 0 {
		t.Fatalf("notices of an end with a final report = %+v, want none", h.mail.sent)
	}
	if err := h.reopen(child, false); err != nil {
		t.Fatal(err)
	}
	if err := h.db.SupersedeCoordTerminalReport(h.ctx, child); err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.end(child, domain.RunCompleted, "closed")
	h.settle()
	if len(h.mail.sent) != 1 {
		t.Fatalf("notices = %+v, want one", h.mail.sent)
	}
	body := h.mail.sent[0].body
	head := "Subsession " + string(child) + " (Rewrite the cart reducer) ended completed with no final report since it was reopened: closed\nIts final report before the reopen, success at "
	if !strings.HasPrefix(body, head) || !strings.Contains(body, ": reducer rewritten") {
		t.Fatalf("notice %q; want it to start %q and carry the earlier report", body, head)
	}
}
