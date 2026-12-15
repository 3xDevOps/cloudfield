package sshd

import (
	"context"
	"encoding/json"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func init() {
	registerMethod(protocol.MethodAssistantConversations, (*Server).assistantConversations)
	registerMethod(protocol.MethodAssistantHistoryDelete, (*Server).assistantHistoryDelete)
}

func (s *Server) assistantConversations(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	svc := s.cfg.Services.Assistant
	if svc == nil {
		return nil, errAssistantUnavailable
	}
	p, perr := decodeParams[protocol.AssistantConversationsParams](raw)
	if perr != nil {
		return nil, perr
	}
	conversations, more, err := svc.Conversations(ctx, member, p.BeforeGeneration, p.Limit)
	if err != nil {
		return nil, assistantError(err)
	}
	return protocol.AssistantConversationsResult{V: protocol.AssistantHistoryVersion, Conversations: conversations, More: more}, nil
}

// assistantHistoryDelete is the person's own: never the Assistant's, nor a
// connector's.
func (s *Server) assistantHistoryDelete(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if perr := memberOnly(ctx, protocol.MethodAssistantHistoryDelete); perr != nil {
		return nil, perr
	}
	svc := s.cfg.Services.Assistant
	if svc == nil {
		return nil, errAssistantUnavailable
	}
	if _, perr := decodeParams[protocol.AssistantHistoryDeleteParams](raw); perr != nil {
		return nil, perr
	}
	n, size, err := svc.DeleteHistory(ctx, member)
	if err != nil {
		return nil, assistantError(err)
	}
	status, err := svc.Status(ctx, member)
	if err != nil {
		return nil, assistantError(err)
	}
	return protocol.AssistantHistoryDeleteResult{V: protocol.AssistantHistoryVersion, Conversations: n, Bytes: size, Status: status}, nil
}
