package scheduler

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// protectedRoom is run's room wired to the scheduler as the server wires
// it, the send of a teammate in control of run, who is neither its owner
// nor an admin, and the room message events published for run. opts change
// its configuration after that wiring.
func protectedRoom(t *testing.T, e *testEnv, run *domain.Run, opts ...func(*collab.Config)) (*collab.Service, func(string, bool) (collab.Result, error), events.Subscription) {
	t.Helper()
	return protectedRoomAs(t, e, run, addMember(t, e, "Lin", domain.RoleCollaborator).ID, opts...)
}

// addMember adds a member with role who reaches e's workspace, as its owner
// for an admin, and has e's member, run owner in these tests, reach it too.
func addMember(t *testing.T, e *testEnv, name string, role domain.Role) *domain.Member {
	t.Helper()
	m := &domain.Member{DisplayName: name, PublicKey: testPublicKey(t), Color: "#4363d8", Role: role}
	err := e.db.CreateMember(t.Context(), m)
	if err == nil && role == domain.RoleAdmin {
		_, err = e.db.SetWorkspaceOwner(t.Context(), e.ws.ID, m.ID, "")
	} else if err == nil {
		err = e.db.GrantWorkspace(t.Context(), e.ws.ID, m.ID, "")
	}
	if err == nil {
		err = e.db.GrantWorkspace(t.Context(), e.ws.ID, e.member.ID, "")
	}
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// roomSenderAs is a room for run, and sender's post of body under body as
// its idempotency key, made in control of run: sender takes control for the
// post and lets go of it after.
func roomSenderAs(t *testing.T, e *testEnv, run *domain.Run, sender domain.MemberID, opts ...func(*collab.Config)) (*collab.Service, func(body string, steer bool) (collab.Result, error)) {
	t.Helper()
	cfg := collab.Config{Store: e.db, Runs: storetest.Unscoped{DB: e.db}, Workspaces: e.db, Bus: e.bus, Control: control.New(control.Config{}), Inject: e.sched.Inject, SteerQueued: e.sched.SteerQueued}
	for _, opt := range opts {
		opt(&cfg)
	}
	room, err := collab.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return room, func(body string, steer bool) (collab.Result, error) {
		lease, _, err := cfg.Control.Acquire(string(run.ID), string(sender), "session", false)
		if err != nil {
			return collab.Result{}, err
		}
		defer func() { _ = cfg.Control.Release(string(run.ID), sender, lease.SessionID, lease.Generation) }()
		return room.Post(t.Context(), collab.MessageInput{
			WorkspaceID: e.ws.ID, RunID: run.ID, ActorID: sender, Kind: store.RoomMessageSteerRequest,
			Body: body, IdempotencyKey: body, ControllerSessionID: lease.SessionID, ControllerGeneration: lease.Generation, Steer: steer,
		})
	}
}

// protectedRoomAs is protectedRoom with sender, in control of run, sending.
func protectedRoomAs(t *testing.T, e *testEnv, run *domain.Run, sender domain.MemberID, opts ...func(*collab.Config)) (*collab.Service, func(string, bool) (collab.Result, error), events.Subscription) {
	t.Helper()
	sub, err := e.bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Run: run.ID, Types: []events.Type{events.TypeRoomMessage}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })
	room, send := roomSenderAs(t, e, run, sender, append([]func(*collab.Config){func(cfg *collab.Config) {
		cfg.Awaiting, cfg.TakeBackHeld, cfg.LetGo = e.sched.Awaiting, e.sched.TakeBackHeld, e.sched.LetGoMessages
	}}, opts...)...)
	e.sched.UseHoldChanged(room.HoldChanged)
	return room, send, sub
}

func protect(t *testing.T, e *testEnv, room *collab.Service, run domain.RunID) {
	t.Helper()
	if err := room.Protect(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("Protect: %v", err)
	}
}

