package scheduler

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/collab"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// keptSenders are the members whose waiting messages a protection keeps: the
// session's owner and an admin.
func keptSenders(t *testing.T, e *testEnv) map[string]domain.MemberID {
	t.Helper()
	return map[string]domain.MemberID{"owner": e.member.ID, "admin": addMember(t, e, "Grace", domain.RoleAdmin).ID}
}

// The owner's and an admin's messages that wait behind the turn when the
// session is protected stay waiting, and reach the agent when the turn ends.
func TestProtectKeepsTheOwnersAndAnAdminsMessageQueuedBehindTheTurn(t *testing.T) {
	t.Parallel()
	for _, who := range []string{"owner", "admin"} {
		t.Run(who, func(t *testing.T) {
			t.Parallel()
			body := "from the " + who
			e, rt, run := workingACP(t)
			room, send, _ := protectedRoomAs(t, e, run, keptSenders(t, e)[who])
			id := queuedSend(t, send, body)
			protect(t, e, room, run.ID)
			if m, err := e.db.GetRoomMessage(t.Context(), id); err != nil || m.State != store.RoomMessageSent || m.AgentDelivery != store.AgentQueued {
				t.Fatalf("after protection the %s's message is %+v, %v; want it still waiting", who, m, err)
			}
			endTheTurn(t, e, run.ID)
			waitFor(t, "the message delivered", func() bool {
				m, err := e.db.GetRoomMessage(t.Context(), id)
				return err == nil && m.State == store.RoomMessageSent && m.AgentDelivery == store.AgentDelivered
			})
			if n := agentsGot(rt, body); n != 1 {
				t.Fatalf("the agent got the %s's message %d times, want once", who, n)
			}
		})
	}
}

// The owner's and an admin's messages held for the session a launch is
// still opening stay held through a protection, and reach the agent after
// the launch's task.
func TestProtectKeepsTheOwnersAndAnAdminsMessageHeldWhileTheLaunchOpens(t *testing.T) {
	t.Parallel()
	for _, who := range []string{"owner", "admin"} {
		t.Run(who, func(t *testing.T) {
			t.Parallel()
			body := "from the " + who
			e, rt := newACPEnv(t)
			launched, open := e.launchOpening(t, rt, "the task")
			run, err := e.db.GetRun(t.Context(), launched.ID)
			if err != nil {
				t.Fatal(err)
			}
			room, send, _ := protectedRoomAs(t, e, run, keptSenders(t, e)[who])
			id := queuedSend(t, send, body)
			protect(t, e, room, run.ID)
			open(nil)
			waitFor(t, "the message delivered", func() bool {
				m, err := e.db.GetRoomMessage(t.Context(), id)
				return err == nil && m.State == store.RoomMessageSent && m.AgentDelivery == store.AgentDelivered
			})
			var got []string
			for _, prompt := range rt.all()[0].wire.prompts(t) {
				got = append(got, textOf(prompt)[0])
			}
			if !slices.Equal(got, []string{"the task", body}) {
				t.Fatalf("the agent got %q, want the task, then the %s's message", got, who)
			}
		})
	}
}

// A message protection cancelled while the launch opens the session is no
// longer counted as waiting behind the launch's task once that runs.
func TestAMessageCancelledWhileTheLaunchOpensIsNotQueuedBehindItsTask(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	launched, open := e.launchOpening(t, rt, acpmock.PromptWait)
	run, err := e.db.GetRun(t.Context(), launched.ID)
	if err != nil {
		t.Fatal(err)
	}
	room, send, sub := protectedRoom(t, e, run)
	id := queuedSend(t, send, "while it opens")
	protect(t, e, room, run.ID)
	toldTheSender(t, e, sub, id)
	unprotect(t, e, run.ID)
	open(nil)
	e.waitAgentWorking(t, run.ID)
	waitFor(t, "the launch's open to end", func() bool { return !e.sched.acp.starting(run.ID) })
	if st := e.sched.acp.session(run.ID).State(); st.Queued != 0 {
		t.Fatalf("%d prompts wait behind the task, want none", st.Queued)
	}
	if n := agentsGot(rt, "while it opens"); n != 0 {
		t.Fatalf("the agent got the cancelled message %d times", n)
	}
	stillCancelled(t, e, id)
}

// An agent that refuses a message it is idle for answers at once: the
// message reads not sent, with the agent's refusal, as one it refuses at a
// turn's end does.
func TestAMessageAnIdleAgentRefusesReadsNotSent(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	_, send, _ := protectedRoom(t, e, run)
	r, err := send(acpmock.PromptRefuse, false)
	if err != nil {
		t.Fatal(err)
	}
	if r.Message.State != store.RoomMessageNotSent || r.Message.Failure == nil || r.Message.Failure.Code != "agent_refused" {
		t.Fatalf("the refused message is %+v; want not sent, as the agent refused it", r.Message)
	}
	if m, err := e.db.GetRoomMessage(t.Context(), r.Message.ID); err != nil || m.State != store.RoomMessageNotSent {
		t.Fatalf("the stored message is %+v, %v; want not sent", m, err)
	}
}

