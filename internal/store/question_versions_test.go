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

func pictureQuestion(run domain.RunID, key string) *Question {
	return &Question{RunID: run, Source: QuestionFromAsk, IdempotencyKey: key, Text: "Which chart?", Default: "a",
		Pick: "b", Reason: "weekly reads better", GroupID: "charts", GroupName: "Weekly insights",
		Options: []QuestionOption{
			{ID: "a", Label: "Daily bars", Pictures: []QuestionPicture{{PacketID: "pk1", ArtifactID: "ar1", Viewport: "desktop", Caption: "Daily", Alt: "Bars by day"}}},
			{ID: "b", Label: "Weekly bars", Pictures: []QuestionPicture{{PacketID: "pk1", ArtifactID: "ar2", Viewport: "phone", Caption: "Weekly", Alt: "Bars by week"}}},
		}}
}

// A retry under an ask's key returns its question only when it asks the
// same: each field the asker set, pictures and group included, refuses it
// as a key conflict when it differs.
func TestQuestionKeyRetryComparesEveryAskedField(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := questionsWorkspace(t, db)
	run := mustCreateRun(t, db, ws.ID, mustCreateMember(t, db).ID, domain.RunRunning)
	q := pictureQuestion(run.ID, "k1")
	if created, err := db.CreateQuestion(ctx, q, 3); err != nil || !created || q.Version != 1 {
		t.Fatalf("ask = %+v, %v, %v", q, created, err)
	}
	same := pictureQuestion(run.ID, "k1")
	same.Options[0].Pictures[0].Digest = "sha256:filled-by-the-server"
	if created, err := db.CreateQuestion(ctx, same, 3); err != nil || created || same.ID != q.ID {
		t.Fatalf("retry = %+v, %v, %v; want %s", same, created, err, q.ID)
	}
	for name, change := range map[string]func(*Question){
		"pick":    func(r *Question) { r.Pick = "a" },
		"reason":  func(r *Question) { r.Reason = "other" },
		"default": func(r *Question) { r.Default = "b" },
		"label":   func(r *Question) { r.Options[1].Label = "Monthly bars" },
		"option":  func(r *Question) { r.Options = r.Options[:1] },
		"picture": func(r *Question) { r.Options[1].Pictures[0].ArtifactID = "ar3" },
		"caption": func(r *Question) { r.Options[1].Pictures[0].Caption = "Week" },
		"group":   func(r *Question) { r.GroupID = "other" },
	} {
		retry := pictureQuestion(run.ID, "k1")
		change(retry)
		if _, err := db.CreateQuestion(ctx, retry, 3); !errors.Is(err, ErrQuestionKeyConflict) {
			t.Errorf("retry with another %s = %v, want ErrQuestionKeyConflict", name, err)
		}
		retry.IdempotencyKey = "k-" + name
		if created, err := db.CreateQuestion(ctx, retry, 0); err != nil || !created || retry.ID == q.ID {
			t.Errorf("another %s under a new key = %+v, %v, %v; want a new question, not the open one", name, retry, created, err)
		}
	}
}

