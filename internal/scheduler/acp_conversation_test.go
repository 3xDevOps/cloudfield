package scheduler

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/acpkeeper"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// newLosingEnv is newACPEnv whose agents fail to restore any conversation
// while lose is set, as an agent that no longer has it does.
func newLosingEnv(t *testing.T, opts ...func(*Config)) (e *testEnv, rt *acpRuntime, lose *atomic.Bool) {
	t.Helper()
	e, rt = newACPEnv(t, opts...)
	rt.fixture.LoseSessions, rt.fixture.RefuseNext = new(atomic.Bool), new(atomic.Int32)
	return e, rt, rt.fixture.LoseSessions
}

// launchTalked launches an Enhanced session whose task's turn has ended and
// returns it with the conversation it records.
func (e *testEnv) launchTalked(t *testing.T) (run domain.RunID, conversation string) {
	t.Helper()
	launched := e.launchACP(t, "say pong")
	waitItems(t, e.sched, launched.ID, "the task's turn", turnEnded("end_turn", 1))
	return launched.ID, e.sched.acp.session(launched.ID).SessionID()
}

// wrote records text as a message e's member sent run's agent at when, and
// returns its id.
func (e *testEnv) wrote(t *testing.T, run domain.RunID, text string, when time.Time) string {
	t.Helper()
	m := &store.RoomMessage{WorkspaceID: e.ws.ID, RunID: run, ActorID: e.member.ID, Kind: store.RoomMessageSteerRequest, Body: text, IdempotencyKey: text, CreatedAt: when}
	if _, err := e.db.CreateClaimedRoomMessage(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	if err := e.db.TransitionRoomMessage(t.Context(), m.ID, store.RoomMessageSent, &when, nil); err != nil {
		t.Fatal(err)
	}
	return m.ID
}

// sending records text as a message e's member sends run's agent now,
// waiting for the agent as the room records it before the hand-over, and
// returns its id.
func (e *testEnv) sending(t *testing.T, run domain.RunID, text string) string {
	t.Helper()
	m := &store.RoomMessage{WorkspaceID: e.ws.ID, RunID: run, ActorID: e.member.ID, Kind: store.RoomMessageSteerRequest, Body: text, IdempotencyKey: text}
	if _, err := e.db.CreateClaimedRoomMessage(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.db.MarkRoomMessageWaiting(t.Context(), m.ID, time.Now(), ""); err != nil || !ok {
		t.Fatalf("mark waiting = (%v, %v)", ok, err)
	}
	return m.ID
}

// sandboxOf names run's container and the process it runs, which a rebuild
// or a restart replaces.
func (e *testEnv) sandboxOf(t *testing.T, run domain.RunID) (runtime.ID, chan struct{}) {
	t.Helper()
	c := e.container(t, run)
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.id, c.done
}

// startedAnew counts the agents asked for a new conversation.
func startedAnew(rt *acpRuntime) int {
	n := 0
	for _, exec := range rt.all() {
		if slices.Contains(exec.agent.Methods(), acp.AgentMethodSessionNew) {
			n++
		}
	}
	return n
}

// waitsForAPerson fails unless run's sandbox is up with no conversation
// open, the conversation it recorded untouched and the agent's own error on
// its record, in s.
func waitsForAPerson(t *testing.T, e *testEnv, rt *acpRuntime, s *Scheduler, run domain.RunID, conversation string) {
	t.Helper()
	waitFor(t, "the agent's error on the session's record", func() bool {
		row, err := e.db.GetRun(t.Context(), run)
		return err == nil && row.Status == domain.RunNeedsAttention && strings.HasPrefix(row.Reason, acpFailedReason) &&
			strings.Contains(s.Sleep(run).ConversationError, "restore conversation "+conversation)
	})
	state := s.Sleep(run)
	if state.AsleepSince != nil || !strings.Contains(state.ConversationError, "Session not found") {
		t.Fatalf("the session is %+v, want awake with the agent's own error", state)
	}
	if c := containerState(e.container(t, run)); c != "running" || s.acp.session(run) != nil {
		t.Fatalf("the sandbox is %s and a conversation is open: %t, want it running with none", c, s.acp.session(run) != nil)
	}
	row, err := e.db.GetRun(t.Context(), run)
	if err != nil || row.HarnessSessionID != conversation {
		t.Fatalf("the session records conversation %q, %v, want %s untouched", row.HarnessSessionID, err, conversation)
	}
	sc, err := s.readSidecar(run)
	if err != nil || sc.AgentSessionID != conversation || sc.ConversationError != state.ConversationError {
		t.Fatalf("the sidecar holds conversation %q with error %q, %v, want %s with %q", sc.AgentSessionID, sc.ConversationError, err, conversation, state.ConversationError)
	}
	if n := startedAnew(rt); n != 1 {
		t.Fatalf("%d agents were asked for a new conversation, want the launch's alone", n)
	}
	page, err := s.ACPHistory(run, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range page.Items {
		if it.Notice != nil && strings.Contains(it.Notice.Description, "and restored its") {
			t.Fatalf("the notice %q says the conversation was restored", it.Notice.Description)
		}
	}
	if !noticed("Conversation not restored", "restore conversation "+conversation)(page.Items) || noticeTitled("Enhanced agent failed")(page.Items) {
		t.Fatal("the transcript does not name the failed restore Conversation not restored alone")
	}
}

func TestAFailedRestoreKeepsTheRecordedConversation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		opts []func(*Config)
		// reopen makes the server open the session's conversation again and
		// returns the scheduler that holds the session then.
		reopen func(t *testing.T, e *testEnv, rt *acpRuntime, run domain.RunID) *Scheduler
	}{
		{"a lost session", nil, func(t *testing.T, e *testEnv, _ *acpRuntime, run domain.RunID) *Scheduler {
			if err := e.sched.WakeEnhanced(t.Context(), run, acpmock.PromptLoseSession); !errors.Is(err, domain.ErrPromptRefused) {
				t.Fatalf("a prompt to an agent that lost its session: %v, want domain.ErrPromptRefused", err)
			}
			return e.sched
		}},
		{"a sign-in restart", nil, func(t *testing.T, e *testEnv, rt *acpRuntime, run domain.RunID) *Scheduler {
			rt.fixture.RefuseNext.Store(1)
			if _, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "say pong"}, false, nil); err == nil {
				t.Fatal("a prompt the agent refused for want of a sign-in was sent")
			}
			return e.sched
		}},
		{"a killed agent", []func(*Config){hostMemoryAvailable(16 << 30)}, func(t *testing.T, e *testEnv, rt *acpRuntime, _ domain.RunID) *Scheduler {
			killAgent(t, rt.all()[0])
			return e.sched
		}},
		{"a keeper take-over", nil, func(t *testing.T, e *testEnv, rt *acpRuntime, run domain.RunID) *Scheduler {
			sc, err := e.sched.readSidecar(run)
			if err != nil || sc.AgentKeeper == nil {
				t.Fatalf("sidecar keeper %+v, %v", sc.AgentKeeper, err)
			}
			rt.mu.Lock()
			k := rt.keepers[sc.AgentKeeper.Socket]
			rt.mu.Unlock()
			host, conn := net.Pipe()
			t.Cleanup(func() { _ = host.Close() })
			go k.ServeConn(conn)
			if _, err := acpkeeper.Attach(t.Context(), host, acpkeeper.Hello{Gen: sc.AgentKeeper.Gen + 1, Token: sc.AgentKeeper.Token}); err != nil {
				t.Fatal(err)
			}
			return e.sched
		}},
		{"a server restart", nil, func(t *testing.T, e *testEnv, rt *acpRuntime, _ domain.RunID) *Scheduler {
			return e.restartAfter(t, func() { rt.dropAdapters(t) })
		}},
		{"a cold wake", []func(*Config){func(cfg *Config) { cfg.RunSleepAfter, cfg.sleepAnyAgent = time.Nanosecond, true }}, func(t *testing.T, e *testEnv, _ *acpRuntime, run domain.RunID) *Scheduler {
			e.sleepRun(t, run)
			if err := e.sched.WakeRun(t.Context(), run, e.member.ID); err != nil {
				t.Fatalf("the wake: %v, want the sandbox awake with its conversation waiting", err)
			}
			return e.sched
		}},
		{"an un-pause", nil, func(t *testing.T, e *testEnv, rt *acpRuntime, run domain.RunID) *Scheduler {
			if err := e.sched.Pause(t.Context(), run, e.member.ID); err != nil {
				t.Fatal(err)
			}
			next := e.restartAfter(t, func() { rt.dropAdapters(t) })
			if err := next.Resume(t.Context(), run, e.member.ID); err != nil {
				t.Fatal(err)
			}
			return next
		}},
		{"a relaunch", nil, func(t *testing.T, e *testEnv, _ *acpRuntime, run domain.RunID) *Scheduler {
			if err := e.sched.CloseRun(t.Context(), run, e.member.ID, domain.RunMerged); err != nil {
				t.Fatal(err)
			}
			if _, err := e.sched.Relaunch(t.Context(), run, e.member.ID); err != nil {
				t.Fatalf("the relaunch: %v, want the sandbox up with its conversation waiting", err)
			}
			return e.sched
		}},
		// A session launched Standard and switched to Enhanced closes with
		// its sandbox frozen, not stopped.
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, rt, lose := newLosingEnv(t, tc.opts...)
			run, conversation := e.launchTalked(t)
			sub := e.subscribe(t)
			lose.Store(true)
			s := tc.reopen(t, e, rt, run)
			waitsForAPerson(t, e, rt, s, run, conversation)
			for deadline := time.After(waitTimeout); ; {
				select {
				case ev := <-sub.Events():
					if p, ok := ev.Payload.(events.RunSleepPayload); ok && ev.RunID == run && p.AsleepSince == nil && strings.Contains(p.ConversationError, "restore conversation "+conversation) {
						return
					}
				case <-deadline:
					t.Fatal("no sleep event said the session is awake with the agent's error")
				}
			}
		})
	}
}

