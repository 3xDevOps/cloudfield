package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func questionKeyRows(t *testing.T, db *DB, id string) int {
	t.Helper()
	var n int
	if err := db.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM question_keys WHERE question_id = ?`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// An open question matches at most QuestionKeyCap new keys; the next new
// key is refused naming the question and adds no row, while a retry under
// a key it matched still returns it, open or answered.
func TestQuestionKeysStopAtTheCap(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := questionsWorkspace(t, db)
	m := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	q := pictureQuestion(run.ID, "k0")
	if _, err := db.CreateQuestion(ctx, q, 3); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= QuestionKeyCap; i++ {
		again := pictureQuestion(run.ID, fmt.Sprintf("m%d", i))
		if created, err := db.CreateQuestion(ctx, again, 3); err != nil || created || again.ID != q.ID {
			t.Fatalf("ask %d under a new key = %+v, %v, %v; want %s", i, again, created, err, q.ID)
		}
	}
	var full *QuestionKeysFullError
	if _, err := db.CreateQuestion(ctx, pictureQuestion(run.ID, "over"), 3); !errors.As(err, &full) || full.ID != q.ID || !errors.Is(err, ErrQuestionKeysFull) {
		t.Fatalf("ask under one key too many = %v, want ErrQuestionKeysFull naming %s", err, q.ID)
	}
	if n := questionKeyRows(t, db, q.ID); n != QuestionKeyCap {
		t.Fatalf("%d key rows, want %d", n, QuestionKeyCap)
	}
	retry := pictureQuestion(run.ID, "m5")
	if created, err := db.CreateQuestion(ctx, retry, 3); err != nil || created || retry.ID != q.ID {
		t.Fatalf("retry under a matched key = %+v, %v, %v; want %s", retry, created, err, q.ID)
	}
	if _, _, err := db.CloseQuestion(ctx, QuestionClose{ID: q.ID, To: "answered", Kind: "option", OptionID: "a", Answer: "a", Version: 1, AnsweredBy: m.ID, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	retry = pictureQuestion(run.ID, "m5")
	if created, err := db.CreateQuestion(ctx, retry, 3); err != nil || created || retry.ID != q.ID || retry.State != "answered" {
		t.Fatalf("retry under a matched key after the answer = %+v, %v, %v; want %s answered", retry, created, err, q.ID)
	}
}

// Two asks racing for the last key slot leave exactly QuestionKeyCap rows:
// one lands and the other is refused.
func TestQuestionKeysCapHoldsUnderARace(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := questionsWorkspace(t, db)
	run := mustCreateRun(t, db, ws.ID, mustCreateMember(t, db).ID, domain.RunRunning)
	q := pictureQuestion(run.ID, "k0")
	if _, err := db.CreateQuestion(ctx, q, 3); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < QuestionKeyCap; i++ {
		if _, err := db.CreateQuestion(ctx, pictureQuestion(run.ID, fmt.Sprintf("m%d", i)), 3); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Go(func() { _, errs[i] = db.CreateQuestion(ctx, pictureQuestion(run.ID, fmt.Sprintf("race%d", i)), 3) })
	}
	wg.Wait()
	refused := 0
	for _, err := range errs {
		switch {
		case errors.Is(err, ErrQuestionKeysFull):
			refused++
		case err != nil:
			t.Fatal(err)
		}
	}
	if n := questionKeyRows(t, db, q.ID); refused != 1 || n != QuestionKeyCap {
		t.Fatalf("racing asks: %d refused, %d key rows; want 1 and %d", refused, n, QuestionKeyCap)
	}
}

// A question has at most QuestionVersionCap versions: the next
// replacement is refused and changes nothing, while a retry of the last
// one still returns the question.
func TestQuestionVersionsStopAtTheCap(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := questionsWorkspace(t, db)
	run := mustCreateRun(t, db, ws.ID, mustCreateMember(t, db).ID, domain.RunRunning)
	q := pictureQuestion(run.ID, "k1")
	if _, err := db.CreateQuestion(ctx, q, 3); err != nil {
		t.Fatal(err)
	}
	replace := func(v int) *Question {
		next := pictureQuestion(run.ID, fmt.Sprintf("k%d", v))
		next.Options[1].Pictures[0].ArtifactID = fmt.Sprintf("ar-%d", v)
		return next
	}
	for v := 2; v <= QuestionVersionCap; v++ {
		if replaced, err := db.ReplaceQuestion(ctx, q.ID, replace(v)); err != nil || !replaced {
			t.Fatalf("replacement to version %d = %v, %v", v, replaced, err)
		}
	}
	if _, err := db.ReplaceQuestion(ctx, q.ID, replace(QuestionVersionCap+1)); !errors.Is(err, ErrQuestionVersionsFull) {
		t.Fatalf("replacement past the cap = %v, want ErrQuestionVersionsFull", err)
	}
	last := replace(QuestionVersionCap)
	if replaced, err := db.ReplaceQuestion(ctx, q.ID, last); err != nil || replaced || last.Version != QuestionVersionCap {
		t.Fatalf("retry of the last replacement = %+v, %v, %v; want version %d", last, replaced, err, QuestionVersionCap)
	}
	versions, err := db.QuestionVersions(ctx, []string{q.ID})
	if err != nil || len(versions[q.ID]) != QuestionVersionCap {
		t.Fatalf("%d versions, %v; want %d", len(versions[q.ID]), err, QuestionVersionCap)
	}
}
