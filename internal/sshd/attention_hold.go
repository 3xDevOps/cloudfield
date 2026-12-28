package sshd

import (
	"context"
	"errors"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type heldPushes interface {
	GetCarryHold(ctx context.Context, member domain.MemberID, needKey string) (*store.CarryHold, error)
}

// withHolds sets the Hold of each of items that member's push of it holds
// or held, while assistant-carry-answers is on.
func (s *Server) withHolds(ctx context.Context, member domain.MemberID, items []protocol.AttentionItem) error {
	holds, ok := s.cfg.Store.(heldPushes)
	if !ok || s.cfg.CarryAnswersOn == nil || !s.cfg.CarryAnswersOn(ctx) {
		return nil
	}
	for i := range items {
		key := holdKey(&items[i])
		if key == "" {
			continue
		}
		h, err := holds.GetCarryHold(ctx, member, key)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		items[i].Hold = attentionHold(h)
	}
	return nil
}

// holdKey is the need key a push of item is held under, empty for an item
// no push of which is held.
func holdKey(item *protocol.AttentionItem) string {
	switch {
	case item.Question != nil:
		return domain.QuestionNeed(item.Question.ID)
	case item.Request != nil && !item.Request.Carry:
		return domain.InputNeed(domain.RunID(item.RunID), item.Request.ID)
	}
	return ""
}

func attentionHold(h *store.CarryHold) *protocol.AttentionHold {
	out := &protocol.AttentionHold{State: h.State}
	if h.State == store.CarryHolding {
		out.Until = h.UntilAt.UTC().Format(time.RFC3339)
		return out
	}
	if h.ReleasedAt != nil {
		out.Waited = int(h.ReleasedAt.Sub(h.AroseAt) / time.Second)
	}
	out.Why, out.Error = h.ReleasedWhy, h.ReleasedError
	return out
}