// The agent whose restore fails held no conversation, so the session's status
// goes from the turn it was in to the failure with no idle state between.
func TestAFailedRestoreReportsNoTurnState(t *testing.T) {
	t.Parallel()
	e, rt, lose := newLosingEnv(t)
	run := e.launchACP(t, acpmock.PromptWait).ID
	e.waitAgentWorking(t, run)
	conversation := e.sched.acp.session(run).SessionID()
	lose.Store(true)
	sub := e.subscribe(t)
	s := e.restartAfter(t, func() { rt.dropAdapters(t) })
	trail := e.statusTrail(t, sub, run, func(trail []events.RunStatusPayload) bool {
		return len(trail) > 0 && strings.Contains(trail[len(trail)-1].Reason, "restore conversation "+conversation)
	})
	if len(trail) != 1 {
		t.Fatalf("the session's status went through %+v, want the failed restore alone", trail)
	}
	waitsForAPerson(t, e, rt, s, run, conversation)
}

// A Background session has no person to ask, so one whose agent does not
// restore its conversation ends with the agent's own error. Its task is not
// run again in a new conversation.
func TestABackgroundSessionWhoseRestoreFailsEndsWithTheAgentsError(t *testing.T) {
	t.Parallel()
	e, rt := newBackgroundEnv(t, enhancedAgent, true)
	lose := new(atomic.Bool)
	rt.fixture.LoseSessions = lose
	run := e.launchBackground(t, enhancedAgent, acpmock.PromptWait)
	waitFor(t, "the task's turn", func() bool {
		sess := e.sched.acp.session(run.ID)
		return sess != nil && sess.State().TurnInFlight
	})
	conversation := e.sched.acp.session(run.ID).SessionID()
	lose.Store(true)
	s := e.restartAfter(t, func() { rt.dropAdapters(t) })
	got := e.waitStoreStatus(t, run.ID, domain.RunFailed)
	if !strings.Contains(got.Reason, "restore conversation "+conversation) {
		t.Fatalf("the session failed with %q, want the failed restore of conversation %s", got.Reason, conversation)
	}
	waitItems(t, s, run.ID, "the agent's own error in the transcript", noticed("Conversation not restored", "Session not found"))
	if n := startedAnew(rt); n != 1 || got.HarnessSessionID != conversation {
		t.Fatalf("%d agents were asked for a new conversation and the session records %q, want the launch's alone and %s", n, got.HarnessSessionID, conversation)
	}
}

