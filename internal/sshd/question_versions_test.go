package sshd

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/coord"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
)

func pictureChoice(packet, artifact string, inPerson bool) protocol.CoordQuestionChoice {
	return protocol.CoordQuestionChoice{Default: "wait", InPerson: inPerson,
		Options: []protocol.CoordQuestionOption{
			{ID: "wait", Label: "Wait for the review"},
			{ID: "merge", Label: "Merge now", Pictures: []protocol.QuestionPicture{{PacketID: packet, ArtifactID: artifact,
				Viewport: protocol.PictureViewportDesktop, Caption: "Merged", Alt: "The pull request merged"}}},
		}}
}

// retainPictures records, once, run's packet holding captures ar1 and ar2,
// clean at commit c1, and returns its id.
func retainPictures(t *testing.T, e *testEnv, run *domain.Run) string {
	t.Helper()
	clean := false
	packet := handlerPacket("pictures", run.WorkspaceID, run.ID, run.MemberID)
	for _, a := range []string{"ar1", "ar2"} {
		packet.Captures = append(packet.Captures, protocol.DevArtifact{ID: a, RunID: string(run.ID), ContentType: "image/png", Bytes: 3,
			Width: 1280, Height: 800, GitHead: "c1", Dirty: &clean, Digest: "sha256:" + a})
	}
	if err := e.db.CreateEvidencePacket(t.Context(), packet); err != nil {
		t.Fatal(err)
	}
	return packet.ID
}

// askPictures asks a question with a picture and replaces the picture, so
// the question is at version 2.
func askPictures(t *testing.T, e *testEnv, svc *coord.Service, run *domain.Run, key string, inPerson bool) string {
	t.Helper()
	packet := retainPictures(t, e, run)
	id := askOwner(t, svc, run.ID, key, pictureChoice(packet, "ar1", inPerson))
	replaced, perr := svc.Ask(t.Context(), run.ID, protocol.CoordAskParams{To: protocol.CoordAskOwner, Body: "Merge #12 now? (" + key + ")",
		IdempotencyKey: key + "-2", Replaces: id, CoordQuestionChoice: pictureChoice(packet, "ar2", inPerson)})
	if perr != nil || replaced.Version != 2 {
		t.Fatalf("replace = %+v, %v", replaced, perr)
	}
	return id
}

func answerVersioned(t *testing.T, caller *Local, params protocol.QuestionAnswerParams) (protocol.QuestionAnswerResult, *protocol.Error) {
	t.Helper()
	raw, _ := json.Marshal(params)
	out, perr := caller.Call(t.Context(), protocol.MethodQuestionAnswer, raw)
	var result protocol.QuestionAnswerResult
	if perr == nil {
		if err := json.Unmarshal(out, &result); err != nil {
			t.Fatal(err)
		}
	}
	return result, perr
}

