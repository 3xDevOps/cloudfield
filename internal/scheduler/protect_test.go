package scheduler

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/collab"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// protectedRoom is run's room wired to the scheduler as the server wires
// it, its send, and the room message events published for run.
func protectedRoom(t *testing.T, e *testEnv, run *domain.Run) (*collab.Service, func(string, bool) (collab.Result, error), events.Subscription) {
	t.Helper()
	sub, err := e.bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Run: run.ID, Types: []events.Type{events.TypeRoomMessage}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })
	room, send := roomSender(t, e, run, func(cfg *collab.Config) {
		cfg.Awaiting, cfg.TakeBackHeld, cfg.Withhold = e.sched.Awaiting, e.sched.TakeBackHeld, e.sched.Withhold
	})
	e.sched.UseHoldChanged(room.HoldChanged)
	return room, send, sub
}

func protect(t *testing.T, e *testEnv, room *collab.Service, run domain.RunID) {
	t.Helper()
	if err := room.Protect(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("Protect: %v", err)
	}
}

// toldTheSender checks that message id reads want, with the reason the
// session's protection gives, and that the room published it as want: the
// event the dashboard reads the sender's row again on, and the CLI's
// timeline prints.
func toldTheSender(t *testing.T, e *testEnv, sub events.Subscription, id string, want store.RoomMessageState) {
	t.Helper()
	m, err := e.db.GetRoomMessage(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if m.State != want || m.Failure == nil || *m.Failure != store.ProtectedFailure {
		t.Fatalf("message %q is %q, agent %q, failure %+v; want %q with the protection's reason", m.Body, m.State, m.AgentDelivery, m.Failure, want)
	}
	deadline := time.After(waitTimeout)
	for {
		select {
		case ev := <-sub.Events():
			if p, ok := ev.Payload.(events.RoomMessagePayload); ok && p.MessageID == id && p.State == string(want) {
				return
			}
		case <-deadline:
			t.Fatalf("no room event says message %q is %q", m.Body, want)
		}
	}
}

func waitState(t *testing.T, e *testEnv, id string, want store.RoomMessageState) {
	t.Helper()
	waitFor(t, "message "+id+" "+string(want), func() bool {
		m, err := e.db.GetRoomMessage(t.Context(), id)
		return err == nil && m.State == want
	})
}

func queuedSend(t *testing.T, send func(string, bool) (collab.Result, error), body string) string {
	t.Helper()
	r, err := send(body, false)
	if err != nil || r.Message.State != store.RoomMessageSent || r.Message.AgentDelivery != store.AgentQueued {
		t.Fatalf("send %q = %+v, %v; want it queued for the agent", body, r.Message, err)
	}
	return r.Message.ID
}

func workingACP(t *testing.T) (*testEnv, *acpRuntime, *domain.Run) {
	t.Helper()
	e, rt := newACPEnv(t)
	run := e.launchACP(t, acpmock.PromptWait)
	e.waitAgentWorking(t, run.ID)
	return e, rt, run
}

// endTheTurn cancels run's running turn and waits for its end, after which
// no prompt waits behind it.
func endTheTurn(t *testing.T, e *testEnv, run domain.RunID) {
	t.Helper()
	if err := e.sched.ACPCancel(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run, "the cancelled turn", turnEnded("cancelled", 1))
	if st := e.sched.acp.session(run).State(); st.Queued != 0 {
		t.Fatalf("%d prompts still wait behind the ended turn", st.Queued)
	}
}

func TestProtectCancelsAMessageWaitingForTheMemberInControl(t *testing.T) {
	t.Parallel()
	e, _, run := workingACP(t)
	room, _, sub := protectedRoom(t, e, run)
	r, err := room.Post(t.Context(), collab.MessageInput{
		WorkspaceID: e.ws.ID, RunID: run.ID, ActorID: e.member.ID, Kind: store.RoomMessageSteerRequest,
		Body: "waits for approval", IdempotencyKey: "waits", ControllerSessionID: "an-earlier-session", ControllerGeneration: 1,
	})
	if err != nil || r.Message.State != store.RoomMessageQueued {
		t.Fatalf("post = %+v, %v; want it queued for the member in control", r.Message, err)
	}
	protect(t, e, room, run.ID)
	toldTheSender(t, e, sub, r.Message.ID, store.RoomMessageCancelled)
}

func TestProtectCancelsAMessageQueuedBehindTheTurn(t *testing.T) {
	t.Parallel()
	const body = "behind the turn"
	e, _, run := workingACP(t)
	room, send, sub := protectedRoom(t, e, run)
	id := queuedSend(t, send, body)
	protect(t, e, room, run.ID)
	toldTheSender(t, e, sub, id, store.RoomMessageCancelled)
	endTheTurn(t, e, run.ID)
	if n := sentTimes(t, e, run.ID, body); n != 0 {
		t.Fatalf("the agent got the cancelled message %d times", n)
	}
}

func TestProtectCancelsMessagesHeldWhileTheSandboxIsAway(t *testing.T) {
	t.Parallel()
	const body = "carry on"
	e, _ := newACPEnv(t, hostMemoryAvailable(16<<30))
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	waitFor(t, "the ended session's sandbox removed", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run.ID] == nil && e.rt.byName(string(run.ID)) == nil
	})
	failedStart(t, e, run.ID)
	forgetStartError(t, e.sched, run.ID)
	room, send, sub := protectedRoom(t, e, run)
	id := queuedSend(t, send, body)
	protect(t, e, room, run.ID)
	toldTheSender(t, e, sub, id, store.RoomMessageCancelled)
	if err := e.sched.WakeRun(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("WakeRun: %v", err)
	}
	e.sched.parkedMu.Lock()
	held := e.sched.parked[run.ID]
	e.sched.parkedMu.Unlock()
	if held != nil {
		t.Fatalf("the session still holds %d prompts", len(held.prompts))
	}
	if n := sentTimes(t, e, run.ID, body); n != 0 {
		t.Fatalf("the agent got the cancelled message %d times", n)
	}
}

