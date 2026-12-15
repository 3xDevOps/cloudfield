package tools

import (
	"context"
	"encoding/json"

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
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
	var card protocol.DailyKnowledgeCardResult
	if rpcErr := s.call(ctx, protocol.MethodDailyKnowledgeCard, req.Params, &card); rpcErr != nil {
		return rpcErr
	}
	params, err := json.Marshal(card.Params)
	if err != nil {
		return &protocol.Error{Code: protocol.CodeInternal, Message: req.Method + ": " + err.Error()}
	}
	c.Params = params
	return s.dailyCard(ctx, protocol.Request{Method: req.Method, Params: params}, c, card.Card)
}

// knowledgeFacts are the workspace's knowledge switch and the member's
// role in it.
func knowledgeFacts(s *Server, ctx context.Context, params json.RawMessage) ([]protocol.DailyFact, *protocol.Error) {
	p, err := protocol.DecodeParams[protocol.KnowledgeWriteParams](params)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: protocol.MethodDailyKnowledgePropose + ": " + err.Error()}
	}
	var got protocol.WorkspaceGetResult
	if rpcErr := s.call(ctx, protocol.MethodWorkspaceGet, protocol.WorkspaceGetParams{WorkspaceID: p.WorkspaceID}, &got); rpcErr != nil {
		return nil, rpcErr
	}
	on := "off"
	if got.Workspace.Knowledge {
		on = "on"
	}
	return []protocol.DailyFact{{Name: "knowledge_switch", Label: "Knowledge in the workspace", Value: on},
		{Name: "role", Label: "Your role in the workspace", Value: got.Workspace.Role}}, nil
}
