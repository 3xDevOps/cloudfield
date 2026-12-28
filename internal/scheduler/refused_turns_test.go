package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func waitRefusalReason(t *testing.T, e *testEnv, s *Scheduler, run domain.RunID, want string) {
	t.Helper()
	var row *domain.Run
	waitFor(t, "the reason "+want, func() bool {
		var err error
		row, err = e.db.GetRun(t.Context(), run)
		s.mu.Lock()
		defer s.mu.Unlock()
		return err == nil && row.Status == domain.RunNeedsAttention && row.Reason == want && s.runs[run].agentReport.Reason == want
	})
	if row.Activity != domain.ActivityNeedsYou {
		t.Fatalf("%q has the activity %s, want needs-you", want, row.Activity)
	}
}

func say(t *testing.T, e *testEnv, s *Scheduler, run domain.RunID, text string) {
	t.Helper()
	if _, err := s.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: text}, false, nil); err != nil {
		t.Fatal(err)
	}
}

// refuseTurns has the provider refuse refusedTurnsStop typed turns of a session none was
// refused in.
func refuseTurns(t *testing.T, e *testEnv, rt *acpRuntime, run domain.RunID) {
	t.Helper()
	rt.fixture.ProviderRefuses.Store(true)
	for i := range refusedTurnsStop {
		say(t, e, e.sched, run, fmt.Sprintf("refused prompt %d", i+1))
		want := "turn ended: refusal"
		if i+1 >= refusedTurnsStop {
			want = fmt.Sprintf("The model provider refused %d turns in a row", i+1)
		}
		waitItems(t, e.sched, run, "the refused turn", turnEnded("refusal", i+1))
		waitRefusalReason(t, e, e.sched, run, want)
	}
	rt.fixture.ProviderRefuses.Store(false)
}

// Refused turns count whoever started them, also one a queued prompt
// follows at once, and outlast a restart. From the third on mail and report
// reminders start no turn, and what a person types still does.
func TestRefusedTurnsStopMailWakes(t *testing.T) {
	t.Parallel()
	// The poll would read the mail set below first.
	e, rt := newACPEnv(t, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")), func(cfg *Config) { cfg.PollInterval = time.Hour })
	refuses := new(atomic.Bool)
	rt.fixture.ProviderRefuses = refuses
	coord, _ := withCoordination(t, e)
	coord.remind = func(ctx context.Context, run domain.RunID, prompt string) error {
		refuses.Store(true)
		return e.sched.Wake(ctx, run, prompt)
	}
	run := e.launchACP(t, "say pong").ID
	waitItems(t, e.sched, run, "the refused reminder", turnEnded("refusal", 1))
	waitRefusalReason(t, e, e.sched, run, "turn ended: refusal")
	if err := e.sched.Wake(t.Context(), run, "unread mail"); err != nil {
		t.Fatalf("a wake after one refused turn: %v", err)
	}
	waitItems(t, e.sched, run, "the refused wake", turnEnded("refusal", 2))
	waitRefusalReason(t, e, e.sched, run, "turn ended: refusal")

	say(t, e, e.sched, run, acpmock.PromptAskPermission)
	waitFor(t, "the permission", func() bool { return len(e.sched.PendingInputs(run)) == 1 })
	say(t, e, e.sched, run, "queued behind it")
	if err := e.sched.ACPAnswer(run, e.sched.PendingInputs(run)[0].ID, "allow", nil); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run, "the queued prompt's turn", turnEnded("refusal", 4))
	waitRefusalReason(t, e, e.sched, run, "The model provider refused 4 turns in a row")
	waitFor(t, "the senders told", func() bool {
		coord.mu.Lock()
		defer coord.mu.Unlock()
		return slices.Equal(coord.toldRefused, []int{3})
	})

	prompts := len(rt.all()[0].wire.prompts(t))
	if err := e.sched.Wake(t.Context(), run, "unread mail"); err == nil {
		t.Fatal("mail started a turn the provider would refuse")
	}
	if e.sched.Wakeable(run) || e.sched.MailWakes(run) {
		t.Fatal("the refused session says mail wakes it")
	}
	owed := &store.RunMessage{WorkspaceID: e.ws.ID, FromRun: run, ToRun: run, Body: "hello", IdempotencyKey: "m", CreatedAt: time.Now().Add(-time.Hour)}
	if err := e.db.AppendRunMessage(t.Context(), owed, 10); err != nil {
		t.Fatal(err)
	}
	// A resumed session shows no reason until its agent is back, an activity
	// a stall replaces.
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	turn := entry.turnStartedAt
	err := e.sched.transitionOutcomeLocked(t.Context(), run, entry.workspaceID, entry.status, domain.RunNeedsAttention, "", "", causeStarted)
	entry.turnStartedAt, entry.parkedSince = time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour)
	shows := owedWakeShows(entry.activity)
	e.sched.mu.Unlock()
	if err != nil || !shows {
		t.Fatalf("the session with no reason: %v, an activity a stall replaces %t", err, shows)
	}
	e.sched.readOwedWakes(t.Context())
	if row, getErr := e.db.GetRun(t.Context(), run); getErr != nil || row.Reason != "" {
		t.Fatalf("the refused session's mail made it %q, %v, want no stall", row.Reason, getErr)
	}
	e.sched.mu.Lock()
	entry.turnStartedAt = turn
	err = e.sched.endServerReasonLocked(t.Context(), entry)
	e.sched.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	waitRefusalReason(t, e, e.sched, run, "The model provider refused 4 turns in a row")
	if now := len(rt.all()[0].wire.prompts(t)); now != prompts {
		t.Fatalf("the agent got %d prompts after the refusals", now-prompts)
	}

	s := e.restart(t, e.sched)
	if turns, since := s.ProviderRefused(run); turns != 4 || since.IsZero() {
		t.Fatalf("after a restart %d refused turns since %v, want 4", turns, since)
	}
	waitRefusalReason(t, e, s, run, "The model provider refused 4 turns in a row")
	say(t, e, s, run, "typed again")
	waitRefusalReason(t, e, s, run, "The model provider refused 5 turns in a row")
	if sent := textOf(rt.all()[0].wire.prompts(t)[prompts]); sent[0] != "typed again" {
		t.Fatalf("the agent got %q, want what the person typed", sent)
	}
	refuses.Store(false)
	say(t, e, s, run, "say pong")
	waitFor(t, "the count to start over", func() bool {
		turns, _ := s.ProviderRefused(run)
		return turns == 0 && s.IdleEnhanced(run)
	})
}