func TestProtectCancelsAMessageKeptWhileTheSessionIsSaved(t *testing.T) {
	t.Parallel()
	const body = "behind the saved turn"
	e, mr := newMemoryEnv(t)
	cid := e.launchVM(t, mr, acpmock.PromptWait, 3<<30)
	run, err := e.db.GetRun(t.Context(), e.waitStoreStatus(t, e.runOf(t, cid), domain.RunRunning).ID)
	if err != nil {
		t.Fatal(err)
	}
	room, send, sub := protectedRoom(t, e, run)
	id := queuedSend(t, send, body)
	mr.setAvailable(3 << 30)
	e.guard(t)
	if !mr.isSaved(cid) {
		t.Fatal("the guard did not save the working VM")
	}
	protect(t, e, room, run.ID)
	toldTheSender(t, e, sub, id, store.RoomMessageCancelled)
	mr.setAvailable(wakeMemory)
	e.guard(t)
	if woken := e.sched.acp.session(run.ID); woken == nil || woken.State().Queued != 0 {
		t.Fatal("the woken session holds a prompt behind its turn")
	}
	if err := e.interrupt(t, run); err != nil {
		t.Fatalf("Interrupt of the woken turn: %v", err)
	}
	if n := agentsGot(mr.acpRuntime, body); n != 0 {
		t.Fatalf("the agent got the cancelled message %d times", n)
	}
}

// A message held for the session a launch is still opening is not sent
// once that session opens.
func TestProtectSettlesAMessageHeldWhileTheLaunchOpens(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	launched, open := e.launchOpening(t, rt, "the task")
	run, err := e.db.GetRun(t.Context(), launched.ID)
	if err != nil {
		t.Fatal(err)
	}
	room, send, sub := protectedRoom(t, e, run)
	id := queuedSend(t, send, "while it opens")
	protect(t, e, room, run.ID)
	open(nil)
	waitState(t, e, id, store.RoomMessageNotSent)
	toldTheSender(t, e, sub, id, store.RoomMessageNotSent)
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	var got []string
	for _, prompt := range rt.all()[0].wire.prompts(t) {
		got = append(got, textOf(prompt)[0])
	}
	if !slices.Equal(got, []string{"the task"}) {
		t.Fatalf("the agent got %q, want the task alone", got)
	}
}

// The turn's end takes the message before protection: it stays delivered.
func TestMessageTakenBeforeProtectStaysDelivered(t *testing.T) {
	t.Parallel()
	const body = "taken first"
	e, _, run := workingACP(t)
	room, send, _ := protectedRoom(t, e, run)
	id := queuedSend(t, send, body)
	endTheTurn(t, e, run.ID)
	waitFor(t, "the message delivered", func() bool {
		m, err := e.db.GetRoomMessage(t.Context(), id)
		return err == nil && m.AgentDelivery == store.AgentDelivered
	})
	protect(t, e, room, run.ID)
	if m, err := e.db.GetRoomMessage(t.Context(), id); err != nil || m.State != store.RoomMessageSent || m.AgentDelivery != store.AgentDelivered {
		t.Fatalf("after protection the delivered message is %+v, %v; want it still delivered", m, err)
	}
	if n := sentTimes(t, e, run.ID, body); n != 1 {
		t.Fatalf("the agent got the message %d times, want once", n)
	}
}

