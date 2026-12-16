package scheduler

import (
	"testing"

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// The final report of a session a build reopened no longer stands once the
// server restarts after that build started the agent.
func TestTheFinalReportOfAReopenedSessionNoLongerStandsAfterARestart(t *testing.T) {
	t.Parallel()
	e, ended := endedWithNoSandbox(t)
	ctx := t.Context()
	if _, err := e.sched.ResumeSession(ctx, ended.ID, e.member.ID, ResumeOptions{}); err != nil {
		t.Fatal(err)
	}
	waitAwake(t, e.sched, ended.ID)
	e.sched.mu.Lock()
	sc := e.sched.runs[ended.ID].sidecar()
	e.sched.mu.Unlock()
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	report := &store.CoordReport{WorkspaceID: ended.WorkspaceID, RunID: ended.ID, Outcome: store.CoordOutcomeSuccess, Summary: "done", IdempotencyKey: "success-1"}
	if err := e.db.AppendCoordReport(ctx, report); err != nil {
		t.Fatal(err)
	}
	sc.Starting = &startIntent{Step: protocol.SandboxStepConversation, Agent: true}
	sc.EndedBefore = endedAs(ended)
	if err := e.sched.writeSidecar(sc); err != nil {
		t.Fatal(err)
	}
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	t.Cleanup(func() { _ = s2.Close() })
	if err := s2.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	if got, err := e.db.GetCoordReport(ctx, report.ID); err != nil || got.SupersededAt == nil {
		t.Fatalf("final report after the restart = %+v, %v; want it superseded", got, err)
	}
}