// While the provider keeps refusing, a follow-up turn background work starts
// is asked for no report, and a sandbox that starts again leaves the session
// on the refusals' reason.
func TestARefusedSessionKeepsItsReason(t *testing.T) {
	t.Parallel()
	const refused = "The model provider refused 3 turns in a row"
	e, rt := newACPEnv(t, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")))
	rt.fixture.ProviderRefuses = new(atomic.Bool)
	coord, _ := withCoordination(t, e)
	run, _ := e.launchTalked(t)
	refuseTurns(t, e, rt, run)
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	e.sched.mu.Unlock()
	reminded := make(chan struct{}, 1)
	coord.remind = func(context.Context, domain.RunID, string) error {
		reminded <- struct{}{}
		return nil
	}
	e.sched.acp.turnState(entry, e.sched.acp.current(run), false, acphost.TurnState{Reason: "end_turn"})
	e.sched.acp.reminders.Wait()
	if len(reminded) != 0 {
		t.Fatal("the follow-up turn was asked for a report")
	}
	waitRefusalReason(t, e, e.sched, run, refused)

	// Background work cut off with no prompt turn open ends no turn.
	e.sched.acp.turnState(entry, e.sched.acp.current(run), false, acphost.TurnState{Reason: "interrupted"})
	if turns, _ := e.sched.ProviderRefused(run); turns != 3 {
		t.Fatalf("%d refused turns after background work was cut off, want 3", turns)
	}

	e.sched.mu.Lock()
	err := e.sched.transitionOutcomeLocked(t.Context(), run, entry.workspaceID, entry.status, domain.RunNeedsAttention, domain.SandboxNotStartedReasonPrefix+"no room", "", causeHeld)
	if err == nil {
		err = e.sched.endServerReasonLocked(t.Context(), entry)
	}
	e.sched.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	waitRefusalReason(t, e, e.sched, run, refused)
}

// Every change that ends the refusals takes the session off their reason
// and offers its mail again.
func TestWhatEndsTheRefusedTurns(t *testing.T) {
	t.Parallel()
	// offered counts the wakes offered once no refusal stops them.
	offered := func(e *testEnv, coord *fakeCoordinator) {
		coord.mu.Lock()
		defer coord.mu.Unlock()
		coord.idleWakes = nil
		coord.onWake = func(run domain.RunID) {
			if turns, _ := e.sched.ProviderRefused(run); turns != 0 {
				coord.mu.Lock()
				defer coord.mu.Unlock()
				coord.idleWakes = nil
			}
		}
	}
	ended := func(t *testing.T, e *testEnv, coord *fakeCoordinator, run domain.RunID) {
		t.Helper()
		waitFor(t, "the refusals over", func() bool {
			row, err := e.db.GetRun(t.Context(), run)
			coord.mu.Lock()
			defer coord.mu.Unlock()
			turns, _ := e.sched.ProviderRefused(run)
			return err == nil && turns == 0 && coord.owedAgain == 1 && !strings.HasPrefix(row.Reason, domain.ProviderRefusedReasonPrefix) &&
				len(coord.idleWakes) != 0 && coord.idleWakes[len(coord.idleWakes)-1] == run
		})
	}
	server := withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n"))

	t.Run("a turn that ends otherwise", func(t *testing.T) {
		t.Parallel()
		e, rt := newACPEnv(t, server)
		rt.fixture.ProviderRefuses = new(atomic.Bool)
		coord, _ := withCoordination(t, e)
		run, _ := e.launchTalked(t)
		refuseTurns(t, e, rt, run)
		offered(e, coord)
		say(t, e, e.sched, run, "say pong")
		ended(t, e, coord, run)
	})
	t.Run("another model", func(t *testing.T) {
		t.Parallel()
		e, rt := newACPEnv(t, withMockClaude, server)
		rt.fixture.ProviderRefuses = new(atomic.Bool)
		coord, _ := withCoordination(t, e)
		run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP)
		if err != nil {
			t.Fatal(err)
		}
		waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
		refuseTurns(t, e, rt, run.ID)
		sess := e.sched.acp.session(run.ID)
		if err = e.sched.ACPSetOption(t.Context(), run.ID, sess.ModelOptionID(), sess.Model()); err != nil {
			t.Fatal(err)
		}
		if turns, _ := e.sched.ProviderRefused(run.ID); turns != 3 {
			t.Fatalf("the model it had left %d refused turns, want 3", turns)
		}
		offered(e, coord)
		if _, _, err = e.sched.ACPSetModelEffort(t.Context(), run, e.member.ID, "Opus", ""); err != nil {
			t.Fatal(err)
		}
		ended(t, e, coord, run.ID)
	})
	t.Run("an agent switch", func(t *testing.T) {
		t.Parallel()
		e, rt := newACPEnv(t, server)
		installInHome(t, e, "omp")
		rt.fixture.ProviderRefuses = new(atomic.Bool)
		coord, _ := withCoordination(t, e)
		run, _ := e.launchTalked(t)
		refuseTurns(t, e, rt, run)
		offered(e, coord)
		if err := e.sched.SwitchHarness(t.Context(), run, e.member.ID, "omp", false, admitNow); err != nil {
			t.Fatal(err)
		}
		ended(t, e, coord, run)
	})
	t.Run("another mode", func(t *testing.T) {
		t.Parallel()
		e := newSwitchEnv(t)
		e.rt.fixture.ProviderRefuses = new(atomic.Bool)
		run := e.launch(t, "say pong", domain.LaunchACP).ID
		waitItems(t, e.sched, run, "the task's turn", turnEnded("end_turn", 1))
		refuseTurns(t, e.testEnv, e.rt, run)
		if err := e.sched.SwitchMode(t.Context(), run, e.member.ID, domain.LaunchTUI, admitNow); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the refusals over", func() bool {
			e.sched.mu.Lock()
			defer e.sched.mu.Unlock()
			e.coord.mu.Lock()
			defer e.coord.mu.Unlock()
			return e.sched.runs[run].refusedTurns == 0 && e.coord.owedAgain == 1
		})
	})
	for name, lost := range map[string]bool{"another login": false, "another login, its conversation restored by a retry": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, rt, _, _, second := newLoginMoveEnv(t, func(cfg *Config) { enhancedClaude(cfg); server(cfg) })
			rt.fixture.ProviderRefuses, rt.fixture.LoseSessions = new(atomic.Bool), new(atomic.Bool)
			coord, _ := withCoordination(t, e.testEnv)
			run := e.launchClaudeACP(t, "say pong").ID
			waitItems(t, e.sched, run, "the task's turn", turnEnded("end_turn", 1))
			refuseTurns(t, e.testEnv, rt, run)
			conversation := e.sched.acp.session(run).SessionID()
			offered(e.testEnv, coord)
			rt.fixture.LoseSessions.Store(lost)
			err := e.sched.SwitchSubscription(t.Context(), run, e.member.ID, second, admitNow)
			if (err != nil) != lost {
				t.Fatalf("the switch: %v, want it to fail %t", err, lost)
			}
			if lost {
				rt.fixture.LoseSessions.Store(false)
				if restored, openErr := e.sched.OpenConversation(t.Context(), run, e.member.ID, false); openErr != nil || !restored {
					t.Fatalf("the retry on the new login: restored %t, %v", restored, openErr)
				}
			}
			ended(t, e.testEnv, coord, run)
			if row, err := e.db.GetRun(t.Context(), run); err != nil || row.HarnessSessionID != conversation || row.Account() != second {
				t.Fatalf("the session is on %s with %q, %v, want %s with %s", row.Account(), row.HarnessSessionID, err, second, conversation)
			}
		})
	}
	for name, asleep := range map[string]bool{"a new conversation": false, "a new conversation while asleep": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, rt := newACPEnv(t, server, func(cfg *Config) {
				if asleep {
					cfg.RunSleepAfter, cfg.sleepAnyAgent = 10*time.Millisecond, true
				}
			})
			rt.fixture.ProviderRefuses = new(atomic.Bool)
			coord, _ := withCoordination(t, e)
			run, earlier := e.launchTalked(t)
			if _, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, true); err == nil {
				t.Fatal("a new conversation replaced one the provider does not refuse")
			}
			sendMessage := func(text string) {
				t.Helper()
				if _, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: text, MessageID: e.sending(t, run, text)}, false, nil); err != nil {
					t.Fatal(err)
				}
			}
			sendMessage("keep the tests green")
			waitItems(t, e.sched, run, "the carried message's turn", turnEnded("end_turn", 2))
			e.waitStoreStatus(t, run, domain.RunNeedsAttention)
			rt.fixture.ProviderRefuses.Store(true)
			for i, text := range []string{"refused prompt", "refused prompt too"} {
				sendMessage(text)
				waitItems(t, e.sched, run, "the refused message's turn", turnEnded("refusal", i+1))
				waitRefusalReason(t, e, e.sched, run, "turn ended: refusal")
			}
			// A refused wake is no message, and is not counted.
			waitFor(t, "the session idle", func() bool { return e.sched.IdleEnhanced(run) })
			if err := e.sched.Wake(t.Context(), run, "mail"); err != nil {
				t.Fatal(err)
			}
			waitRefusalReason(t, e, e.sched, run, "The model provider refused 3 turns in a row")
			rt.fixture.ProviderRefuses.Store(false)
			if asleep {
				e.sleepRun(t, run)
			}
			if _, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, false); err == nil {
				t.Fatal("a retry replaced the open conversation")
			}
			offered(e, coord)
			rt.fixture.SessionNew = json.RawMessage(`{"sessionId":"second"}`)
			anew := startedAnew(rt)
			if restored, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, true); err != nil || restored {
				t.Fatalf("a new conversation: restored %t, %v", restored, err)
			}
			ended(t, e, coord, run)
			if row, err := e.db.GetRun(t.Context(), run); err != nil || row.HarnessSessionID == earlier || startedAnew(rt) != anew+1 {
				t.Fatalf("the session records %q, %v, and %d agents opened a new conversation, want one in place of %s", row.HarnessSessionID, err, startedAnew(rt)-anew, earlier)
			}
			if err := e.sched.Wake(t.Context(), run, "unread mail"); err != nil {
				t.Fatalf("a wake of the new conversation: %v", err)
			}
			execs := rt.all()
			agent := execs[len(execs)-1]
			waitFor(t, "the wake at the new agent", func() bool { return len(agent.wire.prompts(t)) == 1 })
			sent := strings.Join(textOf(agent.wire.prompts(t)[0]), "\n")
			if !strings.Contains(sent, "keep the tests green") || !strings.Contains(sent, "already worked on:\n    say pong") || strings.Contains(sent, "refused prompt") {
				t.Fatalf("the brief must keep what was not refused and leave out what was:\n%s", sent)
			}
			const line = "2 earlier messages are not carried into this conversation because the model provider refused them."
			if !strings.Contains(sent, "\n"+line+"\n") {
				t.Fatalf("the brief lacks %q:\n%s", line, sent)
			}
			items := waitItems(t, e.sched, run, "the new conversation's turn", turnEnded("end_turn", 3))
			reset := slices.IndexFunc(items, func(it acphost.Item) bool { return it.Kind == acphost.KindReset })
			told := slices.IndexFunc(items, func(it acphost.Item) bool { return it.Kind == acphost.KindNotice && it.Notice.Description == line })
			prompted := slices.IndexFunc(items, func(it acphost.Item) bool { return it.Kind == acphost.KindMessage && it.Message.Text == "unread mail" })
			if reset < 0 || told < reset || prompted < told {
				t.Fatalf("the notice is item %d, want it between the new conversation's start %d and its first prompt %d", told, reset, prompted)
			}
			waitFor(t, "the new conversation idle", func() bool { return e.sched.IdleEnhanced(run) })
			// Its own refusals count from zero.
			rt.fixture.ProviderRefuses.Store(true)
			for i, want := range []string{"turn ended: refusal", "turn ended: refusal", "The model provider refused 3 turns in a row"} {
				say(t, e, e.sched, run, "again")
				waitItems(t, e.sched, run, "the refused turn", turnEnded("refusal", 4+i))
				waitRefusalReason(t, e, e.sched, run, want)
			}
			if e.sched.Wakeable(run) {
				t.Fatal("mail still wakes the new conversation after 3 refusals")
			}
		})
	}
}