// An answer to a question with pictures names the version it saw: none or
// a replaced one is refused, the current one is recorded once, and its
// retry returns the same result with no second mail. Another answer under
// the key is a conflict, and one under another key learns who answered.
func TestQuestionAnswerIsBoundToItsVersion(t *testing.T) {
	e, svc := newQuestionEnv(t)
	owner := e.srv.Local(e.member.ID)
	id := askPictures(t, e, svc, e.run, "k1", false)

	if _, perr := answerVersioned(t, owner, protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge"}); perr == nil ||
		perr.Code != protocol.CodeInvalidParams || !strings.Contains(perr.Message, "version") {
		t.Fatalf("answer naming no version = %v, want invalid params", perr)
	}
	if _, perr := answerVersioned(t, owner, protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: 1}); perr == nil ||
		perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "changed: it is at version 2") ||
		questionRefusal(t, perr) != (protocol.QuestionRefusal{Reason: protocol.ErrorReasonVersionChanged, Version: 2, State: protocol.QuestionOpen}) {
		t.Fatalf("answer to version 1 = %v %s, want a version_changed conflict at version 2", perr, perr.Data)
	}
	var listed *protocol.AttentionQuestion
	for _, item := range attentionItems(t, e, e.member.ID, protocol.AttentionListParams{WorkspaceID: string(e.ws.ID)}) {
		if item.Question != nil && item.Question.ID == id {
			listed = item.Question
		}
	}
	if listed == nil || listed.Version != 2 || len(listed.Options) != 2 || len(listed.Options[1].Pictures) != 1 || listed.Options[1].Pictures[0].ArtifactID != "ar2" {
		t.Fatalf("Needs you lists %+v, want version 2 with its picture", listed)
	}
	params := protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: 2, IdempotencyKey: "answer-1"}
	first, perr := answerVersioned(t, owner, params)
	if perr != nil || first.State != protocol.QuestionAnswered || first.Version != 2 {
		t.Fatalf("answer = %+v, %v", first, perr)
	}
	again, perr := answerVersioned(t, owner, params)
	if perr != nil || again != first {
		t.Fatalf("retry = %+v, %v; want %+v", again, perr, first)
	}
	if _, perr = answerVersioned(t, owner, protocol.QuestionAnswerParams{QuestionID: id, Text: "wait", Version: 2, IdempotencyKey: "answer-1"}); perr == nil ||
		perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "idempotency_key") {
		t.Fatalf("another answer under the key = %v, want a key conflict", perr)
	}
	if _, perr = answerVersioned(t, owner, protocol.QuestionAnswerParams{QuestionID: id, OptionID: "wait", Version: 2, IdempotencyKey: "answer-2"}); perr == nil ||
		perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "by "+e.member.DisplayName) {
		t.Fatalf("another answer under another key = %v, want who answered", perr)
	}
	if closed := questionRefusal(t, perr); closed.Reason != protocol.ErrorReasonAlreadyAnswered || closed.State != protocol.QuestionAnswered || closed.Version != 2 ||
		closed.AnsweredBy != string(e.member.ID) || closed.AnsweredByName != e.member.DisplayName || closed.ClosedAt == "" {
		t.Fatalf("refusal data = %s, want already_answered naming who answered", perr.Data)
	}
	inbox, perr := svc.Inbox(t.Context(), e.run.ID, protocol.CoordInboxParams{})
	if perr != nil || len(inbox.Messages) != 1 || !strings.Contains(inbox.Messages[0].Body, "version 2, was answered") {
		t.Fatalf("inbox = %+v, %v; want one mail for version 2", inbox, perr)
	}
	history, perr := questionHistory(t, e, e.member.ID, protocol.QuestionHistoryParams{})
	if perr != nil || len(history.Items) != 1 {
		t.Fatalf("history = %+v, %v", history, perr)
	}
	item := history.Items[0]
	if item.AnswerKind != protocol.AnswerKindOption || item.AnswerOption != "merge" || item.AnswerVersion != 2 || item.Question.Version != 2 ||
		len(item.Earlier) != 1 || item.Earlier[0].Version != 1 || item.Earlier[0].Options[1].Pictures[0].ArtifactID != "ar1" {
		t.Fatalf("history item = %+v", item)
	}
}

// Refusals other than a changed version or another answer carry neither
// reason: a withdrawn question's says only what happened.
func TestWithdrawnQuestionRefusalCarriesNoReason(t *testing.T) {
	e, svc := newQuestionEnv(t)
	id := askPictures(t, e, svc, e.run, "k1", false)
	if _, perr := svc.Withdraw(t.Context(), e.run.ID, protocol.CoordWithdrawParams{QuestionID: id}); perr != nil {
		t.Fatal(perr)
	}
	_, perr := answerVersioned(t, e.srv.Local(e.member.ID), protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: 2})
	if perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "the session withdrew it") || len(perr.Data) != 0 {
		t.Fatalf("answer to a withdrawn question = %v %s, want a conflict with no data", perr, perr.Data)
	}
}

// History reads how a new question was answered from its stored kind: an
// answer in words that is also an option's id stays words.
func TestHistoryReadsTheStoredAnswerKind(t *testing.T) {
	e, svc := newQuestionEnv(t)
	id := askOwner(t, svc, e.run.ID, "k1", protocol.CoordQuestionChoice{})
	if _, perr := answerVersioned(t, e.srv.Local(e.member.ID), protocol.QuestionAnswerParams{QuestionID: id, Text: "merge"}); perr != nil {
		t.Fatal(perr)
	}
	history, perr := questionHistory(t, e, e.member.ID, protocol.QuestionHistoryParams{})
	if perr != nil || len(history.Items) != 1 || history.Items[0].AnswerKind != protocol.AnswerKindWords ||
		history.Items[0].AnswerText != "merge" || history.Items[0].AnswerOption != "" {
		t.Fatalf("history = %+v, %v; want the words merge, not the option", history, perr)
	}
}

