package scheduler

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// heldRoom is the room of run, following what run's session holds, and its
// post of body, which the session holds for its sandbox.
func heldRoom(t *testing.T, e *testEnv, run domain.RunID) (*collab.Service, func(body string) string) {
	t.Helper()
	r, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	room, send := roomSender(t, e, r, func(cfg *collab.Config) { cfg.Awaiting, cfg.TakeBackHeld = e.sched.Awaiting, e.sched.TakeBackHeld })
	e.sched.UseHoldChanged(room.HoldChanged)
	return room, func(body string) string {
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
	e, _ := newACPEnv(t, hostMemoryAvailable(16<<30))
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
	_, post := heldRoom(t, e, run.ID)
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
	_, post := heldRoom(t, e.testEnv, run)
	ids := []string{post("run the tests again"), post("then push")}
	e.sup.setState("exited 1\n")
	if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	for _, id := range ids {
		waitCause(t, e.testEnv, id, store.CauseAgentNotRunning, store.AgentQueued)
	}
}

// The message riding the command of a new sandbox's agent is not offered to
// be taken back while that sandbox starts, as it is taken for the agent,
// and is again once the start fails and the session holds it again.
func TestTheBootMessageIsNotHeldWhileItsSandboxStarts(t *testing.T) {
	t.Parallel()
	e, run := bootEnv(t)
	room, post := heldRoom(t, e.testEnv, run)
	id := post("run the tests again")
	takeBack := func() error {
		_, err := room.TakeBack(t.Context(), e.ws.ID, run, id, e.member.ID)
		return err
	}
	creating, fail := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.rt.createHook = func() { once.Do(func() { close(creating); <-fail }) }
	resumed := make(chan error, 1)
	go func() { resumed <- e.sched.Resume(t.Context(), run, e.member.ID) }()
	select {
	case <-creating:
	case <-time.After(waitTimeout):
		t.Fatal("the new sandbox was never created")
	}
	waitCause(t, e.testEnv, id, "", store.AgentTaken)
	if err := takeBack(); !errors.Is(err, store.ErrConflict) {
		close(fail)
		t.Fatalf("take back while the message rides the boot = %v; want it refused", err)
	}
	e.rt.fakeRuntime.mu.Lock()
	e.rt.createErr = errors.New("fake runtime: no room to create")
	e.rt.fakeRuntime.mu.Unlock()
	close(fail)
	<-resumed
	waitCause(t, e.testEnv, id, store.CauseSandbox, store.AgentQueued)
	if err := takeBack(); err != nil {
		t.Fatalf("take back once the start failed: %v", err)
	}
}

func TestTakeBackBehindDrainingHold(t *testing.T) {
	e := newSwitchEnv(t)
	run := e.launchTerminal(t, "omp", true)
	e.agentExits(t, run, "0")
	r, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	room, send := roomSender(t, e.testEnv, r, func(cfg *collab.Config) { cfg.Awaiting, cfg.TakeBackHeld = e.sched.Awaiting, e.sched.TakeBackHeld })
	first, err := send("first", false)
	if err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	var once sync.Once
	e.sched.UseHoldChanged(func(id domain.RunID, ids []string) error {
		if len(ids) == 1 && ids[0] == first.Message.ID && e.sched.Awaiting(run, ids[0]) == "" {
			once.Do(func() { close(started); <-release })
		}
		return room.HoldChanged(id, ids)
	})
	if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("hold did not drain")
	}
	next, err := send("second", false)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := e.db.GetRoomMessage(t.Context(), next.Message.ID)
	if err != nil || msg.Cause != store.CauseAgentNotRunning || msg.AgentDelivery != store.AgentQueued {
		t.Fatalf("waiting behind first: %+v, %v", msg, err)
	}
	if _, err := room.TakeBack(t.Context(), e.ws.ID, run, msg.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
}

func TestParkKeepsTheCauseThatAdmittedTheMessage(t *testing.T) {
	run := &domain.Run{ID: "run"}
	entry := &supervised{launchMode: domain.LaunchTUI, conversationErr: "stopped"}
	s := &Scheduler{runs: map[domain.RunID]*supervised{run.ID: entry}, parked: make(map[domain.RunID]*parked)}
	s.park(parkedPrompt{run: run, prompt: domain.AgentPrompt{MessageID: "first"}}, func() string {
		cause := s.awaits(run.ID)
		entry.conversationErr = ""
		return cause
	})
	if got := s.Awaiting(run.ID, "first"); got != store.CauseAgentNotRunning {
		t.Fatalf("held after resume for %q", got)
	}
}
