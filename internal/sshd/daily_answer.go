package sshd

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	grants "github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// dailyAnswerAuthority refuses, while assistant-actions is on, an Assistant
// answer no grant passed unless the running card a person approved names
// exactly this answer, and one whose question is no longer in the state,
// or whose answer would now go elsewhere than, that card showed. It
// returns the session the card showed reading the answer, which the
// answer is then pinned to.
func (s *Server) dailyAnswerAuthority(ctx context.Context, member domain.MemberID, raw json.RawMessage, q *store.Question) (domain.RunID, *protocol.Error) {
	const method = protocol.MethodQuestionAnswer
	if !fromAssistant(ctx) || !s.assistantActions() {
		return "", nil
	}
	if _, passed := grants.PassOf(ctx); passed {
		return "", nil
	}
	if perr := s.cardCall(ctx, member, method, raw); perr != nil {
		if perr.Code != protocol.CodeDenied {
			return "", perr
		}
		return "", &protocol.Error{Code: protocol.CodeDenied, Message: method + " was not run: no card you approved names this answer"}
	}
	row, err := s.cfg.Store.AssistantCard(ctx, member, grants.VoucherOf(ctx).Card)
	if err != nil {
		return "", rpcError(err)
	}
	var card protocol.AssistantConfirmation
	if err = json.Unmarshal([]byte(row.Card), &card); err != nil {
		return "", &protocol.Error{Code: protocol.CodeInternal, Message: method + ": read the approved card: " + err.Error()}
	}
	shown := map[string]string{}
	if card.Daily != nil {
		for _, f := range card.Daily.Facts {
			shown[f.Name] = f.Value
		}
	}
	if was := shown["question_version"]; was != strconv.Itoa(q.Version) {
		return "", s.questionChangeError(ctx, method, q, q, store.ErrQuestionChanged)
	}
	goes, reader, err := s.answerGoes(ctx, q)
	if err != nil {
		return "", rpcError(err)
	}
	for _, f := range []struct{ name, label, now string }{
		{"question_state", "Question", q.State}, {"answer_goes", "Goes to", goes}, {"answer_reader", "Read by", string(reader)},
	} {
		if was := shown[f.name]; was != f.now {
			return "", &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf(
				"Nothing was run: %s changed after the card was made. It was %s; it is now %s.", f.label, cmp.Or(was, "not set"), f.now)}
		}
	}
	return reader, nil
}

// answerGoes is where an answer to q goes now and the session that reads
// it: the session's next prompt for a needs-input question, else its
// inbox, or its live parent's inbox once an attached subsession ended.
func (s *Server) answerGoes(ctx context.Context, q *store.Question) (string, domain.RunID, error) {
	if q.Source == store.QuestionFromNeedsInput {
		return tools.AnswerGoesNextPrompt, q.RunID, nil
	}
	run, err := s.cfg.Store.GetRun(ctx, q.RunID)
	if err != nil {
		return "", "", err
	}
	if !run.Status.Terminal() || !run.OutcomeHeld() || run.ParentRunID == "" {
		return tools.AnswerGoesMail, q.RunID, nil
	}
	parent, err := s.cfg.Store.GetRun(ctx, run.ParentRunID)
	if err != nil {
		return "", "", err
	}
	if parent.Status.Terminal() {
		return tools.AnswerGoesMail, q.RunID, nil
	}
	return tools.AnswerGoesParentMail, parent.ID, nil
}
