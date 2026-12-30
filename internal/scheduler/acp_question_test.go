package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
)

const heldQuestion = "needs input: which region?"

func mailTurnEnded(items []acphost.Item) bool {
	return slices.ContainsFunc(items, func(it acphost.Item) bool {
		return it.Kind == acphost.KindMessage && it.Message.Role == "user" && it.Message.Text == "unread mail"
	}) && turnEnded("end_turn", 2)(items)
}

func (e *testEnv) askWhileHeld(t *testing.T, run domain.RunID) {
	t.Helper()
	waitFor(t, "the session to report its task", func() bool {
		r, err := e.db.GetRun(t.Context(), run)
		return err == nil && r.Reason == "working in background: 1 task"
	})
	if err := e.sched.ReportNeedsInput(t.Context(), run, "needs-input-1", "which region?", time.Now()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the question", func() bool {
		r, err := e.db.GetRun(t.Context(), run)
		return err == nil && r.Status == domain.RunNeedsAttention && r.Reason == heldQuestion
	})
}

func TestEnhancedClaudeRunWakesForMailWhileATaskIsHeldAfterAPromptTurn(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t)
	coord, _ := withCoordination(t, e)
	var mail sync.Once
	coord.mu.Lock()
	coord.onWake = func(r domain.RunID) {
		if e.sched.IdleEnhanced(r) {
			mail.Do(func() { go func() { _ = e.sched.WakeEnhanced(context.Background(), r, "unread mail") }() })
		}
	}
	coord.mu.Unlock()
	run := e.launchClaudeACP(t, acpmock.PromptHold)
	waitItems(t, e.sched, run.ID, "the mail prompt", mailTurnEnded)
	if !e.sched.acp.session(run.ID).State().Background {
		t.Fatal("the held task ended before the mail prompt")
	}
}

func TestEnhancedClaudeRunKeepsAQuestionThroughAMailPromptTurn(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t)
	withCoordination(t, e)
	sub := e.subscribe(t)
	run := e.launchClaudeACP(t, acpmock.PromptHold)
	e.askWhileHeld(t, run.ID)
	trail := e.statusTrail(t, sub, run.ID, func(trail []events.RunStatusPayload) bool {
		return statusIndex(trail, domain.RunNeedsAttention, heldQuestion) >= 0
	})

	if err := e.sched.WakeEnhanced(t.Context(), run.ID, "unread mail"); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "the mail prompt turn", mailTurnEnded)
	waitFor(t, "the mail turn to settle", func() bool { return !e.sched.acp.session(run.ID).State().TurnInFlight })
	trail = append(trail, e.runStatusEvents(sub, run.ID)...)
	for _, p := range trail[statusIndex(trail, domain.RunNeedsAttention, heldQuestion):] {
		if p.To != domain.RunNeedsAttention || p.Reason != heldQuestion {
			t.Fatalf("status events %+v, want nothing to move the session off its question", trail)
		}
	}
	if r, err := e.db.GetRun(t.Context(), run.ID); err != nil || r.Status != domain.RunNeedsAttention || r.Reason != heldQuestion {
		t.Fatalf("run = %+v, %v; want the question kept through the mail turn", r, err)
	}
}

func TestEnhancedClaudeRunQuestionClearsWhenAMemberMessageReachesTheAgent(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t)
	withCoordination(t, e)
	run := e.launchClaudeACP(t, acpmock.PromptHold)
	e.askWhileHeld(t, run.ID)
	if err := e.sched.WakeEnhanced(t.Context(), run.ID, acpmock.PromptDemo); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the paced mail turn", func() bool { return e.sched.acp.session(run.ID).State().TurnInFlight })
	if r, err := e.db.GetRun(t.Context(), run.ID); err != nil || r.Status != domain.RunNeedsAttention || r.Reason != heldQuestion {
		t.Fatalf("run = %+v, %v; want the question kept while the mail turn runs", r, err)
	}
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "us-east"}, true, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the answer to resume the session", func() bool {
		r, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && r.Status == domain.RunRunning
	})
	if reason := e.idleReason(run.ID); reason != "" {
		t.Fatalf("idle reason %q after the answer reached the agent, want none", reason)
	}
}

func (e *testEnv) idleReason(run domain.RunID) string {
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	return e.sched.runs[run].idleReason
}