// A message on its way to the agent as the session is protected, as one
// the hold handed over just before, reaches no agent.
func TestProtectWithholdsAMessageHandedOverDuringProtection(t *testing.T) {
	t.Parallel()
	const body = "on its way"
	e, rt, run := workingACP(t)
	room, _, _ := protectedRoom(t, e, run)
	protect(t, e, room, run.ID)
	_, err := e.sched.acp.prompt(t.Context(), e.sched.acp.session(run.ID), run, domain.AgentPrompt{Text: body, MessageID: "room-on-its-way"}, false, nil)
	if !errors.Is(err, acphost.ErrWithheld) {
		t.Fatalf("the hand-over = %v, want acphost.ErrWithheld", err)
	}
	delivered := make(chan error, 1)
	e.sched.acp.deliverHeld(t.Context(), run, domain.AgentPrompt{Text: body, MessageID: "room-held"}, false, func(err error) { delivered <- err })
	if err := <-delivered; !errors.Is(err, acphost.ErrWithheld) {
		t.Fatalf("the held message's hand-over = %v, want acphost.ErrWithheld", err)
	}
	if n := agentsGot(rt, body); n != 0 {
		t.Fatalf("the agent got the message %d times", n)
	}
}

// The session that takes up a saved one's queue after protection drops
// the people's messages in it: each reads not sent, with why.
func TestProtectWithholdsMessagesTheWokenSessionTakesUp(t *testing.T) {
	t.Parallel()
	const body = "taken up after the save"
	e, mr := newMemoryEnv(t)
	cid := e.launchVM(t, mr, acpmock.PromptWait, 3<<30)
	run, err := e.db.GetRun(t.Context(), e.waitStoreStatus(t, e.runOf(t, cid), domain.RunRunning).ID)
	if err != nil {
		t.Fatal(err)
	}
	room, send, sub := protectedRoom(t, e, run)
	id := queuedSend(t, send, body)
	mr.setAvailable(3 << 30)
	e.guard(t)
	if !mr.isSaved(cid) {
		t.Fatal("the guard did not save the working VM")
	}
	// What the wake's setRun takes off the saved queue before protection.
	e.sched.acp.mu.Lock()
	taken := e.sched.acp.behind[run.ID]
	delete(e.sched.acp.behind, run.ID)
	e.sched.acp.mu.Unlock()
	if len(taken) != 1 {
		t.Fatalf("the save kept %d prompts, want the message", len(taken))
	}
	protect(t, e, room, run.ID)
	mr.setAvailable(wakeMemory)
	e.guard(t)
	woken := e.sched.acp.session(run.ID)
	if woken == nil || !woken.Requeue(taken) {
		t.Fatal("no woken session took up the queue")
	}
	waitState(t, e, id, store.RoomMessageNotSent)
	toldTheSender(t, e, sub, id, store.RoomMessageNotSent)
	if err := e.interrupt(t, run); err != nil {
		t.Fatalf("Interrupt of the woken turn: %v", err)
	}
	if n := agentsGot(mr.acpRuntime, body); n != 0 {
		t.Fatalf("the agent got the message %d times", n)
	}
}

