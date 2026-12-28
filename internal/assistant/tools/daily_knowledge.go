package tools

import (
	"context"
	"encoding/json"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/secretscreen"
)

// dailyReads are the reads of accessTiers the socket serves only while the
// server's assistant-actions option is on as well.
var dailyReads = map[string]bool{}

func init() {
	read, propose := protocol.MethodDailyKnowledgeRead, protocol.MethodDailyKnowledgePropose
	accessTiers[read], dailyReads[read] = tierRead, true
	fields[read] = secretscreen.Shape{Params: protocol.DailyKnowledgeReadParams{}, Fields: []string{
		"items[].id", "items[].type", "items[].directive", "items[].scope", "items[].scope_ref", "items[].state", "items[].version",
		"items[].expires_at", "items[].title", "items[].body", "items[].files", "items[].author_id", "items[].approved_by", "items[].updated_at",
		"versions[].version", "versions[].body", "versions[].author_id", "versions[].approved_by", "versions[].created_at"}}
	accessTiers[propose], dailyMethods[propose] = tierConfirmed, true
	fields[propose] = secretscreen.Shape{Params: protocol.KnowledgeWriteParams{}, Fields: []string{"item.id", "item.state", "item.version"}}
	actSummaries[propose] = summarizeKnowledgePropose
	dailyFacts[propose] = knowledgeFacts
}

// summarizeKnowledgePropose writes the card the server makes of a rule
// proposal and pins the call to what the card shows.
func summarizeKnowledgePropose(s *Server, ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	card, rpcErr := s.knowledgeCard(ctx, req.Params, false)
	if rpcErr != nil {
		return rpcErr
	}
	params, err := json.Marshal(card.Params)
	if err != nil {
		return &protocol.Error{Code: protocol.CodeInternal, Message: req.Method + ": " + err.Error()}
	}
	c.Params = params
	return s.dailyCard(ctx, protocol.Request{Method: req.Method, Params: params}, c, card.Card)
}

// knowledgeFacts are the facts the server reads for a proposal's card.
func knowledgeFacts(s *Server, ctx context.Context, params json.RawMessage) ([]protocol.DailyFact, *protocol.Error) {
	card, rpcErr := s.knowledgeCard(ctx, params, true)
	return card.Card.Facts, rpcErr
}

func (s *Server) knowledgeCard(ctx context.Context, params json.RawMessage, facts bool) (protocol.DailyKnowledgeCardResult, *protocol.Error) {
	var card protocol.DailyKnowledgeCardResult
	p, err := protocol.DecodeParams[protocol.KnowledgeWriteParams](params)
	if err != nil {
		return card, &protocol.Error{Code: protocol.CodeInvalidParams, Message: protocol.MethodDailyKnowledgePropose + ": " + err.Error()}
	}
	return card, s.call(ctx, protocol.MethodDailyKnowledgeCard, protocol.DailyKnowledgeCardParams{Proposal: p, Facts: facts}, &card)
}