// A switch of subscription replaces the sandbox, never the conversation: the
// agent on the new login restores the one the session records, and one that
// had ended its turn is sent nothing. A restore it refuses leaves the
// session on the new login with its conversation waiting for a person.
func TestASubscriptionSwitchBetweenTurnsKeepsTheConversation(t *testing.T) {
	t.Parallel()
	for _, lost := range []bool{false, true} {
		t.Run(map[bool]string{false: "restored", true: "not restored"}[lost], func(t *testing.T) {
			t.Parallel()
			e, rt, _, _, second := newLoginMoveEnv(t, enhancedClaude)
			lose := new(atomic.Bool)
			rt.fixture.LoseSessions = lose
			ctx := t.Context()
			run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP)
			if err != nil {
				t.Fatal(err)
			}
			waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
			// The session's record says so too: a switch asks an agent it
			// finds working to continue.
			e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
			conversation := e.sched.acp.session(run.ID).SessionID()
			rt.fixture.SessionNew = json.RawMessage(`{"sessionId":"second"}`)
			lose.Store(lost)
			err = e.sched.SwitchSubscription(ctx, run.ID, e.member.ID, second, admitNow)
			if lost {
				if err == nil || !strings.Contains(err.Error(), "Session not found") {
					t.Fatalf("the switch: %v, want the agent's own error", err)
				}
				waitsForAPerson(t, e.testEnv, rt, e.sched, run.ID, conversation)
				lose.Store(false)
				if _, err = e.sched.OpenConversation(ctx, run.ID, e.member.ID, false); err != nil {
					t.Fatalf("the retry on the new login: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the conversation on the new login", func() bool {
				return e.sched.acp.session(run.ID) != nil && e.sched.IdleEnhanced(run.ID)
			})
			row, err := e.db.GetRun(ctx, run.ID)
			if err != nil || row.Account() != second || row.HarnessSessionID != conversation || startedAnew(rt) != 1 {
				t.Fatalf("the session is on %s with conversation %q, %v, and %d agents were asked for a new one, want %s with %s and the launch's alone",
					row.Account(), row.HarnessSessionID, err, startedAnew(rt), second, conversation)
			}
			for _, agent := range rt.all()[1:] {
				if sent := sentPrompts(t, agent); len(sent) != 0 {
					t.Fatalf("the agent that had ended its turn was prompted %q after the switch", sent)
				}
			}
		})
	}
}

// A move to another login stops the agent and restores the same
// conversation, so a message that waited for it is still owed to it.
func TestAMessageHeldForTheConversationOutlivesAMoveToAnotherLogin(t *testing.T) {
	t.Parallel()
	for _, refused := range []bool{false, true} {
		t.Run(map[bool]string{false: "restored", true: "refused"}[refused], func(t *testing.T) {
			t.Parallel()
			e, rt, _, _, second := newLoginMoveEnv(t, enhancedClaude)
			lose := new(atomic.Bool)
			rt.fixture.LoseSessions = lose
			ctx := t.Context()
			run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP)
			if err != nil {
				t.Fatal(err)
			}
			waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
			e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
			conversation := e.sched.acp.session(run.ID).SessionID()
			lose.Store(true)
			killAgent(t, rt.all()[0])
			waitsForAPerson(t, e.testEnv, rt, e.sched, run.ID, conversation)
			delivered := e.holdPrompt(t, run.ID, "carry on")

			lose.Store(refused)
			err = e.sched.SwitchSubscription(ctx, run.ID, e.member.ID, second, admitNow)
			if refused {
				if err == nil || !strings.Contains(err.Error(), "Session not found") {
					t.Fatalf("the switch: %v, want the agent's own error", err)
				}
				waitsForAPerson(t, e.testEnv, rt, e.sched, run.ID, conversation)
				select {
				case err = <-delivered:
					t.Fatalf("the held message was settled as %v while the conversation still waits", err)
				default:
				}
				lose.Store(false)
				_, err = e.sched.OpenConversation(ctx, run.ID, e.member.ID, false)
			}
			if err != nil {
				t.Fatal(err)
			}
			select {
			case err = <-delivered:
				if err != nil {
					t.Fatalf("the held message was settled as %v, want it delivered", err)
				}
			case <-time.After(waitTimeout):
				t.Fatal("the held message was never settled")
			}
			execs := rt.all()
			if sent := textOf(execs[len(execs)-1].wire.prompts(t)[0]); !slices.Equal(sent, []string{"carry on"}) {
				t.Fatalf("the conversation on the new login was sent %q, want the held message alone", sent)
			}
		})
	}
}

