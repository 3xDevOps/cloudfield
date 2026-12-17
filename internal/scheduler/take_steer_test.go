package scheduler

import (
	"slices"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// restrictSteering lets only owners and admins steer others' sessions in
// e's workspace.
func restrictSteering(t *testing.T, e *testEnv) {
	t.Helper()
	if err := e.db.SetWorkspaceSteerOthers(t.Context(), e.ws.ID, domain.SteerOthersAdminsOnly); err != nil {
		t.Fatal(err)
	}
}

func steerDenied(t *testing.T, e *testEnv, id string) {
	t.Helper()
	waitState(t, e, id, store.RoomMessageNotSent)
	if m, err := e.db.GetRoomMessage(t.Context(), id); err != nil || m.Failure == nil || m.Failure.Code != "steer_denied" {
		t.Fatalf("the message is %+v, %v; want not sent, as its sender may no longer steer the session", m, err)
	}
}

// A teammate's message waiting behind an Enhanced session's turn when the
// workspace comes to let only owners and admins steer others' sessions is
// not handed to the agent at the turn's end: it reads not sent with the
// rule.
func TestAWaitingMessageIsTakenOnlyUnderTheSteerPolicyAtTheTake(t *testing.T) {
	t.Parallel()
	const body = "behind the turn"
	e, rt, run := workingACP(t)
	_, send, _ := protectedRoom(t, e, run)
	id := queuedSend(t, send, body)
	restrictSteering(t, e)
	endTheTurn(t, e, run.ID)
	steerDenied(t, e, id)
	if n := agentsGot(rt, body); n != 0 {
		t.Fatalf("the agent got the message %d times", n)
	}
}

// A teammate's message held for a terminal session's agent is not typed once
// the workspace lets only owners and admins steer others' sessions.
func TestAHeldMessageIsTypedOnlyUnderTheSteerPolicyAtTheTake(t *testing.T) {
	t.Parallel()
	const body = "held for the agent"
	e := newTerminalEnv(t)
	runID := e.launchTerminal(t, "omp", true)
	e.agentExits(t, runID, "0")
	e.sleepRun(t, runID)
	run, err := e.db.GetRun(t.Context(), runID)
	if err != nil {
		t.Fatal(err)
	}
	_, send, _ := protectedRoom(t, e.testEnv, run)
	id := queuedSend(t, send, body)
	restrictSteering(t, e.testEnv)
	if err := e.sched.Resume(t.Context(), runID, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	steerDenied(t, e.testEnv, id)
	if got := e.typed(runID); slices.Contains(got, body) {
		t.Fatalf("typed %q into the session", got)
	}
}
