package sshd

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// waitingRun is a session of e's member that waits on its needs-input
// question.
func waitingRun(t *testing.T, e *testEnv) (*domain.Run, *store.Question) {
	t.Helper()
	ctx := t.Context()
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "ship it", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := e.store.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.UpdateRunStatus(ctx, run.ID, domain.RunNeedsAttention, "needs input: which database?", domain.ActivityNeedsYou, nil, nil); err != nil {
		t.Fatal(err)
	}
	q := &store.Question{RunID: run.ID, Source: store.QuestionFromNeedsInput, IdempotencyKey: "needs-input:1", Text: "which database?", Urgency: protocol.QuestionUrgencyBlocking}
	if _, err := e.db.CreateQuestion(ctx, q, 0); err != nil {
		t.Fatal(err)
	}
	return run, q
}

// While a teammate controls a session that waits on its needs-input
// question, the question is theirs alone: the owner lists neither it nor
// the session's needs-input row. The list says when it was read while
// questions are on, and nothing new with them off.
func TestControlledNeedsInputIsListedOnlyToItsController(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) { cfg.Control = control.New(control.Config{}) })
	questionService(t, e)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	run, q := waitingRun(t, e)
	if _, _, err := e.srv.cfg.Control.Acquire(string(run.ID), string(bob.ID), "bob-tab", false); err != nil {
		t.Fatal(err)
	}
	owner := attentionResult(t, e, e.member.ID)
	if asks, rows := asksOf(owner.Items); len(asks) != 0 || len(rows[string(run.ID)]) != 0 {
		t.Fatalf("owner lists %v and rows %v while Bob controls the session, want neither", asks, rows[string(run.ID)])
	}
	if _, err := time.Parse(time.RFC3339Nano, owner.ReadAt); err != nil {
		t.Fatalf("read_at = %q: %v", owner.ReadAt, err)
	}
	if asks, _ := asksOf(attentionResult(t, e, bob.ID).Items); asks[q.ID].Question == nil || !asks[q.ID].Question.Answers {
		t.Fatalf("controller lists %+v, want the question, answerable", asks)
	}
	if err := e.db.SetWorkspaceQuestions(t.Context(), e.ws.ID, false, ""); err != nil {
		t.Fatal(err)
	}
	if off := attentionResult(t, e, e.member.ID); off.ReadAt != "" {
		t.Fatalf("questions off: read_at = %q, want none", off.ReadAt)
	}
}

