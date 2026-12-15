package tools

import (
	"cmp"
	"context"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/push"
)

// Where an answer goes, as an answer card's answer_goes fact names it.
const (
	AnswerGoesNextPrompt = "next_prompt"
	AnswerGoesMail       = "mail"
	AnswerGoesParentMail = "parent_mail"
)

// summarizeDailyAnswer is an answer's card while assistant-actions is on:
// the whole question, the whole answer and where it goes, for a question
// whose recipient is the member. A question for a person, one nothing
// reads an answer to now, and words over a message's limit are refused
// before any card. The server checks where the answer goes again when it
// runs.
func (s *Server) summarizeDailyAnswer(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	const method = protocol.MethodQuestionAnswer
	p, err := protocol.DecodeParams[protocol.QuestionAnswerParams](req.Params)
	if err != nil || p.QuestionID == "" {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: method + ": question_id is required"}
	}
	if n := len(p.Text); n > protocol.CoordMaxBodyBytes {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: fmt.Sprintf("%s: the words are %d bytes; an answer takes at most %d bytes", method, n, protocol.CoordMaxBodyBytes)}
	}
	var res protocol.AttentionListResult
	if rpcErr := s.call(ctx, protocol.MethodAttentionList, protocol.AttentionListParams{}, &res); rpcErr != nil {
		return rpcErr
	}
	var it protocol.AttentionItem
	for _, item := range append(res.Items, res.Defaulted...) {
		if item.Kind == protocol.AttentionKindAsk && item.Question != nil && item.Question.ID == p.QuestionID {
			it = item
		}
	}
	q := it.Question
	switch {
	case q == nil:
		return &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: question %s is not open in Needs you", method, p.QuestionID)}
	case q.InPerson:
		return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(
			"%s: question %s is for a person, so the Assistant cannot answer it, even on a card; open it in Needs you: %s", method, q.ID, push.QuestionLink(q.ID))}
	case !q.Answers:
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf(
			"%s: question %s is %s and nothing reads an answer to it now; open it in Needs you: %s", method, q.ID, q.State, push.QuestionLink(q.ID))}
	}
	run, rpcErr := s.ownedRun(ctx, it.RunID, c)
	if rpcErr != nil {
		return rpcErr
	}
	recipient := cmp.Or(run.ControllerMemberID, run.MemberID)
	if recipient != s.Member {
		var who protocol.AssistantConfirmation
		if rpcErr := s.owner(ctx, recipient, &who); rpcErr != nil {
			return rpcErr
		}
		return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(
			"%s: session %s is %s's to answer now; ask them, or take control in the dashboard", method, run.ID, cmp.Or(who.OtherOwner, recipient))}
	}
	if rpcErr := s.summarizeAnswer(ctx, req, c); rpcErr != nil {
		return rpcErr
	}
	session := runLabel(run)
	goes, goesTo := AnswerGoesMail, session+"'s inbox"
	switch {
	case q.Source == "needs-input":
		goes, goesTo = AnswerGoesNextPrompt, session+", as its next prompt"
	case q.ToParent:
		goes, goesTo = AnswerGoesParentMail, "the session "+session+" reports to"
	}
	lines := []protocol.DailyLine{{Label: "Question", Value: q.Text}}
	var body *protocol.DailyBody
	if p.OptionID != "" {
		option := p.OptionID
		for _, o := range q.Options {
			if o.ID == p.OptionID && o.Label != "" {
				option = o.ID + " · " + o.Label
			}
		}
		lines = append(lines, protocol.DailyLine{Label: "Answer", Value: option})
	} else {
		body = &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "Answer", Text: p.Text}
	}
	lines = append(lines, protocol.DailyLine{Label: "Goes to", Value: goesTo}, protocol.DailyLine{Label: "Sent as", Value: "your answer"})
	if q.State == protocol.QuestionDefaulted {
		lines = append(lines, protocol.DailyLine{Label: "Late", Value: "the session already took its default; this answer reaches it as a late answer"})
	}
	card := &protocol.DailyCard{Title: truncate("Answer " + session + "'s question"), Target: protocol.DailyTarget{Kind: protocol.DailyTargetQuestion, ID: q.ID, Label: truncate(session)},
		Lines: lines, Body: body, Confirm: "Send answer", Facts: []protocol.DailyFact{
			{Name: "question_state", Label: "Question", Value: q.State},
			{Name: "recipient", Label: "Answered by", Value: recipient},
			{Name: "answer_goes", Label: "Goes to", Value: goes},
		}}
	if rpcErr := protocol.ValidateDailyCard(method, card); rpcErr != nil {
		return rpcErr
	}
	c.Daily = card
	return nil
}
