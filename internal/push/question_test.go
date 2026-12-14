package push

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type fakeControl struct {
	mu      sync.Mutex
	holders map[string]domain.MemberID
}

func (f *fakeControl) Status(run string) (control.Snapshot, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	holder, ok := f.holders[run]
	return control.Snapshot{MemberID: holder}, ok
}

// take gives member control of run, as a dashboard tab taking it does.
func (h *harness) take(run *domain.Run, member *domain.Member) {
	h.holders.mu.Lock()
	h.holders.holders = map[string]domain.MemberID{string(run.ID): member.ID}
	h.holders.mu.Unlock()
	h.publish(run, events.RunControllerPayload{MemberID: member.ID})
}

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
	c := store.QuestionClose{ID: q.ID, To: to, Kind: protocol.AnswerKindDefault, Answer: "wait", At: time.Now()}
	if to != protocol.QuestionDefaulted {
		c.Kind, c.AnsweredBy = protocol.AnswerKindWords, q.OwnerMemberID
	}
	if _, _, err := h.db.CloseQuestion(h.ctx, c); err != nil {
		h.t.Fatal(err)
	}
	h.publish(run, events.RunQuestionPayload{QuestionID: q.ID, State: to})
}

// A blocking or soon question pushes as a need does and clears once
// answered; an fyi one goes to the digest; once two of a run's questions
// took their default within the hour, its next one goes to the digest
// too, but not once two were withdrawn, which the owner answered in chat;
// with the questions setting off nothing is pushed or queued.
func TestQuestionsPushByUrgency(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	if err := h.db.SetWorkspaceQuestions(h.ctx, h.ws.ID, true, ""); err != nil {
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

	chat := h.run(h.ada, "Answered in chat", domain.LaunchACP)
	for i := range loopingDefaults {
		q := h.ask(chat, fmt.Sprint("w", i), protocol.QuestionUrgencyBlocking)
		phone.expect(t, notification{Title: "Answered in chat", Body: "Asks you: " + q.Text, Run: string(chat.ID)})
		if _, err := h.db.WithdrawQuestion(h.ctx, q.ID, chat.ID, time.Now()); err != nil {
			t.Fatal(err)
		}
		h.publish(chat, events.RunQuestionPayload{QuestionID: q.ID, State: protocol.QuestionWithdrawn})
		phone.expect(t, notification{Title: "Answered in chat", Body: clearedBody, Run: string(chat.ID), Clear: true})
	}
	next := h.ask(chat, "w-next", protocol.QuestionUrgencyBlocking)
	phone.expect(t, notification{Title: "Answered in chat", Body: "Asks you: " + next.Text, Run: string(chat.ID)})
	h.closeQuestion(chat, next, protocol.QuestionAnswered)
	phone.expect(t, notification{Title: "Answered in chat", Body: clearedBody, Run: string(chat.ID), Clear: true})

	if err := h.db.SetWorkspaceQuestions(h.ctx, h.ws.ID, false, ""); err != nil {
		t.Fatal(err)
	}
	off := h.run(h.ada, "Off", domain.LaunchACP)
	h.ask(off, "k-off", protocol.QuestionUrgencyBlocking)
	phone.expectNone(t, testQuiet)
	if n := len(h.digestItems(h.ada)); n != 2 {
		t.Fatalf("digest holds %d items with questions off, want the 2 queued before", n)
	}
}

// Once a run's session withdrew loopingWithdrawals of its questions within
// the hour, its next question goes to the digest instead of the phone.
func TestWithdrawnQuestionsSendTheNextToTheDigest(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	if err := h.db.SetWorkspaceQuestions(h.ctx, h.ws.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	run := h.run(h.ada, "Ask and withdraw", domain.LaunchACP)
	for i := range loopingWithdrawals {
		q := h.ask(run, fmt.Sprint("w", i), protocol.QuestionUrgencyBlocking)
		phone.expect(t, notification{Title: "Ask and withdraw", Body: "Asks you: " + q.Text, Run: string(run.ID)})
		if _, err := h.db.WithdrawQuestion(h.ctx, q.ID, run.ID, time.Now()); err != nil {
			t.Fatal(err)
		}
		h.publish(run, events.RunQuestionPayload{QuestionID: q.ID, State: protocol.QuestionWithdrawn})
		phone.expect(t, notification{Title: "Ask and withdraw", Body: clearedBody, Run: string(run.ID), Clear: true})
	}
	next := h.ask(run, "w-next", protocol.QuestionUrgencyBlocking)
	h.eventuallyQueued(h.ada, 1)
	if item := h.digestItems(h.ada)[0]; item.Key != string(h.ada.ID)+"|question:"+next.ID {
		t.Fatalf("digest item %+v, want the question after the withdrawals", item)
	}
	phone.expectNone(t, testQuiet)
}

// A question never stands in for the run's own status: a run that waits
// on input pushes that, fyi question or not. Of a run's questions the most
// urgent pushes, so an fyi asked first does not hide a blocking one, and
// a tap opens Needs you at that question.
func TestQuestionPushKeepsTheStatusAndPicksTheMostUrgent(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	if err := h.db.SetWorkspaceQuestions(h.ctx, h.ws.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	waiting := h.run(h.ada, "Pick a region", domain.LaunchACP)
	h.status(waiting, domain.RunNeedsAttention, domain.ActivityNeedsYou, "needs input: which region?")
	phone.expect(t, notification{Title: "Pick a region", Body: "which region?", Run: string(waiting.ID)})
	h.ask(waiting, "k-fyi", protocol.QuestionUrgencyFYI)
	phone.expectNone(t, testQuiet)
	if n := len(h.digestItems(h.ada)); n != 0 {
		t.Fatalf("digest holds %d items, want the status push to stand alone", n)
	}

	// Apart, so the burst of two runs' needs does not coalesce.
	h = newHarness(t)
	phone = h.subscribe(h.ada)
	if err := h.db.SetWorkspaceQuestions(h.ctx, h.ws.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	run := h.run(h.ada, "Ship it", domain.LaunchACP)
	h.ask(run, "k1", protocol.QuestionUrgencyFYI)
	h.eventuallyQueued(h.ada, 1)
	blocking := h.ask(run, "k2", protocol.QuestionUrgencyBlocking)
	phone.expect(t, notification{Title: "Ship it", Body: "Asks you: " + blocking.Text, Run: string(run.ID)})
	if got := phone.url.Load(); got != QuestionLink(blocking.ID) {
		t.Fatalf("notification opens %v, want %s", got, QuestionLink(blocking.ID))
	}
}

// A question waits on whoever may answer it: the member in control of the
// run while one is, else its owner, and only with Steer on it.
func TestQuestionPushGoesToItsRecipient(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	adas, bobs := h.subscribe(h.ada), h.subscribe(h.bob)
	if err := h.db.SetWorkspaceQuestions(h.ctx, h.ws.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	run := h.run(h.ada, "Ship it", domain.LaunchACP)
	h.take(run, h.bob)
	q := h.ask(run, "k1", protocol.QuestionUrgencyBlocking)
	bobs.expect(t, notification{Title: "Ship it", Body: "Asks you: " + q.Text, Run: string(run.ID)})
	adas.expectNone(t, testQuiet)

	viewer := &domain.Member{DisplayName: "Vic", TailnetLogin: "vic@example.com", Color: "#e6194b", Role: domain.RoleViewer}
	if err := h.db.CreateMember(h.ctx, viewer); err != nil {
		t.Fatal(err)
	}
	if err := h.db.GrantWorkspace(h.ctx, h.ws.ID, viewer.ID, ""); err != nil {
		t.Fatal(err)
	}
	vics := h.subscribe(viewer)
	h.ask(h.run(viewer, "Read only", domain.LaunchACP), "k2", protocol.QuestionUrgencyBlocking)
	vics.expectNone(t, testQuiet)
}

// A needs-input report whose question is open waits on that question's
// recipient: while a teammate controls the run, its status pushes to them
// and not to the owner.
func TestNeedsInputPushGoesToTheQuestionsRecipient(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	adas, bobs := h.subscribe(h.ada), h.subscribe(h.bob)
	if err := h.db.SetWorkspaceQuestions(h.ctx, h.ws.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	run := h.run(h.ada, "Pick a region", domain.LaunchACP)
	h.take(run, h.bob)
	q := &store.Question{RunID: run.ID, Source: store.QuestionFromNeedsInput, IdempotencyKey: "needs-input:1", Text: "which region?", Urgency: protocol.QuestionUrgencyBlocking}
	if _, err := h.db.CreateQuestion(h.ctx, q, 0); err != nil {
		t.Fatal(err)
	}
	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "needs input: which region?")
	bobs.expect(t, notification{Title: "Pick a region", Body: "which region?", Run: string(run.ID)})
	adas.expectNone(t, testQuiet)
}

// A queued question notification holds while its question is open and
// its member's to answer, though a more urgent question of the same run
// is pushed meanwhile.
func TestQueuedQuestionStaysBesideAMoreUrgentOne(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.subscribe(h.ada)
	if err := h.db.SetWorkspaceQuestions(h.ctx, h.ws.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	run := h.run(h.ada, "Ship it", domain.LaunchACP)
	fyi := h.ask(run, "k1", protocol.QuestionUrgencyFYI)
	h.eventuallyQueued(h.ada, 1)
	h.ask(run, "k2", protocol.QuestionUrgencyBlocking)
	item := h.digestItems(h.ada)[0]
	if why, err := (runItems{h.svc}).Stale(h.ctx, item); err != nil || why != "" {
		t.Fatalf("fyi beside a blocking question: stale %q, %v; want it kept", why, err)
	}
	h.closeQuestion(run, fyi, protocol.QuestionAnswered)
	if why, err := (runItems{h.svc}).Stale(h.ctx, item); err != nil || why == "" {
		t.Fatalf("answered fyi: stale %q, %v; want it dropped", why, err)
	}
}