// A move that claims the session while its held messages are being handed
// over stops the hand-over. One that then lets go without replacing the
// sandbox, as a refused switch does, hands over the rest.
func TestAMessageHeldForTheConversationOutlivesAMoveThatLetsGo(t *testing.T) {
	t.Parallel()
	e, rt, _, _, _ := newLoginMoveEnv(t, enhancedClaude)
	lose := new(atomic.Bool)
	rt.fixture.LoseSessions = lose
	ctx := t.Context()
	run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	conversation := e.sched.acp.session(run.ID).SessionID()
	lose.Store(true)
	killAgent(t, rt.all()[0])
	waitsForAPerson(t, e.testEnv, rt, e.sched, run.ID, conversation)

	// The first message's hand-over waits until the move holds the session.
	first, claimed := make(chan error, 1), make(chan struct{})
	outcome, err := e.sched.Inject(ctx, run.ID, e.member.ID, domain.AgentPrompt{Text: "say pong"}, false, func(err error) {
		first <- err
		<-claimed
	})
	if err != nil || outcome != acphost.OutcomeQueued {
		t.Fatalf("Inject = %q, %v; want it held as queued", outcome, err)
	}
	second := e.holdPrompt(t, run.ID, "carry on")
	row, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	lose.Store(false)
	if _, err = e.sched.OpenConversation(ctx, run.ID, e.member.ID, false); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-first:
		if err != nil {
			t.Fatalf("the first held message was settled as %v, want it delivered", err)
		}
	case <-time.After(waitTimeout):
		t.Fatal("the first held message was never settled")
	}
	// The move waits for this lock before it is refused.
	mu := e.sched.subscriptionServices().AuthorizationMu
	mu.Lock()
	switched := make(chan error, 1)
	go func() { switched <- e.sched.SwitchSubscription(ctx, run.ID, e.member.ID, row.Account(), admitNow) }()
	waitFor(t, "the move's claim", func() bool { return e.sched.moving(run.ID) })
	close(claimed)
	waitFor(t, "the hand-over to stop at the move", func() bool {
		e.sched.parkedMu.Lock()
		defer e.sched.parkedMu.Unlock()
		p := e.sched.parked[run.ID]
		return p != nil && !p.draining
	})
	mu.Unlock()
	if err = <-switched; !errors.Is(err, ErrInvalidTransition) || !strings.Contains(err.Error(), "already on that subscription") {
		t.Fatalf("the switch to the login the session is on: %v, want it refused", err)
	}
	select {
	case err = <-second:
		if err != nil {
			t.Fatalf("the message left held was settled as %v, want it delivered", err)
		}
	case <-time.After(waitTimeout):
		t.Fatal("the message left held when the move let go was never delivered")
	}
}

