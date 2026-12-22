package scheduler

import (
	"errors"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
)

const titleFailure = "Cloudfield could not handle this session's terminal: title not handled"

// terminalFails ends run's terminal of now as one the server failed to
// handle.
func (e *testEnv) terminalFails(run domain.RunID) {
	e.sched.TerminalFailed(run, e.pty.SessionGeneration(ptyhost.RunSession(run)), errors.New("title not handled"))
}

func (e *testEnv) wantRow(t *testing.T, run domain.RunID, status domain.RunStatus, activity domain.RunActivity, reason string) {
	t.Helper()
	row, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != status || row.Activity != activity || row.Reason != reason {
		t.Fatalf("session = %s, %s, %q; want %s, %s, %q", row.Status, row.Activity, row.Reason, status, activity, reason)
	}
}

func TestFirstOutputFailureSurvivesProvisioning(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	e.git.watchHook = e.terminalFails
	run, c := e.launchFake(t, "one")
	if run.Status != domain.RunNeedsAttention {
		t.Errorf("launched session = %s, want %s", run.Status, domain.RunNeedsAttention)
	}
	e.wantRow(t, run.ID, domain.RunNeedsAttention, domain.ActivityNeedsYou, titleFailure)
	c.exitNow(0)
	e.waitStoreStatus(t, run.ID, domain.RunCompleted)
}

func TestAnOlderTerminalsFailureLeavesTheNewerOneStanding(t *testing.T) {
	t.Parallel()
	e := newReportingEnv(t, nil)
	run, _ := e.launchReporting(t)
	key := ptyhost.RunSession(run.ID)
	older := e.pty.SessionGeneration(key)
	if err := e.pty.StartSession(t.Context(), key, e.pty.sessions[key].att); err != nil {
		t.Fatal(err)
	}
	e.terminalFails(run.ID)
	e.sched.TerminalFailed(run.ID, older, errors.New("older terminal not handled"))
	if err := e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Working}); err != nil {
		t.Fatal(err)
	}
	e.sched.refreshActivities(t.Context())
	e.wantRow(t, run.ID, domain.RunNeedsAttention, domain.ActivityNeedsYou, titleFailure)
}

func TestAShownQuestionStaysWhenTheTerminalFails(t *testing.T) {
	t.Parallel()
	e := newReportingEnv(t, nil)
	run, _ := e.launchReporting(t)
	if err := e.sched.ReportNeedsInput(t.Context(), run.ID, "needs-input-1", "which region?", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.ReportAgentState(t.Context(), run.ID, waitingForInput); err != nil {
		t.Fatal(err)
	}
	const question = "needs input: which region?"
	e.wantRow(t, run.ID, domain.RunNeedsAttention, domain.ActivityNeedsYou, question)
	e.terminalFails(run.ID)
	if err := e.sched.ReportAgentState(t.Context(), run.ID, waitingForInput); err != nil {
		t.Fatal(err)
	}
	e.wantRow(t, run.ID, domain.RunNeedsAttention, domain.ActivityNeedsYou, question)
}

func TestAnEnhancedSessionReportsSuccessAfterItsTerminalFailed(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "first turn", turnEnded("end_turn", 1))
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	e.terminalFails(run.ID)
	e.wantRow(t, run.ID, domain.RunNeedsAttention, domain.ActivityWaiting, turnEndedReason)
	if err := e.sched.FinishReported(t.Context(), run.ID, "report-1", domain.RunCompleted, time.Now()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the session to be finished for review", func() bool {
		row, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && row.Reason == reportedSuccessReason && row.Activity == domain.ActivityFinished && row.Review == domain.ReviewReady
	})
}

func TestWorkingReportKeepsEndedTerminalVisible(t *testing.T) {
	t.Parallel()
	e := newReportingEnv(t, nil)
	run, _ := e.launchReporting(t)
	other, _ := e.launchReporting(t)
	report := func(state agentstatus.State, reason string) {
		t.Helper()
		if err := e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: state, Reason: reason}); err != nil {
			t.Fatal(err)
		}
	}
	report(agentstatus.Working, "")
	e.terminalFails(run.ID)
	e.wantRow(t, run.ID, domain.RunNeedsAttention, domain.ActivityNeedsYou, titleFailure)
	sub := e.subscribe(t)
	report(agentstatus.Working, "")
	expectNoStatusEvent(t, sub, run.ID, "a working report on a session whose terminal ended")
	report(agentstatus.Idle, agentstatus.ReasonIdle)
	quietFor(t, e)
	e.wantRow(t, run.ID, domain.RunNeedsAttention, domain.ActivityNeedsYou, titleFailure)
	if row, err := e.db.GetRun(t.Context(), other.ID); err != nil || row.Reason == titleFailure {
		t.Errorf("the other session = %+v, %v; want its own reason", row, err)
	}

	key := ptyhost.RunSession(run.ID)
	failed := e.pty.SessionGeneration(key)
	if err := e.pty.StartSession(t.Context(), key, e.pty.sessions[key].att); err != nil {
		t.Fatal(err)
	}
	e.sched.refreshActivities(t.Context())
	e.wantRow(t, run.ID, domain.RunNeedsAttention, domain.ActivityWaiting, turnEndedReason)
	e.sched.TerminalFailed(run.ID, failed, errors.New("title not handled"))
	report(agentstatus.Working, "")
	e.wantRow(t, run.ID, domain.RunRunning, domain.ActivityWorking, agentstatus.ReasonResumed)
}