// Two answers at once: one is recorded, the other learns who answered.
func TestConcurrentVersionedAnswersHaveOneWinner(t *testing.T) {
	e, svc := newQuestionEnv(t)
	owner := e.srv.Local(e.member.ID)
	id := askPictures(t, e, svc, e.run, "k1", false)
	var (
		wg      sync.WaitGroup
		results [2]*protocol.Error
	)
	for i, option := range []string{"wait", "merge"} {
		wg.Go(func() {
			_, results[i] = answerVersioned(t, owner, protocol.QuestionAnswerParams{QuestionID: id, OptionID: option, Version: 2, IdempotencyKey: option})
		})
	}
	wg.Wait()
	won, lost := 0, 0
	for _, perr := range results {
		switch {
		case perr == nil:
			won++
		case perr.Code == protocol.CodeConflict && strings.Contains(perr.Message, "is already answered") && strings.Contains(perr.Message, "by "+e.member.DisplayName):
			lost++
		default:
			t.Fatalf("answer = %v", perr)
		}
	}
	if won != 1 || lost != 1 {
		t.Fatalf("won %d, lost %d; want one of each", won, lost)
	}
}

// A versioned question with pictures keeps every check on who answers:
// the questions setting, an in-person question against a connector and the
// Assistant, and the controller rule.
func TestVersionedPictureQuestionKeepsAuthority(t *testing.T) {
	e, run := newACPEnv(t)
	e.runs.acpStream = scheduler.ACPStream{Items: make(chan acphost.Item)}
	svc := questionService(t, e)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	owner := e.srv.Local(e.member.ID)

	personal := askPictures(t, e, svc, run, "k1", true)
	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT",
		[]string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	for name, caller := range map[string]*Local{"connector": connector, "Assistant": e.srv.AssistantLocal(e.member.ID)} {
		if _, perr := answerVersioned(t, caller, protocol.QuestionAnswerParams{QuestionID: personal, OptionID: "merge", Version: 2}); perr == nil ||
			perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "is marked for a person, so only a person answers it") {
			t.Fatalf("%s's answer to an in-person question = %v, want an in-person refusal", name, perr)
		}
	}

	id := askPictures(t, e, svc, run, "k2", false)
	if err := e.db.SetWorkspaceQuestions(t.Context(), e.ws.ID, false, ""); err != nil {
		t.Fatal(err)
	}
	if _, perr := answerVersioned(t, owner, protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: 2}); perr == nil ||
		perr.Code != protocol.CodeUnavailable || !strings.Contains(perr.Message, "has the questions setting off") {
		t.Fatalf("answer with questions off = %v, want a refusal naming the setting", perr)
	}
	if err := e.db.SetWorkspaceQuestions(t.Context(), e.ws.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	if _, perr := answerVersioned(t, e.srv.Local(bob.ID), protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: 2}); perr == nil ||
		perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "nobody controls it") {
		t.Fatalf("a collaborator's answer with nobody in control = %v, want a refusal", perr)
	}
	writer, _, err := e.srv.Local(bob.ID).ACP(t.Context(), protocol.ACPStreamRequest{RunID: string(run.ID), Write: true, ControlSessionID: "bob-tab"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Close() }()
	if _, perr := answerVersioned(t, owner, protocol.QuestionAnswerParams{QuestionID: id, OptionID: "wait", Version: 2}); perr == nil ||
		perr.Code != protocol.CodeConflict || !strings.Contains(string(perr.Data), protocol.ErrorReasonControlHeld) {
		t.Fatalf("the owner's answer while Bob controls the session = %+v, want control_held", perr)
	}
	if res, perr := answerVersioned(t, e.srv.Local(bob.ID), protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: 2}); perr != nil ||
		res.State != protocol.QuestionAnswered || res.Version != 2 {
		t.Fatalf("the controller's answer = %+v, %v", res, perr)
	}

	stale := askPictures(t, e, svc, run, "k3", false)
	if err = e.db.DeleteEvidencePacket(t.Context(), retainPictures(t, e, run)); err != nil {
		t.Fatal(err)
	}
	if err = e.db.SetWorkspaceQuestions(t.Context(), e.ws.ID, false, ""); err != nil {
		t.Fatal(err)
	}
	if _, perr := answerVersioned(t, e.srv.Local(bob.ID), protocol.QuestionAnswerParams{QuestionID: stale, OptionID: "merge", Version: 2}); perr == nil ||
		perr.Code != protocol.CodeUnavailable || !strings.Contains(perr.Message, "has the questions setting off") {
		t.Fatalf("answer picking expired pictures with questions off = %v, want a refusal naming the setting", perr)
	}
}

func questionRefusal(t *testing.T, perr *protocol.Error) protocol.QuestionRefusal {
	t.Helper()
	var r protocol.QuestionRefusal
	if perr != nil && len(perr.Data) > 0 {
		if err := json.Unmarshal(perr.Data, &r); err != nil {
			t.Fatal(err)
		}
	}
	return r
}