// A replacement makes the next version of the asker's open question and
// keeps the earlier one; it cannot change what was asked, reach another
// session's question or one that closed, and its key replays like an
// ask's.
func TestReplaceQuestionKeepsEarlierVersions(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := questionsWorkspace(t, db)
	m := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	q := pictureQuestion(run.ID, "k1")
	if _, err := db.CreateQuestion(ctx, q, 3); err != nil {
		t.Fatal(err)
	}
	next := pictureQuestion(run.ID, "k2")
	next.Options[1].Pictures[0].ArtifactID, next.Pick = "ar9", "a"
	if replaced, err := db.ReplaceQuestion(ctx, q.ID, next); err != nil || !replaced || next.ID != q.ID || next.Version != 2 || next.State != "open" {
		t.Fatalf("replace = %+v, %v, %v; want version 2 of %s, open", next, replaced, err, q.ID)
	}
	retry := pictureQuestion(run.ID, "k2")
	retry.Options[1].Pictures[0].ArtifactID, retry.Pick = "ar9", "a"
	if replaced, err := db.ReplaceQuestion(ctx, q.ID, retry); err != nil || replaced || retry.Version != 2 {
		t.Fatalf("replace retry = %+v, %v, %v; want version 2 again", retry, replaced, err)
	}
	if _, err := db.ReplaceQuestion(ctx, q.ID, pictureQuestion(run.ID, "k2")); !errors.Is(err, ErrQuestionKeyConflict) {
		t.Fatalf("replace retry with other pictures = %v, want ErrQuestionKeyConflict", err)
	}
	first := pictureQuestion(run.ID, "k1")
	if created, err := db.CreateQuestion(ctx, first, 3); err != nil || created || first.ID != q.ID || first.Version != 2 {
		t.Fatalf("retry of the first ask = %+v, %v, %v; want %s at version 2", first, created, err, q.ID)
	}
	changed := pictureQuestion(run.ID, "k3")
	changed.Text = "Which graph?"
	if _, err := db.ReplaceQuestion(ctx, q.ID, changed); !errors.Is(err, ErrQuestionReplaceChanges) {
		t.Fatalf("replace changing the text = %v, want ErrQuestionReplaceChanges", err)
	}
	other := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	if _, err := db.ReplaceQuestion(ctx, q.ID, pictureQuestion(other.ID, "k4")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("replace by another session = %v, want ErrNotFound", err)
	}
	versions, err := db.QuestionVersions(ctx, []string{q.ID})
	if err != nil || len(versions[q.ID]) != 2 || versions[q.ID][0].Options[1].Pictures[0].ArtifactID != "ar2" ||
		versions[q.ID][1].Options[1].Pictures[0].ArtifactID != "ar9" || versions[q.ID][0].Pick != "b" {
		t.Fatalf("versions = %+v, %v", versions, err)
	}
	if _, _, err = db.CloseQuestion(ctx, QuestionClose{ID: q.ID, To: "answered", Kind: "option", OptionID: "a", Answer: "a", Version: 2, AnsweredBy: m.ID, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ReplaceQuestion(ctx, q.ID, pictureQuestion(run.ID, "k5")); !errors.Is(err, ErrQuestionClosed) {
		t.Fatalf("replace after the answer = %v, want ErrQuestionClosed", err)
	}
}

// An answer binds to the version it names, records its kind, option,
// words and version, and replays under its key; another answer under the
// key is a conflict and one under another key lost.
func TestCloseQuestionBindsTheVersionAndReplaysItsKey(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := questionsWorkspace(t, db)
	m := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	q := pictureQuestion(run.ID, "k1")
	if _, err := db.CreateQuestion(ctx, q, 3); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ReplaceQuestion(ctx, q.ID, pictureQuestion(run.ID, "k2")); err != nil {
		t.Fatal(err)
	}
	words := QuestionClose{ID: q.ID, To: "answered", Kind: "words", Words: "b, but in green", Answer: "b, but in green",
		Version: 1, Key: "answer-1", AnsweredBy: m.ID, At: time.Now()}
	if got, _, err := db.CloseQuestion(ctx, words); !errors.Is(err, ErrQuestionChanged) || got.Version != 2 || got.State != "open" {
		t.Fatalf("answer to version 1 = %+v, %v; want ErrQuestionChanged and the question open at version 2", got, err)
	}
	words.Version = 2
	got, _, err := db.CloseQuestion(ctx, words)
	if err != nil || got.AnswerKind != "words" || got.AnswerWords != "b, but in green" || got.AnswerOption != "" || got.AnswerVersion != 2 || got.AnswerKey != "answer-1" {
		t.Fatalf("answer = %+v, %v", got, err)
	}
	if got, _, err = db.CloseQuestion(ctx, words); !errors.Is(err, ErrAnswerReplayed) || got.AnswerWords != "b, but in green" {
		t.Fatalf("retry = %+v, %v; want ErrAnswerReplayed", got, err)
	}
	other := words
	other.Kind, other.Words, other.OptionID = "option", "", "b"
	if _, _, err = db.CloseQuestion(ctx, other); !errors.Is(err, ErrAnswerKeyConflict) {
		t.Fatalf("another answer under the key = %v, want ErrAnswerKeyConflict", err)
	}
	other.Key = "answer-2"
	if _, _, err = db.CloseQuestion(ctx, other); !errors.Is(err, ErrQuestionClosed) {
		t.Fatalf("another answer under another key = %v, want ErrQuestionClosed", err)
	}
}

// A default never names a person and a person's answer is never a
// default, through CloseQuestion and in the table itself.
func TestDefaultNeverNamesAPerson(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := questionsWorkspace(t, db)
	m := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	q := pictureQuestion(run.ID, "k1")
	if _, err := db.CreateQuestion(ctx, q, 3); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]QuestionClose{
		"default by a person":    {To: "defaulted", Kind: "default", OptionID: "a", AnsweredBy: m.ID},
		"default through":        {To: "defaulted", Kind: "default", OptionID: "a", AnsweredThrough: "ChatGPT connector"},
		"default as an answer":   {To: "answered", Kind: "default", OptionID: "a"},
		"answer with no person":  {To: "answered", Kind: "option", OptionID: "a"},
		"answer as the deadline": {To: "defaulted", Kind: "option", OptionID: "a", AnsweredBy: m.ID},
	} {
		c.ID, c.At = q.ID, time.Now()
		if _, _, err := db.CloseQuestion(ctx, c); err == nil {
			t.Errorf("%s was recorded", name)
		}
	}
	for name, by := range map[string]domain.MemberID{"default with a person": m.ID, "option with no person": ""} {
		kind, state := "default", "defaulted"
		if by == "" {
			kind, state = "option", "answered"
		}
		if _, err := db.db.ExecContext(ctx, `UPDATE questions SET state = ?, answer_kind = ?, answered_by = ? WHERE id = ?`, state, kind, by, q.ID); err == nil {
			t.Errorf("the table took a %s", name)
		}
	}
	got, err := db.QuestionByID(ctx, q.ID)
	if err != nil || got.State != "open" || got.AnswerKind != "" {
		t.Fatalf("question = %+v, %v; want it open", got, err)
	}
}

// The asking session reads its own question, and a parent the one whose
// answer mail reached it; any other session reads nothing.
func TestQuestionForReaderIsTheAskerOrTheReplysReader(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := questionsWorkspace(t, db)
	m := mustCreateMember(t, db)
	lead := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	sub := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	attachChild(t, db, lead, sub)
	stranger := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	q := pictureQuestion(sub.ID, "k1")
	if _, err := db.CreateQuestion(ctx, q, 3); err != nil {
		t.Fatal(err)
	}
	if _, err := db.QuestionForReader(ctx, q.ID, sub.ID); err != nil {
		t.Fatalf("asker's read = %v", err)
	}
	for _, reader := range []domain.RunID{lead.ID, stranger.ID} {
		if _, err := db.QuestionForReader(ctx, q.ID, reader); !errors.Is(err, ErrNotFound) {
			t.Fatalf("read by %s before any mail = %v, want ErrNotFound", reader, err)
		}
	}
	endRun(t, db, sub.ID)
	mail := &RunMessage{WorkspaceID: ws.ID, FromRun: sub.ID, Body: "answered", CorrelationID: q.ID, IdempotencyKey: "question:" + q.ID + ":1:answered"}
	if _, _, err := db.CloseQuestion(ctx, QuestionClose{ID: q.ID, To: "answered", Kind: "option", OptionID: "b", Answer: "b", Version: 1,
		AnsweredBy: m.ID, At: time.Now(), ParentReply: mail}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.QuestionForReader(ctx, q.ID, lead.ID); err != nil {
		t.Fatalf("parent's read after its mail = %v", err)
	}
	if _, err := db.QuestionForReader(ctx, q.ID, stranger.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stranger's read = %v, want ErrNotFound", err)
	}
}

// An answer racing a replacement either lands on the version the person
// saw, and the replacement finds the question closed, or finds the
// question changed; it is never recorded against the new version.
func TestAnswerRacingAReplacementNeverLandsOnTheNewVersion(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := questionsWorkspace(t, db)
	m := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	answered, changed := 0, 0
	for i := range 40 {
		q := pictureQuestion(run.ID, fmt.Sprintf("ask-%d", i))
		if _, err := db.CreateQuestion(ctx, q, 0); err != nil {
			t.Fatal(err)
		}
		var (
			wg                    sync.WaitGroup
			answerErr, replaceErr error
		)
		wg.Go(func() {
			_, _, answerErr = db.CloseQuestion(ctx, QuestionClose{ID: q.ID, To: "answered", Kind: "option", OptionID: "b", Answer: "b",
				Version: 1, AnsweredBy: m.ID, At: time.Now()})
		})
		wg.Go(func() {
			_, replaceErr = db.ReplaceQuestion(ctx, q.ID, pictureQuestion(run.ID, fmt.Sprintf("replace-%d", i)))
		})
		wg.Wait()
		got, err := db.QuestionByID(ctx, q.ID)
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case answerErr == nil && errors.Is(replaceErr, ErrQuestionClosed) && got.AnswerVersion == 1 && got.Version == 1:
			answered++
		case errors.Is(answerErr, ErrQuestionChanged) && replaceErr == nil && got.State == "open" && got.Version == 2:
			changed++
		default:
			t.Fatalf("answer %v, replacement %v left %+v", answerErr, replaceErr, got)
		}
		if _, err = db.db.ExecContext(ctx, `UPDATE questions SET state = 'withdrawn' WHERE id = ?`, q.ID); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("answered first %d times, replaced first %d times", answered, changed)
}
