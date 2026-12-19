package children

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// leadWithAnsweredHelper starts a lead and one subsession that answered and
// still runs.
func (h *harness) leadWithAnsweredHelper() (lead, helper domain.RunID) {
	h.t.Helper()
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	lead = h.run(h.ada.ID, domain.LaunchACP, "lead").ID
	helper = domain.RunID(h.mustStart(lead, protocol.ChildStartParams{Harness: "codex"}).RunID)
	h.settle()
	if _, err := h.db.UpdateRunStatus(h.ctx, helper, domain.RunNeedsAttention, "answered", domain.ActivityAnswered, nil, nil); err != nil {
		h.t.Fatal(err)
	}
	return lead, helper
}

func (h *harness) wake(run domain.RunID) {
	h.t.Helper()
	if _, err := h.db.UpdateRunStatus(h.ctx, run, domain.RunRunning, "", domain.ActivityWorking, nil, nil); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) live(run domain.RunID) bool {
	h.t.Helper()
	r, err := h.db.GetRun(h.ctx, run)
	if err != nil {
		h.t.Fatal(err)
	}
	return !r.Status.Terminal()
}

// listHookStore runs listed once settle listed the children to settle.
type listHookStore struct {
	Store
	listed func()
}

func (s listHookStore) ChildrenToSettle(ctx context.Context, since time.Time) ([]*domain.ChildReservation, error) {
	list, err := s.Store.ChildrenToSettle(ctx, since)
	s.listed()
	return list, err
}

// A subsession resumed on its own under a lead whose success stands
// leaves the lead, so the next sweep does not stop it again.
func TestASubsessionResumedOnItsOwnUnderALeadsSuccessStaysOpen(t *testing.T) {
	h := newHarness(t)
	lead, helper := h.leadWithAnsweredHelper()
	h.reportSuccess(lead)
	h.settle()
	if h.live(helper) {
		t.Fatal("the subsession still runs under its lead's success")
	}
	if err := h.resume(helper, true, nil); err != nil {
		t.Fatalf("resume on its own: %v", err)
	}
	if err := h.reopen(helper, true); err != nil {
		t.Fatal(err)
	}
	h.settle()
	c, err := h.db.GetChild(h.ctx, helper)
	if err != nil || !c.Detached || !h.live(helper) {
		t.Fatalf("after the resume on its own: %+v, %v, live %v; want it detached and still open", c, err, h.live(helper))
	}
}

// A lead woken after the sweep listed its live subsession neither loses
// it nor hears that it ended.
func TestALeadWokenAfterTheSweepListedItsSubsessionHearsNothing(t *testing.T) {
	h := newHarness(t)
	lead, helper := h.leadWithAnsweredHelper()
	h.reportSuccess(lead)
	h.svc.cfg.Store = listHookStore{Store: h.db, listed: func() { h.wake(lead) }}
	if err := h.svc.settle(h.ctx); err != nil {
		t.Fatal(err)
	}
	h.svc.ends.Wait()
	if !h.live(helper) || len(h.mail.sent) != 0 {
		t.Fatalf("live %v, mail %+v; want the subsession running and no notice", h.live(helper), h.mail.sent)
	}
}

// A lead woken as its subsession is about to be stopped keeps it, and
// hears of its later end as it would have.
func TestALeadWokenAsItsSubsessionIsStoppedKeepsIt(t *testing.T) {
	h := newHarness(t)
	lead, helper := h.leadWithAnsweredHelper()
	h.reportSuccess(lead)
	h.runs.beforeStop = func(domain.RunID) { h.wake(lead) }
	h.settle()
	c, err := h.db.GetChild(h.ctx, helper)
	if err != nil || !h.live(helper) || c.EndNotified || len(h.runs.killed) != 0 {
		t.Fatalf("live %v, child %+v (%v), killed %v; want it running and its end still to be told", h.live(helper), c, err, h.runs.killed)
	}
}

