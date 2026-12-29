package store

import (
	"context"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// A teammate's room message, mail from a teammate's session and a
// teammate's answer each mark the tree they reach; the owner's own words
// mark nothing.
func TestTeammatesMessageMarksTheTree(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	w := mustCreateWorkspace(t, db)
	if _, err := db.db.ExecContext(ctx, `UPDATE workspaces SET questions = 1 WHERE id = ?`, w.ID); err != nil {
		t.Fatal(err)
	}
	ada, bob := mustCreateMember(t, db), mustCreateMember(t, db)
	mustGrantWorkspace(t, db, w.ID, ada.ID, bob.ID)
	marked := func(when string, run domain.RunID, want bool) {
		t.Helper()
		got, err := db.TreeMarked(ctx, run)
		if err != nil || got != want {
			t.Fatalf("%s: TreeMarked(%s) = %v, %v; want %v", when, run, got, err, want)
		}
	}
	room := func(run domain.RunID, actor domain.MemberID, key string) {
		t.Helper()
		if err := db.CreateRoomMessage(ctx, &RoomMessage{WorkspaceID: w.ID, RunID: run, ActorID: actor, Kind: RoomMessageReply,
			Body: "hello", IdempotencyKey: key}); err != nil {
			t.Fatal(err)
		}
	}

	posted := mustCreateRun(t, db, w.ID, ada.ID, domain.RunRunning)
	room(posted.ID, ada.ID, "own")
	marked("after the owner's room message", posted.ID, false)
	room(posted.ID, bob.ID, "teammate")
	marked("after a teammate's room message", posted.ID, true)

	mailed := mustCreateRun(t, db, w.ID, ada.ID, domain.RunRunning)
	own := mustCreateRun(t, db, w.ID, ada.ID, domain.RunRunning)
	bobs := mustCreateRun(t, db, w.ID, bob.ID, domain.RunRunning)
	if _, err := db.AppendRunMessageCreated(ctx, &RunMessage{WorkspaceID: w.ID, FromRun: own.ID, ToRun: mailed.ID, Body: "hi"}, 10); err != nil {
		t.Fatal(err)
	}
	marked("after mail from the owner's session", mailed.ID, false)
	if _, err := db.AppendRunMessageCreated(ctx, &RunMessage{WorkspaceID: w.ID, FromRun: bobs.ID, ToRun: mailed.ID, Body: "hi"}, 10); err != nil {
		t.Fatal(err)
	}
	marked("after mail from a teammate's session", mailed.ID, true)

	asked := mustCreateRun(t, db, w.ID, ada.ID, domain.RunRunning)
	answer := func(by domain.MemberID, key string) {
		t.Helper()
		q := &Question{RunID: asked.ID, Source: QuestionFromAsk, IdempotencyKey: key, Text: "keep it?", Urgency: "blocking", CreatedAt: time.Now()}
		if _, err := db.CreateQuestion(ctx, q, 0); err != nil {
			t.Fatal(err)
		}
		reply := &RunMessage{WorkspaceID: w.ID, FromRun: asked.ID, Body: "keep", IdempotencyKey: "answer-" + key}
		if _, _, err := db.CloseQuestion(ctx, QuestionClose{ID: q.ID, To: "answered", Kind: "words", Answer: "keep", AnsweredBy: by,
			AnsweredThrough: "cli", At: time.Now(), Reply: reply}); err != nil {
			t.Fatal(err)
		}
	}
	answer(ada.ID, "q1")
	marked("after the owner's answer", asked.ID, false)
	answer(bob.ID, "q2")
	marked("after a teammate's answer", asked.ID, true)
}