func TestEnhancedClaudeRunKeepsAQuestionAskedAfterTheMessageWasSent(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t)
	withCoordination(t, e)
	run := e.launchClaudeACP(t, acpmock.PromptHold)
	e.askWhileHeld(t, run.ID)
	e.sched.mu.Lock()
	asked := e.sched.runs[run.ID].idleReportAt
	e.sched.mu.Unlock()
	if err := e.sched.answerReached(run.ID, asked.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if reason := e.idleReason(run.ID); reason != heldQuestion {
		t.Fatalf("idle reason %q after a message sent before the question reached the agent", reason)
	}
	if err := e.sched.answerReached(run.ID, asked.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if reason := e.idleReason(run.ID); reason != "" {
		t.Fatalf("idle reason %q after the answer reached the agent, want none", reason)
	}
}

func (e *testEnv) waitRunReason(t *testing.T, run domain.RunID, reason string) {
	t.Helper()
	waitFor(t, "the session to need attention because "+reason, func() bool {
		r, err := e.db.GetRun(t.Context(), run)
		return err == nil && r.Status == domain.RunNeedsAttention && r.Reason == reason
	})
}

func TestEnhancedInterruptionKeepsOutstandingReports(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, reason string
		held         bool
	}{
		{"question before turn end", heldQuestion, false},
		{"question shown while tasks run", heldQuestion, true},
		{"blocked before turn end", "blocked: on review", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := newACPEnv(t)
			run := e.launchACP(t, "hello")
			e.waitRunReason(t, run.ID, turnEndedReason)
			s := e.sched
			s.mu.Lock()
			entry := s.runs[run.ID]
			s.mu.Unlock()
			agent := s.acp.current(run.ID)
			state := func(st acphost.TurnState) { s.acp.turnState(entry, agent, false, st) }
			check := func(activity domain.RunActivity, reason string) {
				t.Helper()
				r, err := e.db.GetRun(t.Context(), run.ID)
				if err != nil || r.Activity != activity || r.Reason != reason {
					t.Fatalf("run = %+v, %v; want %s, %q", r, err, activity, reason)
				}
			}
			prompt := acphost.TurnState{Working: true, Reason: "prompt"}
			interrupted := acphost.TurnState{Reason: "interrupted"}
			state(prompt)
			at := time.Now()
			report := func() error {
				if tc.reason == heldQuestion {
					return s.ReportNeedsInput(t.Context(), run.ID, "question-1", "which region?", at)
				}
				return s.ReportBlocked(t.Context(), run.ID, "blocked-1", "on review", at)
			}
			if err := report(); err != nil {
				t.Fatal(err)
			}
			if tc.held {
				state(acphost.TurnState{Working: true, Reason: "background", Tasks: 1})
				check(domain.ActivityNeedsYou, tc.reason)
			}
			state(interrupted)
			check(domain.ActivityNeedsYou, tc.reason)
			state(prompt)
			if tc.reason == heldQuestion {
				check(domain.ActivityNeedsYou, tc.reason)
				if err := s.answerReached(run.ID, at.Add(time.Second)); err != nil {
					t.Fatal(err)
				}
			}
			state(interrupted)
			if err := report(); err != nil {
				t.Fatal(err)
			}
			check(domain.ActivityWaiting, acpInterruptedReason)
		})
	}
}

func TestEnhancedInterruptionDoesNotReshowAQuestionWithAnAcceptedAnswer(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t)
	run := e.launchClaudeACP(t, acpmock.PromptWait)
	e.waitAgentWorking(t, run.ID)
	at := time.Now()
	if err := e.sched.ReportNeedsInput(t.Context(), run.ID, "question-1", "which region?", at); err != nil {
		t.Fatal(err)
	}
	e.sched.promptTaken(run.ID, at.Add(time.Second))
	if err := e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: acpInterruptedReason}); err != nil {
		t.Fatal(err)
	}
	e.sched.finishOverdueReports()
	if r, err := e.db.GetRun(t.Context(), run.ID); err != nil || r.Activity != domain.ActivityWaiting || r.Reason != acpInterruptedReason {
		t.Fatalf("run = %+v, %v; want a quiet interruption after the answer", r, err)
	}
}

