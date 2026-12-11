package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// A session holds one pending side question at a time; a retry under its
// key returns it, and a restart fails the one left pending.
func TestSideQuestionLifecycle(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	m := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	ask := func(key, question string) (*SideQuestion, bool, error) {
		q := &SideQuestion{RunID: run.ID, AskerMemberID: m.ID, Question: question, IdempotencyKey: key}
		created, err := db.CreateSideQuestion(ctx, q)
		return q, created, err
	}

	first, created, err := ask("k1", "What is left?")
	if err != nil || !created || first.State != SideQuestionPending || first.WorkspaceID != ws.ID {
		t.Fatalf("first ask = %+v, %v, %v", first, created, err)
	}
	again, created, err := ask("k1", "What is left?")
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("retry = %+v, %v, %v; want the stored question", again, created, err)
	}
	if _, _, err = ask("k2", "And then?"); !errors.Is(err, ErrSideQuestionBusy) {
		t.Fatalf("a second question while one is pending = %v, want ErrSideQuestionBusy", err)
	}
	answered, err := db.FinishSideQuestion(ctx, first.ID, "The tests.", "")
	if err != nil || answered.State != SideQuestionAnswered || answered.Answer != "The tests." || answered.AnsweredAt == nil {
		t.Fatalf("finish = %+v, %v", answered, err)
	}
	if _, err = db.FinishSideQuestion(ctx, first.ID, "again", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("finishing an answered question = %v, want ErrNotFound", err)
	}

	second, _, err := ask("k2", "And then?")
	if err != nil {
		t.Fatal(err)
	}
	if cut, cutErr := db.FailPendingSideQuestions(ctx, "the server restarted"); cutErr != nil || len(cut) != 1 || cut[0].ID != second.ID || cut[0].State != SideQuestionFailed {
		t.Fatalf("failed pending = %+v, %v; want the second", cut, cutErr)
	}
	list, err := db.SideQuestions(ctx, run.ID, "", 100)
	if err != nil || len(list) != 2 || list[0].ID != first.ID || list[1].ID != second.ID {
		t.Fatalf("list = %+v, %v; want both, oldest first", list, err)
	}
	if got := list[1]; got.State != SideQuestionFailed || got.Error != "the server restarted" || got.Answer != "" {
		t.Fatalf("pending question after a restart = %+v", got)
	}
	if list, err = db.SideQuestions(ctx, run.ID, SideQuestionAnswered, 20); err != nil || len(list) != 1 || list[0].ID != first.ID {
		t.Fatalf("answered = %+v, %v", list, err)
	}

	endRun(t, db, run.ID)
	if err = db.DeleteRun(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	if list, err = db.SideQuestions(ctx, run.ID, "", 100); err != nil || len(list) != 0 {
		t.Fatalf("side questions of a deleted session = %+v, %v", list, err)
	}
}

// A list holds the newest questions, oldest first.
func TestSideQuestionsListTheNewest(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	m := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	start := time.Now()
	for i := range 5 {
		q := &SideQuestion{RunID: run.ID, AskerMemberID: m.ID, Question: fmt.Sprint(i), IdempotencyKey: fmt.Sprint(i),
			CreatedAt: start.Add(time.Duration(i) * time.Second)}
		if _, err := db.CreateSideQuestion(ctx, q); err != nil {
			t.Fatal(err)
		}
		if _, err := db.FinishSideQuestion(ctx, q.ID, "a", ""); err != nil {
			t.Fatal(err)
		}
	}
	list, err := db.SideQuestions(ctx, run.ID, "", 3)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, q := range list {
		got = append(got, q.Question)
	}
	if fmt.Sprint(got) != "[2 3 4]" {
		t.Fatalf("newest three = %v, want [2 3 4]", got)
	}
}
