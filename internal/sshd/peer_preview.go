package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memstore"
	"github.com/3xDevOps/cloudfield/internal/peer"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// PeerPreviewFunc returns the whole quote eligible for release, or nil for no quote.
type PeerPreviewFunc func(context.Context, peer.Device, domain.WorkspaceID, string, int) (*protocol.PeerPreviewQuote, error)

func peerPreview(service func(*Server) PeerPreviewFunc) methodHandler {
	return func(s *Server, ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
		preview := service(s)
		if !s.cfg.AssistantMemory || preview == nil {
			return nil, &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "method not found: " + protocol.MethodAssistantMemoryPeerPreview}
		}
		id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
		if id.connector != "" || id.connectorClient != "" || domain.ViaFrom(ctx) != "" {
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: memstore.ErrConnector.Error()}
		}
		if _, ok := s.PersonPresent(ctx); !ok || id.device == "" || id.member != member {
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: memstore.ErrNoDevice.Error()}
		}
		p, ok := protocol.DecodePeerPreview(raw)
		if !ok {
			return nil, invalidParams("expected workspace_id, id and a positive expected_version")
		}
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		ws := domain.WorkspaceID(p.WorkspaceID)
		actor, err := resolveActor(ctx, s.cfg.Store, member)
		if err != nil {
			return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "Unavailable"}
		}
		if role, ok := actor.RoleIn(ws); !ok || role != domain.RoleAdmin && role != domain.RoleCollaborator {
			return protocol.PeerPreviewResult{}, nil
		}
		q, err := preview(ctx, peer.Device{Member: member, ID: id.device}, ws, p.ID, p.ExpectedVersion)
		if errors.Is(err, peer.ErrUnavailable) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			return protocol.PeerPreviewResult{}, nil
		}
		if err != nil {
			return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: "Unavailable"}
		}
		if q == nil || q.ID != p.ID || q.Version != p.ExpectedVersion {
			return protocol.PeerPreviewResult{}, nil
		}
		return protocol.PeerPreviewResult{Quote: q}, nil
	}
}

func (s *Server) peerDevice(ctx context.Context, member domain.MemberID) bool {
	id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	if _, ok := s.PersonPresent(ctx); !ok || id.member != member || id.device == "" || id.connectorClient != "" {
		return false
	}
	ids, err := s.identityStore()
	if err != nil {
		return false
	}
	dev, err := ids.GetDevice(ctx, id.device)
	return err == nil && dev.Member == member && dev.Status == domain.DeviceApproved && (!id.direct || !leaseRunOut(dev))
}
