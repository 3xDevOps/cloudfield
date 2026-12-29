package sshd

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	grants "github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestAnOutsideAgentAnswersNoCarriedQuestion: the Assistant and the
// connector of the member who controls a carried session, outside its
// tree, are refused with the line an answer to its questions and its
// permission requests; the question stays on the controller's Needs you,
// waiting since it was asked. Before the tree is carried they answer its
// questions, and the controller in person answers as before.
func TestAnOutsideAgentAnswersNoCarriedQuestion(t *testing.T) {
	c := newLiftEnv(t)
	svc := questionService(t, c.testEnv)
	run := c.run.ID
	acp := &domain.Run{WorkspaceID: c.ws.ID, MemberID: c.member.ID, Task: "t", Harness: "codex", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err := c.store.CreateRun(t.Context(), acp); err != nil {
		t.Fatal(err)
	}
	_, bob := addMember(t, c.testEnv, "Bob", domain.RoleCollaborator, false)
	for _, r := range []domain.RunID{run, acp.ID} {
		if _, _, err := c.srv.cfg.Control.Acquire(string(r), string(bob.ID), "bob-tab", false); err != nil {
			t.Fatal(err)
		}
	}
	turn := grants.WithVoucher(t.Context(), grants.Voucher{Turn: "entry-1"})
	agents := map[string]*Local{
		"the controller's Assistant": c.srv.AssistantLocal(bob.ID),
		"the controller's connector": c.srv.ConnectorLocal(ConnectorGrant{Member: bob.ID}, "con-test", "ChatGPT",
			[]string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl}),
	}
	answer := func(caller *Local, id string) *protocol.Error {
		return answerQuestionCtx(t, caller, turn, protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge"})
	}
	for who, caller := range agents {
		if perr := answer(caller, askOwner(t, svc, run, "before "+who, protocol.CoordQuestionChoice{})); perr != nil {
			t.Fatalf("%s answers before the tree is carried: %v", who, perr)
		}
	}
	if _, err := c.db.AdoptCarriedTrees(t.Context(), c.member.ID, []domain.RunID{run, acp.ID}, "dev-test", time.Now()); err != nil {
		t.Fatalf("carry the tree: %v", err)
	}
	line := fmt.Sprintf(carry.HiddenLine, "Ada")
	respond, _ := json.Marshal(protocol.RunInputRespondParams{RunID: string(acp.ID), RequestID: "perm-1", OptionID: "allow"})
	for who, caller := range agents {
		id := askOwner(t, svc, run, "after "+who, protocol.CoordQuestionChoice{})
		if perr := answer(caller, id); perr == nil || perr.Code != protocol.CodeDenied || perr.Message != line {
			t.Errorf("%s answers the carried session's question = %v, want CodeDenied with the line", who, perr)
		}
		q, err := c.db.QuestionByID(t.Context(), id)
		if err != nil || q.State != protocol.QuestionOpen {
			t.Fatalf("the question after %s's answer = %+v, %v; want it open", who, q, err)
		}
		listed := slices.ContainsFunc(attentionResult(t, c.testEnv, bob.ID).Optional, func(it protocol.AttentionItem) bool {
			return it.Kind == protocol.AttentionKindAsk && it.Question != nil && it.Question.ID == id && it.Since == since(&q.CreatedAt)
		})
		if !listed {
			t.Errorf("Bob's Needs you after %s was refused holds no ask item for %s waiting since it was asked", who, id)
		}
		if _, perr := caller.Call(turn, protocol.MethodRunInputRespond, respond); perr == nil || perr.Code != protocol.CodeDenied || perr.Message != line {
			t.Errorf("%s answers the carried session's permission request = %v, want CodeDenied with the line", who, perr)
		}
	}
	id := askOwner(t, svc, run, "in person", protocol.CoordQuestionChoice{})
	if state, perr := answerQuestion(t, c.srv.Local(bob.ID), protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge"}); perr != nil || state != protocol.QuestionAnswered {
		t.Fatalf("the controller in person answers = %q, %v", state, perr)
	}
}
