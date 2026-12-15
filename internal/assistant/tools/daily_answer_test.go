package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/grant"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// askCaller answers attention.list with one question of run-1 and run.get
// with run-1, its controller set to controller.
type askCaller struct {
	fakeCaller
	question   protocol.AttentionQuestion
	controller string
}

func (c *askCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	_, _ = c.fakeCaller.Call(ctx, method, params)
	switch method {
	case protocol.MethodAttentionList:
		b, _ := json.Marshal(protocol.AttentionListResult{Items: []protocol.AttentionItem{{Kind: protocol.AttentionKindAsk, RunID: "run-1", Title: "Fix login", Question: &c.question}}})
		return b, nil
	case protocol.MethodRunGet:
		return json.RawMessage(fmt.Sprintf(`{"run":{"id":"run-1","title":"Fix login","task":"t","member_id":"m1","controller_member_id":%q}}`, c.controller)), nil
	}
	return c.fakeCaller.Call(ctx, method, params)
}

func openQuestion() protocol.AttentionQuestion {
	return protocol.AttentionQuestion{ID: "q-1", Text: "Merge #12 now?", Source: "coord", State: protocol.QuestionOpen, Answers: true,
		Options: []protocol.CoordQuestionOption{{ID: "wait", Label: "Wait for the review"}, {ID: "merge", Label: "Merge now"}}}
}

// answerCard dispatches the Assistant's question.answer with p for a member
// who uses no grants, on a server whose assistant-actions option is actions.
func answerCard(t *testing.T, actions bool, caller *askCaller, p protocol.QuestionAnswerParams) (*protocol.AssistantConfirmation, *protocol.Error) {
	t.Helper()
	var card *protocol.AssistantConfirmation
	s := &Server{Caller: caller, Member: "m1", Access: actions, Actions: actions,
		Delegates: func(context.Context) (bool, error) { return false, nil },
		Confirm: func(_ context.Context, c protocol.AssistantConfirmation) error {
			card = &c
			return nil
		}}
	raw, _ := json.Marshal(p)
	_, perr, _ := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodQuestionAnswer, Params: raw})
	return card, perr
}

func answered(c *askCaller) bool {
	return slices.Contains(c.called(), protocol.MethodQuestionAnswer)
}

// TestDailyAnswerWithoutGrantsRaisesCard: with assistant-actions on, the
// Assistant's answer for a member who uses no grants raises a card that
// shows the whole question, the answer, where it goes and whose it is.
func TestDailyAnswerWithoutGrantsRaisesCard(t *testing.T) {
	caller := &askCaller{question: openQuestion()}
	card, perr := answerCard(t, true, caller, protocol.QuestionAnswerParams{QuestionID: "q-1", OptionID: "merge"})
	if perr != nil || card == nil || card.Daily == nil {
		t.Fatalf("answer = %v, card %+v", perr, card)
	}
	d := card.Daily
	want := []protocol.DailyLine{{Label: "Question", Value: "Merge #12 now?"}, {Label: "Answer", Value: "merge · Merge now"},
		{Label: "Goes to", Value: "Fix login's inbox"}, {Label: "Sent as", Value: "your answer"}}
	if d.Title != "Answer Fix login's question" || !slices.Equal(d.Lines, want) || d.Confirm != "Send answer" {
		t.Fatalf("card = %+v, want lines %+v", d, want)
	}
	if !slices.Contains(d.Facts, protocol.DailyFact{Name: "answer_goes", Label: "Goes to", Value: "mail"}) ||
		!slices.Contains(d.Facts, protocol.DailyFact{Name: "recipient", Label: "Answered by", Value: "m1"}) {
		t.Fatalf("facts = %+v", d.Facts)
	}

	q := openQuestion()
	q.Source, q.State = "needs-input", protocol.QuestionDefaulted
	words := strings.Repeat("retry with backoff\n", 40)
	card, perr = answerCard(t, true, &askCaller{question: q}, protocol.QuestionAnswerParams{QuestionID: "q-1", Text: words})
	if perr != nil || card.Daily.Body == nil || card.Daily.Body.Text != words || !slices.Contains(card.Daily.Lines, protocol.DailyLine{Label: "Goes to", Value: "Fix login, as its next prompt"}) ||
		!slices.ContainsFunc(card.Daily.Lines, func(l protocol.DailyLine) bool { return l.Label == "Late" }) {
		t.Fatalf("late answer in words = %v, card %+v", perr, card)
	}
}