func TestEnhancedClaudeRunShowsAQuestionAgainAfterAStopAndAWake(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t)
	withCoordination(t, e)
	run := e.launchClaudeACP(t, acpmock.PromptHold)
	e.askWhileHeld(t, run.ID)
	if err := e.sched.ACPCancel(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	e.waitRunReason(t, run.ID, acpCancelledReason)
	if reason := e.idleReason(run.ID); reason != heldQuestion {
		t.Fatalf("idle reason %q after the stop, want the pending question kept", reason)
	}
	if err := e.sched.WakeEnhanced(t.Context(), run.ID, "unread mail"); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "the mail turn", mailTurnEnded)
	e.waitRunReason(t, run.ID, heldQuestion)
	if reason := e.idleReason(run.ID); reason != heldQuestion {
		t.Fatalf("idle reason %q after the mail turn, want the question kept", reason)
	}
}

func TestEnhancedClaudeRunShowsAQuestionAgainAfterTheSessionEnds(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	withCoordination(t, e)
	run := e.launchClaudeACP(t, acpmock.PromptHold)
	e.askWhileHeld(t, run.ID)
	if _, err := rt.all()[0].Stop(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the ended session's reason", func() bool {
		r, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && r.Status == domain.RunNeedsAttention && strings.HasPrefix(r.Reason, acpEndedReason)
	})
	if reason := e.idleReason(run.ID); reason != heldQuestion {
		t.Fatalf("idle reason %q after the session ended, want the pending question kept", reason)
	}
	if err := e.sched.Pause(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.Resume(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the reopened session", func() bool { return e.sched.IdleEnhanced(run.ID) })
	if err := e.sched.WakeEnhanced(t.Context(), run.ID, "unread mail"); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "the mail turn", mailTurnEnded)
	e.waitRunReason(t, run.ID, heldQuestion)
}

func TestEnhancedClaudeRunQuestionAskedMidTurnClearsWhenAMessageFollows(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t)
	withCoordination(t, e)
	run := e.launchClaudeACP(t, acpmock.PromptWait)
	e.waitAgentWorking(t, run.ID)
	if err := e.sched.ReportNeedsInput(t.Context(), run.ID, "needs-input-1", "which region?", time.Now()); err != nil {
		t.Fatal(err)
	}
	if reason := e.idleReason(run.ID); reason != heldQuestion {
		t.Fatalf("idle reason %q after the question, want it pending", reason)
	}
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "us-east"}, true, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the answer to clear the question", func() bool { return e.idleReason(run.ID) == "" })
	if err := e.sched.ACPCancel(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "the cancelled turn", turnEnded("cancelled", 1))
	e.waitRunReason(t, run.ID, acpCancelledReason)
}

