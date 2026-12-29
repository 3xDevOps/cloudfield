package tools

import (
	"context"
	"encoding/json"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
)

func init() {
	const method = protocol.MethodDailyCheckoutChange
	accessTiers[method] = tierConfirmed
	fields[method] = secretscreen.Shape{Params: protocol.DailyCheckoutParams{}, Fields: []string{
		"revision", "commit.committed", "commit.head", "commit.error", "commit.actual",
		"push.pushed", "push.head", "push.target", "push.error", "push.actual"}}
	dailyMethods[method] = true
	actSummaries[method] = summarizeCheckoutChange
	dailyFacts[method] = checkoutFacts
}

// summarizeCheckoutChange writes the card the server makes of a checkout
// change and pins the call to what the card shows.
func summarizeCheckoutChange(s *Server, ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	card, rpcErr := s.checkoutCard(ctx, req.Params)
	if rpcErr != nil {
		return rpcErr
	}
	var p protocol.DailyCheckoutParams
	if err := json.Unmarshal(card.Params, &p); err != nil {
		return &protocol.Error{Code: protocol.CodeInternal, Message: req.Method + ": decode the pinned params: " + err.Error()}
	}
	if _, rpcErr = s.ownedRun(ctx, p.RunID, c); rpcErr != nil {
		return rpcErr
	}
	c.Params = card.Params
	return s.dailyCard(ctx, protocol.Request{Method: req.Method, Params: card.Params}, c, card.Card)
}

func checkoutFacts(s *Server, ctx context.Context, params json.RawMessage) ([]protocol.DailyFact, *protocol.Error) {
	card, rpcErr := s.checkoutCard(ctx, params)
	if rpcErr != nil {
		return nil, rpcErr
	}
	return card.Card.Facts, nil
}

// checkoutCard is the server's card of a checkout change, read without the
// pin params may hold: the server pins what it reads now.
func (s *Server) checkoutCard(ctx context.Context, params json.RawMessage) (protocol.DailyCheckoutCardResult, *protocol.Error) {
	var card protocol.DailyCheckoutCardResult
	p, err := protocol.DecodeParams[protocol.DailyCheckoutParams](params)
	if err != nil {
		return card, &protocol.Error{Code: protocol.CodeInvalidParams, Message: protocol.MethodDailyCheckoutChange + ": " + err.Error()}
	}
	p.Pin = nil
	return card, s.call(ctx, protocol.MethodDailyCheckoutCard, p, &card)
}