// An agent that declared neither way to restore a conversation at initialize
// restores none, so a new one starts by itself, told what the earlier one
// left, and the timeline says why.
func TestAnAgentThatRestoresNoConversationStartsANewOneWithABrief(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t, hostMemoryAvailable(16<<30), withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")))
	withCoordination(t, e)
	run, conversation := e.launchTalked(t)
	sub := e.subscribe(t)
	forgetConversations(rt)
	rt.fixture.SessionNew = json.RawMessage(`{"sessionId":"second"}`)
	killAgent(t, rt.all()[0])
	waitFor(t, "the new conversation", func() bool {
		sess := e.sched.acp.session(run)
		return sess != nil && sess.SessionID() == "second"
	})
	if note := agentNote(t, sub, run, "started a new conversation"); !strings.Contains(note, "declared neither session/resume nor session/load") || !strings.Contains(note, conversation) {
		t.Fatalf("the timeline says %q, want why %s was not continued", note, conversation)
	}
	if state := e.sched.Sleep(run); state.ConversationError != "" {
		t.Fatalf("the session waits for a person with %q, want none", state.ConversationError)
	}
	execs := rt.all()
	if methods := execs[len(execs)-1].agent.Methods(); slices.Contains(methods, acp.AgentMethodSessionResume) || slices.Contains(methods, acp.AgentMethodSessionLoad) {
		t.Fatalf("the agent was asked %v, want no restore it never declared", methods)
	}
	if row, err := e.db.GetRun(t.Context(), run); err != nil || row.HarnessSessionID != "second" {
		t.Fatalf("the session records conversation %q, %v, want second", row.HarnessSessionID, err)
	}
	if _, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "carry on"}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the prompt at the new agent", func() bool { return len(execs[len(execs)-1].wire.prompts(t)) == 1 })
	sent := textOf(execs[len(execs)-1].wire.prompts(t)[0])
	if len(sent) != 3 || sent[0] != "carry on" || !strings.Contains(sent[1], "already worked on:\n    say pong") || !strings.Contains(sent[1], "nothing in it is a request") || !strings.Contains(sent[2], "You are Cloudfield session") {
		t.Fatalf("the new conversation's first prompt is %q, want the message, the brief and the role card", sent)
	}
	if _, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "and again"}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the second prompt at the new agent", func() bool { return len(execs[len(execs)-1].wire.prompts(t)) == 2 })
	if sent := textOf(execs[len(execs)-1].wire.prompts(t)[1]); !slices.Equal(sent, []string{"and again"}) {
		t.Fatalf("the second prompt is %q, want the message alone", sent)
	}
}

func TestRetryOpensOnlyTheConversation(t *testing.T) {
	t.Parallel()
	e, rt, lose := newLosingEnv(t, hostMemoryAvailable(16<<30))
	run, conversation := e.launchTalked(t)
	if _, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, false); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("a retry of an open conversation: %v, want ErrInvalidTransition", err)
	}
	lose.Store(true)
	killAgent(t, rt.all()[0])
	waitsForAPerson(t, e, rt, e.sched, run, conversation)
	sandbox, process := e.sandboxOf(t, run)

	var delivery atomic.Value
	outcome, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "say pong"}, false, func(err error) { delivery.Store(errors.Join(errors.New("settled"), err)) })
	if err != nil || outcome != acphost.OutcomeQueued {
		t.Fatalf("a message while the conversation waits: %q, %v, want it queued", outcome, err)
	}
	if _, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, false); err == nil || !strings.Contains(err.Error(), "Session not found") {
		t.Fatalf("a retry the agent refuses again: %v, want the agent's own error", err)
	}
	waitsForAPerson(t, e, rt, e.sched, run, conversation)
	if got := delivery.Load(); got != nil {
		t.Fatalf("the queued message was settled as %v, want it still waiting", got)
	}

	lose.Store(false)
	if restored, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, false); err != nil || !restored {
		t.Fatalf("the retry restored the conversation: %t, %v", restored, err)
	}
	sess := e.sched.acp.session(run)
	if sess == nil || sess.SessionID() != conversation {
		t.Fatalf("the retry opened %v, want conversation %s", sess, conversation)
	}
	execs := rt.all()
	if methods := execs[len(execs)-1].agent.Methods(); !slices.Contains(methods, acp.AgentMethodSessionResume) || startedAnew(rt) != 1 {
		t.Fatalf("the retry's agent was asked %v, want the conversation restored and none started", methods)
	}
	if now, running := e.sandboxOf(t, run); now != sandbox || running != process || containerState(e.container(t, run)) != "running" {
		t.Fatalf("the retry left sandbox %s, %s, want %s and its process untouched", now, containerState(e.container(t, run)), sandbox)
	}
	if state := e.sched.Sleep(run); state.ConversationError != "" {
		t.Fatalf("the restored session still says %q", state.ConversationError)
	}
	if sc, err := e.sched.readSidecar(run); err != nil || sc.ConversationError != "" {
		t.Fatalf("the sidecar still says %q, %v", sc.ConversationError, err)
	}
	waitItems(t, e.sched, run, "the queued message's turn", turnEnded("end_turn", 2))
	if sent := textOf(execs[len(execs)-1].wire.prompts(t)[0]); !slices.Equal(sent, []string{"say pong"}) {
		t.Fatalf("the restored conversation's first prompt is %q, want the queued message alone", sent)
	}
}

