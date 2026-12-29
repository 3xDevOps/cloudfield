package scheduler

import (
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// An answer typed into a Standard session's terminal settles its
// needs-input question: the working report that follows the shown question
// supersedes it, so a session that then ends does not list it as
// unanswered. A working report before the question shows, and any with the
// questions setting off, leaves it open.
func TestTypedAnswerSettlesTheNeedsInputQuestion(t *testing.T) {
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
	ask := func(key string) *store.Question {
		t.Helper()
		if err := e.sched.ReportNeedsInput(ctx, run.ID, key, "which region?", time.Now()); err != nil {
			t.Fatalf("ReportNeedsInput: %v", err)
		}
		q := &store.Question{RunID: run.ID, Source: store.QuestionFromNeedsInput, IdempotencyKey: "needs-input:" + key, Text: "which region?", Urgency: protocol.QuestionUrgencyBlocking}
		if _, err := e.db.CreateQuestion(ctx, q, 0); err != nil {
			t.Fatal(err)
		}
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

	if err := e.db.SetWorkspaceQuestions(ctx, e.ws.ID, false, ""); err != nil {
		t.Fatal(err)
	}
	off := ask("k-off")
	report(waitingForInput)
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	report(agentstatus.Report{State: agentstatus.Working})
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	if got := state(off); got != protocol.QuestionOpen {
		t.Fatalf("questions off: typed answer left the question %s, want open", got)
	}
	if err := e.db.SetWorkspaceQuestions(ctx, e.ws.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.SupersedeNeedsInputQuestions(ctx, run.ID, ""); err != nil {
		t.Fatal(err)
	}

	q := ask("k1")
	report(agentstatus.Report{State: agentstatus.Working})
	if got := state(q); got != protocol.QuestionOpen {
		t.Fatalf("working before the question showed: question %s, want open", got)
	}
	report(waitingForInput)
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	report(agentstatus.Report{State: agentstatus.Working})
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	if got := state(q); got != protocol.QuestionSuperseded {
		t.Fatalf("typed answer left the question %s, want superseded", got)
	}
}
