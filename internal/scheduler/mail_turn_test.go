package scheduler

import (
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// A turn a native hook woke a Standard session for, to read mail, does not
// answer the needs-input question it shows: the question stays until the
// turn after it, a member's message, or the next idle report of a wake that
// started no turn.
func TestHookMailTurnKeepsTheNeedsInputQuestion(t *testing.T) {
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
	working := agentstatus.Report{State: agentstatus.Working}
	ask := func(key string) *store.Question {
		t.Helper()
		if err := e.sched.ReportNeedsInput(ctx, run.ID, key, "which region?", time.Now()); err != nil {
			t.Fatalf("ReportNeedsInput: %v", err)
		}
		q := &store.Question{RunID: run.ID, Source: store.QuestionFromNeedsInput, IdempotencyKey: "needs-input:" + key, Text: "which region?", Urgency: protocol.QuestionUrgencyBlocking}
		if _, err := e.db.CreateQuestion(ctx, q, 0); err != nil {
			t.Fatal(err)
		}
		report(waitingForInput)
		e.waitRunReason(t, run.ID, heldQuestion)
		return q
	}
	kept := func(q *store.Question, when string) {
		t.Helper()
		got, err := e.db.QuestionByID(ctx, q.ID)
		if err != nil {
			t.Fatal(err)
		}
		r, err := e.db.GetRun(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.State != protocol.QuestionOpen || r.Status != domain.RunNeedsAttention || r.Reason != heldQuestion {
			t.Fatalf("%s: question %s, run %s %q; want the question kept", when, got.State, r.Status, r.Reason)
		}
	}
	answered := func(q *store.Question, when string) {
		t.Helper()
		e.waitStoreStatus(t, run.ID, domain.RunRunning)
		got, err := e.db.QuestionByID(ctx, q.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.State != protocol.QuestionSuperseded {
			t.Fatalf("%s: question %s, want superseded", when, got.State)
		}
	}

	q := ask("k1")
	e.sched.MarkMailTurn(run.ID)
	report(working)
	report(working)
	kept(q, "mail turn")
	report(waitingForInput)
	kept(q, "mail turn's end")
	report(working)
	answered(q, "the turn after the mail turn")

	q = ask("k2")
	e.sched.MarkMailTurn(run.ID)
	report(waitingForInput)
	report(working)
	answered(q, "a turn after a wake that started none")

	q = ask("k3")
	e.sched.MarkMailTurn(run.ID)()
	report(working)
	answered(q, "a turn after a wake that was not sent")

	q = ask("k4")
	e.sched.MarkMailTurn(run.ID)
	report(working)
	kept(q, "mail turn")
	if _, err := e.sched.Inject(ctx, run.ID, e.member.ID, domain.AgentPrompt{Text: "us-east"}, false, nil); err != nil {
		t.Fatal(err)
	}
	report(working)
	answered(q, "a member's message during the mail turn")
}