// TestDailyAnswerSwitchOffKeepsGrantRefusal: with assistant-actions off, a
// member who uses no grants gets the refusal they get without the option.
func TestDailyAnswerSwitchOffKeepsGrantRefusal(t *testing.T) {
	caller := &askCaller{question: openQuestion()}
	card, perr := answerCard(t, false, caller, protocol.QuestionAnswerParams{QuestionID: "q-1", OptionID: "merge"})
	want := protocol.MethodQuestionAnswer + ": the Assistant answers a session's question only for a member who uses grants; " +
		"give it one with `cloudfield grant set --workspace <name> --allow answer.questions`, or answer the question yourself in Needs you or with `cloudfield answer`"
	if perr == nil || perr.Code != protocol.CodeDenied || perr.Message != want || card != nil || slices.Contains(caller.called(), protocol.MethodQuestionAnswer) {
		t.Fatalf("answer with the option off = %v, card %+v, calls %v", perr, card, caller.called())
	}
}

// TestDailyAnswerCardRefusesPersonOnly: a question for a person, and one
// nothing reads an answer to now, are refused before any card with the
// question's Needs you link.
func TestDailyAnswerCardRefusesPersonOnly(t *testing.T) {
	person := openQuestion()
	person.InPerson = true
	ended := openQuestion()
	ended.Answers, ended.Ended = false, true
	for q, want := range map[*protocol.AttentionQuestion]string{
		&person: "question.answer: question q-1 is for a person, so the Assistant cannot answer it, even on a card; open it in Needs you: /?page=needs-you&id=q-1",
		&ended:  "question.answer: question q-1 is open and nothing reads an answer to it now; open it in Needs you: /?page=needs-you&id=q-1",
	} {
		caller := &askCaller{question: *q}
		card, perr := answerCard(t, true, caller, protocol.QuestionAnswerParams{QuestionID: "q-1", OptionID: "merge"})
		if perr == nil || perr.Message != want || card != nil || answered(caller) {
			t.Fatalf("answer = %v, card %+v; want %q", perr, card, want)
		}
	}
}

// TestDailyAnswerCardRefusesAnotherRecipient: a question of a session
// another member controls is theirs to answer, and the refusal names them.
func TestDailyAnswerCardRefusesAnotherRecipient(t *testing.T) {
	caller := &askCaller{question: openQuestion(), controller: "m2"}
	card, perr := answerCard(t, true, caller, protocol.QuestionAnswerParams{QuestionID: "q-1", OptionID: "merge"})
	want := "question.answer: session run-1 is Grace's to answer now; ask them, or take control in the dashboard"
	if perr == nil || perr.Code != protocol.CodeDenied || perr.Message != want || card != nil || answered(caller) {
		t.Fatalf("answer = %v, card %+v; want %q", perr, card, want)
	}
}

// TestDailyAnswerWordsOverLimitRefused: words over a message's limit are
// refused before any card, naming the limit; nothing is cut.
func TestDailyAnswerWordsOverLimitRefused(t *testing.T) {
	caller := &askCaller{question: openQuestion()}
	card, perr := answerCard(t, true, caller, protocol.QuestionAnswerParams{QuestionID: "q-1", Text: strings.Repeat("x", protocol.CoordMaxBodyBytes+1)})
	want := fmt.Sprintf("question.answer: the words are %d bytes; an answer takes at most %d bytes", protocol.CoordMaxBodyBytes+1, protocol.CoordMaxBodyBytes)
	if perr == nil || perr.Code != protocol.CodeInvalidParams || perr.Message != want || card != nil || answered(caller) {
		t.Fatalf("answer = %v, card %+v; want %q", perr, card, want)
	}
}

// TestDailyFollowUpMethodsAreCardOnly: the follow-ups are served only
// behind assistant-actions, each confirmed on a card no rule, grant or
// auto-approval passes.
func TestDailyFollowUpMethodsAreCardOnly(t *testing.T) {
	for _, method := range grant.DailyFollowUpMethods {
		if _, ok := tiers[method]; ok || accessTiers[method] != tierConfirmed || !dailyMethods[method] {
			t.Errorf("%s: tiers %q, accessTiers %q, daily %v", method, tiers[method], accessTiers[method], dailyMethods[method])
		}
		if _, restricted, _ := grant.Capability(method, true); !restricted || slices.Contains(grant.RuleMethods, method) {
			t.Errorf("%s: restricted %v, rule method %v", method, restricted, slices.Contains(grant.RuleMethods, method))
		}
		if !slices.Contains(coordtransport.ConfirmedMethods, method) {
			t.Errorf("%s is not in ConfirmedMethods", method)
		}
	}
}
