package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// A session holds one pending side question at a time; a retry under its
// key returns it, and a restart fails the one left pending.
func TestSideQuestionLifecycle(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	m := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	asked := time.Now().UTC()
	ask := func(key, question string, at time.Time) (*SideQuestion, bool, error) {
		q := &SideQuestion{RunID: run.ID, AskerMemberID: m.ID, Question: question, IdempotencyKey: key, CreatedAt: at}
		created, err := db.CreateSideQuestion(ctx, q)
		return q, created, err
	}

	first, created, err := ask("k1", "What is left?", asked)
	if err != nil || !created || first.State != SideQuestionPending || first.WorkspaceID != ws.ID {
		t.Fatalf("first ask = %+v, %v, %v", first, created, err)
	}
	again, created, err := ask("k1", "What is left?", asked)
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("retry = %+v, %v, %v; want the stored question", again, created, err)
	}
	if _, _, err = ask("k2", "And then?", asked.Add(time.Second)); !errors.Is(err, ErrSideQuestionBusy) {
		t.Fatalf("a second question while one is pending = %v, want ErrSideQuestionBusy", err)
	}
	answered, err := db.FinishSideQuestion(ctx, first.ID, "The tests.", "")
	if err != nil || answered.State != SideQuestionAnswered || answered.Answer != "The tests." || answered.AnsweredAt == nil {
		t.Fatalf("finish = %+v, %v", answered, err)
	}
	if _, err = db.FinishSideQuestion(ctx, first.ID, "again", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("finishing an answered question = %v, want ErrNotFound", err)
	}

	second, _, err := ask("k2", "And then?", asked.Add(time.Second))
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

// A side question's replay is per member: a key another asker holds on the
// session is refused, and the asker's own repeat replays the stored question.
func TestASideQuestionsReplayIsPerMember(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	a := mustCreateMember(t, db)
	b := domain.MemberID("m-second-asker")
	run := mustCreateRun(t, db, ws.ID, a.ID, domain.RunRunning)
	ask := func(asker domain.MemberID, key, question string) (*SideQuestion, bool, error) {
		q := &SideQuestion{RunID: run.ID, AskerMemberID: asker, Question: question, IdempotencyKey: key}
		created, err := db.CreateSideQuestion(ctx, q)
		return q, created, err
	}

	first, _, err := ask(a.ID, "k", "What is left?")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.FinishSideQuestion(ctx, first.ID, "The tests.", ""); err != nil {
		t.Fatal(err)
	}
	refused, created, err := ask(b, "k", "Who is asking?")
	if !errors.Is(err, ErrSideQuestionKeyInUse) || created {
		t.Fatalf("the key of a question by a different asker = %v, %v; want ErrSideQuestionKeyInUse", created, err)
	}
	if refused.ID != "" || refused.AskerMemberID != b || refused.Question != "Who is asking?" || refused.Answer != "" || refused.State != "" {
		t.Fatalf("refused call = %+v; want only the caller's own fields", refused)
	}
	again, created, err := ask(a.ID, "k", "What is left?")
	if err != nil || created || again.ID != first.ID || again.Answer != "The tests." {
		t.Fatalf("the asker's repeat = %+v, %v, %v; want the stored question", again, created, err)
	}
	own, created, err := ask(b, "k-b", "Who is asking?")
	if err != nil || !created || own.AskerMemberID != b || own.State != SideQuestionPending {
		t.Fatalf("a new key = %+v, %v, %v; want a new question", own, created, err)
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
