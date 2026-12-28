package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// dailyCardItems are member's own cards with a daily payload that wait for
// them, as Needs you rows: listed from the moment the card is raised, each
// only to its member. A card on a question listed has that question's
// row, which takes the card's NotAlone. Cards are listed as stored: their facts are read again only when
// one is approved. A card is a person's to decide, so neither a
// connector's read nor the Assistant's own lists it.
func (s *Server) dailyCardItems(ctx context.Context, member domain.MemberID, listed []protocol.AttentionItem) ([]protocol.AttentionItem, error) {
	if id, _ := ctx.Value(connIdentityKey{}).(connIdentity); fromAssistant(ctx) || id.connector != "" {
		return nil, nil
	}
	rows, err := s.cfg.Store.AssistantCards(ctx, member, protocol.AssistantCardPending)
	if err != nil {
		return nil, fmt.Errorf("list the assistant's waiting cards: %w", err)
	}
	var items []protocol.AttentionItem
	for _, row := range rows {
		var c protocol.AssistantConfirmation
		if err = json.Unmarshal([]byte(row.Card), &c); err != nil {
			return nil, fmt.Errorf("decode card %s: %w", row.ID, err)
		}
		if c.Daily == nil || !row.ExpiresAt.After(time.Now()) {
			continue
		}
		if c.Daily.Target.Kind == protocol.DailyTargetQuestion {
			if i := slices.IndexFunc(listed, func(it protocol.AttentionItem) bool {
				return it.Kind == protocol.AttentionKindAsk && it.Question != nil && it.Question.ID == c.Daily.Target.ID
			}); i >= 0 {
				listed[i].Question.NotAlone = c.NotAlone
				continue
			}
		}
		items = append(items, protocol.AttentionItem{
			Kind: protocol.AttentionKindAssistantCard, Title: c.Daily.Title, Reason: c.Daily.Target.Label,
			Since: since(&row.CreatedAt),
			Card:  &protocol.AttentionCard{ID: row.ID, ExpiresAt: row.ExpiresAt.UTC().Format(time.RFC3339), NotAlone: c.NotAlone},
		})
	}
	return items, nil
}
