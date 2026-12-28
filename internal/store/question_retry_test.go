package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// A key that matched an open question keeps the version it matched: after
// a replacement, its retry returns that question again, never a new one
// with the old pictures, and a retry asking anything else is a conflict.
func TestMatchedKeyKeepsItsVersionAfterAReplacement(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := questionsWorkspace(t, db)
	run := mustCreateRun(t, db, ws.ID, mustCreateMember(t, db).ID, domain.RunRunning)
	q := pictureQuestion(run.ID, "k1")
	if _, err := db.CreateQuestion(ctx, q, 3); err != nil {
		t.Fatal(err)
	}
	alias := pictureQuestion(run.ID, "k2")
	if created, err := db.CreateQuestion(ctx, alias, 3); err != nil || created || alias.ID != q.ID {
		t.Fatalf("repeat under k2 = %+v, %v, %v; want %s", alias, created, err, q.ID)
	}
	next := pictureQuestion(run.ID, "k3")
	next.Options[1].Pictures[0].ArtifactID = "ar9"
	if replaced, err := db.ReplaceQuestion(ctx, q.ID, next); err != nil || !replaced {
		t.Fatalf("replace = %v, %v", replaced, err)
	}
	retry := pictureQuestion(run.ID, "k2")
	if created, err := db.CreateQuestion(ctx, retry, 3); err != nil || created || retry.ID != q.ID || retry.Version != 2 {
		t.Fatalf("retry under k2 after the replacement = %+v, %v, %v; want question %s at version 2", retry, created, err, q.ID)
	}
	changed := pictureQuestion(run.ID, "k2")
	changed.Options[1].Pictures[0].ArtifactID = "ar7"
	if _, err := db.CreateQuestion(ctx, changed, 3); !errors.Is(err, ErrQuestionKeyConflict) {
		t.Fatalf("k2 asking other pictures = %v, want ErrQuestionKeyConflict", err)
	}
	open, err := db.OpenQuestionsOwnedBy(ctx, ws.ID, run.MemberID)
	if err != nil || len(open) != 1 {
		t.Fatalf("open questions = %d, %v; want the one", len(open), err)
	}
}

// Questions with no pictures and no group match as they did before
// versions: an open one with the same text, source and urgency is the
// same question whatever else differs, under the same key or another.
func TestPlainAsksMatchAsBefore(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := questionsWorkspace(t, db)
	run := mustCreateRun(t, db, ws.ID, mustCreateMember(t, db).ID, domain.RunRunning)
	plain := func(key, reason string) *Question {
		return &Question{RunID: run.ID, Source: QuestionFromAsk, IdempotencyKey: key, Text: "Backport #12?", Default: "a",
			Pick: "a", Reason: reason, DeadlineMinutes: 30, Options: []QuestionOption{{ID: "a", Label: "Yes"}, {ID: "b", Label: "No"}}}
	}
	q := plain("k1", "it is a fix")
	if _, err := db.CreateQuestion(ctx, q, 3); err != nil {
		t.Fatal(err)
	}
	for _, again := range []*Question{plain("k2", "the release needs it"), plain("k1", "reworded")} {
		again.DeadlineMinutes = 60
		if created, err := db.CreateQuestion(ctx, again, 3); err != nil || created || again.ID != q.ID {
			t.Fatalf("plain ask under %s = %+v, %v, %v; want %s", again.IdempotencyKey, again, created, err, q.ID)
		}
	}
}