// A message held for a terminal session's sandbox rides no boot command
// once the session is protected, before the resume took it out of the
// hold or after.
func TestBootCommandCarriesNoMessageAfterProtect(t *testing.T) {
	t.Parallel()
	t.Run("held at the protection", func(t *testing.T) {
		t.Parallel()
		e, runID := bootEnv(t)
		run, err := e.db.GetRun(t.Context(), runID)
		if err != nil {
			t.Fatal(err)
		}
		room, send, sub := protectedRoom(t, e.testEnv, run)
		id := queuedSend(t, send, "run the tests again")
		protect(t, e.testEnv, room, runID)
		toldTheSender(t, e.testEnv, sub, id, store.RoomMessageCancelled)
		if err := e.sched.Resume(t.Context(), runID, e.member.ID); err != nil {
			t.Fatalf("Resume: %v", err)
		}
		container := e.rt.byName(string(runID))
		if container == nil {
			t.Fatal("Resume built no sandbox")
		}
		if slices.ContainsFunc(container.spec.Command, func(a string) bool { return strings.Contains(a, "run the tests again") }) {
			t.Fatalf("the new sandbox boots %q, with the cancelled message", container.spec.Command)
		}
	})
	t.Run("taken out of the hold first", func(t *testing.T) {
		t.Parallel()
		e, runID := bootEnv(t)
		run, err := e.db.GetRun(t.Context(), runID)
		if err != nil {
			t.Fatal(err)
		}
		room, send, sub := protectedRoom(t, e.testEnv, run)
		id := queuedSend(t, send, "run the tests again")
		message, _, settle := e.sched.bootPrompt(runID)
		if message != id {
			t.Fatalf("the boot took %q, want the message", message)
		}
		protect(t, e.testEnv, room, runID)
		settle(false)
		waitState(t, e.testEnv, id, store.RoomMessageNotSent)
		toldTheSender(t, e.testEnv, sub, id, store.RoomMessageNotSent)
		e.sched.parkedMu.Lock()
		held := e.sched.parked[runID]
		e.sched.parkedMu.Unlock()
		if held != nil {
			t.Fatalf("the session holds %d prompts again", len(held.prompts))
		}
	})
}

// Deliver now and protection share the session's control admission, so
// one comes first: before protection the message reaches the turn, after it
// nothing is sent and the message reads cancelled.
func TestDeliverNowAfterProtectSendsNothing(t *testing.T) {
	t.Parallel()
	t.Run("deliver now first", func(t *testing.T) {
		t.Parallel()
		const body = "now, then protect"
		e, _, run := workingACP(t)
		room, send, _ := protectedRoom(t, e, run)
		id := queuedSend(t, send, body)
		if r, err := send(body, true); err != nil || r.Outcome != acphost.OutcomeInjected {
			t.Fatalf("deliver now = %+v, %v; want it injected", r, err)
		}
		protect(t, e, room, run.ID)
		if m, err := e.db.GetRoomMessage(t.Context(), id); err != nil || m.State != store.RoomMessageSent || m.AgentDelivery != store.AgentDelivered {
			t.Fatalf("the injected message is %+v, %v; want it delivered", m, err)
		}
	})
	t.Run("protect first", func(t *testing.T) {
		t.Parallel()
		const body = "protect, then now"
		e, _, run := workingACP(t)
		room, send, sub := protectedRoom(t, e, run)
		id := queuedSend(t, send, body)
		protect(t, e, room, run.ID)
		r, err := send(body, true)
		if err != nil || r.Outcome != "" || r.Message.State != store.RoomMessageCancelled {
			t.Fatalf("deliver now = %+v, %v; want nothing sent and the cancelled row", r, err)
		}
		toldTheSender(t, e, sub, id, store.RoomMessageCancelled)
		if n := sentTimes(t, e, run.ID, body); n != 0 {
			t.Fatalf("the agent got the message %d times", n)
		}
	})
}

// Unprotecting lets later messages reach the agent, and protecting again
// cancels those still queued.
func TestUnprotectLetsLaterMessagesThroughUntilProtectedAgain(t *testing.T) {
	t.Parallel()
	e, _, run := workingACP(t)
	room, send, sub := protectedRoom(t, e, run)
	first := queuedSend(t, send, "first protection")
	protect(t, e, room, run.ID)
	toldTheSender(t, e, sub, first, store.RoomMessageCancelled)
	if _, err := e.db.SetRunProtectedAndCancelQueuedSteerRequests(t.Context(), run.ID, false, e.member.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	e.sched.Unwithhold(run.ID)
	through := queuedSend(t, send, acpmock.PromptThink)
	again := queuedSend(t, send, "second protection")
	e.sched.acp.mu.Lock()
	sess := e.sched.acp.runs[run.ID].session
	e.sched.acp.mu.Unlock()
	// The message sent after unprotecting starts the next turn, which runs
	// until cancelled; the second waits behind it.
	if err := e.sched.ACPCancel(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the message after unprotect delivered", func() bool {
		m, err := e.db.GetRoomMessage(t.Context(), through)
		return err == nil && m.AgentDelivery == store.AgentDelivered
	})
	if sess.State().Queued != 1 {
		t.Fatalf("%d prompts wait behind the new turn, want the second message", sess.State().Queued)
	}
	protect(t, e, room, run.ID)
	toldTheSender(t, e, sub, again, store.RoomMessageCancelled)
}
