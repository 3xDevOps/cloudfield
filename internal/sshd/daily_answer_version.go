package sshd

import (
	"context"
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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
		result := protocol.QuestionAnswerResult{State: q.State, Version: q.AnswerVersion}
		if q.Source == store.QuestionFromNeedsInput {
			var perr *protocol.Error
			if result.Delivery, perr = s.needsInputDelivery(ctx, member, q); perr != nil {
				return nil, perr
			}
		}
		return result, nil
	}
	if q.State != protocol.QuestionOpen {
		return nil, s.questionClosed(ctx, q)
	}
	return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s: question %s records no answer under this idempotency_key", method, q.ID)}
}

// needsInputDelivery is how the prompt carrying the answer q closed with
// stands: "" once sent with nothing outstanding, AnswerDeliveryQueued
// while it waits in the room or for the agent, and a refusal once it
// failed, was denied or cancelled, or is uncertain or not recorded. A
// closed question says nothing of the prompt's delivery.
func (s *Server) needsInputDelivery(ctx context.Context, member domain.MemberID, q *store.Question) (string, *protocol.Error) {
	lookup, ok := s.cfg.Store.(interface {
		GetRoomMessageByIdempotency(context.Context, domain.MemberID, domain.RunID, string) (*store.RoomMessage, error)
	})
	var msg *store.RoomMessage
	err := store.ErrNotFound
	if ok && q.ClosedAt != nil {
		msg, err = lookup.GetRoomMessageByIdempotency(ctx, member, q.RunID, needsInputPromptKey(q))
	}
	if err != nil {
		why := "no delivery of it is recorded"
		if !errors.Is(err, store.ErrNotFound) {
			why = "its delivery could not be read: " + err.Error()
		}
		return "", &protocol.Error{Code: protocol.CodeUnavailable, Message: fmt.Sprintf(
			"%s: the answer may have reached session %s, so question %s stays answered: %s; check the session before sending it again",
			protocol.MethodQuestionAnswer, q.RunID, q.ID, why)}
	}
	m := protocol.RoomMessageFromStore(msg)
	switch {
	case msg.State == store.RoomMessageQueued, msg.State == store.RoomMessageSent && msg.AgentDelivery == store.AgentQueued:
		return protocol.AnswerDeliveryQueued, nil
	case msg.State == store.RoomMessageSent:
		return "", nil
	case msg.State == store.RoomMessageUncertain:
		return "", needsInputReceipt(q, string(collab.ReceiptUncertain), m.ID, m.Failure)
	}
	failure := m.Failure
	if failure == nil {
		failure = &protocol.RoomMessageFailure{Code: string(msg.State), Message: "its prompt, room message " + m.ID + ", was " + string(msg.State)}
	}
	return "", needsInputReceipt(q, string(collab.ReceiptNotSent), m.ID, failure)
}
