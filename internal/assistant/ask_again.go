package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// AskedAgainError refuses asking again for a card that already was.
type AskedAgainError = store.AskedAgainError

var (
	// ErrNoCard is a card the member does not have.
	ErrNoCard = errors.New("assistant: no such card")
	// ErrNotAskable is a card that is not a daily card that expired or can
	// no longer run.
	ErrNotAskable = errors.New("only a daily card that expired or can no longer run can be asked again")
)

// AskAgain queues text, under key, as the member's ask again for their
// daily card that expired or can no longer run, and marks the card asked
// in the same step: a card is asked again once. A prompt that is not taken
// leaves the card unmarked.
func (s *Service) AskAgain(ctx context.Context, id domain.MemberID, card, text, key string, view *protocol.AssistantViewContext, origin Origin) (Entry, error) {
	if err := s.askable(ctx, id, card); err != nil {
		return Entry{}, err
	}
	entry, err := s.prompt(ctx, id, text, key, view, origin, card)
	var asked *AskedAgainError
	if err != nil && entry.ID != "" && entry.State == protocol.AssistantQueueFailed && !errors.As(err, &asked) {
		if uerr := s.cfg.Store.UnmarkAssistantCardAskedAgain(context.WithoutCancel(ctx), id, card, entry.CreatedAt); uerr != nil {
			err = errors.Join(err, uerr)
		}
		s.member(id).notify()
	}
	return entry, err
}

// askable refuses card unless it is the member's daily card that expired,
// or failed because a fact it was made on changed.
func (s *Service) askable(ctx context.Context, id domain.MemberID, card string) error {
	row, err := s.cfg.Store.AssistantCard(ctx, id, card)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("%w: card %s not found", ErrNoCard, card)
	}
	if err != nil {
		return fmt.Errorf("assistant: read card %s: %w", card, err)
	}
	var c protocol.AssistantConfirmation
	if err = json.Unmarshal([]byte(row.Card), &c); err != nil {
		return fmt.Errorf("assistant: decode card %s: %w", card, err)
	}
	ended := row.State == protocol.AssistantCardExpired
	if row.State == protocol.AssistantCardFailed {
		var a protocol.AssistantAction
		ended = json.Unmarshal([]byte(row.Result), &a) == nil && a.Again
	}
	if c.Daily == nil || !ended {
		return fmt.Errorf("assistant: card %s is %s, so it cannot be asked again: %w", card, row.State, ErrNotAskable)
	}
	return nil
}
