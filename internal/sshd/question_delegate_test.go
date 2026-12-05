package sshd

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	grants "github.com/3xDevOps/cloudfield/internal/grant"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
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
	if _, perr := answer(turn, inPerson); perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "is for a person") {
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
