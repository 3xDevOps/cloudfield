package scheduler

import (
	"encoding/json"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
)

// replacedUnasked fails unless run's conversation is open in s as next, with
// nobody asked, and the timeline names the one it replaced and why.
func replacedUnasked(t *testing.T, e *testEnv, s *Scheduler, sub events.Subscription, run domain.RunID, earlier, next string) {
	t.Helper()
	waitFor(t, "a new conversation in place of the one that never had a message", func() bool {
		sess := s.acp.session(run)
		return sess != nil && sess.SessionID() == next
	})
	if state := s.Sleep(run); state.AsleepSince != nil || state.ConversationError != "" {
		t.Fatalf("the session is %+v, want awake and asking nobody", state)
	}
	row, err := e.db.GetRun(t.Context(), run)
	if err != nil || row.HarnessSessionID != next || strings.HasPrefix(row.Reason, acpFailedReason) {
		t.Fatalf("the session records conversation %q with reason %q, %v, want %s and no failure", row.HarnessSessionID, row.Reason, err, next)
	}
	want := "started a new conversation: " + earlier + " never had a message, and the agent did not restore it"
	for {
		if note := waitTimelineEvent(t, sub, run, events.TimelineNote).Payload.(events.TimelinePayload).Message; note == want {
			return
		} else if strings.Contains(note, "new conversation") {
			t.Fatalf("the timeline says %q, want %q", note, want)
		}
	}
}

func TestAConversationThatNeverHadAMessageIsReplacedWithoutAsking(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		opts   []func(*Config)
		reopen func(t *testing.T, e *testEnv, rt *acpRuntime, run domain.RunID) *Scheduler
	}{
		{"a killed agent", []func(*Config){hostMemoryAvailable(16 << 30)}, func(t *testing.T, e *testEnv, rt *acpRuntime, _ domain.RunID) *Scheduler {
			killAgent(t, rt.all()[0])
			return e.sched
		}},
		{"a server restart", nil, func(t *testing.T, e *testEnv, rt *acpRuntime, _ domain.RunID) *Scheduler {
			return e.restartAfter(t, func() { rt.dropAdapters(t) })
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, rt, lose := newLosingEnv(t, tc.opts...)
			run := e.launchACP(t, "").ID
			earlier := e.sched.acp.session(run).SessionID()
			sub := e.subscribe(t)
			lose.Store(true)
			rt.fixture.SessionNew = json.RawMessage(`{"sessionId":"second"}`)
			s := tc.reopen(t, e, rt, run)
			replacedUnasked(t, e, s, sub, run, earlier, "second")
			// Nothing came before it, so it is told of no earlier one.
			if _, err := s.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "say pong"}, false, nil); err != nil {
				t.Fatal(err)
			}
			execs := rt.all()
			agent := execs[len(execs)-1]
			waitFor(t, "the message at the new agent", func() bool { return len(agent.wire.prompts(t)) == 1 })
			if sent := textOf(agent.wire.prompts(t)[0]); slices.ContainsFunc(sent, func(text string) bool { return strings.Contains(text, "could not be continued") }) {
				t.Fatalf("the first prompt is %q, want no brief of an earlier conversation", sent)
			}
		})
	}
}

// The agent's terminal took turns the session's log does not hold, so a
// conversation it held is never taken for one without a message.
func TestAConversationTheTerminalHeldStillWaitsForAPerson(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t, hostMemoryAvailable(16<<30))
	lose := new(atomic.Bool)
	e.rt.fixture.LoseSessions = lose
	run := e.launch(t, "", domain.LaunchACP).ID
	e.opened(t, run)
	conversation := e.sched.acp.session(run).SessionID()
	for _, mode := range []domain.LaunchMode{domain.LaunchTUI, domain.LaunchACP} {
		if err := e.sched.SwitchMode(t.Context(), run, e.member.ID, mode, admitNow); err != nil {
			t.Fatalf("switch to %s: %v", mode, err)
		}
	}
	lose.Store(true)
	execs := e.rt.all()
	killAgent(t, execs[len(execs)-1])
	waitFor(t, "the session waiting for a person", func() bool {
		return strings.Contains(e.sched.Sleep(run).ConversationError, "restore conversation "+conversation)
	})
	if row, err := e.db.GetRun(t.Context(), run); err != nil || row.HarnessSessionID != conversation {
		t.Fatalf("the session records conversation %q, %v, want %s untouched", row.HarnessSessionID, err, conversation)
	}
	if n := startedAnew(e.rt); n != 1 {
		t.Fatalf("%d agents were asked for a new conversation, want the launch's alone", n)
	}
}

