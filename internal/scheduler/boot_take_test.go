package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// bootCommandHolds reports whether the command run's new sandbox boots
// carries text.
func bootCommandHolds(t *testing.T, e *switchEnv, run domain.RunID, text string) bool {
	t.Helper()
	container := e.rt.byName(string(run))
	if container == nil {
		t.Fatal("Resume built no sandbox")
	}
	return slices.ContainsFunc(container.spec.Command, func(a string) bool { return strings.Contains(a, text) })
}

// heldFromTeammate is a terminal session with no sandbox, a teammate's
// message held for it, and then one of its owner's: the teammate's send and
// the owner's.
func heldFromTeammate(t *testing.T) (e *switchEnv, run domain.RunID, room *collab.Service, mate domain.MemberID, mates, owners string) {
	t.Helper()
	e, run = bootEnv(t)
	r, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	mate = addMember(t, e.testEnv, "Lin", domain.RoleCollaborator).ID
	room, send, _ := protectedRoomAs(t, e.testEnv, r, mate)
	mates = queuedSend(t, send, "from the teammate")
	_, ownerSend, _ := protectedRoomAs(t, e.testEnv, r, e.member.ID)
	owners = queuedSend(t, ownerSend, "from the owner")
	return e, run, room, mate, mates, owners
}

func resume(t *testing.T, e *switchEnv, run domain.RunID) {
	t.Helper()
	if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
}

// refusedFor waits for message id to read not sent with code.
func refusedFor(t *testing.T, e *testEnv, id, code string) {
	t.Helper()
	waitState(t, e, id, store.RoomMessageNotSent)
	if m, err := e.db.GetRoomMessage(t.Context(), id); err != nil || m.Failure == nil || m.Failure.Code != code || m.AgentDelivery != "" {
		t.Fatalf("the message is %+v, %v; want not sent with %s", m, err, code)
	}
}

func rodeTheCommand(t *testing.T, e *testEnv, id string) {
	t.Helper()
	waitCause(t, e, id, "", store.AgentDelivered)
	if m, err := e.db.GetRoomMessage(t.Context(), id); err != nil || m.State != store.RoomMessageSent {
		t.Fatalf("the message that rode the command is %+v, %v; want it sent", m, err)
	}
}

// The first held message goes on the command of a terminal session's new
// agent only once the take lets it through: a teammate's message, once the
// workspace lets only owners and admins steer others' sessions, reads not
// sent with the rule, and the owner's next message rides instead.
func TestTheStartCommandCarriesAMessageOnlyUnderTheSteerPolicyAtTheTake(t *testing.T) {
	t.Parallel()
	e, run, _, _, mates, owners := heldFromTeammate(t)
	restrictSteering(t, e.testEnv)
	resume(t, e, run)
	if bootCommandHolds(t, e, run, "from the teammate") || !bootCommandHolds(t, e, run, "from the owner") {
		t.Fatalf("the new sandbox boots %q; want the owner's message and not the teammate's", e.rt.byName(string(run)).spec.Command)
	}
	refusedFor(t, e.testEnv, mates, "steer_denied")
	rodeTheCommand(t, e.testEnv, owners)
}

// A sender made a viewer, or removed, before the resume does not have their
// message carried on the start command.
func TestTheStartCommandCarriesNoMessageOfASenderWhoMayNoLongerSteer(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		lose func(t *testing.T, e *switchEnv, mate domain.MemberID)
		code string
	}{
		"made a viewer": {func(t *testing.T, e *switchEnv, mate domain.MemberID) {
			if _, err := e.db.SetMemberRole(t.Context(), mate, domain.RoleViewer, ""); err != nil {
				t.Fatal(err)
			}
		}, "steer_denied"},
		"removed": {func(t *testing.T, e *switchEnv, mate domain.MemberID) {
			super := &domain.Member{DisplayName: "Root", PublicKey: testPublicKey(t), Color: "#911eb4", Role: domain.RoleSuperAdmin}
			if err := e.db.CreateMember(t.Context(), super); err != nil {
				t.Fatal(err)
			}
			if err := e.db.DeleteMember(t.Context(), mate, super.ID); err != nil {
				t.Fatal(err)
			}
		}, "access_revoked"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, run, _, mate, mates, owners := heldFromTeammate(t)
			tc.lose(t, e, mate)
			resume(t, e, run)
			if bootCommandHolds(t, e, run, "from the teammate") {
				t.Fatal("the new sandbox boots the message of a sender who may no longer steer the session")
			}
			refusedFor(t, e.testEnv, mates, tc.code)
			rodeTheCommand(t, e.testEnv, owners)
		})
	}
}

