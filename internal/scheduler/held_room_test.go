package scheduler

import (
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/collab"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// heldRoom is the room of run, following what run's session holds, and its
// post of body, which the session holds for its sandbox.
func heldRoom(t *testing.T, e *testEnv, run domain.RunID) func(body string) string {
	t.Helper()
	r, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	room, send := roomSender(t, e, r, func(cfg *collab.Config) { cfg.Awaiting, cfg.TakeBackHeld = e.sched.Awaiting, e.sched.TakeBackHeld })
	e.sched.UseHoldChanged(room.HoldChanged)
	return func(body string) string {
		t.Helper()
		result, err := send(body, false)
		if err != nil || result.Message.AgentDelivery != store.AgentQueued || result.Message.Cause != store.CauseSandbox {
			t.Fatalf("post %q = %+v, %v; want it held for the sandbox", body, result.Message, err)
		}
		return result.Message.ID
	}
}

func waitCause(t *testing.T, e *testEnv, id, want string, delivery store.AgentDelivery) {
	t.Helper()
	var m *store.RoomMessage
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var err error
		if m, err = e.db.GetRoomMessage(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		if m.Cause == want && m.AgentDelivery == delivery {
			return
		}
	}
	t.Fatalf("message %q is %s, %q, cause %q; want %q, cause %q", m.Body, m.State, m.AgentDelivery, m.Cause, delivery, want)
}

// Messages held for an Enhanced session's sandbox stop saying so once the
// new sandbox's agent has them, the second behind the first one's turn.
func TestHeldMessagesTheAgentTookNoLongerWaitForTheSandbox(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t, hostMemoryAvailable(16<<30), func(cfg *Config) { cfg.RunContainerTTL = -time.Second })
	ctx := t.Context()
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	if err := e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	waitFor(t, "the ended session's sandbox removed", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run.ID] == nil && e.rt.byName(string(run.ID)) == nil
	})
	failedStart(t, e, run.ID)
	forgetStartError(t, e.sched, run.ID)
	post := heldRoom(t, e, run.ID)
	first, second := post("carry on"), post("then push")
	if err := e.sched.WakeRun(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("WakeRun: %v", err)
	}
	for _, id := range []string{first, second} {
		waitCause(t, e, id, "", store.AgentDelivered)
	}
}

// Messages held for a terminal session's sandbox say they wait for its
// agent once the new sandbox runs a shell in the agent's place.
func TestHeldMessagesWaitForTheAgentWhenTheNewSandboxRunsAShell(t *testing.T) {
	t.Parallel()
	e, run := bootEnv(t)
	post := heldRoom(t, e.testEnv, run)
	ids := []string{post("run the tests again"), post("then push")}
	e.sup.setState("exited 1\n")
	if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	for _, id := range ids {
		waitCause(t, e.testEnv, id, store.CauseAgentNotRunning, store.AgentQueued)
	}
}
