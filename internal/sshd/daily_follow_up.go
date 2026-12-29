package sshd

import (
	"context"
	"encoding/json"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func init() {
	registerGuarded(protocol.MethodDailyRoomMessage, permissions.View, dailyRoomMessageTarget, (*Server).dailyRoomMessage)
}

// dailyRoomMessageTarget is the session of the message daily.room.message
// reads, which it serves only the Assistant while assistant-actions is on.
func dailyRoomMessageTarget(s *Server, ctx context.Context, raw json.RawMessage) (permissions.Target, *protocol.Error) {
	if !fromAssistant(ctx) || !s.assistantActions() {
		return permissions.Target{}, &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "method not found: " + protocol.MethodDailyRoomMessage}
	}
	return roomMessageTarget(s, ctx, raw)
}

// dailyRoomMessage is daily.room.message: one room message whole, for the
// Assistant's card.
func (s *Server) dailyRoomMessage(ctx context.Context, _ domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.DailyRoomMessageParams](raw)
	if perr != nil {
		return nil, perr
	}
	msg, err := s.cfg.Store.GetRoomMessage(ctx, p.MessageID)
	if err != nil {
		return nil, rpcError(err)
	}
	return protocol.DailyRoomMessageResult{Message: protocol.RoomMessageFromStore(msg)}, nil
}