// Only the turn a prompt was sent in decides whether the brief carries it:
// the same text sent again in a turn that was answered is carried.
func TestTheBriefLeavesOutOnlyPromptsOfRefusedTurns(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	rt.fixture.ProviderRefuses = new(atomic.Bool)
	rt.fixture.ProviderRefuses.Store(true)
	run := e.launchACP(t, "review the parser").ID
	waitItems(t, e.sched, run, "the refused task", turnEnded("refusal", 1))
	waitRefusalReason(t, e, e.sched, run, "turn ended: refusal")
	const one = "1 earlier message is not carried into this conversation. The model provider refused a message with the same words."
	check := func(id, what string, carried int) {
		t.Helper()
		waitFor(t, "the message recorded as sent", func() bool {
			m, err := e.db.GetRoomMessage(t.Context(), id)
			return id == "" || err == nil && m.State == store.RoomMessageSent && m.AgentDelivery != store.AgentQueued
		})
		row, err := e.db.GetRun(t.Context(), run)
		if err != nil {
			t.Fatal(err)
		}
		if text, left := e.sched.conversationBrief(t.Context(), row, time.Time{}); left != one || !strings.Contains(text, "\n"+one+"\n") || strings.Count(text, "    review the parser\n") != carried {
			t.Fatalf("%s: the brief says %q, want one message left out and the text carried %d times:\n%s", what, left, carried, text)
		}
	}
	check("", "the refused task", 0)
	rt.fixture.ProviderRefuses.Store(false)
	id := e.sending(t, run, "review the parser")
	if _, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "review the parser", MessageID: id}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run, "the answered message", turnEnded("end_turn", 1))
	check(id, "the same text answered later", 1)
	// A text that only starts as a refused one does is its own.
	longer := e.sending(t, run, "review the parser\nand its tests")
	if _, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "review the parser\nand its tests", MessageID: longer}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run, "the longer message answered", turnEnded("end_turn", 2))
	check(longer, "a longer text answered later", 2)
}

