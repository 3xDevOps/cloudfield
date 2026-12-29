package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// askCaller answers attention.list with one question of run-1, run.get
// with run-1, its controller set to controller and its parent to parent,
// or with run-0, and member.list with m1 and m2. A question.answer with
// replay_only returns replayed, or not found without it; answers keeps the
// params of every question.answer.
type askCaller struct {
	fakeCaller
	question   protocol.AttentionQuestion
	controller string
	parent     string
	replayed   json.RawMessage
	answers    []protocol.QuestionAnswerParams
}

func (c *askCaller) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	_, _ = c.fakeCaller.Call(ctx, method, params)
	switch method {
	case protocol.MethodAttentionList:
		b, _ := json.Marshal(protocol.AttentionListResult{Items: []protocol.AttentionItem{{Kind: protocol.AttentionKindAsk, RunID: "run-1", Title: "Fix login", Question: &c.question}}})
		return b, nil
	case protocol.MethodRunGet:
		if p, _ := protocol.DecodeParams[protocol.RunIDParams](params); p.RunID == "run-0" {
			return json.RawMessage(`{"run":{"id":"run-0","title":"Release train","task":"t","member_id":"m1"}}`), nil
		}
		return json.RawMessage(fmt.Sprintf(`{"run":{"id":"run-1","title":"Fix login","task":"t","member_id":"m1","controller_member_id":%q,"parent_run_id":%q}}`, c.controller, c.parent)), nil
	case protocol.MethodMemberList:
		return json.RawMessage(`{"members":[{"id":"m1","display_name":"Ada"},{"id":"m2","display_name":"Grace"}]}`), nil
	case protocol.MethodQuestionAnswer:
		p, _ := protocol.DecodeParams[protocol.QuestionAnswerParams](params)
		c.answers = append(c.answers, p)
		if p.ReplayOnly && c.replayed == nil {
			return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "question.answer: no answer to return"}
		}
		if p.ReplayOnly {
			return c.replayed, nil
		}
	}
	return c.fakeCaller.Call(ctx, method, params)
}

func openQuestion() protocol.AttentionQuestion {
	return protocol.AttentionQuestion{ID: "q-1", Text: "Merge #12 now?", Source: "coord", State: protocol.QuestionOpen, Answers: true, Version: 1,
		Options: []protocol.CoordQuestionOption{{ID: "wait", Label: "Wait for the review"}, {ID: "merge", Label: "Merge now"}}}
}

// answerCard dispatches the Assistant's question.answer with p for a member
// who uses no grants, on a server whose assistant-actions option is actions.
func answerCard(t *testing.T, actions bool, caller *askCaller, p protocol.QuestionAnswerParams) (*protocol.AssistantConfirmation, *protocol.Error) {
	t.Helper()
	return answerCardAdmitted(t, actions, false, allowReads, caller, p)
}

// answerCardAdmitted is answerCard in a turn admit admits reads in, for a
// member who uses grants when grants is set.
func answerCardAdmitted(t *testing.T, actions, grants bool, admit func(context.Context, string) (func(), *protocol.Error), caller *askCaller, p protocol.QuestionAnswerParams) (*protocol.AssistantConfirmation, *protocol.Error) {
	t.Helper()
	var card *protocol.AssistantConfirmation
	s := &Server{Caller: caller, Member: "m1", Access: actions, Actions: actions, AdmitRead: admit, Shown: &seenVersions{},
		Delegates: func(context.Context) (bool, error) { return grants, nil },
		Confirm: func(_ context.Context, c protocol.AssistantConfirmation) error {
			card = &c
			return nil
		}}
	readNeedsYou(t, s)
	raw, _ := json.Marshal(p)
	_, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodQuestionAnswer, Params: raw})
	return card, perr
}

// seenVersions keeps the question versions reads returned, for one
// conversation.
type seenVersions map[string]map[int]bool

func (v seenVersions) Saw(id string, version int) {
	if v[id] == nil {
		v[id] = map[int]bool{}
	}
	v[id][version] = true
}

func (v seenVersions) Seen(id string, version int) bool { return v[id][version] }

// readNeedsYou has the Assistant read Needs you through s, as
// cloudfield_needs_attention does.
func readNeedsYou(t *testing.T, s *Server) {
	t.Helper()
	if _, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodAttentionList, Params: json.RawMessage(`{"shown":true}`)}); perr != nil {
		t.Fatalf("read Needs you: %v", perr)
	}
}

