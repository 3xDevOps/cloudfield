package sshd

import (
	"context"
	"encoding/json"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func init() {
	registerMethod(protocol.MethodAssistantMemoryUndo, (*Server).assistantMemoryUndo)
}

func (s *Server) assistantMemoryUndo(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	svc := s.cfg.Services.Assistant
	if svc == nil {
		return nil, errAssistantUnavailable
	}
	p, perr := decodeParams[protocol.AssistantMemoryUndoParams](raw)
	if perr != nil {
		return nil, perr
	}
	e, err := svc.UndoMemoryWrite(ctx, member, p.ID, p.Version, connDevice(ctx))
	if err != nil {
		return nil, assistantError(err)
	}
	return protocol.AssistantMemoryEntryResult{Entry: e}, nil
}