// unprotect turns run's protection off as the store records it.
func unprotect(t *testing.T, e *testEnv, run domain.RunID) {
	t.Helper()
	if _, err := e.db.SetRunProtectedAndCancelQueuedSteerRequests(t.Context(), run, false, e.member.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// toldTheSender checks that message id reads cancelled, with the reason the
// session's protection gives, and that the room published it as cancelled:
// the event the dashboard reads the sender's row again on, and the CLI's
// timeline prints.
func toldTheSender(t *testing.T, e *testEnv, sub events.Subscription, id string) {
	t.Helper()
	const want = store.RoomMessageCancelled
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

func stillCancelled(t *testing.T, e *testEnv, id string) {
	t.Helper()
	if m, err := e.db.GetRoomMessage(t.Context(), id); err != nil || m.State != store.RoomMessageCancelled {
		t.Fatalf("the cancelled message is now %+v, %v", m, err)
	}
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

// awaySession is an Enhanced session whose sandbox is gone, so a message
// sent to it is held for its next sandbox.
func awaySession(t *testing.T) (*testEnv, *domain.Run) {
	t.Helper()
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
	return e, run
}

func nothingHeld(t *testing.T, e *testEnv, run domain.RunID) {
	t.Helper()
	e.sched.parkedMu.Lock()
	held := e.sched.parked[run]
	e.sched.parkedMu.Unlock()
	if held != nil {
		t.Fatalf("the session still holds %d prompts", len(held.prompts))
	}
}

func TestProtectCancelsAMessageWaitingForTheMemberInControl(t *testing.T) {
	t.Parallel()
	e, _, run := workingACP(t)
	mate := addMember(t, e, "Lin", domain.RoleCollaborator)
	room, _, sub := protectedRoomAs(t, e, run, mate.ID)
	r, err := room.Post(t.Context(), collab.MessageInput{
		WorkspaceID: e.ws.ID, RunID: run.ID, ActorID: mate.ID, Kind: store.RoomMessageSteerRequest,
		Body: "waits for approval", IdempotencyKey: "waits", ControllerSessionID: "an-earlier-session", ControllerGeneration: 1,
	})
	if err != nil || r.Message.State != store.RoomMessageQueued {
		t.Fatalf("post = %+v, %v; want it queued for the member in control", r.Message, err)
	}
	protect(t, e, room, run.ID)
	toldTheSender(t, e, sub, r.Message.ID)
}

func TestProtectCancelsAMessageQueuedBehindTheTurn(t *testing.T) {
	t.Parallel()
	const body = "behind the turn"
	e, _, run := workingACP(t)
	room, send, sub := protectedRoom(t, e, run)
	id := queuedSend(t, send, body)
	protect(t, e, room, run.ID)
	toldTheSender(t, e, sub, id)
	endTheTurn(t, e, run.ID)
	if n := sentTimes(t, e, run.ID, body); n != 0 {
		t.Fatalf("the agent got the cancelled message %d times", n)
	}
}

func TestProtectCancelsMessagesHeldWhileTheSandboxIsAway(t *testing.T) {
	t.Parallel()
	const body = "carry on"
	e, run := awaySession(t)
	room, send, sub := protectedRoom(t, e, run)
	id := queuedSend(t, send, body)
	protect(t, e, room, run.ID)
	toldTheSender(t, e, sub, id)
	if err := e.sched.WakeRun(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("WakeRun: %v", err)
	}
	nothingHeld(t, e, run.ID)
	if n := sentTimes(t, e, run.ID, body); n != 0 {
		t.Fatalf("the agent got the cancelled message %d times", n)
	}
}

// savedSession is a working Enhanced session on a VM whose memory guard
// saved it, with a message from send queued behind its turn.
func savedSession(t *testing.T, body string) (e *testEnv, mr *memoryRuntime, run *domain.Run, room *collab.Service, sub events.Subscription, id string) {
	t.Helper()
	e, mr = newMemoryEnv(t)
	cid := e.launchVM(t, mr, acpmock.PromptWait, 3<<30)
	run, err := e.db.GetRun(t.Context(), e.waitStoreStatus(t, e.runOf(t, cid), domain.RunRunning).ID)
	if err != nil {
		t.Fatal(err)
	}
	room, send, sub := protectedRoom(t, e, run)
	id = queuedSend(t, send, body)
	mr.setAvailable(3 << 30)
	e.guard(t)
	if !mr.isSaved(cid) {
		t.Fatal("the guard did not save the working VM")
	}
	return e, mr, run, room, sub, id
}

func TestProtectCancelsAMessageKeptWhileTheSessionIsSaved(t *testing.T) {
	t.Parallel()
	const body = "behind the saved turn"
	e, mr, run, room, sub, id := savedSession(t, body)
	protect(t, e, room, run.ID)
	toldTheSender(t, e, sub, id)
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

// heldWhileOpening sends a message to a session a launch is still opening,
// protects the session, runs between, then lets the open finish.
func heldWhileOpening(t *testing.T, between func(*testEnv, domain.RunID)) {
	t.Helper()
	e, rt := newACPEnv(t)
	launched, open := e.launchOpening(t, rt, "the task")
	run, err := e.db.GetRun(t.Context(), launched.ID)
	if err != nil {
		t.Fatal(err)
	}
	room, send, sub := protectedRoom(t, e, run)
	id := queuedSend(t, send, "while it opens")
	protect(t, e, room, run.ID)
	toldTheSender(t, e, sub, id)
	between(e, run.ID)
	open(nil)
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	waitFor(t, "the launch's open to end", func() bool { return !e.sched.acp.starting(run.ID) })
	var got []string
	for _, prompt := range rt.all()[0].wire.prompts(t) {
		got = append(got, textOf(prompt)[0])
	}
	if !slices.Equal(got, []string{"the task"}) {
		t.Fatalf("the agent got %q, want the task alone", got)
	}
	stillCancelled(t, e, id)
}

// A message held for the session a launch is still opening reads cancelled
// as soon as the session is protected, and is not sent once it opens.
func TestProtectCancelsAMessageHeldWhileTheLaunchOpens(t *testing.T) {
	t.Parallel()
	heldWhileOpening(t, func(*testEnv, domain.RunID) {})
}

// Unprotecting before the launch's open ends does not bring it back.
func TestAMessageHeldWhileTheLaunchOpensStaysCancelledAfterUnprotect(t *testing.T) {
	t.Parallel()
	heldWhileOpening(t, func(e *testEnv, run domain.RunID) { unprotect(t, e, run) })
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

// A message protection cancelled is not handed to the agent by a hand-over
// that held it from before, to the live session or after an open.
func TestAMessageHandedOverAfterProtectIsNotTaken(t *testing.T) {
	t.Parallel()
	const body = "on its way"
	e, rt, run := workingACP(t)
	room, send, _ := protectedRoom(t, e, run)
	id := queuedSend(t, send, body)
	protect(t, e, room, run.ID)
	endTheTurn(t, e, run.ID)
	prompt := domain.AgentPrompt{Text: body, MessageID: id}
	if _, err := e.sched.acp.prompt(t.Context(), e.sched.acp.session(run.ID), run, prompt, false, nil); !errors.Is(err, acphost.ErrNotTaken) {
		t.Fatalf("the hand-over = %v, want acphost.ErrNotTaken", err)
	}
	delivered := make(chan error, 1)
	e.sched.acp.deliverHeld(t.Context(), run, prompt, false, func(err error) { delivered <- err })
	if err := <-delivered; !errors.Is(err, acphost.ErrNotTaken) {
		t.Fatalf("the held message's hand-over = %v, want acphost.ErrNotTaken", err)
	}
	if n := agentsGot(rt, body); n != 0 {
		t.Fatalf("the agent got the message %d times", n)
	}
	stillCancelled(t, e, id)
}

// The session that takes up a saved one's queue, after a protection that
// came while setRun held it and an unprotect, sends none of it.
func TestASavedMessageTakenUpDuringProtectIsNeverDelivered(t *testing.T) {
	t.Parallel()
	const body = "taken up after the save"
	e, mr, run, room, sub, id := savedSession(t, body)
	// What the wake's setRun takes off the saved queue before protection.
	e.sched.acp.mu.Lock()
	taken := e.sched.acp.behind[run.ID]
	delete(e.sched.acp.behind, run.ID)
	e.sched.acp.mu.Unlock()
	if len(taken) != 1 {
		t.Fatalf("the save kept %d prompts, want the message", len(taken))
	}
	protect(t, e, room, run.ID)
	toldTheSender(t, e, sub, id)
	unprotect(t, e, run.ID)
	mr.setAvailable(wakeMemory)
	e.guard(t)
	woken := e.sched.acp.session(run.ID)
	if woken == nil || !woken.Requeue(taken) {
		t.Fatal("no woken session took up the queue")
	}
	if err := e.interrupt(t, run); err != nil {
		t.Fatalf("Interrupt of the woken turn: %v", err)
	}
	reachedAfter(t, e, mr.acpRuntime, run.ID)
	if n := agentsGot(mr.acpRuntime, body); n != 0 {
		t.Fatalf("the agent got the message %d times", n)
	}
	stillCancelled(t, e, id)
}

// reachedAfter sends run's agent a prompt of the server's and waits for the
// agent to get it, after every prompt queued before it.
func reachedAfter(t *testing.T, e *testEnv, rt *acpRuntime, run domain.RunID) {
	t.Helper()
	const after = "the server's prompt after"
	if _, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: after}, false, nil); err != nil {
		t.Fatalf("Inject: %v", err)
	}
	waitFor(t, "the later prompt to reach the agent", func() bool { return agentsGot(rt, after) == 1 })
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
		toldTheSender(t, e, sub, id)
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
	toldTheSender(t, e, sub, first)
	unprotect(t, e, run.ID)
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
	toldTheSender(t, e, sub, again)
}

// Whether a session takes a message is the store's protection alone:
// protection turned off behind the server's back lets the next one through.
func TestAMessageIsTakenOnceTheStoreSaysTheSessionIsNotProtected(t *testing.T) {
	t.Parallel()
	const body = "after the protection is gone"
	e, _, run := workingACP(t)
	room, send, _ := protectedRoom(t, e, run)
	protect(t, e, room, run.ID)
	// As a stale write of the run row, such as a failed resume's rollback,
	// stores it.
	if err := e.db.SetRunProtected(t.Context(), run.ID, false); err != nil {
		t.Fatal(err)
	}
	id := queuedSend(t, send, body)
	endTheTurn(t, e, run.ID)
	waitFor(t, "the message delivered", func() bool {
		m, err := e.db.GetRoomMessage(t.Context(), id)
		return err == nil && m.AgentDelivery == store.AgentDelivered
	})
	if n := sentTimes(t, e, run.ID, body); n != 1 {
		t.Fatalf("the agent got the message %d times, want once", n)
	}
}

// A message the agent refuses once the turn's end handed it over reads not
// sent, though it was recorded as handed over before the agent answered.
func TestARefusedMessageReadsNotSent(t *testing.T) {
	t.Parallel()
	e, _, run := workingACP(t)
	_, send, _ := protectedRoom(t, e, run)
	id := queuedSend(t, send, acpmock.PromptRefuse)
	// The refusal restarts the agent, so there may be no session to ask, as
	// endTheTurn does.
	if err := e.sched.ACPCancel(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	waitState(t, e, id, store.RoomMessageNotSent)
	if m, err := e.db.GetRoomMessage(t.Context(), id); err != nil || m.Failure == nil || m.Failure.Code != "agent_refused" {
		t.Fatalf("the refused message is %+v, %v; want not sent, as the agent refused it", m, err)
	}
}

func waitState(t *testing.T, e *testEnv, id string, want store.RoomMessageState) {
	t.Helper()
	waitFor(t, "message "+id+" "+string(want), func() bool {
		m, err := e.db.GetRoomMessage(t.Context(), id)
		return err == nil && m.State == want
	})
}
