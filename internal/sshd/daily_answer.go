package sshd

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/domain"
	grants "github.com/3xDevOps/cloudfield/internal/grant"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// dailyAnswerAuthority refuses, while assistant-actions is on, an Assistant
// answer no grant passed unless the running card a person approved names
// exactly this answer, and one whose answer would now go elsewhere than
// that card showed.
func (s *Server) dailyAnswerAuthority(ctx context.Context, member domain.MemberID, raw json.RawMessage, q *store.Question) *protocol.Error {
	const method = protocol.MethodQuestionAnswer
	if !fromAssistant(ctx) || !s.assistantActions() {
		return nil
	}
	if _, passed := grants.PassOf(ctx); passed {
		return nil
	}
	if perr := s.cardCall(ctx, member, method, raw); perr != nil {
		if perr.Code != protocol.CodeDenied {
			return perr
		}
		return &protocol.Error{Code: protocol.CodeDenied, Message: method + " was not run: no card you approved names this answer"}
	}
	row, err := s.cfg.Store.AssistantCard(ctx, member, grants.VoucherOf(ctx).Card)
	if err != nil {
		return rpcError(err)
	}
	var card protocol.AssistantConfirmation
	if err = json.Unmarshal([]byte(row.Card), &card); err != nil {
		return &protocol.Error{Code: protocol.CodeInternal, Message: method + ": read the approved card: " + err.Error()}
	}
	shown := ""
	if card.Daily != nil {
		for _, f := range card.Daily.Facts {
			if f.Name == "answer_goes" {
				shown = f.Value
			}
		}
	}
	goes, err := s.answerGoes(ctx, q)
	if err != nil {
		return rpcError(err)
	}
	if goes != shown {
		return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf(
			"Nothing was run: Goes to changed after the card was made. It was %s; it is now %s.", shown, goes)}
	}
	return nil
}

// answerGoes is where an answer to q goes now: the session's next prompt
// for a needs-input question, else its inbox, or its live parent's inbox
// once an attached subsession ended.
func (s *Server) answerGoes(ctx context.Context, q *store.Question) (string, error) {
	if q.Source == store.QuestionFromNeedsInput {
		return tools.AnswerGoesNextPrompt, nil
	}
	run, err := s.cfg.Store.GetRun(ctx, q.RunID)
	if err != nil {
		return "", err
	}
	if !run.Status.Terminal() || !run.OutcomeHeld() || run.ParentRunID == "" {
		return tools.AnswerGoesMail, nil
	}
	parent, err := s.cfg.Store.GetRun(ctx, run.ParentRunID)
	if err != nil {
		return "", err
	}
	if parent.Status.Terminal() {
		return tools.AnswerGoesMail, nil
	}
	return tools.AnswerGoesParentMail, nil
}
