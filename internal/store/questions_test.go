package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

func mustAsk(t *testing.T, db *DB, run domain.RunID, text string) *Question {
	t.Helper()
	q := &Question{RunID: run, Source: QuestionFromReport, IdempotencyKey: text, Text: text}
	if _, err := db.CreateQuestion(context.Background(), q, 3); err != nil {
		t.Fatalf("ask %q: %v", text, err)
	}
	return q
}

func endRun(t *testing.T, db *DB, run domain.RunID) {
	t.Helper()
	if _, err := db.db.ExecContext(context.Background(), `UPDATE runs SET status = 'completed' WHERE id = ?`, run); err != nil {
		t.Fatal(err)
	}
}

// A live subsession's open questions count against its lead's cap of
// three; once the subsessions end, theirs count against no one, though
// they stay open.
func TestQuestionCapCountsOnlyLiveRunsOfTheLead(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	m := mustCreateMember(t, db)
	lead := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	var subs []domain.RunID
	for i := range 3 {
		sub := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
		if _, err := db.db.ExecContext(ctx, `INSERT INTO run_children (run_id, parent_run_id, root_run_id, tree_key, workspace_id,
			owner_member_id, account_member_id, harness, mode, purpose, task, base_commit, idempotency_key, request_hash, state, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, 'claude', 'tui', 'work', 'task', 'abc', ?, 'h', 'started', 1)`,
			sub.ID, lead.ID, lead.ID, lead.ID, ws.ID, m.ID, m.ID, fmt.Sprintf("child-%d", i)); err != nil {
			t.Fatal(err)
		}
		mustAsk(t, db, sub.ID, fmt.Sprintf("Which fixture for part %d?", i))
		subs = append(subs, sub.ID)
	}
	held := &Question{RunID: lead.ID, Source: QuestionFromAsk, IdempotencyKey: "lead-1", Text: "Ship it?"}
	if _, err := db.CreateQuestion(ctx, held, 3); !errors.Is(err, ErrQuestionCap) {
		t.Fatalf("lead's question with three live subsessions asking = %v, want ErrQuestionCap", err)
	}
	for _, sub := range subs {
		endRun(t, db, sub)
	}
	if created, err := db.CreateQuestion(ctx, held, 3); err != nil || !created {
		t.Fatalf("lead's question after its subsessions ended = %v, %v", created, err)
	}
	if q, err := db.QuestionByID(ctx, mustAsk(t, db, lead.ID, "Which fixture for part 0?").ID); err != nil || q.State != "open" {
		t.Fatalf("lead's second question = %+v, %v", q, err)
	}
	ended, err := db.QuestionByID(ctx, held.ID)
	if err != nil || ended.OwnerMemberID != m.ID || ended.WorkspaceID != ws.ID {
		t.Fatalf("question = %+v, %v; want the run's owner and workspace", ended, err)
	}
}

// Only one change from open wins, and the winner alone writes its reply.
func TestCloseQuestionHasOneWinner(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	m := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	q := mustAsk(t, db, run.ID, "Ship it?")
	reply := func(key string) *RunMessage {
		return &RunMessage{WorkspaceID: ws.ID, FromRun: run.ID, ToRun: run.ID, Body: key, CorrelationID: q.ID, IdempotencyKey: key}
	}
	now := time.Now().UTC()
	if _, wrote, err := db.CloseQuestion(ctx, QuestionClose{ID: q.ID, To: "defaulted", At: now, Reply: reply("default")}); err != nil || !wrote {
		t.Fatalf("default = %v, %v", wrote, err)
	}
	got, wrote, err := db.CloseQuestion(ctx, QuestionClose{ID: q.ID, To: "answered", Answer: "yes", AnsweredBy: m.ID, At: now, Reply: reply("answer")})
	if !errors.Is(err, ErrQuestionClosed) || wrote || got.State != "defaulted" {
		t.Fatalf("answer after the default = %+v, %v, %v; want it to lose", got, wrote, err)
	}
	if n, err := db.CountUnackedRunMessages(ctx, run.ID); err != nil || n != 1 {
		t.Fatalf("unread = %d, %v; want only the winner's reply", n, err)
	}
}

// A person dismisses an open question only once its run ended, and
// archiving a run dismisses its open questions.
func TestQuestionsOfEndedRunsAreDismissed(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	m := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	q := mustAsk(t, db, run.ID, "Backport it?")
	now := time.Now().UTC()
	if _, err := db.DismissQuestion(ctx, q.ID, m.ID, now); !errors.Is(err, ErrQuestionRunLive) {
		t.Fatalf("dismiss while live = %v, want ErrQuestionRunLive", err)
	}
	endRun(t, db, run.ID)
	if got, err := db.DismissQuestion(ctx, q.ID, m.ID, now); err != nil || got.State != "dismissed" || got.AnsweredBy != m.ID {
		t.Fatalf("dismiss after the run ended = %+v, %v", got, err)
	}
	if _, err := db.DismissQuestion(ctx, q.ID, m.ID, now); !errors.Is(err, ErrQuestionClosed) {
		t.Fatalf("second dismiss = %v, want ErrQuestionClosed", err)
	}

	other := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	open := mustAsk(t, db, other.ID, "Rename the flag?")
	endRun(t, db, other.ID)
	if archived, err := db.SetRunArchived(ctx, other.ID, &now); err != nil || !archived {
		t.Fatalf("archive = %v, %v", archived, err)
	}
	if got, err := db.QuestionByID(ctx, open.ID); err != nil || got.State != "dismissed" {
		t.Fatalf("question of an archived run = %+v, %v; want dismissed", got, err)
	}
}

// Deleting a session that asked deletes its questions with it.
func TestDeleteRunDeletesItsQuestions(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	m := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	q := mustAsk(t, db, run.ID, "Drop the old table?")
	endRun(t, db, run.ID)
	if err := db.DeleteRun(ctx, run.ID); err != nil {
		t.Fatalf("delete a session with a question: %v", err)
	}
	if _, err := db.QuestionByID(ctx, q.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("question after its session was deleted: %v, want ErrNotFound", err)
	}
}

// A handoff moves the run's questions to the new owner in its transaction.
func TestHandoffMovesQuestionsToTheNewOwner(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	from := mustCreateMember(t, db)
	to := mustCreateTeammate(t, db)
	run := mustCreateRun(t, db, ws.ID, from.ID, domain.RunRunning)
	q := mustAsk(t, db, run.ID, "Ship it?")
	if err := db.TransferRunWithHandoff(ctx, &HandoffOutbox{ID: "handoff-q", WorkspaceID: ws.ID, RunID: run.ID,
		ActorID: from.ID, FromMemberID: from.ID, ToMemberID: to.ID}); err != nil {
		t.Fatal(err)
	}
	if got, err := db.QuestionByID(ctx, q.ID); err != nil || got.OwnerMemberID != to.ID {
		t.Fatalf("question after the handoff = %+v, %v; want owner %s", got, err, to.ID)
	}
}
