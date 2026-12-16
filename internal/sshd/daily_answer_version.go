package sshd

import (
	"context"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// dailyAnswerReplay is question.answer with replay_only: it answers
// nothing and returns the result of the Assistant's answer q records for
// member under p's key, answer and version. Only the Assistant asks, and
// only while assistant-actions is on. Another answer q records is refused
// as already answered, and an open q as having none.
func (s *Server) dailyAnswerReplay(ctx context.Context, member domain.MemberID, q *store.Question, p protocol.QuestionAnswerParams) (any, *protocol.Error) {
	const method = protocol.MethodQuestionAnswer
	switch {
	case !fromAssistant(ctx) || !s.assistantActions():
		return nil, invalidParams("replay_only returns only an answer of the Assistant's, while the server option assistant-actions is on")
	case p.IdempotencyKey == "":
		return nil, invalidParams("replay_only needs the idempotency_key of the answer to return")
	case p.RunID == "":
		return nil, invalidParams("replay_only needs run_id, the question's session")
	}
	kind, option, words := protocol.AnswerKindWords, "", p.Text
	if p.OptionID != "" {
		kind, option, words = protocol.AnswerKindOption, p.OptionID, ""
	}
	if q.AnswerKey == p.IdempotencyKey && q.AnsweredBy == member && q.AnswerKind == kind && q.AnswerOption == option && q.AnswerWords == words &&
		q.AnswerVersion == max(p.Version, 1) {
		return protocol.QuestionAnswerResult{State: q.State, Version: q.AnswerVersion}, nil
	}
	if q.State != protocol.QuestionOpen {
		return nil, s.questionClosed(ctx, q)
	}
	return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: question %s records no answer under this idempotency_key", method, q.ID)}
}