// A new conversation in place of an open one waits for the member in
// control, awake or asleep.
func TestANewConversationIsRefusedWhileAnotherMemberControlsTheSession(t *testing.T) {
	t.Parallel()
	for name, asleep := range map[string]bool{"awake": false, "asleep": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctl := control.New(control.Config{})
			e, rt := newACPEnv(t, func(cfg *Config) {
				cfg.Control = ctl
				if asleep {
					cfg.RunSleepAfter, cfg.sleepAnyAgent = 10*time.Millisecond, true
				}
			})
			rt.fixture.ProviderRefuses = new(atomic.Bool)
			run, conversation := e.launchTalked(t)
			refuseTurns(t, e, rt, run)
			if asleep {
				e.sleepRun(t, run)
			}
			if _, _, err := ctl.Acquire(string(run), "mem-other", "tab", false); err != nil {
				t.Fatal(err)
			}
			_, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, true)
			var held *ControlHeldError
			if !errors.As(err, &held) || held.Holder != "mem-other" {
				t.Fatalf("a new conversation while another member is in control: %v, want it refused with their name", err)
			}
			row, err := e.db.GetRun(t.Context(), run)
			turns, _ := e.sched.ProviderRefused(run)
			if err != nil || row.HarnessSessionID != conversation || turns != 3 || startedAnew(rt) != 1 || e.asleep(run) != asleep {
				t.Fatalf("the session records %q, %v, after %d refused turns, asleep %t; want %s as it was", row.HarnessSessionID, err, turns, e.asleep(run), conversation)
			}
			if _, err = e.sched.OpenConversation(t.Context(), run, "mem-other", true); err != nil {
				t.Fatalf("a new conversation by the member in control: %v", err)
			}
		})
	}
}

