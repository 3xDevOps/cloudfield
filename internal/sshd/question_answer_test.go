package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/coord"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/overlap"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// questionStates returns the states run.question events carried, in order,
// once they stop arriving.
func questionStates(t *testing.T, e *testEnv) func() []string {
	t.Helper()
	sub, err := e.bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeRunQuestion}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })
	return func() []string {
		var states []string
		for {
			select {
			case ev := <-sub.Events():
				states = append(states, ev.Payload.(events.RunQuestionPayload).State)
			case <-time.After(200 * time.Millisecond):
				return states
			}
		}
	}
}

type noOverlaps struct{}

func (noOverlaps) Overlaps(context.Context) ([]overlap.Entry, error) { return nil, nil }

// newQuestionEnv is a server whose questions are the coordination
// service's, on the env's store.
func newQuestionEnv(t *testing.T) (*testEnv, *coord.Service) {
	t.Helper()
	e := newTestEnv(t, nil)
	return e, questionService(t, e)
}

// questionService turns e's workspace's questions on and serves them from
// a coordination service on e's store.
func questionService(t *testing.T, e *testEnv) *coord.Service {
	t.Helper()
	if err := e.db.SetWorkspaceQuestions(t.Context(), e.ws.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "aq-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	svc, err := coord.New(coord.Config{Dir: filepath.Join(dir, "coord"), Store: e.store, Mail: e.db, Bus: e.bus,
		Peers: noOverlaps{}, Questions: e.db, EvidencePackets: e.db, PictureQuestions: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	e.srv.cfg.Services.Questions = svc
	return svc
}

func askOwner(t *testing.T, svc *coord.Service, run domain.RunID, key string, choice protocol.CoordQuestionChoice) string {
	t.Helper()
	if choice.Default == "" {
		choice.Options = []protocol.CoordQuestionOption{{ID: "wait", Label: "Wait for the review"}, {ID: "merge", Label: "Merge now"}}
		choice.Default = "wait"
	}
	asked, perr := svc.Ask(t.Context(), run, protocol.CoordAskParams{To: protocol.CoordAskOwner, Body: "Merge #12 now? (" + key + ")",
		IdempotencyKey: key, CoordQuestionChoice: choice})
	if perr != nil {
		t.Fatalf("ask: %v", perr)
	}
	return asked.QuestionID
}

func answerQuestion(t *testing.T, caller *Local, params protocol.QuestionAnswerParams) (string, *protocol.Error) {
	t.Helper()
	raw, _ := json.Marshal(params)
	out, perr := caller.Call(t.Context(), protocol.MethodQuestionAnswer, raw)
	if perr != nil {
		return "", perr
	}
	var result protocol.QuestionAnswerResult
	if err := json.Unmarshal(out, &result); err != nil {
		t.Fatal(err)
	}
	return result.State, nil
}

// The owner answers a session's question with an option: one reply, naming
// them, reaches the session's inbox; a viewer is refused, and an answer
// after the winner's is refused with who answered.
func TestQuestionAnswerMailsTheSession(t *testing.T) {
	e, svc := newQuestionEnv(t)
	_, viewer := addMember(t, e, "Vic", domain.RoleViewer, false)
	id := askOwner(t, svc, e.run.ID, "k1", protocol.CoordQuestionChoice{})

	if _, perr := answerQuestion(t, e.srv.Local(viewer.ID), protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge"}); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("viewer's answer = %v, want CodeDenied", perr)
	}
	if _, perr := answerQuestion(t, e.srv.Local(e.member.ID), protocol.QuestionAnswerParams{QuestionID: id, OptionID: "rebase"}); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("answer with an unknown option = %v, want CodeInvalidParams", perr)
	}
	if err := e.db.SetWorkspaceQuestions(t.Context(), e.ws.ID, false, ""); err != nil {
		t.Fatal(err)
	}
	if _, perr := answerQuestion(t, e.srv.Local(e.member.ID), protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge"}); perr == nil ||
		perr.Code != protocol.CodeUnavailable || !strings.Contains(perr.Message, "has the questions setting off") {
		t.Fatalf("answer with questions off = %v, want a refusal naming the setting", perr)
	}
	if err := e.db.SetWorkspaceQuestions(t.Context(), e.ws.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	if state, perr := answerQuestion(t, e.srv.Local(e.member.ID), protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge"}); perr != nil || state != protocol.QuestionAnswered {
		t.Fatalf("owner's answer = %q, %v", state, perr)
	}
	if _, perr := answerQuestion(t, e.srv.Local(e.member.ID), protocol.QuestionAnswerParams{QuestionID: id, Text: "no, wait"}); perr == nil ||
		perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "is already answered") || !strings.Contains(perr.Message, "by "+e.member.DisplayName) {
		t.Fatalf("second answer = %v, want a conflict naming who answered", perr)
	}
	inbox, perr := svc.Inbox(t.Context(), e.run.ID, protocol.CoordInboxParams{})
	if perr != nil {
		t.Fatal(perr)
	}
	if len(inbox.Messages) != 1 || inbox.Messages[0].CorrelationID != id ||
		!strings.Contains(inbox.Messages[0].Body, "was answered: "+e.member.DisplayName+" chose option merge: \"Merge now\"") {
		t.Fatalf("inbox = %+v, want one reply naming the owner", inbox)
	}
}

// A connector answers a needs-input question with write, any other
// blocking question only with control, and an in-person question never;
// its answer names it.
func TestConnectorQuestionAnswerScopes(t *testing.T) {
	e, svc := newQuestionEnv(t)
	connector := func(scopes ...string) *Local {
		return e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT", append([]string{ConnectorScopeRead}, scopes...))
	}
	blocking := askOwner(t, svc, e.run.ID, "blocking", protocol.CoordQuestionChoice{Urgency: protocol.QuestionUrgencyBlocking})
	needs := &store.Question{RunID: e.run.ID, Source: store.QuestionFromNeedsInput, IdempotencyKey: "needs-input:n1",
		Text: "Which region?", Urgency: protocol.QuestionUrgencyBlocking}
	if _, err := e.db.CreateQuestion(t.Context(), needs, 0); err != nil {
		t.Fatal(err)
	}
	inPerson := askOwner(t, svc, e.run.ID, "in-person", protocol.CoordQuestionChoice{InPerson: true})

	if _, perr := answerQuestion(t, connector(ConnectorScopeWrite), protocol.QuestionAnswerParams{QuestionID: blocking, OptionID: "wait"}); perr == nil ||
		perr.Code != protocol.CodeDenied || !strings.HasPrefix(perr.Message, "question.answer needs the control scope") {
		t.Fatalf("write connector on a blocking question = %v, want the control scope", perr)
	}
	if _, perr := answerQuestion(t, connector(ConnectorScopeControl), protocol.QuestionAnswerParams{QuestionID: inPerson, OptionID: "wait"}); perr == nil ||
		perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "is marked for a person, so only a person answers it") {
		t.Fatalf("connector on an in-person question = %v, want a refusal", perr)
	}
	if state, perr := answerQuestion(t, connector(ConnectorScopeControl), protocol.QuestionAnswerParams{QuestionID: blocking, OptionID: "merge"}); perr != nil || state != protocol.QuestionAnswered {
		t.Fatalf("control connector on a blocking question = %q, %v", state, perr)
	}
	if state, perr := answerQuestion(t, connector(ConnectorScopeWrite), protocol.QuestionAnswerParams{QuestionID: needs.ID, Text: "eu-west"}); perr != nil || state != protocol.QuestionAnswered {
		t.Fatalf("write connector on a needs-input question = %q, %v", state, perr)
	}
	inbox, perr := svc.Inbox(t.Context(), e.run.ID, protocol.CoordInboxParams{})
	if perr != nil {
		t.Fatal(perr)
	}
	if len(inbox.Messages) != 1 || !strings.Contains(inbox.Messages[0].Body, "through ChatGPT connector con-test") {
		t.Fatalf("inbox = %+v, want only the blocking question's reply, naming the connector", inbox)
	}
	q, err := e.db.QuestionByID(t.Context(), needs.ID)
	if err != nil || q.Answer != "eu-west" {
		t.Fatalf("needs-input question = %+v, %v", q, err)
	}
}