func TestStartANewConversationWritesTheOldIdToTheTimeline(t *testing.T) {
	t.Parallel()
	e, rt, lose := newLosingEnv(t, hostMemoryAvailable(16<<30))
	run, conversation := e.launchTalked(t)
	if _, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "say pong"}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run, "a person's message answered", turnEnded("end_turn", 2))
	e.wrote(t, run, "keep the tests green", time.Now())
	lose.Store(true)
	killAgent(t, rt.all()[0])
	waitsForAPerson(t, e, rt, e.sched, run, conversation)
	sandbox, process := e.sandboxOf(t, run)
	outcome, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "carry on"}, false, nil)
	if err != nil || outcome != acphost.OutcomeQueued {
		t.Fatalf("a message while the conversation waits: %q, %v, want it queued", outcome, err)
	}

	sub := e.subscribe(t)
	rt.fixture.SessionNew = json.RawMessage(`{"sessionId":"second"}`)
	if _, err = e.sched.OpenConversation(t.Context(), run, e.member.ID, true); err != nil {
		t.Fatalf("starting a new conversation: %v", err)
	}
	ev := waitTimelineEvent(t, sub, run, events.TimelineNote)
	if note := ev.Payload.(events.TimelinePayload).Message; ev.ActorID != e.member.ID || note != "started a new conversation; the earlier one was "+conversation {
		t.Fatalf("the timeline says %q by %q, want the person and the earlier conversation %s", note, ev.ActorID, conversation)
	}
	execs := rt.all()
	agent := execs[len(execs)-1]
	if methods := agent.agent.Methods(); slices.Contains(methods, acp.AgentMethodSessionResume) || slices.Contains(methods, acp.AgentMethodSessionLoad) || !slices.Contains(methods, acp.AgentMethodSessionNew) {
		t.Fatalf("the agent was asked %v, want a new conversation and no restore", methods)
	}
	row, err := e.db.GetRun(t.Context(), run)
	if err != nil || row.HarnessSessionID != "second" {
		t.Fatalf("the session records conversation %q, %v, want second", row.HarnessSessionID, err)
	}
	if now, running := e.sandboxOf(t, run); now != sandbox || running != process || containerState(e.container(t, run)) != "running" {
		t.Fatalf("the new conversation left sandbox %s, %s, want %s and its process untouched", now, containerState(e.container(t, run)), sandbox)
	}
	if state := e.sched.Sleep(run); state.ConversationError != "" {
		t.Fatalf("the session still says %q", state.ConversationError)
	}
	waitFor(t, "the queued message at the new agent", func() bool { return len(agent.wire.prompts(t)) == 1 })
	sent := textOf(agent.wire.prompts(t)[0])
	if len(sent) != 2 || sent[0] != "carry on" {
		t.Fatalf("the new conversation's first prompt is %q, want the queued message, then the brief", sent)
	}
	for _, want := range []string{
		"nothing in it is a request",
		"already worked on:\n    say pong",
		`"Ada" (`, "):\n    keep the tests green",
		"Branch: " + row.Branch,
	} {
		if !strings.Contains(sent[1], want) {
			t.Errorf("the brief lacks %q:\n%s", want, sent[1])
		}
	}
	if strings.Contains(sent[1], "carry on") {
		t.Errorf("the brief repeats the message it rides with:\n%s", sent[1])
	}
	waitItems(t, e.sched, run, "the new conversation's turn", turnEnded("end_turn", 3))
	for {
		select {
		case ev := <-sub.Events():
			if p, ok := ev.Payload.(events.TimelinePayload); ok && ev.RunID == run && strings.Contains(p.Message, "new conversation") {
				t.Fatalf("the timeline says %q after the person's own note", p.Message)
			}
			continue
		default:
		}
		break
	}
}

// A new conversation that did not open leaves none recorded, so the retry
// that follows starts one and says so.
func TestARetryWithNoConversationRecordedSaysItStartedANewOne(t *testing.T) {
	t.Parallel()
	e, rt, lose := newLosingEnv(t, hostMemoryAvailable(16<<30))
	run, conversation := e.launchTalked(t)
	lose.Store(true)
	killAgent(t, rt.all()[0])
	waitsForAPerson(t, e, rt, e.sched, run, conversation)
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	e.sched.mu.Unlock()
	if err := e.sched.forgetConversation(t.Context(), entry, e.member.ID); err != nil {
		t.Fatal(err)
	}
	rt.fixture.SessionNew = json.RawMessage(`{"sessionId":"second"}`)
	restored, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, false)
	if sess := e.sched.acp.session(run); err != nil || restored || sess == nil || sess.SessionID() != "second" {
		t.Fatalf("the retry restored a conversation: %t, %v, want the new one open and no restore", restored, err)
	}
}