// Mail whose wake was refused is offered again when the count starts over
// before the stop too, and a turn the provider accepts after it may ask the
// session's owner.
func TestRefusalsBelowTheStopOfferTheirMailAgain(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")))
	rt.fixture.ProviderRefuses = new(atomic.Bool)
	coord, _ := withCoordination(t, e)
	run, _ := e.launchTalked(t)
	rt.fixture.ProviderRefuses.Store(true)
	say(t, e, e.sched, run, "refused once")
	waitRefusalReason(t, e, e.sched, run, "turn ended: refusal")
	rt.fixture.ProviderRefuses.Store(false)
	say(t, e, e.sched, run, "say pong")
	waitItems(t, e.sched, run, "the answered turn", turnEnded("end_turn", 2))
	waitFor(t, "the mail owed again", func() bool {
		coord.mu.Lock()
		defer coord.mu.Unlock()
		return coord.owedAgain == 1
	})

	e.waitStoreStatus(t, run, domain.RunNeedsAttention)
	rt.fixture.ProviderRefuses.Store(true)
	for i := range refusedTurnsStop {
		say(t, e, e.sched, run, "refused")
		waitItems(t, e.sched, run, "the refused turn", turnEnded("refusal", i+2))
	}
	waitRefusalReason(t, e, e.sched, run, "The model provider refused 3 turns in a row")
	rt.fixture.ProviderRefuses.Store(false)
	if e.sched.MailWakes(run) {
		t.Fatal("mail wakes the refused session between turns")
	}
	say(t, e, e.sched, run, acpmock.PromptAskPermission)
	waitFor(t, "the accepted turn to say an answer reaches it", func() bool { return e.sched.MailWakes(run) })
	if e.sched.Wakeable(run) {
		t.Fatal("mail wakes the session during its turn")
	}
}

// closed ends run and waits until nothing of it is supervised.
func closed(t *testing.T, e *testEnv, run domain.RunID) {
	t.Helper()
	if err := e.sched.CloseRun(t.Context(), run, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the ended session let go", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run] == nil
	})
}

