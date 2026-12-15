package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// dailyCardItems are member's own cards with a daily payload that wait for
// them, as Needs you rows: listed from the moment the card is raised, each
// only to its member. A card on a question listed has that question's
// row. Unless the Assistant reads them, a card whose facts changed is
// failed first, so it is not listed: the Assistant's own reads, a fact
// reader's among them, start no recheck.
func (s *Server) dailyCardItems(ctx context.Context, member domain.MemberID, listed []protocol.AttentionItem) ([]protocol.AttentionItem, error) {
	if svc := s.cfg.Services.Assistant; svc != nil && !fromAssistant(ctx) {
		if err := svc.RecheckCards(ctx, member); err != nil {
			return nil, fmt.Errorf("check the assistant's waiting cards: %w", err)
		}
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
		if c.Daily == nil || !row.ExpiresAt.After(time.Now()) || c.Daily.Target.Kind == protocol.DailyTargetQuestion && slices.ContainsFunc(listed, func(it protocol.AttentionItem) bool {
			return it.Kind == protocol.AttentionKindAsk && it.Question != nil && it.Question.ID == c.Daily.Target.ID
		}) {
			continue
		}
		items = append(items, protocol.AttentionItem{
			Kind: protocol.AttentionKindAssistantCard, Title: c.Daily.Title, Reason: c.Daily.Target.Label,
			Since: since(&row.CreatedAt),
			Card:  &protocol.AttentionCard{ID: row.ID, ExpiresAt: row.ExpiresAt.UTC().Format(time.RFC3339)},
		})
	}
	return items, nil
}