// failedWaitStore fails the write that records a message as waiting for the
// agent.
type failedWaitStore struct{ *store.DB }

func (failedWaitStore) MarkRoomMessageWaiting(context.Context, string, time.Time, string) (bool, error) {
	return false, errors.New("disk I/O error")
}

// A message the session holds for its agent, whose record as waiting fails,
// is let go: the agent never gets it and its sender reads it was not sent.
func TestAMessageNotRecordedAsWaitingIsLetGo(t *testing.T) {
	t.Parallel()
	const body = "not recorded"
	e, rt, run := workingACP(t)
	_, send, _ := protectedRoom(t, e, run, func(cfg *collab.Config) { cfg.Store = failedWaitStore{DB: e.db} })
	r, err := send(body, false)
	if err != nil {
		t.Fatal(err)
	}
	if r.Message.State != store.RoomMessageNotSent {
		t.Fatalf("the message is %+v; want not sent", r.Message)
	}
	if st := e.sched.acp.session(run.ID).State(); st.Queued != 0 {
		t.Fatalf("%d prompts wait behind the turn, want none", st.Queued)
	}
	endTheTurn(t, e, run.ID)
	reachedAfter(t, e, rt, run.ID)
	if n := agentsGot(rt, body); n != 0 {
		t.Fatalf("the agent got the message %d times", n)
	}
}

// A held message whose terminal's agent exits once it is taken is not typed
// into the shell left there: it is given back and stays held.
// The terminal's own state, read with the write's claim, decides: an exit
// its supervisor recorded after the take, before the server's record of the
// session follows, keeps the message from the shell too.
func TestAHeldMessageIsNotTypedOnceTheTerminalSaysTheAgentExited(t *testing.T) {
	t.Parallel()
	const body = "held for the agent"
	var (
		once sync.Once
		e    *terminalEnv
		took = make(chan struct{})
	)
	e = newTerminalEnv(t, func(cfg *Config) {
		cfg.Store = takeHookStore{Store: cfg.Store, took: func() {
			once.Do(func() {
				e.sup.setState("exited 0\n")
				close(took)
			})
		}}
	})
	runID := e.launchTerminal(t, "omp", true)
	e.agentExits(t, runID, "0")
	e.sleepRun(t, runID)
	run, err := e.db.GetRun(t.Context(), runID)
	if err != nil {
		t.Fatal(err)
	}
	_, send, _ := protectedRoom(t, e.testEnv, run)
	id := queuedSend(t, send, body)
	if err := e.sched.Resume(t.Context(), runID, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	select {
	case <-took:
	case <-time.After(waitTimeout):
		t.Fatal("the held message was never taken")
	}
	waitFor(t, "the message given back and held again", func() bool {
		m, err := e.db.GetRoomMessage(t.Context(), id)
		e.sched.parkedMu.Lock()
		defer e.sched.parkedMu.Unlock()
		held := e.sched.parked[runID]
		return err == nil && m.State == store.RoomMessageSent && m.AgentDelivery == store.AgentQueued &&
			held != nil && slices.ContainsFunc(held.prompts, func(p parkedPrompt) bool { return p.prompt.MessageID == id })
	})
	if got := e.typed(runID); slices.Contains(got, body) {
		t.Fatalf("typed %q into the terminal the agent left", got)
	}
}

func TestAHeldMessageIsNotTypedOnceTheAgentExited(t *testing.T) {
	t.Parallel()
	const body = "held for the agent"
	var (
		once  sync.Once
		runID domain.RunID
		e     *terminalEnv
		took  = make(chan struct{})
	)
	e = newTerminalEnv(t, func(cfg *Config) {
		cfg.Store = takeHookStore{Store: cfg.Store, took: func() {
			once.Do(func() {
				e.sup.setState("exited 0\n")
				e.sched.mu.Lock()
				entry := e.sched.runs[runID]
				e.sched.mu.Unlock()
				e.sched.setConversationError(entry, "the agent exited with code 0", false)
				close(took)
			})
		}}
	})
	runID = e.launchTerminal(t, "omp", true)
	e.agentExits(t, runID, "0")
	e.sleepRun(t, runID)
	run, err := e.db.GetRun(t.Context(), runID)
	if err != nil {
		t.Fatal(err)
	}
	_, send, _ := protectedRoom(t, e.testEnv, run)
	id := queuedSend(t, send, body)
	if err := e.sched.Resume(t.Context(), runID, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	select {
	case <-took:
	case <-time.After(waitTimeout):
		t.Fatal("the held message was never taken")
	}
	waitFor(t, "the message given back and held again", func() bool {
		m, err := e.db.GetRoomMessage(t.Context(), id)
		e.sched.parkedMu.Lock()
		defer e.sched.parkedMu.Unlock()
		held := e.sched.parked[runID]
		return err == nil && m.State == store.RoomMessageSent && m.AgentDelivery == store.AgentQueued &&
			held != nil && slices.ContainsFunc(held.prompts, func(p parkedPrompt) bool { return p.prompt.MessageID == id })
	})
	if got := e.typed(runID); slices.Contains(got, body) {
		t.Fatalf("typed %q into the terminal the agent left", got)
	}
}
