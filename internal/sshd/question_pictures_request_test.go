package sshd

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func requestPictures(t *testing.T, caller *Local, id string, version int, key string) (string, *protocol.Error) {
	t.Helper()
	raw, _ := json.Marshal(protocol.QuestionPicturesRequestParams{QuestionID: id, Version: version, IdempotencyKey: key})
	out, perr := caller.Call(t.Context(), protocol.MethodQuestionPicturesRequest, raw)
	if perr != nil {
		return "", perr
	}
	var result protocol.QuestionPicturesRequestResult
	if err := json.Unmarshal(out, &result); err != nil {
		t.Fatal(err)
	}
	return result.State, nil
}

func listedQuestion(t *testing.T, e *testEnv, member domain.MemberID, id string) *protocol.AttentionQuestion {
	t.Helper()
	raw, perr := callJSON(t, e, member, protocol.MethodAttentionList, protocol.AttentionListParams{WorkspaceID: string(e.ws.ID)})
	if perr != nil {
		t.Fatal(perr)
	}
	var result protocol.AttentionListResult
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	for item := range result.All() {
		if item.Question != nil && item.Question.ID == id {
			return item.Question
		}
	}
	return nil
}

func pictureMails(t *testing.T, e *testEnv, run domain.RunID) []*store.RunMessage {
	t.Helper()
	var out []*store.RunMessage
	page, err := e.db.ListRunMessages(t.Context(), store.RunMessageFilter{WorkspaceID: e.ws.ID, RunID: run, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range page.Items {
		if strings.Contains(m.Body, "asks for new pictures") {
			out = append(out, &m.RunMessage)
		}
	}
	return out
}

// Only whoever may answer the question now may ask for new pictures, once
// per version whoever asks and from whatever client; a retry returns the
// first result, the request is listed on the question, and a replacement
// clears it. The question stays open.
func TestPicturesRequestIsTheRecipientsOncePerVersion(t *testing.T) {
	e, run := newACPEnv(t)
	e.runs.acpStream = scheduler.ACPStream{Items: make(chan acphost.Item)}
	svc := questionService(t, e)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	id := askPictures(t, e, svc, run, "k1", false)
	owner := e.srv.Local(e.member.ID)

	notAllowed := func(name string, perr *protocol.Error) {
		t.Helper()
		if perr == nil || perr.Code != protocol.CodeDenied {
			t.Fatalf("%s = %v, want CodeDenied", name, perr)
		}
	}
	_, perr := requestPictures(t, e.srv.Local(bob.ID), id, 2, "b0")
	notAllowed("a collaborator's request with nobody in control", perr)
	if string(perr.Data) != string(notAllowedData) || strings.Contains(perr.Message, e.member.DisplayName) {
		t.Fatalf("refusal = %v %s, want only the reason not_allowed", perr, perr.Data)
	}
	_, perr = requestPictures(t, e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT",
		[]string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl}), id, 2, "c0")
	notAllowed("a connector's request", perr)
	_, perr = requestPictures(t, e.srv.AssistantLocal(e.member.ID), id, 2, "a0")
	notAllowed("the Assistant's request", perr)
	if _, perr = requestPictures(t, owner, id, 1, "o1"); perr == nil || perr.Code != protocol.CodeConflict ||
		questionRefusal(t, perr) != (protocol.QuestionRefusal{Reason: protocol.ErrorReasonVersionChanged, Version: 2, State: protocol.QuestionOpen}) {
		t.Fatalf("request for version 1 = %v %s, want version_changed at version 2", perr, perr.Data)
	}
	if n := len(pictureMails(t, e, run.ID)); n != 0 {
		t.Fatalf("%d mails after refused requests, want none", n)
	}

	for i, key := range []string{"o1", "o1"} {
		if state, rerr := requestPictures(t, owner, id, 2, key); rerr != nil || state != protocol.PicturesRequested {
			t.Fatalf("request %d = %q, %v; want requested", i, state, rerr)
		}
	}
	if state, rerr := requestPictures(t, owner, id, 2, "o2"); rerr != nil || state != protocol.PicturesAlreadyRequested {
		t.Fatalf("request from a second client = %q, %v; want already_requested", state, rerr)
	}
	mails := pictureMails(t, e, run.ID)
	want := "Your owner asks for new pictures for your question " + id + ". Take them again and replace that question's pictures; the question stays open. " +
		"Replace them with `cloudfield-internal ask --owner --question-file <path> --replaces " + id + "`, or cloudfield_ask with replaces."
	if len(mails) != 1 || mails[0].Body != want || mails[0].Kind != store.RunMessageKindMessage || mails[0].FromRun != run.ID || mails[0].CorrelationID != id {
		t.Fatalf("mails = %+v, want one message to the session: %q", mails, want)
	}
	listed := listedQuestion(t, e, e.member.ID, id)
	if listed == nil || listed.State != protocol.QuestionOpen || listed.PicturesRequested == nil || listed.PicturesRequested.ByName != e.member.DisplayName || listed.PicturesRequested.At == "" {
		t.Fatalf("listed question = %+v, want open with the owner's request", listed)
	}

	writer, _, err := e.srv.Local(bob.ID).ACP(t.Context(), protocol.ACPStreamRequest{RunID: string(run.ID), Write: true, ControlSessionID: "bob-tab"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Close() }()
	if state, rerr := requestPictures(t, e.srv.Local(bob.ID), id, 2, "b1"); rerr != nil || state != protocol.PicturesAlreadyRequested {
		t.Fatalf("the controller's request after the owner's = %q, %v; want already_requested", state, rerr)
	}
	if _, perr = requestPictures(t, owner, id, 2, "o3"); perr == nil || !strings.Contains(string(perr.Data), protocol.ErrorReasonControlHeld) {
		t.Fatalf("the owner's request while Bob controls the session = %v, want control_held", perr)
	}

	packet := retainPictures(t, e, run)
	replaced, aerr := svc.Ask(t.Context(), run.ID, protocol.CoordAskParams{To: protocol.CoordAskOwner, Body: "Merge #12 now? (k1)",
		IdempotencyKey: "k1-3", Replaces: id, CoordQuestionChoice: pictureChoice(packet, "ar1", false)})
	if aerr != nil || replaced.Version != 3 {
		t.Fatalf("replace = %+v, %v", replaced, aerr)
	}
	if listed = listedQuestion(t, e, bob.ID, id); listed == nil || listed.Version != 3 || listed.PicturesRequested != nil {
		t.Fatalf("listed question after the replacement = %+v, want version 3 with no request", listed)
	}
	if state, rerr := requestPictures(t, e.srv.Local(bob.ID), id, 3, "b2"); rerr != nil || state != protocol.PicturesRequested {
		t.Fatalf("the controller's request for version 3 = %q, %v; want requested", state, rerr)
	}
	if n := len(pictureMails(t, e, run.ID)); n != 2 {
		t.Fatalf("%d mails, want one per version", n)
	}
	if q, err := e.db.QuestionByID(t.Context(), id); err != nil || q.State != protocol.QuestionOpen {
		t.Fatalf("question = %+v, %v; want open", q, err)
	}
}

// A request is refused, in the server's words and with its own reason,
// for a question that closed or whose session ended; a needs-input
// question takes none, and while one is open the session takes no request
// for another of its questions, which leaves it open.
func TestPicturesRequestRefusals(t *testing.T) {
	e, svc := newQuestionEnv(t)
	owner := e.srv.Local(e.member.ID)
	needs := &store.Question{RunID: e.run.ID, Source: store.QuestionFromNeedsInput, IdempotencyKey: "needs-input:n1",
		Text: "Which region?", Urgency: protocol.QuestionUrgencyBlocking}
	if _, err := e.db.CreateQuestion(t.Context(), needs, 0); err != nil {
		t.Fatal(err)
	}
	if _, perr := requestPictures(t, owner, needs.ID, 1, "n1"); perr == nil || perr.Code != protocol.CodeInvalidParams || !strings.Contains(perr.Message, "needs-input") {
		t.Fatalf("request for the needs-input question = %v, want invalid params", perr)
	}
	open := askPictures(t, e, svc, e.run, "k1", false)
	if _, rerr := requestPictures(t, owner, open, 2, "o1"); rerr == nil || questionRefusal(t, rerr).Reason != protocol.ErrorReasonAnswerFirst {
		t.Fatalf("request while the needs-input question is open = %v, want answer_first", rerr)
	}
	if q, err := e.db.QuestionByID(t.Context(), needs.ID); err != nil || q.State != protocol.QuestionOpen || q.PicturesRequested != nil {
		t.Fatalf("needs-input question = %+v, %v; want it open and untouched", q, err)
	}
	if _, err := e.db.SupersedeNeedsInputQuestions(t.Context(), e.run.ID, ""); err != nil {
		t.Fatal(err)
	}
	if state, rerr := requestPictures(t, owner, open, 2, "o1"); rerr != nil || state != protocol.PicturesRequested {
		t.Fatalf("request = %q, %v", state, rerr)
	}

	answered := askPictures(t, e, svc, e.run, "k2", false)
	if _, perr := answerVersioned(t, owner, protocol.QuestionAnswerParams{QuestionID: answered, Text: "later", Version: 2, IdempotencyKey: "ans"}); perr != nil {
		t.Fatal(perr)
	}
	if _, perr := requestPictures(t, owner, answered, 2, "o2"); perr == nil || perr.Code != protocol.CodeConflict ||
		questionRefusal(t, perr).Reason != protocol.ErrorReasonQuestionClosed || !strings.Contains(perr.Message, "is already answered") {
		t.Fatalf("request for an answered question = %v %s, want question_closed", perr, perr.Data)
	}

	ended := askPictures(t, e, svc, e.run, "k3", false)
	e.run.Status = domain.RunCompleted
	if err := e.db.UpdateRun(t.Context(), e.run); err != nil {
		t.Fatal(err)
	}
	if _, perr := requestPictures(t, owner, ended, 2, "o3"); perr == nil || perr.Code != protocol.CodeConflict ||
		questionRefusal(t, perr).Reason != protocol.ErrorReasonSessionEnded || !strings.Contains(perr.Message, "has ended") {
		t.Fatalf("request for an ended session's question = %v %s, want session_ended", perr, perr.Data)
	}
	if n := len(pictureMails(t, e, e.run.ID)); n != 1 {
		t.Fatalf("%d mails, want only the first request's", n)
	}
}

// A caller who may not ask learns only the reason not_allowed, whichever
// check refuses them; a question version that shows no pictures is
// refused with its own reason. Each request is audited.
func TestPicturesRequestRefusalsTellOnlyTheRecipient(t *testing.T) {
	e, svc := newQuestionEnv(t)
	id := askPictures(t, e, svc, e.run, "k1", false)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	_, vera := addMember(t, e, "Vera", domain.RoleViewer, false)
	for name, caller := range map[string]*Local{
		"a collaborator": e.srv.Local(bob.ID),
		"a viewer":       e.srv.Local(vera.ID),
		"a connector":    e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT", []string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl}),
		"the Assistant":  e.srv.AssistantLocal(e.member.ID),
	} {
		_, perr := requestPictures(t, caller, id, 2, "k-"+name)
		if perr == nil || perr.Code != protocol.CodeDenied || string(perr.Data) != string(notAllowedData) ||
			strings.Contains(perr.Message, e.member.DisplayName) || strings.Contains(perr.Message, "version") {
			t.Fatalf("%s's request = %v %s, want Denied with only the reason not_allowed", name, perr, perr.Data)
		}
	}

	plain := askOwner(t, svc, e.run.ID, "k2", protocol.CoordQuestionChoice{})
	if _, perr := requestPictures(t, e.srv.Local(e.member.ID), plain, 1, "o1"); perr == nil || perr.Code != protocol.CodeConflict ||
		questionRefusal(t, perr) != (protocol.QuestionRefusal{Reason: protocol.ErrorReasonNoPictures, Version: 1, State: protocol.QuestionOpen}) {
		t.Fatalf("request for a question with no pictures = %v %s, want no_pictures", perr, perr.Data)
	}
	if q, err := e.db.QuestionByID(t.Context(), plain); err != nil || q.PicturesRequested != nil {
		t.Fatalf("question = %+v, %v; want no request recorded", q, err)
	}
	if n := len(pictureMails(t, e, e.run.ID)); n != 0 {
		t.Fatalf("%d mails after refused requests, want none", n)
	}

	audit, err := e.db.ListAudit(t.Context(), store.AuditQuery{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		code      int
		workspace string
	}
	ws := string(e.ws.ID)
	// The connector is refused before the question is looked up.
	want := map[string]row{
		ViaDashboard + " " + id: {protocol.CodeDenied, ws}, ViaConnector + " " + id: {protocol.CodeDenied, ""},
		ViaAssistant + " " + id: {protocol.CodeDenied, ws}, ViaDashboard + " " + plain: {protocol.CodeConflict, ws},
	}
	audited := 0
	for _, a := range audit {
		if a.Method != protocol.MethodQuestionPicturesRequest {
			continue
		}
		audited++
		w, ok := want[a.Via+" "+a.Target]
		if !ok || a.Code != w.code || a.WorkspaceID != w.workspace {
			t.Fatalf("audit entry %+v; want the question id as target, the workspace and the refusal's code", a)
		}
	}
	if audited != 5 {
		t.Fatalf("audit = %+v, want the 5 requests in it", audit)
	}
}

// A question in a workspace the caller cannot reach gets the same
// not-found as one that does not exist.
func TestPicturesRequestNotFoundIsTheSameOutsideTheWorkspace(t *testing.T) {
	e := newScopedTestEnv(t, nil)
	svc := questionService(t, e)
	id := askPictures(t, e, svc, e.run, "k1", false)
	_, uma := addMember(t, e, "Uma", domain.RoleCollaborator, false)
	for _, q := range []string{id, "q-missing"} {
		_, perr := requestPictures(t, e.srv.Local(uma.ID), q, 2, "u-"+q)
		if perr == nil || perr.Code != protocol.CodeNotFound || perr.Message != "question.pictures.request: unknown question "+q || perr.Data != nil {
			t.Fatalf("request for %s from outside its workspace = %v, want the not-found of a missing question", q, perr)
		}
	}
}

// A session that waits on an open needs-input question takes no request
// for new pictures until that question is answered or superseded.
func TestPicturesRequestWaitsForTheNeedsInputAnswer(t *testing.T) {
	e, svc := newQuestionEnv(t)
	owner := e.srv.Local(e.member.ID)
	id := askPictures(t, e, svc, e.run, "k1", false)
	needs := func(key string) *store.Question {
		t.Helper()
		q := &store.Question{RunID: e.run.ID, Source: store.QuestionFromNeedsInput, IdempotencyKey: "needs-input:" + key,
			Text: "Which region?", Urgency: protocol.QuestionUrgencyBlocking}
		if _, err := e.db.CreateQuestion(t.Context(), q, 0); err != nil {
			t.Fatal(err)
		}
		return q
	}
	refused := func(key string) {
		t.Helper()
		_, perr := requestPictures(t, owner, id, 2, key)
		want := "question.pictures.request: session " + string(e.run.ID) + " waits on a needs-input question; answer that first, then ask for new pictures for question " + id
		if perr == nil || perr.Code != protocol.CodeConflict || perr.Message != want ||
			questionRefusal(t, perr) != (protocol.QuestionRefusal{Reason: protocol.ErrorReasonAnswerFirst, Version: 2, State: protocol.QuestionOpen}) {
			t.Fatalf("request while a needs-input question is open = %v %s, want answer_first", perr, perr.Data)
		}
	}

	answered := needs("n1")
	refused("r1")
	if _, err := e.db.SupersedeNeedsInputQuestions(t.Context(), e.run.ID, ""); err != nil {
		t.Fatal(err)
	}
	if got, err := e.db.QuestionByID(t.Context(), answered.ID); err != nil || got.State != protocol.QuestionSuperseded {
		t.Fatalf("needs-input question = %+v, %v; want superseded", got, err)
	}
	if state, perr := requestPictures(t, owner, id, 2, "r2"); perr != nil || state != protocol.PicturesRequested {
		t.Fatalf("request after the needs-input question was superseded = %q, %v", state, perr)
	}

	next := askPictures(t, e, svc, e.run, "k2", false)
	open := needs("n2")
	if _, perr := requestPictures(t, owner, next, 2, "r3"); perr == nil || questionRefusal(t, perr).Reason != protocol.ErrorReasonAnswerFirst {
		t.Fatalf("request while a needs-input question is open = %v, want answer_first", perr)
	}
	if _, _, err := e.db.CloseQuestion(t.Context(), store.QuestionClose{ID: open.ID, To: protocol.QuestionAnswered, Kind: "words", Answer: "us-east", AnsweredBy: e.member.ID, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if state, perr := requestPictures(t, owner, next, 2, "r4"); perr != nil || state != protocol.PicturesRequested {
		t.Fatalf("request after the needs-input question was answered = %q, %v", state, perr)
	}
	if n := len(pictureMails(t, e, e.run.ID)); n != 2 {
		t.Fatalf("%d mails, want one per allowed request", n)
	}
}