// Protecting the session before the resume cancels the teammate's held
// message, and the owner's rides the start command.
func TestTheStartCommandCarriesTheOwnersMessageThroughProtection(t *testing.T) {
	t.Parallel()
	e, run, room, _, mates, owners := heldFromTeammate(t)
	protect(t, e.testEnv, room, run)
	resume(t, e, run)
	if bootCommandHolds(t, e, run, "from the teammate") || !bootCommandHolds(t, e, run, "from the owner") {
		t.Fatalf("the new sandbox boots %q; want the owner's message alone", e.rt.byName(string(run)).spec.Command)
	}
	stillCancelled(t, e.testEnv, mates)
	rodeTheCommand(t, e.testEnv, owners)
}

// While the new sandbox starts, the message on its agent's command is taken
// for the agent: it cannot be taken back, protecting the session leaves it,
// and it rides.
func TestAMessageOnTheStartCommandIsTakenWhileTheSandboxStarts(t *testing.T) {
	t.Parallel()
	e, run, room, mate, mates, _ := heldFromTeammate(t)
	creating, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.rt.createHook = func() { once.Do(func() { close(creating); <-release }) }
	resumed := make(chan error, 1)
	go func() { resumed <- e.sched.Resume(t.Context(), run, e.member.ID) }()
	<-creating
	waitCause(t, e.testEnv, mates, "", store.AgentTaken)
	_, err := room.TakeBack(t.Context(), e.ws.ID, run, mates, mate)
	if !errors.Is(err, store.ErrConflict) {
		close(release)
		t.Fatalf("take back while the message is on the start command = %v; want it refused", err)
	}
	protect(t, e.testEnv, room, run)
	close(release)
	if err := <-resumed; err != nil {
		t.Fatalf("Resume: %v", err)
	}
	rodeTheCommand(t, e.testEnv, mates)
}

// A new sandbox that boots a login shell in the agent's place carries no
// message, so the first held one is not taken while it starts: it still
// waits for the sandbox and can be taken back.
func TestAStartWithNoAgentCommandTakesNoMessage(t *testing.T) {
	t.Parallel()
	e, run, room, mate, mates, _ := heldFromTeammate(t)
	if err := e.db.SetRunAgentSession(t.Context(), run, ""); err != nil {
		t.Fatal(err)
	}
	e.sched.mu.Lock()
	if entry := e.sched.runs[run]; entry != nil {
		entry.agentSessionID = ""
	}
	e.sched.mu.Unlock()
	creating, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.rt.createHook = func() { once.Do(func() { close(creating); <-release }) }
	resumed := make(chan error, 1)
	go func() { resumed <- e.sched.Resume(t.Context(), run, e.member.ID) }()
	<-creating
	m, err := e.db.GetRoomMessage(t.Context(), mates)
	if err != nil || m.AgentDelivery != store.AgentQueued || m.Cause != store.CauseSandbox {
		close(release)
		t.Fatalf("while a sandbox with no agent command starts the message is %+v, %v; want it queued for the sandbox", m, err)
	}
	if _, err := room.TakeBack(t.Context(), e.ws.ID, run, mates, mate); err != nil {
		close(release)
		t.Fatalf("take back while a sandbox with no agent command starts = %v", err)
	}
	close(release)
	if err := <-resumed; err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if bootCommandHolds(t, e, run, "from the owner") {
		t.Fatal("the login shell's command carries a message")
	}
}

