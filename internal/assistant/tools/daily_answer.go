package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/push"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
)

// An answer on a card, which members without grants have while
// assistant-actions is on, is screened as the other daily actions are; a
// member who uses grants answers as without the option.
func init() {
	dailyAdditions[protocol.MethodQuestionAnswer] = dailyAddition{
		used: func(params json.RawMessage) string {
			if p, err := protocol.DecodeParams[protocol.QuestionAnswerParams](params); err == nil && p.ReplayOnly {
				return "replay_only"
			}
			return ""
		},
		shape:     secretscreen.Shape{Params: protocol.QuestionAnswerParams{}, Fields: []string{"state", "version", "delivery"}},
		always:    true,
		grantable: true,
	}
}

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
		return &protocol.Error{Code: protocol.CodeDenied, Message: personOnly(method, "answer", q.ID)}
	case !q.Answers:
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf(
			"%s: question %s is %s and nothing reads an answer to it now; open it in Needs you: %s", method, q.ID, q.State, push.QuestionLink(q.ID))}
	}
	if rpcErr := pinAnswerVersion(req, p, q, s.Shown, c); rpcErr != nil {
		return rpcErr
	}
	run, rpcErr := s.ownedRun(ctx, it.RunID, c)
	if rpcErr != nil {
		return rpcErr
	}
	recipient := cmp.Or(run.ControllerMemberID, run.MemberID)
	if recipient != s.Member {
		var who protocol.AssistantConfirmation
		if rpcErr = s.owner(ctx, recipient, &who); rpcErr != nil {
			return rpcErr
		}
		return &protocol.Error{Code: protocol.CodeDenied, Message: fmt.Sprintf(
			"%s: session %s is %s's to answer now; ask them, or take control in the dashboard", method, run.ID, cmp.Or(who.OtherOwner, recipient))}
	}
	if rpcErr = s.summarizeAnswer(ctx, req, c); rpcErr != nil {
		return rpcErr
	}
	session := runCardLabel(run)
	goes, goesTo, reader := AnswerGoesMail, session+"'s inbox", run.ID
	switch {
	case q.Source == "needs-input":
		goes, goesTo = AnswerGoesNextPrompt, session+", as its next prompt"
	case q.ToParent:
		goes, goesTo = AnswerGoesParentMail, "the session "+session+" reports to"
		if run.ParentRunID != "" {
			reader = run.ParentRunID
			params, _ := json.Marshal(protocol.RunIDParams{RunID: run.ParentRunID})
			var parent protocol.Run
			if parent, rpcErr = s.getRun(ctx, params); rpcErr != nil {
				return rpcErr
			}
			goesTo = runCardLabel(parent) + ", which " + session + " reports to"
		}
	}
	name, rpcErr := s.memberName(ctx, recipient)
	if rpcErr != nil {
		return rpcErr
	}
	lines := append(replacedLine(q), protocol.DailyLine{Label: "Question", Value: q.Text})
	if q.Pick != "" {
		lines = append(lines, protocol.DailyLine{Label: "Session's pick", Value: optionLabel(q, q.Pick)})
	}
	if q.Reason != "" {
		lines = append(lines, protocol.DailyLine{Label: "Session's reason", Value: q.Reason})
	}
	var body *protocol.DailyBody
	if p.OptionID != "" {
		lines = append(lines, protocol.DailyLine{Label: "Answer", Value: optionLabel(q, p.OptionID)})
	} else {
		body = &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "Answer", Text: p.Text}
	}
	lines = append(lines, protocol.DailyLine{Label: "Goes to", Value: goesTo + " (session " + reader + ")"}, protocol.DailyLine{Label: "Sent as", Value: "your answer"})
	if q.State == protocol.QuestionDefaulted {
		lines = append(lines, protocol.DailyLine{Label: "Late", Value: "the session already took its default; this answer reaches it as a late answer"})
	}
	card := &protocol.DailyCard{Title: truncate("Answer " + session + "'s question"), Target: protocol.DailyTarget{Kind: protocol.DailyTargetQuestion, ID: q.ID, Label: truncate(session)},
		Lines: lines, Body: body, Confirm: "Send answer", Facts: []protocol.DailyFact{
			{Name: "question_state", Label: "Question", Value: q.State},
			{Name: "recipient", Label: "Answered by", Value: name},
			{Name: "answer_goes", Label: "Goes to", Value: goes},
			{Name: "answer_reader", Label: "Read by", Value: reader},
			{Name: "question_version", Label: "Version", Value: strconv.Itoa(q.Version)},
		}}
	if rpcErr := protocol.ValidateDailyCard(method, card); rpcErr != nil {
		return rpcErr
	}
	c.Daily = card
	return nil
}

// optionLabel is option id of q with its label.
func optionLabel(q *protocol.AttentionQuestion, id string) string {
	for _, o := range q.Options {
		if o.ID == id && o.Label != "" {
			return o.ID + " · " + o.Label
		}
	}
	return id
}

// personOnly refuses the Assistant an action on question id, which is for
// a person.
func personOnly(method, action, id string) string {
	return fmt.Sprintf("%s: question %s is for a person, so the Assistant cannot %s it, even on a card; open it in Needs you: %s", method, id, action, push.QuestionLink(id))
}