func TestANewConversationSurvivesASleepBeforeItsFirstMessage(t *testing.T) {
	t.Parallel()
	e, rt, lose := newLosingEnv(t, func(cfg *Config) { cfg.RunSleepAfter, cfg.sleepAnyAgent = time.Nanosecond, true })
	run, conversation := e.launchTalked(t)
	lose.Store(true)
	e.sleepRun(t, run)
	if err := e.sched.WakeRun(t.Context(), run, e.member.ID); err != nil {
		t.Fatal(err)
	}
	waitsForAPerson(t, e, rt, e.sched, run, conversation)
	rt.fixture.SessionNew = json.RawMessage(`{"sessionId":"second"}`)
	if _, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, true); err != nil {
		t.Fatalf("starting a new conversation: %v", err)
	}

	sub := e.subscribe(t)
	rt.fixture.SessionNew = json.RawMessage(`{"sessionId":"third"}`)
	e.sleepRun(t, run)
	if err := e.sched.WakeRun(t.Context(), run, e.member.ID); err != nil {
		t.Fatal(err)
	}
	replacedUnasked(t, e, e.sched, sub, run, "second", "third")
	execs := rt.all()
	agent := execs[len(execs)-1]
	if methods := agent.agent.Methods(); !slices.Contains(methods, acp.AgentMethodSessionNew) {
		t.Fatalf("the woken agent was asked %v, want a new conversation", methods)
	}
	if _, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "carry on"}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the message at the new agent", func() bool { return len(agent.wire.prompts(t)) == 1 })
	if sent := textOf(agent.wire.prompts(t)[0]); len(sent) != 2 || sent[0] != "carry on" || !strings.Contains(sent[1], "already worked on:\n    say pong") {
		t.Fatalf("the new conversation's first prompt is %q, want the message, then the brief", sent)
	}
}

// A session that ran its task in the agent's terminal has no turn in its
// item log. The conversation a person starts in place of the one it lost is
// still a replacement: it is never sent the task again, and its first
// message carries the brief, whatever restarts before that.
func TestANewConversationAfterTheTerminalRanTheTaskIsNotSentItAgain(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	lose := new(atomic.Bool)
	e.rt.fixture.LoseSessions = lose
	run := e.launch(t, "fix the bug", domain.LaunchTUI).ID
	if err := e.sched.ReportAgentState(t.Context(), run, agentstatus.Report{State: agentstatus.Working, SessionID: "tui-session"}); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.SwitchMode(t.Context(), run, e.member.ID, domain.LaunchACP, admitNow); err != nil {
		t.Fatalf("switch to Enhanced: %v", err)
	}
	lose.Store(true)
	execs := e.rt.all()
	killAgent(t, execs[len(execs)-1])
	waitFor(t, "the session waiting for a person", func() bool {
		return strings.Contains(e.sched.Sleep(run).ConversationError, "restore conversation tui-session")
	})
	e.rt.fixture.SessionNew = json.RawMessage(`{"sessionId":"second"}`)
	if _, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, true); err != nil {
		t.Fatalf("starting a new conversation: %v", err)
	}
	lose.Store(false)
	s := e.restartAfter(t, func() { e.rt.dropAdapters(t) })
	waitFor(t, "the new conversation restored", func() bool {
		sess := s.acp.session(run)
		return sess != nil && sess.SessionID() == "second"
	})
	execs = e.rt.all()
	for _, agent := range execs {
		if prompts := agent.wire.prompts(t); len(prompts) != 0 {
			t.Fatalf("an agent was sent %q, want nothing before a person writes", textOf(prompts[0]))
		}
	}
	if _, err := s.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "carry on"}, false, nil); err != nil {
		t.Fatal(err)
	}
	agent := execs[len(execs)-1]
	waitFor(t, "the message at the new agent", func() bool { return len(agent.wire.prompts(t)) == 1 })
	if sent := textOf(agent.wire.prompts(t)[0]); len(sent) != 2 || sent[0] != "carry on" || !strings.Contains(sent[1], "already worked on:\n    fix the bug") {
		t.Fatalf("the new conversation's first prompt is %q, want the message, then the brief", sent)
	}
}