// restartWithBoot stops the server while a held message is on the command of
// a resumed session's new agent, its row as take and confirm leave it and the
// session's record as intent says, and starts it again as the server does:
// the room before the scheduler's recovery. It returns the message as it
// reads after the restart, and what the session holds it for.
func restartWithBoot(t *testing.T, intent startIntent, confirm bool) (*store.RoomMessage, string) {
	t.Helper()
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
	m := &store.RoomMessage{WorkspaceID: ended.WorkspaceID, RunID: ended.ID, ActorID: e.member.ID, Kind: store.RoomMessageSteerRequest, Body: "run the tests again", IdempotencyKey: "boot"}
	if _, err := e.db.CreateClaimedRoomMessage(ctx, m); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.db.MarkRoomMessageWaiting(ctx, m.ID, time.Now(), store.CauseSandbox); err != nil || !ok {
		t.Fatalf("mark waiting = (%v, %v)", ok, err)
	}
	if taken, err := e.db.TakeRoomMessage(ctx, m.ID); err != nil || !taken {
		t.Fatalf("take = (%v, %v)", taken, err)
	}
	if confirm {
		if err := e.db.ConfirmRoomMessage(ctx, m.ID); err != nil {
			t.Fatal(err)
		}
	}
	intent.Boot = m.ID
	sc.Starting = &intent
	if err := e.sched.writeSidecar(sc); err != nil {
		t.Fatal(err)
	}
	s2 := e.newScheduler(t, e.rt, newFakePTY())
	t.Cleanup(func() { _ = s2.Close() })
	room, _ := roomSender(t, e, ended, func(cfg *collab.Config) {
		cfg.Inject, cfg.SteerQueued, cfg.Ready = s2.Inject, s2.SteerQueued, make(chan struct{})
		cfg.Reattached, cfg.Awaiting, cfg.TakeBackHeld = s2.Reattached, s2.Awaiting, s2.TakeBackHeld
	})
	t.Cleanup(func() { _ = room.Close() })
	if err := room.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s2.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := e.db.GetRoomMessage(ctx, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got, s2.Awaiting(ended.ID, m.ID)
}

// A server stop while a message is on the start command of a new agent
// leaves it as the server knows it: taken and not known to have reached the
// agent, before the agent's command started or while it started, it reads
// delivery uncertain and is not sent again; once its delivery was recorded
// it reads sent.
func TestAMessageOnTheStartCommandAcrossARestart(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		intent   startIntent
		confirm  bool
		state    store.RoomMessageState
		delivery store.AgentDelivery
	}{
		"before the sandbox starts": {startIntent{Step: protocol.SandboxStepStart}, false, store.RoomMessageUncertain, ""},
		"while the agent starts":    {startIntent{Step: protocol.SandboxStepConversation, Agent: true}, false, store.RoomMessageUncertain, store.AgentDelivered},
		"after it rode, confirmed":  {startIntent{Step: protocol.SandboxStepConversation, Agent: true}, true, store.RoomMessageSent, store.AgentDelivered},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, held := restartWithBoot(t, tc.intent, tc.confirm)
			if got.State != tc.state || got.AgentDelivery != tc.delivery || held != "" {
				t.Fatalf("after the restart the message is %s, %q, failure %+v, held for %q; want %s, %q, not held", got.State, got.AgentDelivery, got.Failure, held, tc.state, tc.delivery)
			}
			if tc.state == store.RoomMessageUncertain && (got.Failure == nil || got.Failure.Code != "write_uncertain") {
				t.Fatalf("the uncertain message has failure %+v; want write_uncertain", got.Failure)
			}
		})
	}
}

// startWithMessage is a terminal session with no sandbox and one message of
// its owner held for it, the session and the message.
func startWithMessage(t *testing.T) (*switchEnv, *domain.Run, string) {
	t.Helper()
	e, run := bootEnv(t)
	r, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	_, send, _ := protectedRoomAs(t, e.testEnv, r, e.member.ID)
	return e, r, queuedSend(t, send, "run the tests again")
}

// stopPoint is what a server stop leaves: the session's record on disk and
// the row of the message on the start command.
type stopPoint struct {
	sc  sidecar
	row *store.RoomMessage
	err error
}

// take reads both now.
func (p *stopPoint) take(e *switchEnv, run domain.RunID, id string) {
	if p.sc, p.err = e.sched.readSidecar(run); p.err == nil {
		p.row, p.err = e.db.GetRoomMessage(context.Background(), id)
	}
}

// stopAtWatch takes the stop point as the build starts watching the
// checkout, once the start was settled.
func stopAtWatch(e *switchEnv, run domain.RunID, id string) *stopPoint {
	p := &stopPoint{}
	var once sync.Once
	e.git.watchHook = func(domain.RunID) { once.Do(func() { p.take(e, run, id) }) }
	return p
}

