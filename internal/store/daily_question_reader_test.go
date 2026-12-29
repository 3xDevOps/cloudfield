package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// TestDailyAnswerPinnedToItsReader: an answer pinned to the session that
// reads it is refused, with the question left open, once another session
// would read it; an answer pinned to the session reading it now is written.
func TestDailyAnswerPinnedToItsReader(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ws := questionsWorkspace(t, db)
	m := mustCreateMember(t, db)
	lead := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	sub := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	attachChild(t, db, lead, sub)
	now := time.Now().UTC()
	mail := func(q *Question) *RunMessage {
		return &RunMessage{WorkspaceID: ws.ID, FromRun: sub.ID, Body: "a", CorrelationID: q.ID, IdempotencyKey: "question:" + q.ID + ":answered"}
	}
	answer := func(q *Question, readBy domain.RunID) (*RunMessage, error) {
		_, wrote, err := db.CloseQuestion(ctx, QuestionClose{ID: q.ID, To: "answered", Kind: "words", Answer: "a", AnsweredBy: m.ID, At: now,
			Reply: mail(q), ParentReply: mail(q), ReadBy: readBy})
		return wrote, err
	}

	live := mustAsk(t, db, sub.ID, "Which fixture?")
	if _, err := answer(live, lead.ID); !errors.Is(err, ErrQuestionReaderChanged) {
		t.Fatalf("answer pinned to the parent while the asker is live = %v, want ErrQuestionReaderChanged", err)
	}
	if wrote, err := answer(live, sub.ID); err != nil || wrote.ToRun != sub.ID {
		t.Fatalf("answer pinned to the live asker = %+v, %v; want its mail", wrote, err)
	}

	ended := mustAsk(t, db, sub.ID, "Which branch?")
	endRun(t, db, sub.ID)
	if _, err := answer(ended, sub.ID); !errors.Is(err, ErrQuestionReaderChanged) {
		t.Fatalf("answer pinned to the asker after it ended = %v, want ErrQuestionReaderChanged", err)
	}
	if got, err := db.QuestionByID(ctx, ended.ID); err != nil || got.State != "open" {
		t.Fatalf("refused answer left %+v, %v; want it open", got, err)
	}
	if wrote, err := answer(ended, lead.ID); err != nil || wrote.ToRun != lead.ID {
		t.Fatalf("answer pinned to the live parent = %+v, %v; want its mail", wrote, err)
	}
}
