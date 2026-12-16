package sshd

import (
	"context"
	"encoding/json"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func init() {
	registerMethod(protocol.MethodAssistantBrief, (*Server).assistantBrief)
	registerMethod(protocol.MethodAssistantBriefSeen, (*Server).assistantBriefSeen)
}

func (s *Server) assistantBrief(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	svc := s.cfg.Services.Assistant
	if svc == nil {
		return nil, errAssistantUnavailable
	}
	if _, perr := decodeParams[protocol.AssistantBriefParams](raw); perr != nil {
		return nil, perr
	}
	brief, err := svc.Brief(ctx, member, time.Now())
	if err != nil {
		return nil, assistantError(err)
	}
	if count := s.cfg.PeerCountFYI; count != nil && s.cfg.AssistantMemory && member != "" {
		countCtx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
		defer cancel()
		id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
		if !id.edgeSignIn && s.peerDevice(countCtx, member) {
			n, countErr := count(countCtx, member)
			if countErr == nil && n > 0 && s.peerDevice(countCtx, member) && countCtx.Err() == nil {
				brief.TeamUpdates = n
			}
		}
	}
	return brief, nil
}

func (s *Server) assistantBriefSeen(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	svc := s.cfg.Services.Assistant
	if svc == nil {
		return nil, errAssistantUnavailable
	}
	p, perr := decodeParams[protocol.AssistantBriefSeenParams](raw)
	if perr != nil {
		return nil, perr
	}
	if err := svc.BriefSeen(ctx, member, p.At, time.Now()); err != nil {
		return nil, assistantError(err)
	}
	return struct{}{}, nil
}