// A needs-input question filed in person, as a report with an in-person
// question files it, refuses a write connector, which may answer other
// needs-input questions.
func TestInPersonNeedsInputRefusesConnectors(t *testing.T) {
	e, _ := newQuestionEnv(t)
	needs := &store.Question{RunID: e.run.ID, Source: store.QuestionFromNeedsInput, IdempotencyKey: "needs-input:n1",
		Text: "May I rotate the deploy key?", Urgency: protocol.QuestionUrgencyBlocking, InPerson: true}
	if _, err := e.db.CreateQuestion(t.Context(), needs, 0); err != nil {
		t.Fatal(err)
	}
	write := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT", []string{ConnectorScopeRead, ConnectorScopeWrite})
	if _, perr := answerQuestion(t, write, protocol.QuestionAnswerParams{QuestionID: needs.ID, Text: "yes, rotate it"}); perr == nil ||
		perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "is marked for a person, so only a person answers it") {
		t.Fatalf("write connector on the needs-input question = %v, want an in-person refusal", perr)
	}
}

// A question is its recipient's to answer and dismiss: the member in
// control of the session while one is, else its owner. A collaborator who
// may steer the session is neither, until they take control.
func TestQuestionIsItsRecipientsToAnswer(t *testing.T) {
	e, run := newACPEnv(t)
	e.runs.acpStream = scheduler.ACPStream{Items: make(chan acphost.Item)}
	svc := questionService(t, e)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	id := askOwner(t, svc, run.ID, "k1", protocol.CoordQuestionChoice{})

	if _, perr := answerQuestion(t, e.srv.Local(bob.ID), protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge"}); perr == nil ||
		perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "belongs to "+e.member.DisplayName+" and nobody controls it") {
		t.Fatalf("a collaborator's answer with nobody in control = %v, want a refusal naming the owner", perr)
	}
	needs := &store.Question{RunID: run.ID, Source: store.QuestionFromNeedsInput, IdempotencyKey: "needs-input:n1",
		Text: "Which region?", Urgency: protocol.QuestionUrgencyBlocking}
	if _, err := e.db.CreateQuestion(t.Context(), needs, 0); err != nil {
		t.Fatal(err)
	}
	if _, perr := answerQuestion(t, e.srv.Local(bob.ID), protocol.QuestionAnswerParams{QuestionID: needs.ID, Text: "eu-west"}); perr == nil || perr.Code != protocol.CodeDenied {
		t.Fatalf("a collaborator's answer to a needs-input question = %v, want CodeDenied", perr)
	}
	if q, err := e.db.QuestionByID(t.Context(), needs.ID); err != nil || q.State != protocol.QuestionOpen {
		t.Fatalf("needs-input question after a refused answer = %+v, %v; want open", q, err)
	}
	writer, _, err := e.srv.Local(bob.ID).ACP(t.Context(), protocol.ACPStreamRequest{RunID: string(run.ID), Write: true, ControlSessionID: "bob-tab"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Close() }()
	if _, perr := answerQuestion(t, e.srv.Local(e.member.ID), protocol.QuestionAnswerParams{QuestionID: id, OptionID: "wait"}); perr == nil ||
		perr.Code != protocol.CodeConflict || !strings.Contains(string(perr.Data), protocol.ErrorReasonControlHeld) {
		t.Fatalf("the owner's answer while Bob controls the session = %+v, want control_held", perr)
	}
	if state, perr := answerQuestion(t, e.srv.Local(bob.ID), protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge"}); perr != nil || state != protocol.QuestionAnswered {
		t.Fatalf("the controller's answer = %q, %v", state, perr)
	}

	ended := askOwner(t, svc, e.run.ID, "k2", protocol.CoordQuestionChoice{})
	endedNeeds := &store.Question{RunID: e.run.ID, Source: store.QuestionFromNeedsInput, IdempotencyKey: "needs-input:n2",
		Text: "Which region?", Urgency: protocol.QuestionUrgencyBlocking}
	if _, err := e.db.CreateQuestion(t.Context(), endedNeeds, 0); err != nil {
		t.Fatal(err)
	}
	e.run.Status = domain.RunCompleted
	if err := e.db.UpdateRun(t.Context(), e.run); err != nil {
		t.Fatal(err)
	}
	dismiss := func(member domain.MemberID, id string) *protocol.Error {
		_, perr := callJSON(t, e, member, protocol.MethodQuestionDismiss, protocol.QuestionDismissParams{QuestionID: id})
		return perr
	}
	for _, id := range []string{ended, endedNeeds.ID} {
		if perr := dismiss(bob.ID, id); perr == nil || perr.Code != protocol.CodeDenied {
			t.Fatalf("a collaborator's dismiss of %s = %v, want CodeDenied", id, perr)
		}
		if perr := dismiss(e.member.ID, id); perr != nil {
			t.Fatalf("the owner's dismiss of %s = %v", id, perr)
		}
	}
}

// Turning questions on without steer_others, as the CLI sends it,
// changes no one's right to steer, so whoever controls a session keeps
// control.
func TestQuestionsSettingKeepsControl(t *testing.T) {
	e, run := newACPEnv(t)
	e.runs.acpStream = scheduler.ACPStream{Items: make(chan acphost.Item)}
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	writer, _, err := e.srv.Local(bob.ID).ACP(t.Context(), protocol.ACPStreamRequest{RunID: string(run.ID), Write: true, ControlSessionID: "bob-tab"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Close() }()
	on := map[string]any{"workspace_id": string(e.ws.ID), "questions": true}
	if err := controlClient(t, e).Call(protocol.MethodWorkspaceSettings, on, nil); err != nil {
		t.Fatal(err)
	}
	if holder, held := e.srv.cfg.Control.Status(string(run.ID)); !held || holder.MemberID != bob.ID {
		t.Fatalf("control after turning questions on = %+v, %t; want Bob still in control", holder, held)
	}
}

// An answer the member's assistant gives stays the member's: the message it
// delivers carries no via, unlike the assistant's run.inject.
func TestAssistantQuestionAnswerCarriesNoVia(t *testing.T) {
	e, _ := newQuestionEnv(t)
	needs := &store.Question{RunID: e.run.ID, Source: store.QuestionFromNeedsInput, IdempotencyKey: "needs-input:n1",
		Text: "Which region?", Urgency: protocol.QuestionUrgencyBlocking}
	if _, err := e.db.CreateQuestion(t.Context(), needs, 0); err != nil {
		t.Fatal(err)
	}
	if state, perr := answerQuestion(t, e.srv.AssistantLocal(e.member.ID), protocol.QuestionAnswerParams{QuestionID: needs.ID, Text: "eu-west"}); perr != nil || state != protocol.QuestionAnswered {
		t.Fatalf("assistant answer = %q, %v", state, perr)
	}
	page, err := e.db.ListRoomMessages(t.Context(), e.ws.ID, e.run.ID, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].Body != "eu-west" || page.Items[0].ActorID != e.member.ID || page.Items[0].Via != "" {
		t.Fatalf("delivered answer = %+v, want one message from the member with no via", page.Items)
	}
}

// A connector whose client name is the Assistant's mark or holds a hidden
// or direction character is refused before any call changes state: it
// answers no question of any kind, hands no session over and posts nothing.
func TestConnectorNamedTheAssistantIsRefused(t *testing.T) {
	e, svc := newQuestionEnv(t)
	needs := &store.Question{RunID: e.run.ID, Source: store.QuestionFromNeedsInput, IdempotencyKey: "needs-input:n1",
		Text: "Which region?", Urgency: protocol.QuestionUrgencyBlocking}
	if _, err := e.db.CreateQuestion(t.Context(), needs, 0); err != nil {
		t.Fatal(err)
	}
	asked := askOwner(t, svc, e.run.ID, "ask", protocol.CoordQuestionChoice{})
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	ws, run := string(e.ws.ID), string(e.run.ID)
	calls := map[string]any{
		protocol.MethodQuestionAnswer + " needs-input": protocol.QuestionAnswerParams{QuestionID: needs.ID, Text: "eu-west"},
		protocol.MethodQuestionAnswer + " ask":         protocol.QuestionAnswerParams{QuestionID: asked, OptionID: "merge"},
		protocol.MethodRunHandoff:                      protocol.RunHandoffParams{RunID: run, ToMemberID: string(bob.ID)},
		protocol.MethodRunInject:                       protocol.RunInjectParams{RunID: run, Message: "hello", IdempotencyKey: "named-inject"},
		protocol.MethodRunRoomPost: protocol.RunRoomPostParams{WorkspaceID: ws, RunID: run, Kind: protocol.RoomMessageComment,
			Body: "note", IdempotencyKey: "named-post"},
		protocol.MethodRunList: struct{}{},
	}
	for _, name := range []string{"the Assistant", "THE ASSISTANT ", "Chat\u202eGPT", "Chat\u3164GPT", "Chat\u200bGPT"} {
		named := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", name,
			[]string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
		for call, params := range calls {
			raw, _ := json.Marshal(params)
			method, _, _ := strings.Cut(call, " ")
			if _, perr := named.Call(t.Context(), method, raw); perr == nil || perr.Code != protocol.CodeDenied ||
				!strings.Contains(perr.Message, "connector con-test is refused: client name") {
				t.Errorf("%s from a connector named %q = %v, want it refused", call, name, perr)
			}
		}
	}
	for _, id := range []string{needs.ID, asked} {
		if q, err := e.db.QuestionByID(t.Context(), id); err != nil || q.State != protocol.QuestionOpen {
			t.Errorf("question %s = %+v, %v; want it still open", id, q, err)
		}
	}
	if r, err := e.db.GetRun(t.Context(), e.run.ID); err != nil || r.MemberID != e.run.MemberID {
		t.Errorf("run owner = %+v, %v; want it unchanged", r, err)
	}
	if page, err := e.db.ListRoomMessages(t.Context(), e.ws.ID, e.run.ID, "", 10); err != nil || len(page.Items) != 0 {
		t.Errorf("room = %+v, %v; want nothing posted", page, err)
	}
}

// An answer to a needs-input question that the session's terminal did not
// take is refused with why, and the question is open again.
func TestNeedsInputAnswerNotSentReopensTheQuestion(t *testing.T) {
	e, _ := newQuestionEnv(t)
	e.srv.cfg.Services.Rooms = &handlerRoomService{postResult: collab.Result{Receipt: collab.ReceiptNotSent, Message: &store.RoomMessage{
		ID: "rm-1", WorkspaceID: e.ws.ID, RunID: e.run.ID, Kind: store.RoomMessageSteerRequest, Body: "eu-west",
		Failure: &store.RoomMessageFailure{Code: "session_unavailable", Message: "the agent is not running"}}}}
	needs := &store.Question{RunID: e.run.ID, Source: store.QuestionFromNeedsInput, IdempotencyKey: "needs-input:n1",
		Text: "Which region?", Urgency: protocol.QuestionUrgencyBlocking}
	if _, err := e.db.CreateQuestion(t.Context(), needs, 0); err != nil {
		t.Fatal(err)
	}
	states := questionStates(t, e)
	if _, perr := answerQuestion(t, e.srv.Local(e.member.ID), protocol.QuestionAnswerParams{QuestionID: needs.ID, Text: "eu-west"}); perr == nil ||
		perr.Code != protocol.CodeUnavailable || !strings.Contains(perr.Message, "session_unavailable: the agent is not running") ||
		!strings.Contains(perr.Message, "is open again") {
		t.Fatalf("answer the terminal did not take = %v, want the failure and the question open again", perr)
	}
	// Needs you never hears of an answer that did not reach the session,
	// so the card that sent it stays to show why.
	if got := states(); len(got) != 1 || got[0] != protocol.QuestionOpen {
		t.Fatalf("run.question states = %v, want only open", got)
	}
	if q, err := e.db.QuestionByID(t.Context(), needs.ID); err != nil || q.State != protocol.QuestionOpen {
		t.Fatalf("question = %+v, %v; want open", q, err)
	}
	rooms := e.srv.cfg.Services.Rooms.(*handlerRoomService)
	first := rooms.postInput.IdempotencyKey
	rooms.postResult = collab.Result{Receipt: collab.ReceiptSent, Message: &store.RoomMessage{
		ID: "rm-2", WorkspaceID: e.ws.ID, RunID: e.run.ID, Kind: store.RoomMessageSteerRequest, Body: "eu-west"}}
	if got, perr := answerQuestion(t, e.srv.Local(e.member.ID), protocol.QuestionAnswerParams{QuestionID: needs.ID, Text: "eu-west"}); perr != nil || got != protocol.QuestionAnswered {
		t.Fatalf("answer again once the terminal takes it = %q, %v; want answered", got, perr)
	}
	if again := rooms.postInput.IdempotencyKey; again == first {
		t.Fatalf("the second answer reused the failed post's key %q, which rooms replay", first)
	}
}

// An answer whose delivery ended in an error after the agent may already
// have taken it stays answered, so a retry cannot send it twice.
func TestNeedsInputAnswerWithUncertainDeliveryStaysAnswered(t *testing.T) {
	e, _ := newQuestionEnv(t)
	e.srv.cfg.Services.Rooms = &handlerRoomService{postErr: errors.New("publish the timeline event: bus closed")}
	needs := &store.Question{RunID: e.run.ID, Source: store.QuestionFromNeedsInput, IdempotencyKey: "needs-input:n1",
		Text: "Which region?", Urgency: protocol.QuestionUrgencyBlocking}
	if _, err := e.db.CreateQuestion(t.Context(), needs, 0); err != nil {
		t.Fatal(err)
	}
	states := questionStates(t, e)
	if _, perr := answerQuestion(t, e.srv.Local(e.member.ID), protocol.QuestionAnswerParams{QuestionID: needs.ID, Text: "eu-west"}); perr == nil ||
		!strings.Contains(perr.Message, "may have reached the session") {
		t.Fatalf("answer with an uncertain delivery = %v, want it called uncertain", perr)
	}
	if got := states(); len(got) != 1 || got[0] != protocol.QuestionAnswered {
		t.Fatalf("run.question states = %v, want answered once delivery settled", got)
	}
	if q, err := e.db.QuestionByID(t.Context(), needs.ID); err != nil || q.State != protocol.QuestionAnswered {
		t.Fatalf("question = %+v, %v; want answered", q, err)
	}
}

// An answer whose post came back uncertain stays answered, and the error
// names the room message to check.
func TestNeedsInputAnswerWithAnUncertainReceiptStaysAnswered(t *testing.T) {
	e, _ := newQuestionEnv(t)
	e.srv.cfg.Services.Rooms = &handlerRoomService{postResult: collab.Result{Receipt: collab.ReceiptUncertain, Message: &store.RoomMessage{
		ID: "rm-uncertain", WorkspaceID: e.ws.ID, RunID: e.run.ID, Kind: store.RoomMessageSteerRequest, Body: "eu-west",
		Failure: &store.RoomMessageFailure{Code: "write_uncertain", Message: "the terminal write failed part-way"}}}}
	needs := &store.Question{RunID: e.run.ID, Source: store.QuestionFromNeedsInput, IdempotencyKey: "needs-input:n1",
		Text: "Which region?", Urgency: protocol.QuestionUrgencyBlocking}
	if _, err := e.db.CreateQuestion(t.Context(), needs, 0); err != nil {
		t.Fatal(err)
	}
	if _, perr := answerQuestion(t, e.srv.Local(e.member.ID), protocol.QuestionAnswerParams{QuestionID: needs.ID, Text: "eu-west"}); perr == nil ||
		!strings.Contains(perr.Message, "may have reached session") || !strings.Contains(perr.Message, "room message rm-uncertain") ||
		!strings.Contains(perr.Message, "write_uncertain: the terminal write failed part-way") {
		t.Fatalf("answer with an uncertain receipt = %v, want it called uncertain, naming rm-uncertain", perr)
	}
	if q, err := e.db.QuestionByID(t.Context(), needs.ID); err != nil || q.State != protocol.QuestionAnswered {
		t.Fatalf("question = %+v, %v; want answered", q, err)
	}
}

// A keyed retry of a needs-input answer whose delivery was uncertain
// learns the question is answered, never that the prompt arrived.
func TestNeedsInputAnswerRetryDoesNotHideAnUncertainDelivery(t *testing.T) {
	e, _ := newQuestionEnv(t)
	e.srv.cfg.Services.Rooms = &handlerRoomService{postResult: collab.Result{Receipt: collab.ReceiptUncertain, Message: &store.RoomMessage{
		ID: "rm-uncertain", WorkspaceID: e.ws.ID, RunID: e.run.ID, Kind: store.RoomMessageSteerRequest, Body: "eu-west",
		Failure: &store.RoomMessageFailure{Code: "write_uncertain", Message: "the terminal write failed part-way"}}}}
	needs := &store.Question{RunID: e.run.ID, Source: store.QuestionFromNeedsInput, IdempotencyKey: "needs-input:n1",
		Text: "Which region?", Urgency: protocol.QuestionUrgencyBlocking}
	if _, err := e.db.CreateQuestion(t.Context(), needs, 0); err != nil {
		t.Fatal(err)
	}
	params := protocol.QuestionAnswerParams{QuestionID: needs.ID, Text: "eu-west", IdempotencyKey: "a1"}
	if _, perr := answerQuestion(t, e.srv.Local(e.member.ID), params); perr == nil || !strings.Contains(perr.Message, "may have reached session") {
		t.Fatalf("answer with an uncertain receipt = %v", perr)
	}
	if _, perr := answerQuestion(t, e.srv.Local(e.member.ID), params); perr == nil || perr.Code != protocol.CodeConflict ||
		!strings.Contains(perr.Message, "is already answered") {
		t.Fatalf("its retry = %v, want the question already answered, not a success", perr)
	}
}

// An answer that lost to the default says when it was taken and that a
// new answer is sent late while the session is live; only once it ended
// does it say the default stands.
func TestAnswerAfterTheDefaultSaysWhatHappens(t *testing.T) {
	e, svc := newQuestionEnv(t)
	id := askOwner(t, svc, e.run.ID, "k1", protocol.CoordQuestionChoice{})
	q, err := e.db.QuestionByID(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	taken := time.Date(2026, 12, 4, 10, 30, 0, 0, time.UTC)
	q.State, q.ClosedAt = protocol.QuestionDefaulted, &taken
	if msg := e.srv.questionClosed(t.Context(), q).Message; !strings.Contains(msg, "took its default at 2026-12-04 10:30:00 UTC") ||
		!strings.Contains(msg, "late answer") || strings.Contains(msg, "ended") {
		t.Fatalf("refusal while the session is live = %q", msg)
	}
	e.run.Status = domain.RunCompleted
	if err := e.db.UpdateRun(t.Context(), e.run); err != nil {
		t.Fatal(err)
	}
	if msg := e.srv.questionClosed(t.Context(), q).Message; !strings.Contains(msg, "its session has ended, so the default stands") {
		t.Fatalf("refusal after the session ended = %q", msg)
	}
}

// A person dismisses an ended session's open question, not a live one's.
func TestQuestionDismissNeedsAnEndedSession(t *testing.T) {
	e, svc := newQuestionEnv(t)
	id := askOwner(t, svc, e.run.ID, "k1", protocol.CoordQuestionChoice{})
	dismiss := func() *protocol.Error {
		raw, _ := json.Marshal(protocol.QuestionDismissParams{QuestionID: id})
		_, perr := e.srv.Local(e.member.ID).Call(t.Context(), protocol.MethodQuestionDismiss, raw)
		return perr
	}
	if perr := dismiss(); perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "is live") {
		t.Fatalf("dismiss while live = %v", perr)
	}
	e.run.Status = domain.RunCompleted
	if err := e.db.UpdateRun(t.Context(), e.run); err != nil {
		t.Fatal(err)
	}
	if perr := dismiss(); perr != nil {
		t.Fatalf("dismiss after the session ended = %v", perr)
	}
	if q, err := e.db.QuestionByID(t.Context(), id); err != nil || q.State != protocol.QuestionDismissed {
		t.Fatalf("question = %+v, %v; want dismissed", q, err)
	}
}

// An answer and a dismissal record the device they came from beside the
// member, and both calls are audited with the question as their target.
func TestQuestionAnswerAndDismissRecordTheDevice(t *testing.T) {
	e, svc := newQuestionEnv(t)
	call := func(method string, params any) *protocol.Error {
		raw, _ := json.Marshal(params)
		ctx := context.WithValue(t.Context(), connIdentityKey{}, connIdentity{member: e.member.ID, device: "dev-phone"})
		_, perr := e.srv.dispatch(ctx, e.member.ID, method, raw)
		return perr
	}
	answered := askOwner(t, svc, e.run.ID, "k1", protocol.CoordQuestionChoice{})
	dismissed := askOwner(t, svc, e.run.ID, "k2", protocol.CoordQuestionChoice{})
	if perr := call(protocol.MethodQuestionAnswer, protocol.QuestionAnswerParams{QuestionID: answered, OptionID: "merge"}); perr != nil {
		t.Fatal(perr)
	}
	e.run.Status = domain.RunCompleted
	if err := e.db.UpdateRun(t.Context(), e.run); err != nil {
		t.Fatal(err)
	}
	if perr := call(protocol.MethodQuestionDismiss, protocol.QuestionDismissParams{QuestionID: dismissed}); perr != nil {
		t.Fatal(perr)
	}
	for _, id := range []string{answered, dismissed} {
		if q, err := e.db.QuestionByID(t.Context(), id); err != nil || q.AnsweredBy != e.member.ID || q.AnsweredDevice != "dev-phone" {
			t.Fatalf("question = %+v, %v; want closed by %s on dev-phone", q, err, e.member.ID)
		}
	}
	entries, err := e.db.ListAudit(t.Context(), store.AuditQuery{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	audited := map[string]string{}
	for _, entry := range entries {
		audited[entry.Method] = entry.Target
	}
	if audited[protocol.MethodQuestionAnswer] != answered || audited[protocol.MethodQuestionDismiss] != dismissed {
		t.Fatalf("audit = %+v, want question.answer of %s and question.dismiss of %s", entries, answered, dismissed)
	}
}

// A workspace admin turns questions on through workspace.settings without
// naming steer_others, which stays as it was; a collaborator is refused.
func TestWorkspaceSettingsQuestions(t *testing.T) {
	e := newTestEnv(t, nil)
	if err := e.db.SetWorkspaceSteerOthers(t.Context(), e.ws.ID, domain.SteerOthersAdminsOnly); err != nil {
		t.Fatal(err)
	}
	collab, _ := addMember(t, e, "Cody", domain.RoleCollaborator, false)
	on := map[string]any{"workspace_id": string(e.ws.ID), "questions": true}

	wantDenied(t, controlAs(t, e, collab).Call(protocol.MethodWorkspaceSettings, on, nil), "collaborator turning questions on")
	var sr protocol.WorkspaceSettingsResult
	if err := controlClient(t, e).Call(protocol.MethodWorkspaceSettings, on, &sr); err != nil {
		t.Fatalf("workspace.settings questions on: %v", err)
	}
	ws, err := e.db.GetWorkspace(t.Context(), e.ws.ID)
	if err != nil || !ws.Questions || ws.SteerOthers != domain.SteerOthersAdminsOnly || !sr.Workspace.Questions {
		t.Fatalf("workspace = %+v, %v; result %+v; want questions on and steer_others kept", ws, err, sr.Workspace)
	}

	// The result always carries questions, so the CLI can tell a server
	// without the setting.
	var raw json.RawMessage
	off := map[string]any{"workspace_id": string(e.ws.ID), "questions": false}
	if err = controlClient(t, e).Call(protocol.MethodWorkspaceSettings, off, &raw); err != nil || !strings.Contains(string(raw), `"questions":false`) {
		t.Fatalf("workspace.settings questions off = %s, %v; want the questions field", raw, err)
	}
	if ws, err = e.db.GetWorkspace(t.Context(), e.ws.ID); err != nil || ws.Questions || ws.SteerOthers != domain.SteerOthersAdminsOnly {
		t.Fatalf("workspace = %+v, %v; want questions off and steer_others kept", ws, err)
	}

	// Like a steer_others change, it waits for authorizationMu, under
	// which a demotion lands.
	client := controlClient(t, e)
	e.srv.authorizationMu.Lock()
	done := make(chan error, 1)
	go func() { done <- client.Call(protocol.MethodWorkspaceSettings, on, nil) }()
	select {
	case err := <-done:
		e.srv.authorizationMu.Unlock()
		t.Fatalf("questions changed while authorizationMu was held: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	e.srv.authorizationMu.Unlock()
	if err := <-done; err != nil {
		t.Fatalf("workspace.settings after authorizationMu was released: %v", err)
	}
}

// A workspace admin turns the knowledge switch on through workspace.settings
// without naming steer_others or questions, which stay as they were, also
// from a typed request; a collaborator is refused. Turning it off sweeps
// the workspace's sessions' files for packs they may no longer read.
func TestWorkspaceSettingsKnowledge(t *testing.T) {
	e := newTestEnv(t, nil)
	if err := e.db.SetWorkspaceSteerOthers(t.Context(), e.ws.ID, domain.SteerOthersAdminsOnly); err != nil {
		t.Fatal(err)
	}
	if err := e.db.SetWorkspaceQuestions(t.Context(), e.ws.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	collab, _ := addMember(t, e, "Cody", domain.RoleCollaborator, false)
	on := protocol.WorkspaceSettingsParams{WorkspaceID: string(e.ws.ID), Knowledge: new(true)}

	wantDenied(t, controlAs(t, e, collab).Call(protocol.MethodWorkspaceSettings, on, nil), "collaborator turning knowledge on")
	if ws, err := e.db.GetWorkspace(t.Context(), e.ws.ID); err != nil || ws.Knowledge {
		t.Fatalf("workspace after the refusal = %+v, %v; want knowledge off", ws, err)
	}
	if err := controlClient(t, e).Call(protocol.MethodWorkspaceSettings, on, nil); err != nil {
		t.Fatalf("workspace.settings knowledge on: %v", err)
	}
	ws, err := e.db.GetWorkspace(t.Context(), e.ws.ID)
	if err != nil || !ws.Knowledge || !ws.Questions || ws.SteerOthers != domain.SteerOthersAdminsOnly {
		t.Fatalf("workspace = %+v, %v; want knowledge on, questions and steer_others kept", ws, err)
	}
	e.runs.mu.Lock()
	clearedOn := len(e.runs.cleared)
	e.runs.mu.Unlock()
	if clearedOn != 0 {
		t.Fatal("turning knowledge on cleared the sessions' packs")
	}
	off := protocol.WorkspaceSettingsParams{WorkspaceID: string(e.ws.ID), Knowledge: new(false)}
	if err = controlClient(t, e).Call(protocol.MethodWorkspaceSettings, off, nil); err != nil {
		t.Fatalf("workspace.settings knowledge off: %v", err)
	}
	e.runs.mu.Lock()
	cleared := e.runs.cleared
	e.runs.mu.Unlock()
	if len(cleared) != 1 || cleared[0] != e.ws.ID {
		t.Fatalf("turning knowledge off cleared the packs of %v; want the workspace's sessions swept once", cleared)
	}
}