// The refused turns of a conversation outlast the session's end: a resume
// takes them up, tells nobody again, and goes on counting.
func TestAResumeTakesUpTheRefusedTurnsOfItsConversation(t *testing.T) {
	t.Parallel()
	start := func(t *testing.T) (*testEnv, *acpRuntime, *fakeCoordinator, domain.RunID) {
		e, rt := newACPEnv(t, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")))
		rt.fixture.ProviderRefuses = new(atomic.Bool)
		coord, _ := withCoordination(t, e)
		run, _ := e.launchTalked(t)
		return e, rt, coord, run
	}
	resume := func(t *testing.T, e *testEnv, run domain.RunID) {
		t.Helper()
		if _, err := e.sched.ResumeSession(t.Context(), run, e.member.ID, ResumeOptions{}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the resumed session's conversation", func() bool { return e.sched.acp.session(run) != nil })
	}
	told := func(coord *fakeCoordinator) []int {
		coord.mu.Lock()
		defer coord.mu.Unlock()
		return slices.Clone(coord.toldRefused)
	}
	t.Run("stopped", func(t *testing.T) {
		t.Parallel()
		e, rt, coord, run := start(t)
		refuseTurns(t, e, rt, run)
		waitFor(t, "the senders told", func() bool { return slices.Equal(told(coord), []int{3}) })
		_, since := e.sched.ProviderRefused(run)
		closed(t, e, run)
		if turns, _ := e.sched.ProviderRefused(run); turns != 0 {
			t.Fatalf("the ended session still answers %d refused turns", turns)
		}
		resume(t, e, run)
		waitRefusalReason(t, e, e.sched, run, "The model provider refused 3 turns in a row")
		// A parent's notice is keyed by when the wakes stopped.
		if turns, now := e.sched.ProviderRefused(run); turns != 3 || !now.Equal(since) || e.sched.Wakeable(run) {
			t.Fatalf("the resumed session has %d refused turns since %v, want 3 since %v and no wake", turns, now, since)
		}
		rt.fixture.ProviderRefuses.Store(true)
		say(t, e, e.sched, run, "refused again")
		waitRefusalReason(t, e, e.sched, run, "The model provider refused 4 turns in a row")
		if got := told(coord); !slices.Equal(got, []int{3}) {
			t.Fatalf("the senders were told %v, want once", got)
		}
		rt.fixture.ProviderRefuses.Store(false)
		say(t, e, e.sched, run, "say pong")
		waitFor(t, "the count over", func() bool { turns, _ := e.sched.ProviderRefused(run); return turns == 0 })
		closed(t, e, run)
		resume(t, e, run)
		waitFor(t, "the session woken by mail again", func() bool { return e.sched.Wakeable(run) })
	})
	t.Run("below the stop", func(t *testing.T) {
		t.Parallel()
		e, rt, coord, run := start(t)
		rt.fixture.ProviderRefuses.Store(true)
		for i := range refusedTurnsStop - 1 {
			say(t, e, e.sched, run, "refused")
			waitItems(t, e.sched, run, "the refused turn", turnEnded("refusal", i+1))
			waitRefusalReason(t, e, e.sched, run, "turn ended: refusal")
		}
		closed(t, e, run)
		resume(t, e, run)
		waitFor(t, "the resumed session idle", func() bool { return e.sched.Wakeable(run) })
		say(t, e, e.sched, run, "refused")
		waitRefusalReason(t, e, e.sched, run, "The model provider refused 3 turns in a row")
		waitFor(t, "the senders told", func() bool { return slices.Equal(told(coord), []int{3}) })
	})
	t.Run("a prompt the close cut off", func(t *testing.T) {
		t.Parallel()
		e, rt, coord, run := start(t)
		rt.fixture.ProviderRefuses.Store(true)
		for i := range refusedTurnsStop - 1 {
			say(t, e, e.sched, run, "refused")
			waitItems(t, e.sched, run, "the refused turn", turnEnded("refusal", i+1))
			waitRefusalReason(t, e, e.sched, run, "turn ended: refusal")
		}
		rt.fixture.ProviderRefuses.Store(false)
		say(t, e, e.sched, run, acpmock.PromptWait)
		e.waitAgentWorking(t, run)
		closed(t, e, run)
		resume(t, e, run)
		waitFor(t, "the resumed session idle", func() bool { return e.sched.Wakeable(run) })
		rt.fixture.ProviderRefuses.Store(true)
		say(t, e, e.sched, run, "refused")
		waitItems(t, e.sched, run, "the refused turn after the resume", turnEnded("refusal", refusedTurnsStop))
		waitRefusalReason(t, e, e.sched, run, "turn ended: refusal")
		if got := told(coord); len(got) != 0 {
			t.Fatalf("the senders were told %v, want none: the streak was broken", got)
		}
	})
	t.Run("another conversation", func(t *testing.T) {
		t.Parallel()
		e, rt, _, run := start(t)
		refuseTurns(t, e, rt, run)
		closed(t, e, run)
		if err := e.db.SetRunAgentSession(t.Context(), run, "another"); err != nil {
			t.Fatal(err)
		}
		resume(t, e, run)
		waitFor(t, "the resumed session woken by mail", func() bool { return e.sched.Wakeable(run) })
	})
	t.Run("another login", func(t *testing.T) {
		t.Parallel()
		e, rt, _, _, second := newLoginMoveEnv(t, enhancedClaude)
		rt.fixture.ProviderRefuses = new(atomic.Bool)
		run := e.launchClaudeACP(t, "say pong").ID
		waitItems(t, e.sched, run, "the task's turn", turnEnded("end_turn", 1))
		refuseTurns(t, e.testEnv, rt, run)
		closed(t, e.testEnv, run)
		if _, err := e.sched.ResumeSession(t.Context(), run, e.member.ID, ResumeOptions{Account: &second}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the resumed session woken by mail", func() bool { return e.sched.acp.session(run) != nil && e.sched.Wakeable(run) })
	})
}

// Refusals show between prompt turns while background tasks run on.
func TestRefusedTurnsShowWhileBackgroundTasksRun(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	rt.fixture.ProviderRefuses = new(atomic.Bool)
	withCoordination(t, e)
	run := e.launchClaudeACP(t, acpmock.PromptHold).ID
	waitItems(t, e.sched, run, "the task's turn", turnEnded("end_turn", 1))
	rt.fixture.ProviderRefuses.Store(true)
	for i := range refusedTurnsStop {
		say(t, e, e.sched, run, "refused")
		waitItems(t, e.sched, run, "the refused turn", turnEnded("refusal", i+1))
	}
	waitRefusalReason(t, e, e.sched, run, "The model provider refused 3 turns in a row")
	if !e.sched.acp.session(run).State().Background {
		t.Fatalf("the background task ended: %+v", e.sched.acp.session(run).State())
	}
	rt.fixture.ProviderRefuses.Store(false)
	say(t, e, e.sched, run, acpmock.PromptWait)
	waitFor(t, "the turn in flight shown", func() bool {
		row, err := e.db.GetRun(t.Context(), run)
		return err == nil && row.Activity == domain.ActivityWorking && !strings.HasPrefix(row.Reason, domain.ProviderRefusedReasonPrefix)
	})
}

// A sleeping session whose wake starts a new conversation by itself, as its
// agent restores none, has the one that was asked for.
func TestANewConversationTheWakeStartedIsTheOneAskedFor(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t, func(cfg *Config) { cfg.RunSleepAfter, cfg.sleepAnyAgent = 10*time.Millisecond, true })
	rt.fixture.ProviderRefuses = new(atomic.Bool)
	run, _ := e.launchTalked(t)
	refuseTurns(t, e, rt, run)
	e.sleepRun(t, run)
	forgetConversations(rt)
	rt.fixture.SessionNew = json.RawMessage(`{"sessionId":"second"}`)
	if restored, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, true); err != nil || restored {
		t.Fatalf("a new conversation: restored %t, %v", restored, err)
	}
	row, err := e.db.GetRun(t.Context(), run)
	if turns, _ := e.sched.ProviderRefused(run); err != nil || row.HarnessSessionID != "second" || turns != 0 || startedAnew(rt) != 2 {
		t.Fatalf("the session records %q, %v, with %d refused turns and %d conversations started, want second, 0 and 2", row.HarnessSessionID, err, turns, startedAnew(rt))
	}
}

// forgettingStore calls forgets as a session's recorded conversation is
// cleared.
type forgettingStore struct {
	store.Store
	forgets func()
}

func (s *forgettingStore) SetRunAgentSession(ctx context.Context, run domain.RunID, session string) error {
	if session == "" && s.forgets != nil {
		s.forgets()
	}
	return s.Store.SetRunAgentSession(ctx, run, session)
}

// A prompt typed while a new conversation takes the place of the open one
// reaches the new one.
func TestAPromptTypedAsANewConversationStartsReachesIt(t *testing.T) {
	t.Parallel()
	st := &forgettingStore{}
	e, rt := newACPEnv(t, func(cfg *Config) { st.Store, cfg.Store = cfg.Store, st })
	rt.fixture.ProviderRefuses = new(atomic.Bool)
	run, _ := e.launchTalked(t)
	refuseTurns(t, e, rt, run)
	old := rt.all()[0]
	before := len(old.wire.prompts(t))
	var typed error
	st.forgets = func() {
		_, typed = e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "typed meanwhile"}, false, nil)
	}
	if _, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, true); err != nil || typed != nil {
		t.Fatalf("the new conversation: %v; the prompt: %v", err, typed)
	}
	agent := rt.all()[len(rt.all())-1]
	waitFor(t, "the prompt at the new agent", func() bool { return len(agent.wire.prompts(t)) == 1 })
	if sent := textOf(agent.wire.prompts(t)[0]); sent[0] != "typed meanwhile" || len(old.wire.prompts(t)) != before {
		t.Fatalf("the new agent got %q and the old one %d more prompts, want what was typed and none", sent, len(old.wire.prompts(t))-before)
	}

	// A turn that began first is not cut off.
	refuseAgain := e.sched.acp.session(run)
	waitItems(t, e.sched, run, "the typed prompt's turn", turnEnded("end_turn", 2))
	say(t, e, e.sched, run, acpmock.PromptWait)
	if refuseAgain.CloseIdle() {
		t.Fatal("a session with a turn in flight closed as idle")
	}
}

