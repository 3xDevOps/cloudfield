package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// watchQuestions withdraws, while assistant-actions is on, a waiting daily
// card that answers or dismisses a question once the question leaves the
// state its card showed, whoever moved it, so the question's own Needs you
// row is the one left.
func (s *Service) watchQuestions(ctx context.Context) error {
	if s.cfg.Bus == nil || !s.cfg.Actions {
		return nil
	}
	sub, err := s.cfg.Bus.Subscribe(ctx, events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeRunQuestion}}})
	if err != nil {
		return fmt.Errorf("assistant: follow questions: %w", err)
	}
	if !s.spawn(func() {
		defer sub.Close() //nolint:errcheck // shutdown
		for {
			select {
			case <-s.ctx.Done():
				return
			case e, ok := <-sub.Events():
				if !ok {
					return
				}
				p, question := e.Payload.(events.RunQuestionPayload)
				if !question {
					continue
				}
				if err := s.questionMoved(s.ctx, p.QuestionID, p.State); err != nil && s.ctx.Err() == nil {
					slog.Warn("assistant: withdraw the cards of a question that moved on", "question", p.QuestionID, "error", err)
				}
			}
		}
	}) {
		return sub.Close()
	}
	return nil
}

// questionMoved withdraws each waiting daily card on question id whose card
// showed it in another state than state, with a line that says so.
func (s *Service) questionMoved(ctx context.Context, id, state string) error {
	rows, err := s.cfg.Store.AssistantCards(ctx, "", protocol.AssistantCardPending, protocol.AssistantCardApproved)
	if err != nil {
		return fmt.Errorf("list the waiting cards: %w", err)
	}
	var errs []error
	for _, row := range rows {
		if row.Method != protocol.MethodQuestionAnswer && row.Method != protocol.MethodQuestionDismiss {
			continue
		}
		var p struct {
			QuestionID string `json:"question_id"`
		}
		if err = json.Unmarshal([]byte(row.Params), &p); err != nil || p.QuestionID != id {
			continue
		}
		card, cardErr := cardOf(row)
		if cardErr != nil {
			errs = append(errs, cardErr)
			continue
		}
		if card.Daily == nil {
			continue
		}
		shown := protocol.QuestionOpen
		for _, f := range card.Daily.Facts {
			if f.Name == "question_state" {
				shown = f.Value
			}
		}
		if state == shown {
			continue
		}
		cause := fmt.Errorf("question %s is %s now, so this card cannot run", id, state)
		m := s.member(row.MemberID)
		m.raising.Lock()
		var moved bool
		moved, err = s.withdrawCard(ctx, m, row.ID, cause)
		m.raising.Unlock()
		if err != nil || !moved {
			errs = append(errs, err)
			continue
		}
		if current, curErr := s.current(ctx, m, row.Generation); curErr != nil || !current {
			errs = append(errs, curErr)
			continue
		}
		for _, n := range withdrawnLines(row, cause) {
			if err = s.noteIn(ctx, m.conversation(), m, n); err != nil && !errors.Is(err, errConversationEnded) {
				errs = append(errs, fmt.Errorf("record the end of card %s: %w", row.ID, err))
			}
		}
	}
	return errors.Join(errs...)
}
