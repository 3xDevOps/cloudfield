package tools

import (
	"context"
	"encoding/json"

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
)

func init() {
	const method = protocol.MethodDailyDrive
	accessTiers[method] = tierConfirmed
	fields[method] = secretscreen.Shape{Params: assistantDrive{}, Fields: []string{"done", "total", "terminal", "url", "title", "packet_id"}}
	dailyMethods[method] = true
	actSummaries[method] = summarizeDrive
	dailyFacts[method] = func(s *Server, ctx context.Context, params json.RawMessage) ([]protocol.DailyFact, *protocol.Error) {
		card, rpcErr := s.driveCard(ctx, params)
		return card.Card.Facts, rpcErr
	}
}

// assistantDrive is protocol.DailyDriveParams without the incarnation, page
// and pin, which the server sets. Command is taken only so the server
// answers a start with one by name.
type assistantDrive struct {
	Action   string               `json:"action"`
	RunID    string               `json:"run_id"`
	Terminal string               `json:"terminal_id,omitempty"`
	Command  []string             `json:"command,omitempty"`
	Cols     uint                 `json:"cols,omitempty"`
	Rows     uint                 `json:"rows,omitempty"`
	Steps    []protocol.DailyStep `json:"steps,omitempty"`
	URL      string               `json:"url,omitempty"`
	Captures []string             `json:"capture_ids,omitempty"`
	Notes    string               `json:"notes,omitempty"`
}

// summarizeDrive writes the card the server makes of an action on a
// session's terminal, browser or captures and pins the call to it.
func summarizeDrive(s *Server, ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	card, rpcErr := s.driveCard(ctx, req.Params)
	if rpcErr != nil {
		return rpcErr
	}
	c.Params = card.Params
	return s.dailyCard(ctx, protocol.Request{Method: req.Method, Params: card.Params}, c, card.Card)
}

// driveCard is the server's card of params, read without the incarnation,
// page and pin params may hold and with every other field as sent, so a start
// with a command reaches the server's refusal of it.
func (s *Server) driveCard(ctx context.Context, params json.RawMessage) (protocol.DailyDriveCardResult, *protocol.Error) {
	var card protocol.DailyDriveCardResult
	var p map[string]json.RawMessage
	if err := json.Unmarshal(params, &p); err != nil {
		return card, &protocol.Error{Code: protocol.CodeInvalidParams, Message: protocol.MethodDailyDrive + ": " + err.Error()}
	}
	delete(p, "incarnation")
	delete(p, "page_id")
	delete(p, "pin")
	return card, s.call(ctx, protocol.MethodDailyDriveCard, p, &card)
}