// A receipt asks every session for its refusals, so the answer waits for no
// write made under the scheduler's lock.
func TestProviderRefusedTakesNoSchedulerLock(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t)
	run, _ := e.launchTalked(t)
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	answered := make(chan struct{})
	go func() {
		e.sched.ProviderRefused(run)
		close(answered)
	}()
	select {
	case <-answered:
	case <-time.After(5 * time.Second):
		t.Fatal("ProviderRefused waited for the scheduler's lock")
	}
}

// A turn that leaves the session refused forwards no last message to its
// parent, which has a notice of its own; one below the stop does.
func TestARefusedChildForwardsNoProvisionalReport(t *testing.T) {
	shortProvisionalGrace(t)
	e, rt := newACPEnv(t)
	rt.fixture.ProviderRefuses = new(atomic.Bool)
	coord, _ := withCoordination(t, e)
	parent := e.launchACP(t, "")
	child := launchChildRun(t, e, parent, "fake", domain.LaunchACP).ID
	waitItems(t, e.sched, child, "the task's turn", turnEnded("end_turn", 1))
	e.waitStoreStatus(t, child, domain.RunNeedsAttention)
	forwarded := func(n int) {
		t.Helper()
		waitFor(t, "the last message at the parent", func() bool { return len(coord.provisionalReports()) == n })
	}
	forwarded(1)
	rt.fixture.ProviderRefuses.Store(true)
	for i := range refusedTurnsStop {
		say(t, e, e.sched, child, "refused")
		waitItems(t, e.sched, child, "the refused turn", turnEnded("refusal", i+1))
		if i+1 < refusedTurnsStop {
			forwarded(i + 2)
		}
	}
	waitRefusalReason(t, e, e.sched, child, "The model provider refused 3 turns in a row")
	// A follow-up turn of background work ends with end_turn.
	e.sched.mu.Lock()
	entry := e.sched.runs[child]
	e.sched.mu.Unlock()
	e.sched.acp.turnState(entry, e.sched.acp.current(child), false, acphost.TurnState{Reason: "end_turn"})
	time.Sleep(provisionalGrace * 3 / 2)
	if calls := coord.provisionalReports(); len(calls) != refusedTurnsStop {
		t.Fatalf("%d last messages forwarded, want none for the turn that stopped the wakes: %+v", len(calls), calls)
	}
}

// A log from before it named each prompt's message knows them by their whole
// text: every message of a text that was refused once is left out.
func TestTheBriefLeavesOutRefusedPromptsTheLogDoesNotName(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	rt.fixture.ProviderRefuses = new(atomic.Bool)
	run, _ := e.launchTalked(t)
	at := time.Now().Add(-time.Hour)
	for i, sent := range []struct {
		text    string
		refused bool
	}{{"continue with the parser", false}, {"continue", true}, {"check the tests", true}, {"check the tests", false}} {
		rt.fixture.ProviderRefuses.Store(sent.refused)
		// With no message id the prompt is recorded as before.
		say(t, e, e.sched, run, sent.text)
		waitItems(t, e.sched, run, "the turn", func(items []acphost.Item) bool {
			return turnEnded("refusal", 1)(items) && i > 0 || turnEnded("end_turn", 2)(items)
		})
		waitFor(t, "the session idle", func() bool { return e.sched.IdleEnhanced(run) })
		m := &store.RoomMessage{WorkspaceID: e.ws.ID, RunID: run, ActorID: e.member.ID, Kind: store.RoomMessageSteerRequest, Body: sent.text,
			IdempotencyKey: fmt.Sprint(i), CreatedAt: at.Add(time.Duration(i) * time.Minute)}
		if _, err := e.db.CreateClaimedRoomMessage(t.Context(), m); err != nil {
			t.Fatal(err)
		}
		if err := e.db.TransitionRoomMessage(t.Context(), m.ID, store.RoomMessageSent, &m.CreatedAt, nil); err != nil {
			t.Fatal(err)
		}
	}
	row, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	text, left := e.sched.conversationBrief(t.Context(), row, time.Time{})
	const line = "3 earlier messages are not carried into this conversation. The model provider refused a message with the same words."
	if left != line || !strings.Contains(text, "    continue with the parser\n") || strings.Contains(text, "    continue\n") ||
		strings.Contains(text, "    check the tests\n") ||
		!strings.Contains(text, "\n"+line+"\n") {
		t.Fatalf("the brief says %q, want the messages of the two refused texts and nothing else:\n%s", left, text)
	}
}

