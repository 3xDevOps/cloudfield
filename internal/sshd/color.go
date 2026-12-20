package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/3xDevOps/cloudfield/internal/attribution"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func init() {
	registerMethod(protocol.MethodMemberColor, (*Server).memberColor)
}

// chosenColor is the normalized color p chooses, or "" when p hands the
// choice back to the server.
func chosenColor(p protocol.MemberColorParams) (string, error) {
	if !p.Automatic {
		return attribution.Normalize(p.Color)
	}
	if p.Color != "" {
		return "", errors.New("color and automatic exclude each other")
	}
	return "", nil
}

// memberColor sets a member's attribution color, or hands it back to the
// server. Members may recolor themselves; recoloring anyone else is for a
// super admin, or an admin recoloring a member below admin.
func (s *Server) memberColor(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.MemberColorParams](params)
	if perr != nil {
		return nil, perr
	}
	color, err := chosenColor(p)
	if err != nil {
		return nil, invalidParams(err.Error())
	}
	target := member
	if p.MemberID != "" {
		target = domain.MemberID(p.MemberID)
	}
	if perr := ownFromAssistant(ctx, member, target, profileOthers); perr != nil {
		return nil, perr
	}
	if aerr := s.editing(ctx, member, target, protocol.MethodMemberColor); aerr != nil {
		return nil, aerr
	}
	m, changed, serr := s.cfg.Store.SetMemberColor(ctx, target, color)
	if serr != nil {
		return nil, rpcError(serr)
	}
	for _, c := range changed {
		// A member moved out of the chosen color's way was not the
		// caller's doing: a reader who cannot see the caller still learns
		// their new colors.
		actor := member
		if c.ID != target {
			actor = ""
		}
		// The colors are stored, so a failed publish is logged, not returned.
		if _, err := s.cfg.Bus.Publish(ctx, events.Event{WorkspaceID: events.ServerScope, ActorID: actor,
			Payload: events.MemberChanged(c)}); err != nil {
			slog.Warn("sshd: publish member.changed", "member", c.ID, "error", err)
		}
	}
	return protocol.MemberColorResult{Member: protocol.MemberFromDomain(m)}, nil
}
