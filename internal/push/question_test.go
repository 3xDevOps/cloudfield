package push

import (
	"fmt"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func (h *harness) ask(run *domain.Run, key, urgency string) *store.Question {
	h.t.Helper()
	q := &store.Question{RunID: run.ID, Source: store.QuestionFromAsk, IdempotencyKey: key, Text: "Merge #12 now? " + key,
		Options: []store.QuestionOption{{ID: "wait", Label: "Wait"}, {ID: "merge", Label: "Merge"}}, Default: "wait", Urgency: urgency}
	if _, err := h.db.CreateQuestion(h.ctx, q, 0); err != nil {
		h.t.Fatal(err)
	}
	h.publish(run, events.RunQuestionPayload{QuestionID: q.ID, State: q.State})
	return q
}

func (h *harness) closeQuestion(run *domain.Run, q *store.Question, to string) {
	h.t.Helper()
	if _, _, err := h.db.CloseQuestion(h.ctx, store.QuestionClose{ID: q.ID, To: to, Answer: "wait", At: time.Now()}); err != nil {
		h.t.Fatal(err)
	}
	h.publish(run, events.RunQuestionPayload{QuestionID: q.ID, State: to})
}

// A blocking or soon question pushes as a need does and clears once
// answered; an fyi one goes to the digest; once two of a run's questions
// took their default within the hour, its next one goes to the digest
// too; with the questions setting off nothing is pushed or queued.
func TestQuestionsPushByUrgency(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	if err := h.db.SetWorkspaceQuestions(h.ctx, h.ws.ID, true); err != nil {
		t.Fatal(err)
	}

	run := h.run(h.ada, "Ship the release notes", domain.LaunchACP)
	soon := h.ask(run, "k1", protocol.QuestionUrgencySoon)
	phone.expect(t, notification{Title: "Ship the release notes", Body: "Asks you: " + soon.Text, Run: string(run.ID)})
	h.closeQuestion(run, soon, protocol.QuestionAnswered)
	phone.expect(t, notification{Title: "Ship the release notes", Body: clearedBody, Run: string(run.ID), Clear: true})

	quiet := h.run(h.ada, "Tidy the docs", domain.LaunchACP)
	fyi := h.ask(quiet, "k2", protocol.QuestionUrgencyFYI)
	h.eventuallyQueued(h.ada, 1)
	if item := h.digestItems(h.ada)[0]; item.Key != string(h.ada.ID)+"|question:"+fyi.ID {
		t.Fatalf("digest item %+v, want the fyi question", item)
	}
	phone.expectNone(t, testQuiet)

	looping := h.run(h.ada, "Loop", domain.LaunchACP)
	for i := range loopingDefaults {
		q := h.ask(looping, fmt.Sprint("d", i), protocol.QuestionUrgencyBlocking)
		phone.expect(t, notification{Title: "Loop", Body: "Asks you: " + q.Text, Run: string(looping.ID)})
		h.closeQuestion(looping, q, protocol.QuestionDefaulted)
		phone.expect(t, notification{Title: "Loop", Body: clearedBody, Run: string(looping.ID), Clear: true})
	}
	h.ask(looping, "d-next", protocol.QuestionUrgencyBlocking)
	h.eventuallyQueued(h.ada, 2)
	phone.expectNone(t, testQuiet)

	if err := h.db.SetWorkspaceQuestions(h.ctx, h.ws.ID, false); err != nil {
		t.Fatal(err)
	}
	off := h.run(h.ada, "Off", domain.LaunchACP)
	h.ask(off, "k-off", protocol.QuestionUrgencyBlocking)
	phone.expectNone(t, testQuiet)
	if n := len(h.digestItems(h.ada)); n != 2 {
		t.Fatalf("digest holds %d items with questions off, want the 2 queued before", n)
	}
}
