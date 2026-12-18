package sshd

import (
	"context"
	"encoding/json"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/peer"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func init() {
	registerGuarded(protocol.MethodAssistantMemoryPeerSuggestions, permissions.View, nil, func(s *Server, ctx context.Context, m domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
		return peerSuggestions(s, ctx, m, raw, s.cfg.PeerSuggestions)
	})
	registerGuarded(protocol.MethodAssistantMemoryPeerResolveSuggestion, permissions.View, nil, func(s *Server, ctx context.Context, m domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
		return peerResolveSuggestion(s, ctx, m, raw, s.cfg.PeerResolveSuggestion)
	})
}

func (s *Server) peerSuggestionsEnabled() bool {
	return s.cfg.AssistantMemory && s.cfg.PeerSuggestions != nil && s.cfg.PeerResolveSuggestion != nil
}

type PeerSuggestionsFunc func(context.Context, peer.Device, domain.WorkspaceID) ([]protocol.PeerSuggestion, error)
type PeerResolveSuggestionFunc func(context.Context, peer.Device, domain.WorkspaceID, string, int, string) error

func peerSuggestions(s *Server, ctx context.Context, member domain.MemberID, raw json.RawMessage, list PeerSuggestionsFunc) (any, *protocol.Error) {
	return peerSuggestionCall(s, ctx, member, protocol.MethodAssistantMemoryPeerSuggestions, raw, list != nil,
		func(ctx context.Context, d peer.Device, p protocol.PeerSuggestionParams) (any, error) {
			items, err := list(ctx, d, p.Workspace)
			if err != nil {
				return nil, err
			}
			for _, item := range items {
				if item.Workspace != p.Workspace {
					return nil, peer.ErrUnavailable
				}
			}
			if items == nil {
				items = []protocol.PeerSuggestion{}
			}
			if !s.peerDevice(ctx, member) {
				return nil, peer.ErrUnavailable
			}
			return protocol.PeerSuggestionsResult{Suggestions: items}, nil
		})
}

func peerResolveSuggestion(s *Server, ctx context.Context, member domain.MemberID, raw json.RawMessage, resolve PeerResolveSuggestionFunc) (any, *protocol.Error) {
	return peerSuggestionCall(s, ctx, member, protocol.MethodAssistantMemoryPeerResolveSuggestion, raw, resolve != nil,
		func(ctx context.Context, d peer.Device, p protocol.PeerSuggestionParams) (any, error) {
			return struct{}{}, resolve(ctx, d, p.Workspace, p.ID, p.ExpectedVersion, p.Action)
		})
}

func peerSuggestionCall(s *Server, ctx context.Context, member domain.MemberID, method string, raw json.RawMessage, enabled bool,
	call func(context.Context, peer.Device, protocol.PeerSuggestionParams) (any, error)) (any, *protocol.Error) {
	if !enabled || !s.cfg.AssistantMemory {
		return nil, &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "method not found: " + method}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	denied := &protocol.Error{Code: protocol.CodeDenied, Message: "Unavailable"}
	if member == "" || id.edgeSignIn {
		return nil, denied
	}
	ctx, release, ok := s.peerDeviceContext(ctx, member)
	if !ok {
		return nil, denied
	}
	defer release()
	p, ok := protocol.DecodePeerSuggestion(method, raw)
	if !ok {
		if method == protocol.MethodAssistantMemoryPeerSuggestions {
			return nil, invalidParams("expected workspace_id")
		}
		return nil, invalidParams("expected workspace_id, id, a positive expected_version and action share or dismiss")
	}
	actor, err := resolveActor(ctx, s.cfg.Store, member)
	role, reached := actor.RoleIn(p.Workspace)
	if err != nil || ctx.Err() != nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "Unavailable"}
	}
	if !reached || role != domain.RoleAdmin && role != domain.RoleCollaborator {
		return nil, denied
	}
	out, err := call(ctx, peer.Device{Member: member, ID: id.device}, p)
	if err != nil || ctx.Err() != nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "Unavailable"}
	}
	return out, nil
}
