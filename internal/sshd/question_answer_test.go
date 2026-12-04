package sshd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/coord"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/overlap"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type noOverlaps struct{}

func (noOverlaps) Overlaps(context.Context) ([]overlap.Entry, error) { return nil, nil }

// newQuestionEnv is a server whose questions are the coordination
// service's, on the env's store.
func newQuestionEnv(t *testing.T) (*testEnv, *coord.Service) {
	t.Helper()
	e := newTestEnv(t, nil)
	if err := e.db.SetWorkspaceQuestions(t.Context(), e.ws.ID, true); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "aq-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	svc, err := coord.New(coord.Config{Dir: filepath.Join(dir, "coord"), Store: e.store, Mail: e.db, Bus: e.bus,
		Peers: noOverlaps{}, Questions: e.db})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	e.srv.cfg.Services.Questions = svc
	return e, svc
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
		!strings.Contains(inbox.Messages[0].Body, "answered by "+e.member.DisplayName+": Merge now (merge)") {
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
	inPerson := askOwner(t, svc, e.run.ID, "in-person", protocol.CoordQuestionChoice{InPerson: true})
	needs := &store.Question{RunID: e.run.ID, Source: store.QuestionFromNeedsInput, IdempotencyKey: "needs-input:n1",
		Text: "Which region?", Urgency: protocol.QuestionUrgencyBlocking}
	if _, err := e.db.CreateQuestion(t.Context(), needs, 0); err != nil {
		t.Fatal(err)
	}

	if _, perr := answerQuestion(t, connector(ConnectorScopeWrite), protocol.QuestionAnswerParams{QuestionID: blocking, OptionID: "wait"}); perr == nil ||
		perr.Code != protocol.CodeDenied || !strings.HasPrefix(perr.Message, "question.answer needs the control scope") {
		t.Fatalf("write connector on a blocking question = %v, want the control scope", perr)
	}
	if _, perr := answerQuestion(t, connector(ConnectorScopeControl), protocol.QuestionAnswerParams{QuestionID: inPerson, OptionID: "wait"}); perr == nil ||
		perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "is for a person in the Cloudfield app or CLI") {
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
}