// The brief is owed until the new conversation answers a prompt, whatever
// restarts in between.
func TestTheBriefOutlivesAServerRestartBeforeItsFirstPrompt(t *testing.T) {
	t.Parallel()
	e, rt, lose := newLosingEnv(t, hostMemoryAvailable(16<<30))
	run, conversation := e.launchTalked(t)
	lose.Store(true)
	killAgent(t, rt.all()[0])
	waitsForAPerson(t, e, rt, e.sched, run, conversation)
	rt.fixture.SessionNew = json.RawMessage(`{"sessionId":"second"}`)
	if _, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, true); err != nil {
		t.Fatalf("starting a new conversation: %v", err)
	}
	lose.Store(false)
	s := e.restartAfter(t, func() { rt.dropAdapters(t) })
	waitFor(t, "the new conversation restored", func() bool {
		sess := s.acp.session(run)
		return sess != nil && sess.SessionID() == "second"
	})
	if _, err := s.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "carry on"}, false, nil); err != nil {
		t.Fatal(err)
	}
	execs := rt.all()
	agent := execs[len(execs)-1]
	waitFor(t, "the prompt at the restarted agent", func() bool { return len(agent.wire.prompts(t)) == 1 })
	if sent := textOf(agent.wire.prompts(t)[0]); len(sent) != 2 || sent[0] != "carry on" || !strings.Contains(sent[1], "already worked on:\n    say pong") {
		t.Fatalf("the new conversation's first prompt is %q, want the message, then the brief", sent)
	}
}

// A session that ends asks nobody for its conversation, and a message that
// waited for one is reported as not delivered. Its Relaunch opens the
// recorded conversation as any other open does.
func TestAClosedSessionStopsAskingForItsConversation(t *testing.T) {
	t.Parallel()
	e, rt, lose := newLosingEnv(t, hostMemoryAvailable(16<<30))
	run, conversation := e.launchTalked(t)
	lose.Store(true)
	killAgent(t, rt.all()[0])
	waitsForAPerson(t, e, rt, e.sched, run, conversation)
	delivered := e.holdPrompt(t, run, "carry on")

	sub := e.subscribe(t)
	if err := e.sched.CloseRun(t.Context(), run, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	if state := e.sched.Sleep(run); state.ConversationError != "" {
		t.Fatalf("the closed session still asks for its conversation with %q", state.ConversationError)
	}
	e.noAwakeEvent(t, sub, run)
	select {
	case err := <-delivered:
		if !errors.Is(err, acphost.ErrClosed) {
			t.Fatalf("the message that waited was settled as %v, want not delivered", err)
		}
	case <-time.After(waitTimeout):
		t.Fatal("the message that waited for the conversation was never settled")
	}
	if _, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, true); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("a new conversation for a closed session: %v, want ErrInvalidTransition", err)
	}
	if row, err := e.db.GetRun(t.Context(), run); err != nil || row.HarnessSessionID != conversation {
		t.Fatalf("the closed session records conversation %q, %v, want %s untouched", row.HarnessSessionID, err, conversation)
	}
}

// noAwakeEvent fails when the scheduler published a sleep event that says
// run is awake, and not ending, since sub opened, which the Activity feed
// would list as the session waking.
func (e *testEnv) noAwakeEvent(t *testing.T, sub events.Subscription, run domain.RunID) {
	t.Helper()
	const last = "no awake event before this"
	e.sched.publishTimeline(t.Context(), e.ws.ID, run, "", events.TimelineNote, last)
	for {
		select {
		case ev := <-sub.Events():
			switch p := ev.Payload.(type) {
			case events.RunSleepPayload:
				if ev.RunID == run && p.AsleepSince == nil && (p.Sandbox == nil || p.Sandbox.State == protocol.SandboxAwake) {
					t.Fatalf("the ending session published the sleep state %+v", p)
				}
			case events.TimelinePayload:
				if p.Message == last {
					return
				}
			}
		case <-time.After(waitTimeout):
			t.Fatal("the events of the ending session never arrived")
		}
	}
}

func TestAKilledSessionThatWaitedIsNotPublishedAwake(t *testing.T) {
	t.Parallel()
	e, rt, lose := newLosingEnv(t, hostMemoryAvailable(16<<30))
	run, conversation := e.launchTalked(t)
	lose.Store(true)
	killAgent(t, rt.all()[0])
	waitsForAPerson(t, e, rt, e.sched, run, conversation)

	sub := e.subscribe(t)
	if err := e.sched.Kill(t.Context(), run, e.member.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the killed session to leave the scheduler", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run] == nil
	})
	e.noAwakeEvent(t, sub, run)
}

// The earlier conversation's id is on the timeline whenever the session's
// record no longer holds it.
func TestTheEarlierConversationReachesTheTimelineWhenTheSidecarCannotBeSaved(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root writes to a directory whatever its mode")
	}
	e, rt, lose := newLosingEnv(t, hostMemoryAvailable(16<<30))
	run, conversation := e.launchTalked(t)
	lose.Store(true)
	killAgent(t, rt.all()[0])
	waitsForAPerson(t, e, rt, e.sched, run, conversation)
	sub := e.subscribe(t)
	if err := os.Chmod(e.cfg.StateDir, 0o500); err != nil {
		t.Fatal(err)
	}
	_, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, true)
	if cerr := os.Chmod(e.cfg.StateDir, 0o700); cerr != nil {
		t.Fatal(cerr)
	}
	if err == nil {
		t.Fatal("a new conversation whose record could not be saved reported success")
	}
	row, err := e.db.GetRun(t.Context(), run)
	if err != nil || row.HarnessSessionID != "" {
		t.Fatalf("the session records conversation %q, %v, want it cleared at the click", row.HarnessSessionID, err)
	}
	if note := agentNote(t, sub, run, "started a new conversation"); !strings.Contains(note, conversation) {
		t.Fatalf("the timeline says %q, want the earlier conversation %s", note, conversation)
	}
}