// A success report finalized on a retry after the lead was woken stands
// from its finalization.
func TestASuccessFinalizedAfterAWakeStands(t *testing.T) {
	h := newHarness(t)
	lead, helper := h.leadWithAnsweredHelper()
	report := &store.CoordReport{WorkspaceID: h.ws.ID, RunID: lead, Outcome: store.CoordOutcomeSuccess, Summary: "done", IdempotencyKey: "success"}
	if _, err := h.db.ReserveCoordReport(h.ctx, report); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	if _, err := h.db.UpdateRunStatus(h.ctx, lead, domain.RunNeedsAttention, "evidence capture failed", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	h.wake(lead)
	time.Sleep(2 * time.Millisecond)
	if _, err := h.db.FinalizeCoordReport(h.ctx, report); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.UpdateRunStatus(h.ctx, lead, domain.RunNeedsAttention, domain.ReportedSuccessReason, domain.ActivityFinished, nil, nil); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if h.live(helper) {
		t.Fatal("the subsession still runs under a success finalized after a wake")
	}
}

// A report that took effect after a lead's success, such as a question in
// the same turn, replaces it: the subsession runs on, and a start works.
func TestALaterReportReplacesALeadsSuccess(t *testing.T) {
	h := newHarness(t)
	lead, helper := h.leadWithAnsweredHelper()
	h.reportSuccess(lead)
	time.Sleep(2 * time.Millisecond)
	if _, err := h.db.RecordCoordStateReport(h.ctx, &store.CoordStateReport{RunID: lead, IdempotencyKey: "ask", Outcome: protocol.CoordOutcomeNeedsInput, Summary: "which one?"}); err != nil {
		t.Fatal(err)
	}
	if err := h.db.MarkCoordStateReportApplied(h.ctx, lead, "ask"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if !h.live(helper) {
		t.Fatal("the subsession was ended under a success a later report replaced")
	}
	h.mustStart(lead, protocol.ChildStartParams{Harness: "codex"})
}

// The sweep starts an end and goes on: a slow save or stop holds up no
// other session's work.
func TestTheSweepDoesNotWaitForAnEnd(t *testing.T) {
	h := newHarness(t)
	lead, helper := h.leadWithAnsweredHelper()
	h.reportSuccess(lead)
	gate := make(chan struct{})
	h.runs.stopGate = gate
	opened := false
	defer func() {
		if !opened {
			close(gate)
		}
	}()
	done := make(chan struct{})
	go func() {
		h.svc.reconcile(h.ctx)
		h.svc.reconcile(h.ctx)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("reconcile waited for the stop of a subsession under its lead's success")
	}
	opened = true
	close(gate)
	h.svc.ends.Wait()
	if h.live(helper) {
		t.Fatal("the subsession still runs once its stop went on")
	}
	if len(h.runs.killed) != 1 {
		t.Fatalf("stops = %v; want one, as a second pass does not start another while one runs", h.runs.killed)
	}
}

// A cancel of a subsession whose row ended while its end still waits is
// answered by the scheduler, not as done.
func TestCancelOfAnEndedSubsessionAsksTheScheduler(t *testing.T) {
	h := newHarness(t)
	lead, helper := h.leadWithAnsweredHelper()
	h.end(helper, domain.RunCompleted, "stopped by parent session "+string(lead))
	waits := &protocol.Error{Code: protocol.CodeInvalidState, Message: "session " + string(helper) + " did not finish ending: device busy"}
	h.runs.stopErr = waits
	cancel := json.RawMessage(`{"run_id":"` + string(helper) + `"}`)
	if _, err := h.svc.HandleAgent(h.ctx, lead, protocol.MethodChildCancel, cancel); code(err) != protocol.CodeInvalidState || !strings.Contains(err.Error(), "device busy") {
		t.Fatalf("cancel while the end waits = %v; want the scheduler's answer", err)
	}
	h.runs.stopErr = nil
	if _, err := h.svc.HandleAgent(h.ctx, lead, protocol.MethodChildCancel, cancel); err != nil {
		t.Fatalf("cancel once the end is done: %v", err)
	}
}

// A subsession whose work cannot be saved is not stopped: it runs on, and
// its lead is told why once.
func TestASubsessionWhoseWorkCannotBeSavedStaysRunning(t *testing.T) {
	h := newHarness(t)
	lead, helper := h.leadWithAnsweredHelper()
	h.runs.helpers = map[domain.RunID]bool{helper: true}
	h.runs.publishErr = errors.New("the branch is larger than the workspace takes")
	h.reportSuccess(lead)
	h.settle()
	h.settle()
	if !h.live(helper) || len(h.runs.killed) != 0 {
		t.Fatalf("live %v, killed %v; want a subsession whose save failed left running", h.live(helper), h.runs.killed)
	}
	if len(h.mail.sent) != 1 || h.mail.sent[0].to != lead || !strings.Contains(h.mail.sent[0].body, "larger than the workspace takes") {
		t.Fatalf("mail = %+v; want one notice to the lead with the save's error", h.mail.sent)
	}
}

// A subsession whose latest report its lead has not been handed yet is
// not ended until the lead has it.
func TestASubsessionWhoseReportTheLeadWasNotHandedStays(t *testing.T) {
	h := newHarness(t)
	h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
	lead := h.run(h.ada.ID, domain.LaunchACP, "lead").ID
	helper := domain.RunID(h.mustStart(lead, protocol.ChildStartParams{Harness: "codex"}).RunID)
	h.settle()
	report := &store.CoordReport{WorkspaceID: h.ws.ID, RunID: helper, Outcome: store.CoordOutcomeSuccess, Summary: "found it", IdempotencyKey: "found"}
	if err := h.db.AppendCoordReport(h.ctx, report); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.UpdateRunStatus(h.ctx, helper, domain.RunNeedsAttention, domain.ReportedSuccessReason, domain.ActivityFinished, nil, nil); err != nil {
		t.Fatal(err)
	}
	h.reportSuccess(lead)
	h.settle()
	if !h.live(helper) {
		t.Fatal("the subsession was ended before its report was published to its lead")
	}
	h.mailReport(report, lead)
	h.settle()
	if !h.live(helper) {
		t.Fatal("the subsession was ended before its lead was handed its report")
	}
	h.handMail(lead)
	h.settle()
	if h.live(helper) {
		t.Fatal("the subsession still runs once its lead was handed its report")
	}
}
