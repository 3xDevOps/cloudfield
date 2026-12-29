package store

import (
	"fmt"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// An agent acknowledges the mail it read only with a further read, and makes
// none once it reported success, so only what it had not read then counts.
func TestCloseDependentsLeavesOutMailReadBeforeTheSuccess(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	workspace := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	sender := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	run := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	reports := 0
	old := time.Now().Add(-48 * time.Hour)
	send := func(m *RunMessage) string {
		t.Helper()
		m.WorkspaceID, m.Body = workspace.ID, "hi"
		if err := db.AppendRunMessage(ctx, m, 100); err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
	mail := func(at time.Time) {
		t.Helper()
		send(&RunMessage{FromRun: sender.ID, ToRun: run.ID, Kind: RunMessageKindMessage, CreatedAt: at})
	}
	read := func() {
		t.Helper()
		if msgs, _, _, err := db.DeliverRunMessages(ctx, run.ID, "", 100); err != nil || len(msgs) == 0 {
			t.Fatalf("read %d messages (%v), want some", len(msgs), err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	review := func(to domain.RunReview, from ...domain.RunReview) {
		t.Helper()
		if _, _, err := db.SetRunReview(ctx, run.ID, to, from...); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	report := func() {
		t.Helper()
		reports++
		if err := db.AppendCoordReport(ctx, &CoordReport{WorkspaceID: workspace.ID, RunID: run.ID, Outcome: CoordOutcomeSuccess, Summary: "done",
			IdempotencyKey: fmt.Sprintf("done-%d", reports)}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	endTurn := func() {
		t.Helper()
		stamp, err := db.FinishRunReported(ctx, run.ID, domain.RunNeedsAttention, domain.ReportedSuccessReason, domain.ActivityFinished, nil, nil)
		if err != nil || stamp.Review != domain.ReviewReady {
			t.Fatalf("report success: review %q (%v), want ready", stamp.Review, err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	success := func() {
		t.Helper()
		report()
		endTurn()
	}
	counts := func(want int, why string) {
		t.Helper()
		deps, err := db.CloseDependents(ctx, run.ID, time.Now().Add(-30*time.Minute), true)
		if err != nil {
			t.Fatal(err)
		}
		if deps.Messages != want {
			t.Errorf("%s: %d messages count, want %d", why, deps.Messages, want)
		}
	}

	mail(old)
	counts(1, "unread mail")
	read()
	counts(1, "mail read by an agent that reported no success")
	success()
	counts(0, "mail read before the success")
	review(domain.ReviewLater, domain.ReviewReady)
	counts(0, "mail read before a success put off")
	mail(old)
	counts(1, "mail not read when the success was reported")
	mail(time.Now())
	counts(2, "recent mail")

	other := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	run = other
	success()
	mail(old)
	read()
	counts(1, "mail read after the success")
	review(domain.ReviewLater, domain.ReviewReady)
	counts(1, "mail read after the success, which was then put off")
	review(domain.ReviewReady, domain.ReviewLater)
	counts(1, "mail read after the success, put off and taken up again")
	if _, err := db.UpdateRunStatus(ctx, run.ID, domain.RunRunning, "", domain.ActivityWorking, nil, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	success()
	counts(0, "mail read before a later success")

	run = mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	report()
	mail(old)
	read()
	endTurn()
	counts(1, "mail read after the report, in the turn that made it")
	run = mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	mail(time.Now())
	read()
	success()
	counts(1, "mail of the last 30 minutes, read before the success")

	run = mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	question := send(&RunMessage{FromRun: sender.ID, ToRun: run.ID, Kind: RunMessageKindQuestion, CreatedAt: old})
	read()
	success()
	counts(1, "a question read and never answered")
	send(&RunMessage{FromRun: run.ID, ToRun: sender.ID, Kind: RunMessageKindReply, CorrelationID: question, CreatedAt: old})
	counts(0, "a question read and answered")
}
