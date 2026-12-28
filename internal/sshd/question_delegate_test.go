package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"

	grants "github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// The Assistant's answer a grant passed reaches the session as mail naming
// the member's Assistant and the grant, and its audit entry names the
// grant; one a person approved on a card names the person. Either is
// recorded once per question: a second is refused by delegate_actions, and
// one that did not land can be given again. A question for a person is
// never the Assistant's.
func TestAssistantAnswersAQuestionOnce(t *testing.T) {
	e, svc := newQuestionEnv(t)
	assistant := e.srv.AssistantLocal(e.member.ID)
	turn := grants.WithVoucher(t.Context(), grants.Voucher{Turn: "entry-1"})
	answer := func(ctx context.Context, id string) (string, *protocol.Error) {
		t.Helper()
		raw, _ := json.Marshal(protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge"})
		out, perr := assistant.Call(ctx, protocol.MethodQuestionAnswer, raw)
		if perr != nil {
			return "", perr
		}
		var res protocol.QuestionAnswerResult
		if err := json.Unmarshal(out, &res); err != nil {
			t.Fatal(err)
		}
		return res.State, nil
	}
	// mail reads the session's inbox once: a read acknowledges what it
	// returns.
	mail := func(ids ...string) []string {
		t.Helper()
		inbox, perr := svc.Inbox(t.Context(), e.run.ID, protocol.CoordInboxParams{})
		if perr != nil {
			t.Fatal(perr)
		}
		bodies := make([]string, len(ids))
		for _, m := range inbox.Messages {
			for i, id := range ids {
				if m.CorrelationID == id {
					if bodies[i] != "" {
						t.Fatalf("two replies to question %s", id)
					}
					bodies[i] = m.Body
				}
			}
		}
		return bodies
	}

	granted := askOwner(t, svc, e.run.ID, "k1", protocol.CoordQuestionChoice{})
	pass := grants.WithPass(turn, grants.Passed{Origin: "person", NeedKey: "question:" + granted, GrantID: "grant-1", GrantVersion: 2})
	if state, perr := answer(pass, granted); perr != nil || state != protocol.QuestionAnswered {
		t.Fatalf("answer under the grant = %q, %v", state, perr)
	}
	q, err := e.db.QuestionByID(t.Context(), granted)
	if err != nil || q.AnsweredBy != e.member.ID || q.AnsweredThrough != "Assistant under grant grant-1 v2" {
		t.Fatalf("question = %+v, %v; want it answered by the member's Assistant under grant-1 v2", q, err)
	}
	if msg := e.srv.questionClosed(t.Context(), q).Message; !strings.Contains(msg, "through Assistant under grant grant-1 v2") {
		t.Fatalf("a person's late answer is told %q, want it to name the Assistant's grant", msg)
	}
	if _, perr := answer(pass, granted); perr == nil || perr.Code != protocol.CodeConflict ||
		!strings.Contains(perr.Message, "your Assistant's answer to question "+granted+" is already done since") {
		t.Fatalf("second answer = %v, want delegate_actions to refuse it as done", perr)
	}
	audit, err := e.db.ListAudit(t.Context(), store.AuditQuery{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	var passed int
	for _, a := range audit {
		if a.Method == protocol.MethodQuestionAnswer && a.Code == 0 && a.Approval == store.ApprovalGrant && a.GrantID == "grant-1" && a.NeedKey == "question:"+granted {
			passed++
		}
	}
	if passed != 1 {
		t.Fatalf("audit = %+v, want one question.answer naming grant-1", audit)
	}

	defaulted := askOwner(t, svc, e.run.ID, "k-default", protocol.CoordQuestionChoice{})
	if _, _, err = e.db.CloseQuestion(t.Context(), store.QuestionClose{ID: defaulted, To: protocol.QuestionDefaulted, Kind: "default", Answer: "wait", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	judged := grants.WithPass(turn, grants.Passed{Origin: "person", NeedKey: "question:" + defaulted, GrantID: "grant-1", GrantVersion: 2, Judged: true})
	if state, perr := answer(judged, defaulted); perr == nil {
		t.Fatalf("an answer the carry judge passed after the default = %q; want it refused", state)
	}
	if q, err = e.db.QuestionByID(t.Context(), defaulted); err != nil || q.State != protocol.QuestionDefaulted {
		t.Fatalf("question = %+v, %v; want it still defaulted", q, err)
	}
	byHand := grants.WithPass(turn, grants.Passed{Origin: "person", NeedKey: "question:" + defaulted, GrantID: "grant-1", GrantVersion: 2})
	if state, perr := answer(byHand, defaulted); perr != nil || state != protocol.QuestionAnsweredLate {
		t.Fatalf("an answer a grant set by hand passed after the default = %q, %v; want answered_late", state, perr)
	}

	carded := askOwner(t, svc, e.run.ID, "k2", protocol.CoordQuestionChoice{})
	if err = e.db.SetWorkspaceQuestions(t.Context(), e.ws.ID, false, ""); err != nil {
		t.Fatal(err)
	}
	if _, perr := answer(turn, carded); perr == nil || perr.Code != protocol.CodeUnavailable {
		t.Fatalf("answer with questions off = %v, want it refused", perr)
	}
	if err = e.db.SetWorkspaceQuestions(t.Context(), e.ws.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	if state, perr := answer(turn, carded); perr != nil || state != protocol.QuestionAnswered {
		t.Fatalf("answer after a failed one = %q, %v; want it taken again", state, perr)
	}
	if _, perr := answer(turn, carded); perr == nil || !strings.Contains(perr.Message, "is already done since") {
		t.Fatalf("second card answer = %v, want it refused", perr)
	}
	inPerson := askOwner(t, svc, e.run.ID, "k3", protocol.CoordQuestionChoice{InPerson: true})
	if _, perr := answer(turn, inPerson); perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "is marked for a person") {
		t.Fatalf("answer to an in-person question = %v, want it refused", perr)
	}

	name := e.member.DisplayName
	bodies := mail(granted, carded)
	if !strings.Contains(bodies[0], "was answered: "+name+"'s Assistant under grant grant-1 v2 chose option merge: \"Merge now\"") ||
		!strings.HasSuffix(bodies[0], "\nThis is not "+name+"'s consent for releases, credentials, repository settings or other restricted actions.") {
		t.Fatalf("reply to the granted answer = %q, want it to name the Assistant's grant and deny consent", bodies[0])
	}
	if !strings.Contains(bodies[1], "was answered: "+name+" chose option merge") || strings.Contains(bodies[1], "consent") {
		t.Fatalf("reply to a card's answer = %q, want it to name the person", bodies[1])
	}
}

// The Assistant cannot answer a question with pictures, a group or a
// later version, whatever version its params name, even on a card. Its
// answer to a plain question is pinned to the version judged, so a
// replacement before the answer is written is refused, records no answer
// and marks the Assistant's answer failed, free to be given again.
func TestAssistantCannotAnswerAQuestionWithPicturesOrALaterVersion(t *testing.T) {
	e, svc := newQuestionEnv(t)
	assistant := e.srv.AssistantLocal(e.member.ID)
	turn := grants.WithVoucher(t.Context(), grants.Voucher{Turn: "entry-1"})
	refused := func(id string, params json.RawMessage) {
		t.Helper()
		out, perr := assistant.Call(turn, protocol.MethodQuestionAnswer, params)
		if perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "the Assistant cannot answer it") {
			t.Fatalf("Assistant's answer %s = %s, %v; want it refused", params, out, perr)
		}
		if q, err := e.db.QuestionByID(t.Context(), id); err != nil || q.State != protocol.QuestionOpen {
			t.Fatalf("question = %+v, %v; want it open", q, err)
		}
	}
	pictures := askPictures(t, e, svc, e.run, "k1", false)
	refused(pictures, json.RawMessage(`{"question_id":"`+pictures+`","option_id":"merge","Version":2}`))
	refused(pictures, json.RawMessage(`{"question_id":"`+pictures+`","option_id":"merge"}`))
	grouped := askOwner(t, svc, e.run.ID, "k2", protocol.CoordQuestionChoice{Default: "wait", Group: &protocol.QuestionGroup{ID: "release"},
		Options: []protocol.CoordQuestionOption{{ID: "wait", Label: "Wait for the review"}, {ID: "merge", Label: "Merge now"}}})
	refused(grouped, json.RawMessage(`{"question_id":"`+grouped+`","text":"merge it"}`))

	plain := askOwner(t, svc, e.run.ID, "k3", protocol.CoordQuestionChoice{})
	judged, err := e.db.QuestionByID(t.Context(), plain)
	if err != nil {
		t.Fatal(err)
	}
	packet := retainPictures(t, e, e.run)
	if _, perr := svc.Ask(t.Context(), e.run.ID, protocol.CoordAskParams{To: protocol.CoordAskOwner, Body: "Merge #12 now? (k3)",
		IdempotencyKey: "k3-2", Replaces: plain, CoordQuestionChoice: pictureChoice(packet, "ar1", false)}); perr != nil {
		t.Fatal(perr)
	}
	ctx := context.WithValue(turn, assistantCallKey{}, true)
	a := store.QuestionAnswer{ID: plain, OptionID: "merge", Version: 2, Key: "k-assistant", By: e.member.ID, ByName: e.member.DisplayName}
	if perr := e.srv.intendDelegateAnswer(ctx, e.member.ID, judged, &a); perr != nil || a.Version != 1 {
		t.Fatalf("intend on the version judged = %v, version %d; want it pinned to 1", perr, a.Version)
	}
	if _, err = svc.AnswerQuestion(ctx, a); !errors.Is(err, store.ErrQuestionChanged) {
		t.Fatalf("answer after a replacement = %v, want the question changed", err)
	}
	_ = e.srv.failDelegateAnswer(ctx, a, &protocol.Error{Code: protocol.CodeConflict, Message: "changed"})
	if q, qerr := e.db.QuestionByID(t.Context(), plain); qerr != nil || q.State != protocol.QuestionOpen || q.AnswerKind != "" {
		t.Fatalf("question = %+v, %v; want it open with no answer", q, qerr)
	}
	if held, ierr := e.db.IntendDelegateAction(t.Context(), store.DelegateAction{Member: e.member.ID, NeedKey: domain.QuestionNeed(plain),
		Call: protocol.MethodQuestionAnswer, At: time.Now()}); ierr != nil || held != nil {
		t.Fatalf("intend again = %+v, %v; want the failed answer free to be given again", held, ierr)
	}
}