// A warning the session could not record is published beside whatever
// reason the run shows, a reported outcome included, and never in it,
// until the next turn starts.
func TestACPWarningFollowsTheRunsReasonUntilTheNextTurn(t *testing.T) {
	t.Parallel()
	var children *childStore
	e, _ := newACPEnv(t, func(cfg *Config) {
		children = &childStore{Store: cfg.Store}
		cfg.Store = children
	})
	run := e.launchACP(t, "hello")
	e.waitRunReason(t, run.ID, turnEndedReason)
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
	agent := e.sched.acp.current(run.ID)
	const warning = "Codex dismissed questions that could not be recorded for you to see: no space left on device"
	state := func(st acphost.TurnState) func() {
		return func() { e.sched.acp.turnState(entry, agent, false, st) }
	}
	r, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	seq := r.StatusSeq
	sub := e.subscribe(t)
	for _, tc := range []struct {
		name     string
		act      func()
		reason   string
		warning  string
		activity domain.RunActivity
	}{
		{"restored refusal", state(acphost.TurnState{RestoredStop: "refusal"}), acpStoppedReason + "refusal", "", domain.ActivityNeedsYou},
		{"background work", state(acphost.TurnState{Working: true, Reason: "background", Tasks: 1, Agents: 1, Warning: warning}),
			"working in background: 1 task", warning, domain.ActivityWaitingAgents},
		{"interrupted", state(acphost.TurnState{Reason: "interrupted", Warning: warning}), domain.InterruptedReason, warning, domain.ActivityWaiting},
		{"the report reminder refused", func() {
			if _, err := e.sched.applyAgentReportIf(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle},
				func(*supervised) bool { return true }); err != nil {
				t.Fatal(err)
			}
		}, turnEndedReason, warning, domain.ActivityWaiting},
		{"a subsession", func() {
			children.workers.Store(1)
			e.sched.refreshActivities(t.Context())
		}, "waiting for 1 subsession", warning, domain.ActivityWaitingAgents},
		{"the subsession finished", func() {
			children.workers.Store(0)
			e.sched.refreshActivities(t.Context())
		}, turnEndedReason, warning, domain.ActivityWaiting},
		{"a failed turn", state(acphost.TurnState{Failed: errors.New("overloaded")}), acpTurnFailedReason + "overloaded", warning, domain.ActivityFailed},
		{"a reported block", func() {
			if err := e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: "blocked: on review"}); err != nil {
				t.Fatal(err)
			}
		}, "blocked: on review", warning, domain.ActivityNeedsYou},
		{"the next prompt", state(acphost.TurnState{Working: true, Reason: "prompt"}), agentstatus.ReasonResumed, "", domain.ActivityWorking},
		{"its end", state(acphost.TurnState{Reason: "end_turn"}), turnEndedReason, "", domain.ActivityWaiting},
		{"a prompt answered", state(acphost.TurnState{Working: true, Reason: "prompt"}), agentstatus.ReasonResumed, "", domain.ActivityWorking},
		{"the answered turn's end", func() {
			if err := e.sched.ReportAnswered(t.Context(), run.ID, "answered-1", "explained the retry policy", time.Now()); err != nil {
				t.Fatal(err)
			}
			state(acphost.TurnState{Reason: "end_turn", Warning: warning})()
		}, "explained the retry policy", warning, domain.ActivityAnswered},
		{"a prompt that waits", state(acphost.TurnState{Working: true, Reason: "prompt"}), agentstatus.ReasonResumed, "", domain.ActivityWorking},
		{"the waiting turn's end", func() {
			if err := e.sched.ReportWaiting(t.Context(), run.ID, "waiting-1", "", "the build", time.Now()); err != nil {
				t.Fatal(err)
			}
			state(acphost.TurnState{Reason: "end_turn", Warning: warning})()
		}, "the build", warning, domain.ActivityWaitingAgents},
	} {
		tc.act()
		p := nextActivity(t, sub, run.ID, &seq)
		r, err := e.db.GetRun(t.Context(), run.ID)
		if err != nil {
			t.Fatal(err)
		}
		if r.Reason != tc.reason || r.Activity != tc.activity || p.Reason != tc.reason || p.Warning != tc.warning {
			t.Fatalf("%s: the run shows %q, %s and publishes %q beside %q; want %q, %s and %q", tc.name, r.Reason, r.Activity, p.Warning, p.Reason, tc.reason, tc.activity, tc.warning)
		}
		if got := e.sched.Warning(run.ID, r.Activity); got != tc.warning {
			t.Fatalf("%s: a snapshot shows the warning %q, want %q", tc.name, got, tc.warning)
		}
	}
}

// A dismissal the session could not record in a turn that ended without a
// report shows once the report reminder's turn ends, and when wake admission
// refuses the reminder.
func TestACPWarningOfAnUnreportedTurnOutlastsTheReportReminder(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t, withServerBinary(fakeServerBinary(t, "#!/bin/sh\necho cloudfield\n")))
	coord, _ := withCoordination(t, e)
	var reminders atomic.Int32
	var refuse atomic.Bool
	coord.remind = func(ctx context.Context, run domain.RunID, prompt string) error {
		reminders.Add(1)
		if refuse.Load() {
			return errors.New("session is protected")
		}
		return e.sched.Wake(ctx, run, prompt)
	}
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the reminder's turn", turnEnded("end_turn", 2))
	e.waitRunReason(t, run.ID, turnEndedReason)
	if err := e.sched.acp.session(run.ID).Log().Close(); err != nil {
		t.Fatal(err)
	}
	const warning = "Codex dismissed questions that could not be recorded for you to see: acphost: record notice: acphost: item log closed"
	for i, refused := range []bool{false, true} {
		refuse.Store(refused)
		if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptAskAsync}, false, nil); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "the report reminder", func() bool { return reminders.Load() == int32(i+2) })
		waitFor(t, fmt.Sprintf("the warning after a reminder refused %v", refused), func() bool {
			r, err := e.db.GetRun(t.Context(), run.ID)
			return err == nil && r.Status == domain.RunNeedsAttention && r.Reason == turnEndedReason && e.sched.Warning(run.ID, r.Activity) == warning
		})
	}
}