// A message queued behind a turn and the same text steered into that turn
// are delivered in the other order than they were written, which a log that
// names no message does not tell: neither is carried when one was refused.
func TestTheBriefCarriesNoRefusedPromptOfAnAmbiguousText(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t)
	run, _ := e.launchTalked(t)
	say(t, e, e.sched, run, acpmock.PromptWait)
	e.waitAgentWorking(t, run)
	for i, sent := range []struct {
		steer   bool
		outcome string
	}{{false, acphost.OutcomeQueued}, {true, acphost.OutcomeInjected}} {
		outcome, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptProviderRefusal}, sent.steer, nil)
		if err != nil || outcome != sent.outcome {
			t.Fatalf("message %d: %q, %v, want %q", i, outcome, err, sent.outcome)
		}
		at := time.Now().Add(time.Duration(i-10) * time.Minute)
		m := &store.RoomMessage{WorkspaceID: e.ws.ID, RunID: run, ActorID: e.member.ID, Kind: store.RoomMessageSteerRequest, Body: acpmock.PromptProviderRefusal,
			IdempotencyKey: fmt.Sprint(i), CreatedAt: at}
		if _, err = e.db.CreateClaimedRoomMessage(t.Context(), m); err != nil {
			t.Fatal(err)
		}
		if err = e.db.TransitionRoomMessage(t.Context(), m.ID, store.RoomMessageSent, &at, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.sched.ACPCancel(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	items := waitItems(t, e.sched, run, "the queued message refused", turnEnded("refusal", 1))
	if !turnEnded("cancelled", 1)(items) {
		t.Fatal("the turn the message was steered into was not cancelled")
	}
	row, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	const line = "2 earlier messages are not carried into this conversation. The model provider refused a message with the same words."
	if text, left := e.sched.conversationBrief(t.Context(), row, time.Time{}); left != line || strings.Contains(text, "    "+acpmock.PromptProviderRefusal) ||
		!strings.Contains(text, "\n"+line+"\n") {
		t.Fatalf("the brief says %q, want both messages of the text:\n%s", left, text)
	}
}

func TestTheLineOfWhatABriefLeavesOut(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		n      int
		byText bool
		want   string
	}{
		{1, false, "1 earlier message is not carried into this conversation because the model provider refused it."},
		{2, false, "2 earlier messages are not carried into this conversation because the model provider refused them."},
		{1, true, "1 earlier message is not carried into this conversation. The model provider refused a message with the same words."},
		{2, true, "2 earlier messages are not carried into this conversation. The model provider refused a message with the same words."},
	} {
		if got := notCarriedLine(tc.n, tc.byText); got != tc.want {
			t.Errorf("%d left out, by text %t: %q, want %q", tc.n, tc.byText, got, tc.want)
		}
	}
}

// A refused message an unwind removed is out of the conversation already: the
// brief carries neither, and counts only the one the refusal leaves out.
func TestTheBriefDoesNotCountAnUnwoundRefusedMessage(t *testing.T) {
	t.Parallel()
	e, rt, run := unwindEnv(t, "say pong")
	rt.fixture.ProviderRefuses = new(atomic.Bool)
	if err := e.sched.acp.stopAdapter(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	e.sched.acp.connect(t.Context(), e.sched.runs[run], openRestore)
	rt.fixture.ProviderRefuses.Store(true)
	for i, text := range []string{"refused and kept", "refused and unwound"} {
		if _, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: text, MessageID: e.sending(t, run, text)}, false, nil); err != nil {
			t.Fatal(err)
		}
		waitItems(t, e.sched, run, "the refused turn", turnEnded("refusal", i+1))
		waitRefusalReason(t, e, e.sched, run, "turn ended: refusal")
	}
	brief := func() (string, string) {
		t.Helper()
		row, err := e.db.GetRun(t.Context(), run)
		if err != nil {
			t.Fatal(err)
		}
		return e.sched.conversationBrief(t.Context(), row, time.Time{})
	}
	if text, line := brief(); line != notCarriedLine(2, false) || strings.Contains(text, "refused and") {
		t.Fatalf("before the unwind the brief says %q, want 2 left out:\n%s", line, text)
	}
	if err := e.sched.Unwind(t.Context(), run, e.member.ID, e.seqOf(t, run, prompted("refused and unwound")), false, false, admitNow); err != nil {
		t.Fatal(err)
	}
	if text, line := brief(); line != notCarriedLine(1, false) || strings.Contains(text, "refused and") {
		t.Fatalf("after the unwind the brief says %q, want 1 left out:\n%s", line, text)
	}
}