// A session that ended while it waited on its needs-input question lists
// it, ended, so its owner can dismiss it or follow up; an answer would
// reach nothing.
func TestEndedNeedsInputQuestionIsListed(t *testing.T) {
	e, _ := newQuestionEnv(t)
	run, q := waitingRun(t, e)
	if _, err := e.store.UpdateRunStatus(t.Context(), run.ID, domain.RunCompleted, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	list := attentionResult(t, e, e.member.ID)
	asks, _ := asksOf(list.Optional)
	if got := asks[q.ID].Question; len(list.Items) != 0 || got == nil || !got.Ended || got.ToParent || got.Answers {
		t.Fatalf("ended session's needs-input question = %+v, want it listed, ended, with nothing to answer", got)
	}
}

// Only the session's recorded state says it waits on its needs-input
// question: a waiting summary that reads like one lists nothing.
func TestNeedsInputQuestionFollowsTheRecordedState(t *testing.T) {
	e, _ := newQuestionEnv(t)
	run, q := waitingRun(t, e)
	if _, err := e.store.UpdateRunStatus(t.Context(), run.ID, domain.RunNeedsAttention, "needs input: which database?", domain.ActivityWaitingAgents, nil, nil); err != nil {
		t.Fatal(err)
	}
	if asks, _ := asksOf(attentionResult(t, e, e.member.ID).Items); asks[q.ID].Question != nil {
		t.Fatalf("a session waiting on its agents lists its needs-input question %+v, want none", asks[q.ID].Question)
	}
}

// A default taken in a session a teammate controls is listed to them with
// a late answer, and, like its open questions, not to the owner.
func TestControllerListsTheDefaultsOfTheirSession(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) { cfg.Control = control.New(control.Config{}) })
	svc := questionService(t, e)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	if _, _, err := e.srv.cfg.Control.Acquire(string(e.run.ID), string(bob.ID), "bob-tab", false); err != nil {
		t.Fatal(err)
	}
	asked := askOwner(t, svc, e.run.ID, "k1", protocol.CoordQuestionChoice{})
	if _, _, err := e.db.CloseQuestion(t.Context(), store.QuestionClose{ID: asked, To: protocol.QuestionDefaulted, Kind: "default", Answer: "wait", At: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if list := attentionResult(t, e, bob.ID); len(list.Defaulted) != 1 || list.Defaulted[0].Question.ID != asked || !list.Defaulted[0].Question.Answers {
		t.Fatalf("controller lists defaulted %+v, want the question with a late answer", list.Defaulted)
	}
	if list := attentionResult(t, e, e.member.ID); len(list.Defaulted) != 0 {
		t.Fatalf("owner lists defaulted %+v while Bob controls the session, want none", list.Defaulted)
	}
}

// deliveringRooms stamps each post with the time it was stored, then runs
// during, as the agent would while the prompt is delivered.
type deliveringRooms struct {
	*handlerRoomService
	during func()
}

func (r *deliveringRooms) Post(ctx context.Context, in collab.MessageInput) (collab.Result, error) {
	result, err := r.handlerRoomService.Post(ctx, in)
	posted := *result.Message
	posted.CreatedAt = time.Now().UTC()
	result.Message = &posted
	if r.during != nil {
		r.during()
	}
	return result, err
}

// A prompt delivered after its sender's client went away takes the
// question's place too.
func TestAPromptWhoseSenderLeftSupersedesTheQuestion(t *testing.T) {
	e, _ := newQuestionEnv(t)
	run, q := waitingRun(t, e)
	ctx, leave := context.WithCancel(t.Context())
	e.srv.cfg.Services.Rooms = &deliveringRooms{during: leave, handlerRoomService: &handlerRoomService{postResult: collab.Result{Receipt: collab.ReceiptSent, Message: &store.RoomMessage{
		ID: "rm-1", WorkspaceID: e.ws.ID, RunID: run.ID, Kind: store.RoomMessageSteerRequest, Body: "postgres"}}}}
	raw, err := json.Marshal(protocol.RunInjectParams{RunID: string(run.ID), Message: "postgres", IdempotencyKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	if _, perr := e.srv.Local(e.member.ID).Call(ctx, protocol.MethodRunInject, raw); perr != nil {
		t.Fatalf("run.inject: %v", perr)
	}
	if got, err := e.db.QuestionByID(t.Context(), q.ID); err != nil || got.State != protocol.QuestionSuperseded {
		t.Fatalf("question = %+v, %v; want superseded", got, err)
	}
}

// A prompt that reaches a session waiting on its needs-input question
// takes the question's place: a page that still shows it is refused, and
// it no longer counts as open. One not sent, or with the questions setting
// off, leaves it open. A question the agent files while the prompt is
// delivered asks about that prompt, and stays open.
func TestPromptSupersedesTheNeedsInputQuestion(t *testing.T) {
	e, _ := newQuestionEnv(t)
	rooms := &deliveringRooms{handlerRoomService: &handlerRoomService{postResult: collab.Result{Receipt: collab.ReceiptNotSent, Message: &store.RoomMessage{
		ID: "rm-1", WorkspaceID: e.ws.ID, RunID: e.run.ID, Kind: store.RoomMessageSteerRequest, Body: "postgres"}}}}
	e.srv.cfg.Services.Rooms = rooms
	run, q := waitingRun(t, e)
	inject := func(key string) {
		t.Helper()
		raw, _ := json.Marshal(protocol.RunInjectParams{RunID: string(run.ID), Message: "postgres", IdempotencyKey: key})
		if _, perr := e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodRunInject, raw); perr != nil {
			t.Fatalf("run.inject: %v", perr)
		}
	}
	stateOf := func(id string) string {
		t.Helper()
		got, err := e.db.QuestionByID(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		return got.State
	}
	state := func() string { return stateOf(q.ID) }
	inject("k1")
	if got := state(); got != protocol.QuestionOpen {
		t.Fatalf("after a prompt not sent the question is %s, want open", got)
	}
	rooms.postResult.Receipt = collab.ReceiptSent
	if err := e.db.SetWorkspaceQuestions(t.Context(), e.ws.ID, false, ""); err != nil {
		t.Fatal(err)
	}
	inject("k2")
	if got := state(); got != protocol.QuestionOpen {
		t.Fatalf("questions off: after a prompt the question is %s, want open", got)
	}
	if err := e.db.SetWorkspaceQuestions(t.Context(), e.ws.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	asked := &store.Question{RunID: run.ID, Source: store.QuestionFromNeedsInput, IdempotencyKey: "needs-input:2", Text: "which schema?", Urgency: protocol.QuestionUrgencyBlocking}
	rooms.during = func() {
		time.Sleep(time.Millisecond)
		if _, err := e.db.CreateQuestion(t.Context(), asked, 0); err != nil {
			t.Fatal(err)
		}
	}
	inject("k3")
	if got := state(); got != protocol.QuestionSuperseded {
		t.Fatalf("after a prompt the question is %s, want superseded", got)
	}
	if got := stateOf(asked.ID); got != protocol.QuestionOpen {
		t.Fatalf("a question filed while the prompt was delivered is %s, want open", got)
	}
	if _, perr := answerQuestion(t, e.srv.Local(e.member.ID), protocol.QuestionAnswerParams{QuestionID: q.ID, Text: "mysql"}); perr == nil ||
		perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "a prompt sent to it took its place") {
		t.Fatalf("answer from a stale page = %v, want the superseded refusal", perr)
	}
}
