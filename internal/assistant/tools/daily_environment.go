package tools

import (
	"context"
	"encoding/json"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
)

func init() {
	const method = protocol.MethodDailyEnvironment
	accessTiers[method] = tierConfirmed
	fields[method] = secretscreen.Shape{Params: assistantEnvironmentChange{}, Fields: []string{
		"revision", "installed", "enhanced_installed", "error", "removed"}}
	dailyMethods[method] = true
	actSummaries[method] = summarizeEnvironment
	dailyFacts[method] = func(s *Server, ctx context.Context, params json.RawMessage) ([]protocol.DailyFact, *protocol.Error) {
		card, rpcErr := s.environmentCard(ctx, params)
		return card.Card.Facts, rpcErr
	}
}

// assistantEnvironmentChange is protocol.DailyEnvironmentParams without
// the draft time and pin, which the server sets.
type assistantEnvironmentChange struct {
	Action   string `json:"action"`
	Agent    string `json:"agent,omitempty"`
	Enhanced bool   `json:"enhanced,omitempty"`
}

// summarizeEnvironment writes the card the server makes of a change to
// the member's environment and pins the call to it.
func summarizeEnvironment(s *Server, ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	card, rpcErr := s.environmentCard(ctx, req.Params)
	if rpcErr != nil {
		return rpcErr
	}
	c.Params = card.Params
	return s.dailyCard(ctx, protocol.Request{Method: req.Method, Params: card.Params}, c, card.Card)
}

// environmentCard is the server's card of params, read without the pin
// params may hold.
func (s *Server) environmentCard(ctx context.Context, params json.RawMessage) (protocol.DailyEnvironmentCardResult, *protocol.Error) {
	var card protocol.DailyEnvironmentCardResult
	p, err := protocol.DecodeParams[protocol.DailyEnvironmentParams](params)
	if err != nil {
		return card, &protocol.Error{Code: protocol.CodeInvalidParams, Message: protocol.MethodDailyEnvironment + ": " + err.Error()}
	}
	p.Pin = ""
	return card, s.call(ctx, protocol.MethodDailyEnvironmentCard, p, &card)
}