// restartFrom stops the server as p left it and starts it again as the
// server does: the room, the scheduler's recovery, then the room's settling
// of what an earlier server left. It returns what the new server typed into
// terminals.
func restartFrom(t *testing.T, e *switchEnv, r *domain.Run, p *stopPoint) *fakePTY {
	t.Helper()
	if p.err != nil || p.row == nil {
		t.Fatalf("no stop point: %v", p.err)
	}
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.writeSidecar(p.sc); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", filepath.Join(filepath.Dir(e.cfg.StateDir), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	if _, err = raw.ExecContext(t.Context(), `UPDATE room_messages SET state = ?, agent_delivery = ?, cause = ?, failure = NULL WHERE id = ?`,
		p.row.State, p.row.AgentDelivery, p.row.Cause, p.row.ID); err != nil {
		t.Fatal(err)
	}
	pty := newFakePTY()
	s2 := e.newScheduler(t, e.rt, pty)
	t.Cleanup(func() { _ = s2.Close() })
	ready := make(chan struct{})
	room, _ := roomSender(t, e.testEnv, r, func(cfg *collab.Config) {
		cfg.Inject, cfg.SteerQueued, cfg.Ready, cfg.WorkerInterval = s2.Inject, s2.SteerQueued, ready, 10*time.Millisecond
		cfg.Reattached, cfg.Awaiting, cfg.TakeBackHeld = s2.Reattached, s2.Awaiting, s2.TakeBackHeld
	})
	t.Cleanup(func() { _ = room.Close() })
	if err = room.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err = s2.recoverRuns(t.Context()); err != nil {
		t.Fatal(err)
	}
	close(ready)
	return pty
}

// settled waits for message id to leave the state a give-back leaves it in
// before its cause is saved, and returns it.
func settled(t *testing.T, e *switchEnv, id string) *store.RoomMessage {
	t.Helper()
	var m *store.RoomMessage
	waitFor(t, "the message settled after the restart", func() bool {
		var err error
		if m, err = e.db.GetRoomMessage(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		return m.AgentDelivery != store.AgentQueued || m.Cause != ""
	})
	return m
}

// A server stop after the agent's command exited as it started, and gave the
// message on it back, leaves that message waiting: the session's record no
// longer names it as the message the start carried.
func TestAGivenBackStartMessageStaysWaitingAcrossARestart(t *testing.T) {
	t.Parallel()
	e, r, id := startWithMessage(t)
	e.sup.setState("exited 1\n")
	stop := stopAtWatch(e, r.ID, id)
	resume(t, e, r.ID)
	restartFrom(t, e, r, stop)
	if stop.row.Cause != store.CauseSandbox {
		t.Fatalf("at the stop the given-back message waits for %q; want the sandbox", stop.row.Cause)
	}
	waitCause(t, e.testEnv, id, store.CauseAgentNotRunning, store.AgentQueued)
}

// A server stop after the give-back of the message on the command of an
// agent that exited as it started, and before its row says why it waits,
// leaves it as before the start record stopped naming it, never not sent.
func TestAStopBeforeTheGivenBackMessageSaysWhyItWaits(t *testing.T) {
	t.Parallel()
	e, r, id := startWithMessage(t)
	e.sup.setState("exited 1\n")
	stop := &stopPoint{}
	var once sync.Once
	room := e.sched.holdChanged
	e.sched.UseHoldChanged(func(run domain.RunID, messages []string) error {
		if m, err := e.db.GetRoomMessage(context.Background(), id); err == nil && m.AgentDelivery == store.AgentQueued && m.Cause == "" {
			once.Do(func() { stop.take(e, r.ID, id) })
		}
		return room(run, messages)
	})
	resume(t, e, r.ID)
	restartFrom(t, e, r, stop)
	m := settled(t, e, id)
	if m.State != store.RoomMessageSent || m.AgentDelivery == store.AgentQueued && m.Cause == "" {
		t.Fatalf("after the restart the given-back message is %s, %q, cause %q, failure %+v; want it sent or waiting", m.State, m.AgentDelivery, m.Cause, m.Failure)
	}
}

// A give-back whose row could not be told why the message waits leaves the
// start record naming the message: a server stop then recovers it as before
// the record stopped naming a given-back message, never not sent.
func TestAGivenBackMessageWithNoSavedCauseStaysNamedAcrossARestart(t *testing.T) {
	t.Parallel()
	e, r, id := startWithMessage(t)
	e.sup.setState("exited 1\n")
	room := e.sched.holdChanged
	e.sched.UseHoldChanged(func(run domain.RunID, messages []string) error {
		if m, err := e.db.GetRoomMessage(context.Background(), id); err == nil && m.AgentDelivery == store.AgentQueued && m.Cause == "" {
			return errors.New("store: database is locked")
		}
		return room(run, messages)
	})
	stop := stopAtWatch(e, r.ID, id)
	resume(t, e, r.ID)
	restartFrom(t, e, r, stop)
	if m := settled(t, e, id); m.State != store.RoomMessageSent || m.AgentDelivery != store.AgentDelivered {
		t.Fatalf("after the restart the given-back message is %s, %q, cause %q, failure %+v; want it recorded as the agent's start took it", m.State, m.AgentDelivery, m.Cause, m.Failure)
	}
}

// A start whose agent's state cannot be read leaves the record of the
// message on the command as it was: a server stop then does not type it into
// the agent, which may have it, a second time.
func TestAnUnreadableStartKeepsTheMessageOnTheCommandAcrossARestart(t *testing.T) {
	t.Parallel()
	e, r, id := startWithMessage(t)
	e.rt.fakeRuntime.mu.Lock()
	e.rt.execHandler = func(cid runtime.ID, argv []string) (int, string, error) {
		if len(argv) == 6 && argv[3] == "cloudfield-started" {
			return 0, "", errors.New("docker: connection reset")
		}
		return e.sup.exec(cid, argv)
	}
	e.rt.fakeRuntime.mu.Unlock()
	stop := stopAtWatch(e, r.ID, id)
	resume(t, e, r.ID)
	pty := restartFrom(t, e, r, stop)
	if m := settled(t, e, id); m.State != store.RoomMessageSent || m.AgentDelivery != store.AgentDelivered {
		t.Fatalf("after the restart the message is %s, %q, cause %q; want it recorded as the agent's start took it", m.State, m.AgentDelivery, m.Cause)
	}
	for _, in := range pty.injected() {
		if strings.Contains(in.message, "run the tests again") {
			t.Fatalf("the new server typed %q into the agent", in.message)
		}
	}
}

// A start that fails gives the message on the command back, held in front
// as before, unless its sender may no longer steer the session: then it
// reads not sent with the rule.
func TestAFailedStartGivesTheMessageBackOnlyUnderTheSteerPolicy(t *testing.T) {
	t.Parallel()
	for name, tighten := range map[string]bool{"given back": false, "refused at the give-back": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, run, _, _, mates, owners := heldFromTeammate(t)
			var once sync.Once
			e.rt.createHook = func() {
				once.Do(func() {
					if tighten {
						restrictSteering(t, e.testEnv)
					}
					e.rt.fakeRuntime.mu.Lock()
					e.rt.createErr = errors.New("fake runtime: no room to create")
					e.rt.fakeRuntime.mu.Unlock()
				})
			}
			_ = e.sched.Resume(t.Context(), run, e.member.ID)
			waitFor(t, "the failed start", func() bool { return e.sched.Sandbox(run).State == protocol.SandboxNone })
			if tighten {
				refusedFor(t, e.testEnv, mates, "steer_denied")
			} else {
				waitCause(t, e.testEnv, mates, store.CauseSandbox, store.AgentQueued)
			}
			waitCause(t, e.testEnv, owners, store.CauseSandbox, store.AgentQueued)
		})
	}
}

