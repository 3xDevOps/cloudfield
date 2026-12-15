package tools

import (
	"context"
	"encoding/json"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

var dailyMethods = map[string]bool{}

type factReader func(s *Server, ctx context.Context, params json.RawMessage) ([]protocol.DailyFact, *protocol.Error)

var dailyFacts = map[string]factReader{}

func (s *Server) dailyCard(_ context.Context, _ protocol.Request, c *protocol.AssistantConfirmation, card protocol.DailyCard) *protocol.Error {
	c.Summary = card.Title + ": " + card.Target.Label
	return nil
}
