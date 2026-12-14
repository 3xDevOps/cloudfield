package scheduler

import (
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// On a Standard session whose reporter starts a turn only for a prompt, a
// working report that starts none, as a mail wake's turn, keeps the shown
// needs-input question: the run stays at needs attention with it, the
// question stays open, and the turn counts as the agent at work. The next
// prompt's turn answers it. A reporter that does not say so keeps every
// working report an answer.
func TestMailWakeTurnKeepsTheNeedsInputQuestion(t *testing.T) {
	t.Parallel()
	e := newReportingEnv(t, nil)
	ctx := t.Context()
	run, _ := e.launchReporting(t)
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	report := func(r agentstatus.Report) {
		t.Helper()
		if err := e.sched.ReportAgentState(ctx, run.ID, r); err != nil {
			t.Fatalf("report %s: %v", r.State, err)
		}
	}
	ask := func(key string, promptTurns bool) *store.Question {
		t.Helper()
		if err := e.sched.ReportNeedsInput(ctx, run.ID, key, "which region?", time.Now()); err != nil {
			t.Fatalf("ReportNeedsInput: %v", err)
		}
		q := &store.Question{RunID: run.ID, Source: store.QuestionFromNeedsInput, IdempotencyKey: "needs-input:" + key, Text: "which region?", Urgency: protocol.QuestionUrgencyBlocking}
		if _, err := e.db.CreateQuestion(ctx, q, 0); err != nil {
			t.Fatal(err)
		}
		idle := waitingForInput
		idle.PromptTurns = promptTurns
		report(idle)
		e.waitRunReason(t, run.ID, heldQuestion)
		return q
	}
	state := func(q *store.Question) string {
		t.Helper()
		got, err := e.db.QuestionByID(ctx, q.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got.State
	}

	q := ask("k1", true)
	report(agentstatus.Report{State: agentstatus.Working, PromptTurns: true})
	report(agentstatus.Report{State: agentstatus.Working, PromptTurns: true})
	r, err := e.db.GetRun(ctx, run.ID)
	if err != nil || r.Status != domain.RunNeedsAttention || r.Reason != heldQuestion || state(q) != protocol.QuestionOpen {
		t.Fatalf("run %+v, %v, question %s; want the question kept through a turn no prompt started", r, err, state(q))
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
	if !e.sched.agentAtWork(entry) {
		t.Fatal("the agent working under a kept question is not at work")
	}
	if sc, err := e.sched.readSidecar(run.ID); err != nil || !sc.PromptTurns {
		t.Fatalf("sidecar %+v, %v; want prompt_turns kept for a restart", sc, err)
	}
	report(agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle, PromptTurns: true})
	if got := state(q); got != protocol.QuestionOpen {
		t.Fatalf("question %s after the turn ended, want open", got)
	}
	report(agentstatus.Report{State: agentstatus.Working, TurnStart: true, PromptTurns: true})
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	if got := state(q); got != protocol.QuestionSuperseded {
		t.Fatalf("question %s after a prompt's turn, want superseded", got)
	}

	q = ask("k2", false)
	report(agentstatus.Report{State: agentstatus.Working})
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	if got := state(q); got != protocol.QuestionSuperseded {
		t.Fatalf("question %s after a working report from a reporter without prompt_turns, want superseded", got)
	}
}