// Every client reads a message sent from the moment it goes on the start
// command, and waiting for the sandbox again once a failed start gives it
// back: the room publishes the row in each of those states.
func TestAMessageOnTheStartCommandIsPublishedTakenAndGivenBack(t *testing.T) {
	t.Parallel()
	e, run := bootEnv(t)
	r, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	var (
		mu        sync.Mutex
		id        string
		published []string
	)
	record := func(ev events.Event) {
		p, ok := ev.Payload.(events.RoomMessagePayload)
		mu.Lock()
		defer mu.Unlock()
		if !ok || id == "" || p.MessageID != id {
			return
		}
		m, err := e.db.GetRoomMessage(context.Background(), id)
		if err != nil {
			t.Error(err)
			return
		}
		published = append(published, string(m.AgentDelivery)+"/"+m.Cause)
	}
	last := func() string {
		mu.Lock()
		defer mu.Unlock()
		if len(published) == 0 {
			return ""
		}
		return published[len(published)-1]
	}
	_, send, _ := protectedRoomAs(t, e.testEnv, r, e.member.ID, func(cfg *collab.Config) { cfg.Bus = gatedBus{Bus: e.bus, gate: record} })
	sent := queuedSend(t, send, "on the command")
	mu.Lock()
	id = sent
	mu.Unlock()
	creating, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.rt.createHook = func() {
		once.Do(func() {
			close(creating)
			<-release
			e.rt.fakeRuntime.mu.Lock()
			e.rt.createErr = errors.New("fake runtime: no room to create")
			e.rt.fakeRuntime.mu.Unlock()
		})
	}
	resumed := make(chan error, 1)
	go func() { resumed <- e.sched.Resume(t.Context(), run, e.member.ID) }()
	<-creating
	if got := last(); got != string(store.AgentTaken)+"/" {
		close(release)
		t.Fatalf("while the message is on the start command the last published row is %q; want it taken", got)
	}
	close(release)
	<-resumed
	want := string(store.AgentQueued) + "/" + store.CauseSandbox
	waitFor(t, "the given-back row published", func() bool { return last() == want })
}