// answered reports whether c was asked to answer, not only to replay.
func answered(c *askCaller) bool {
	return slices.ContainsFunc(c.answers, func(p protocol.QuestionAnswerParams) bool { return !p.ReplayOnly })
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
		{Label: "Goes to", Value: "Fix login's inbox (session run-1)"}, {Label: "Sent as", Value: "your answer"}}
	if d.Title != "Answer Fix login's question" || !slices.Equal(d.Lines, want) || d.Confirm != "Send answer" {
		t.Fatalf("card = %+v, want lines %+v", d, want)
	}
	if !slices.Contains(d.Facts, protocol.DailyFact{Name: "answer_goes", Label: "Goes to", Value: "mail"}) ||
		!slices.Contains(d.Facts, protocol.DailyFact{Name: "answer_reader", Label: "Read by", Value: "run-1"}) ||
		!slices.Contains(d.Facts, protocol.DailyFact{Name: "question_version", Label: "Version", Value: "1"}) ||
		!slices.Contains(d.Facts, protocol.DailyFact{Name: "recipient", Label: "Answered by", Value: "Ada"}) ||
		!slices.Contains(d.Facts, protocol.DailyFact{Name: "question_state", Label: "Question", Value: protocol.QuestionOpen}) {
		t.Fatalf("facts = %+v", d.Facts)
	}

	q := openQuestion()
	q.Source, q.State = "needs-input", protocol.QuestionDefaulted
	words := strings.Repeat("retry with backoff\n", 40)
	card, perr = answerCard(t, true, &askCaller{question: q}, protocol.QuestionAnswerParams{QuestionID: "q-1", Text: words})
	if perr != nil || card.Daily.Body == nil || card.Daily.Body.Text != words || !slices.Contains(card.Daily.Lines, protocol.DailyLine{Label: "Goes to", Value: "Fix login, as its next prompt (session run-1)"}) ||
		!slices.ContainsFunc(card.Daily.Lines, func(l protocol.DailyLine) bool { return l.Label == "Late" }) {
		t.Fatalf("late answer in words = %v, card %+v", perr, card)
	}

	q = openQuestion()
	q.Ended, q.ToParent = true, true
	card, perr = answerCard(t, true, &askCaller{question: q, parent: "run-0"}, protocol.QuestionAnswerParams{QuestionID: "q-1", OptionID: "merge"})
	if perr != nil || !slices.Contains(card.Daily.Lines, protocol.DailyLine{Label: "Goes to", Value: "Release train, which Fix login reports to (session run-0)"}) {
		t.Fatalf("answer to an ended subsession's question = %v, card %+v", perr, card)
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

// TestDailyAnswerScreenedAsADailyAction: with assistant-actions on, the
// card route of a member who uses no grants runs only in a turn the member
// started, as the other daily actions do; with it off, the turn is not
// asked.
func TestDailyAnswerScreenedAsADailyAction(t *testing.T) {
	refuse := func(context.Context, string) (func(), *protocol.Error) {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: "question.answer needs a turn the member started"}
	}
	caller := &askCaller{question: openQuestion()}
	card, perr := answerCardAdmitted(t, true, false, refuse, caller, protocol.QuestionAnswerParams{QuestionID: "q-1", OptionID: "merge"})
	if perr == nil || perr.Message != "question.answer needs a turn the member started" || card != nil {
		t.Fatalf("card-route answer outside a member's turn = %v, card %+v; want it refused", perr, card)
	}
	_, perr = answerCardAdmitted(t, false, false, refuse, caller, protocol.QuestionAnswerParams{QuestionID: "q-1", OptionID: "merge"})
	if perr == nil || !strings.Contains(perr.Message, "only for a member who uses grants") {
		t.Fatalf("answer with the option off = %v; want the refusal it gets without the option", perr)
	}
}

// TestGrantAnswersFromAConnectorTurnWithActionsOn: with assistant-actions
// on, the answer of a member who uses grants reaches its approval as it
// does without the option, from a connector turn and from an unattended
// one, where a grant may pass it or the call parks.
func TestGrantAnswersFromAConnectorTurnWithActionsOn(t *testing.T) {
	for _, refusal := range []string{"question.answer is not available to connector turns", "question.answer needs a turn the member started"} {
		refuse := func(context.Context, string) (func(), *protocol.Error) {
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: refusal}
		}
		card, perr := answerCardAdmitted(t, true, true, refuse, &askCaller{question: openQuestion()}, protocol.QuestionAnswerParams{QuestionID: "q-1", OptionID: "merge"})
		if perr != nil || card == nil {
			t.Fatalf("grant member's answer in a turn refused with %q = %v, card %+v; want it at its approval", refusal, perr, card)
		}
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

// TestAssistantCannotDismissAPersonOnlyQuestion: a question for a person
// is refused before any dismiss card, with its Needs you link.
func TestAssistantCannotDismissAPersonOnlyQuestion(t *testing.T) {
	q := openQuestion()
	q.InPerson, q.Ended = true, true
	caller := &askCaller{question: q}
	var card *protocol.AssistantConfirmation
	s := &Server{Caller: caller, Member: "m1", Access: true, Actions: true, AdmitRead: allowReads, Confirm: func(_ context.Context, c protocol.AssistantConfirmation) error {
		card = &c
		return nil
	}}
	raw, _ := json.Marshal(protocol.QuestionDismissParams{QuestionID: "q-1"})
	_, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodQuestionDismiss, Params: raw})
	want := "question.dismiss: question q-1 is for a person, so the Assistant cannot dismiss it, even on a card; open it in Needs you: /?page=needs-you&id=q-1"
	if perr == nil || perr.Code != protocol.CodeDenied || perr.Message != want || card != nil {
		t.Fatalf("dismiss of a person-only question = %v, card %+v; want %q", perr, card, want)
	}
}
