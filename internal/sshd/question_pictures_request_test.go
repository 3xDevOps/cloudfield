package sshd

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/store"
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
	for _, item := range result.Items {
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
	if questionRefusal(t, perr).Reason != protocol.ErrorReasonNotAllowed || !strings.Contains(perr.Message, "belongs to "+e.member.DisplayName) {
		t.Fatalf("refusal = %v %s, want not_allowed naming the owner", perr, perr.Data)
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
		"Replace them with `aether-internal ask --owner --question-file <path> --replaces " + id + "`, or aether_ask with replaces."
	if len(mails) != 1 || mails[0].Body != want || mails[0].Kind != store.RunMessageKindMessage || mails[0].FromRun != run.ID {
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
// question takes none, and a request for another question of the same
// session leaves it open.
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
	if state, rerr := requestPictures(t, owner, open, 2, "o1"); rerr != nil || state != protocol.PicturesRequested {
		t.Fatalf("request = %q, %v", state, rerr)
	}
	if q, err := e.db.QuestionByID(t.Context(), needs.ID); err != nil || q.State != protocol.QuestionOpen || q.PicturesRequested != nil {
		t.Fatalf("needs-input question = %+v, %v; want it open and untouched", q, err)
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