// A replacement keeps the question's deadline: naming another duration is
// refused, naming none keeps it, and a retry of the ask under its key with
// another duration is a conflict.
func TestReplacementKeepsTheDeadline(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := questionsWorkspace(t, db)
	run := mustCreateRun(t, db, ws.ID, mustCreateMember(t, db).ID, domain.RunRunning)
	at := time.Now().Add(5 * time.Minute).UTC().Truncate(time.Second)
	q := pictureQuestion(run.ID, "k1")
	q.Deadline, q.DeadlineMinutes = &at, 5
	if _, err := db.CreateQuestion(ctx, q, 3); err != nil {
		t.Fatal(err)
	}
	longer := pictureQuestion(run.ID, "k2")
	longer.DeadlineMinutes = 120
	if _, err := db.ReplaceQuestion(ctx, q.ID, longer); !errors.Is(err, ErrQuestionReplaceChanges) {
		t.Fatalf("replacement naming 120 minutes = %v, want ErrQuestionReplaceChanges", err)
	}
	kept := pictureQuestion(run.ID, "k3")
	if replaced, err := db.ReplaceQuestion(ctx, q.ID, kept); err != nil || !replaced || kept.Deadline == nil || !kept.Deadline.Equal(at) || kept.DeadlineMinutes != 5 {
		t.Fatalf("replacement naming no deadline = %+v, %v, %v; want the deadline %s kept", kept, replaced, err, at)
	}
	retry := pictureQuestion(run.ID, "k1")
	retry.DeadlineMinutes = 10
	if _, err := db.CreateQuestion(ctx, retry, 3); !errors.Is(err, ErrQuestionKeyConflict) {
		t.Fatalf("retry under k1 with 10 minutes = %v, want ErrQuestionKeyConflict", err)
	}
}

// A defaulted question holds no person's answer, even written by SQL.
func TestDefaultedQuestionHoldsNoPersonsAnswer(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := questionsWorkspace(t, db)
	member := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, member.ID, domain.RunRunning)
	q := pictureQuestion(run.ID, "k1")
	if _, err := db.CreateQuestion(ctx, q, 3); err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.ExecContext(ctx, `UPDATE questions SET state = 'defaulted', answer_kind = 'words', answer_words = 'yes', answered_by = ? WHERE id = ?`,
		member.ID, q.ID); err == nil {
		t.Fatal("a defaulted question took a person's answer in words")
	}
}

// Only a key that made a replacement replays one: a replacement under a
// needs-input question's key is refused as a needs-input question, and
// one under the key that asked a question is a conflict, never a silent
// success that changes nothing.
func TestReplacementUnderAnAskKeyIsRefused(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := questionsWorkspace(t, db)
	run := mustCreateRun(t, db, ws.ID, mustCreateMember(t, db).ID, domain.RunRunning)
	needs := &Question{RunID: run.ID, Source: QuestionFromNeedsInput, IdempotencyKey: "needs-input:r1", Text: "Which region?", Urgency: "blocking"}
	if _, err := db.CreateQuestion(ctx, needs, 3); err != nil {
		t.Fatal(err)
	}
	same := &Question{RunID: run.ID, Source: QuestionFromNeedsInput, IdempotencyKey: "needs-input:r1", Text: "Which region?", Urgency: "blocking"}
	if _, err := db.ReplaceQuestion(ctx, needs.ID, same); !errors.Is(err, ErrQuestionNeedsInput) {
		t.Fatalf("replace under the needs-input key = %v, want ErrQuestionNeedsInput", err)
	}
	q := pictureQuestion(run.ID, "k1")
	if _, err := db.CreateQuestion(ctx, q, 3); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ReplaceQuestion(ctx, q.ID, pictureQuestion(run.ID, "k1")); !errors.Is(err, ErrQuestionKeyConflict) {
		t.Fatalf("replace under the asking key = %v, want ErrQuestionKeyConflict", err)
	}
	next := pictureQuestion(run.ID, "k2")
	next.Options[1].Pictures[0].ArtifactID = "ar9"
	if replaced, err := db.ReplaceQuestion(ctx, q.ID, next); err != nil || !replaced {
		t.Fatalf("replace = %v, %v", replaced, err)
	}
	retry := pictureQuestion(run.ID, "k2")
	retry.Options[1].Pictures[0].ArtifactID = "ar9"
	if replaced, err := db.ReplaceQuestion(ctx, q.ID, retry); err != nil || replaced || retry.Version != 2 {
		t.Fatalf("retry of the replacement = %+v, %v, %v; want version 2 replayed", retry, replaced, err)
	}
}
