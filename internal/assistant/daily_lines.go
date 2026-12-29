package assistant

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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
