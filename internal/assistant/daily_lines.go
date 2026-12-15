package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// withdrawnLines is the line that ends row, withdrawn with cause, when it
// is a daily card: every daily card ends with a line that says why.
func withdrawnLines(row store.AssistantCard, cause error) []acphost.Notice {
	card, err := cardOf(row)
	if err != nil || card.Daily == nil {
		return nil
	}
	a := newAction(card.AssistantConfirmation)
	a.ConfirmationID, a.DecidedAt = card.ID, time.Now().UTC()
	a.Outcome, a.FinishedAt = protocol.AssistantActionWithdrawn, a.DecidedAt
	return []acphost.Notice{actionNotice(a, cause.Error())}
}

// recordLinesLocked records lines in the member's conversation, for a
// caller that holds m.op. A member being removed keeps no conversation.
func (s *Service) recordLinesLocked(ctx context.Context, m *member, lines []acphost.Notice) error {
	var errs []error
	for _, n := range lines {
		if err := s.recordLocked(ctx, m, n); err != nil && !errors.Is(err, ErrRemoving) {
			errs = append(errs, fmt.Errorf("record %q: %w", n.Title, err))
		}
	}
	return errors.Join(errs...)
}

type recheckKey struct{}

// RecheckCards reads the facts of member's waiting daily cards again and
// fails each card whose facts changed, with a line naming the fact, so it
// leaves Needs you before anyone approves it. A fact reader's own reads
// start no recheck: one called under a recheck does nothing.
func (s *Service) RecheckCards(ctx context.Context, member domain.MemberID) error {
	if ctx.Value(recheckKey{}) != nil {
		return nil
	}
	ctx = context.WithValue(ctx, recheckKey{}, true)
	rows, err := s.cfg.Store.AssistantCards(ctx, member, protocol.AssistantCardPending)
	if err != nil {
		return fmt.Errorf("assistant: list the waiting cards: %w", err)
	}
	m := s.member(member)
	var errs []error
	for _, row := range rows {
		card, err := cardOf(row)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if card.Daily == nil || expired(row) {
			continue
		}
		if rpcErr := s.toolServer(m).Recheck(ctx, card.AssistantConfirmation); tools.FactChanged(rpcErr) {
			errs = append(errs, s.factChanged(ctx, m, card, rpcErr))
		}
	}
	return errors.Join(errs...)
}

// factChanged fails waiting card whose fact changed with rpcErr, which
// names the fact, and records that line in the card's conversation, even
// once the read that found the change ended.
func (s *Service) factChanged(ctx context.Context, m *member, card Card, rpcErr *protocol.Error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	// A decision between the read and the move would reach neither.
	m.raising.Lock()
	defer m.raising.Unlock()
	a := newAction(card.AssistantConfirmation)
	a.ConfirmationID, a.DecidedAt = card.ID, time.Now().UTC()
	a.Outcome, a.Error, a.FinishedAt, a.Again = protocol.AssistantActionFailed, rpcErr.Message, a.DecidedAt, true
	result, err := json.Marshal(a)
	if err != nil {
		return fmt.Errorf("assistant: encode the outcome of card %s: %w", card.ID, err)
	}
	moved, err := s.cfg.Store.MoveAssistantCard(ctx, m.id, card.ID, []string{protocol.AssistantCardPending},
		store.AssistantCardMove{State: protocol.AssistantCardFailed, Result: string(result), Error: rpcErr.Message})
	if err != nil {
		return fmt.Errorf("assistant: fail card %s: %w", card.ID, err)
	}
	if !moved {
		return nil
	}
	m.confirms.answer(card.ID, rpcErr)
	m.notify()
	s.cardsChanged(m.id)
	errs := []error{s.cardFailed(ctx, m.id, card.ID)}
	if current, err := s.current(ctx, m, card.Generation); err != nil {
		errs = append(errs, err)
	} else if current {
		if err = s.noteAction(ctx, m.conversation(), m, a, rpcErr.Message); err != nil && !errors.Is(err, errConversationEnded) {
			errs = append(errs, fmt.Errorf("record the end of card %s: %w", card.ID, err))
		}
	}
	return errors.Join(errs...)
}
