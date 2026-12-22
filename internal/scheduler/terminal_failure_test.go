package scheduler

import (
	"errors"
	"testing"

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