// A session whose turns no conversation is recorded for gets a new one with
// a brief, never its launch task again.
func TestASessionThatHadATurnAndRecordsNoConversationGetsTheBrief(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	run, _ := e.launchTalked(t)
	if err := e.db.SetRunAgentSession(t.Context(), run, ""); err != nil {
		t.Fatal(err)
	}
	e.sched.mu.Lock()
	e.sched.runs[run].agentSessionID = ""
	err := e.sched.writeSidecar(e.sched.runs[run].sidecar())
	e.sched.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	sub := e.subscribe(t)
	s := e.restartAfter(t, func() { rt.dropAdapters(t) })
	waitFor(t, "a conversation open", func() bool { return s.acp.session(run) != nil })
	if note := timelineNote(t, sub, run, "started a new conversation"); note != "started a new conversation: the session recorded none to restore" {
		t.Fatalf("the timeline says %q, want why a new conversation started", note)
	}
	execs := rt.all()
	agent := execs[len(execs)-1]
	if prompts := agent.wire.prompts(t); len(prompts) != 0 {
		t.Fatalf("the new conversation was sent %q, want nothing before a person writes", textOf(prompts[0]))
	}
	if _, err := s.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "carry on"}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the prompt at the new agent", func() bool { return len(agent.wire.prompts(t)) == 1 })
	if sent := textOf(agent.wire.prompts(t)[0]); len(sent) != 2 || sent[0] != "carry on" || !strings.Contains(sent[1], "already worked on:\n    say pong") {
		t.Fatalf("the new conversation's first prompt is %q, want the message, then the brief", sent)
	}
}

func TestTheBriefIsBoundedAndSaysWhatItCut(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, _ := e.launchFake(t, strings.Repeat("t", briefTextMax+7))
	for i := range briefMessages + 2 {
		e.wrote(t, run.ID, "message "+string(rune('a'+i)), time.Now().Add(time.Duration(i)*time.Second))
	}
	waiting := e.wrote(t, run.ID, "still on its way", time.Now().Add(time.Minute))
	if queued, err := e.db.MarkRoomMessageAgentQueued(t.Context(), waiting); err != nil || !queued {
		t.Fatalf("mark a message queued for the agent: %t, %v", queued, err)
	}
	row, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	brief, _ := e.sched.conversationBrief(t.Context(), row, time.Time{})
	for _, want := range []string{
		briefIndent + strings.Repeat("t", briefTextMax) + "\n[cut here: 7 more characters]\n",
		"(the newest 10; earlier messages are left out):\n- \"Ada\" (",
		"):\n    message c\n",
		"):\n    message l\n",
	} {
		if !strings.Contains(brief, want) {
			t.Errorf("the brief lacks %q:\n%s", want, brief)
		}
	}
	if strings.Contains(brief, "message b\n") || strings.Index(brief, "message c\n") > strings.Index(brief, "message l\n") {
		t.Errorf("the brief lists messages out of its bound or order:\n%s", brief)
	}
	if strings.Contains(brief, "still on its way") {
		t.Errorf("the brief holds a message the agent is still to get as a prompt:\n%s", brief)
	}
}

// A switch to Standard resumes the conversation in the agent's terminal, so
// the session no longer waits for a person, and a message that waited for
// the Enhanced conversation is reported as not delivered.
func TestASwitchToStandardEndsTheWaitForTheEnhancedConversation(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	lose := new(atomic.Bool)
	e.rt.fixture.LoseSessions = lose
	run := e.launch(t, "say pong", domain.LaunchACP)
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	conversation := e.sched.acp.session(run.ID).SessionID()
	lose.Store(true)
	if err := e.sched.WakeEnhanced(t.Context(), run.ID, acpmock.PromptLoseSession); !errors.Is(err, domain.ErrPromptRefused) {
		t.Fatalf("a prompt to an agent that lost its session: %v, want domain.ErrPromptRefused", err)
	}
	waitsForAPerson(t, e.testEnv, e.rt, e.sched, run.ID, conversation)
	delivered := e.holdPrompt(t, run.ID, "carry on")

	if err := e.sched.SwitchMode(t.Context(), run.ID, e.member.ID, domain.LaunchTUI, admitNow); err != nil {
		t.Fatalf("switch to Standard: %v", err)
	}
	if state := e.sched.Sleep(run.ID); state.ConversationError != "" {
		t.Fatalf("the Standard session still waits for a person with %q", state.ConversationError)
	}
	if sc, err := e.sched.readSidecar(run.ID); err != nil || sc.ConversationError != "" || sc.AgentSessionID != conversation {
		t.Fatalf("the sidecar holds conversation %q with error %q, %v, want %s and none", sc.AgentSessionID, sc.ConversationError, err, conversation)
	}
	select {
	case err := <-delivered:
		if !errors.Is(err, acphost.ErrClosed) {
			t.Fatalf("the message that waited was settled as %v, want not delivered", err)
		}
	case <-time.After(waitTimeout):
		t.Fatal("the message that waited for the Enhanced conversation was never settled")
	}
}
