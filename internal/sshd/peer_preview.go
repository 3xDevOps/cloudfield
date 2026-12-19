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
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		ctx, release, ok := s.peerDeviceContext(ctx, member)
		if !ok {
			return nil, &protocol.Error{Code: protocol.CodeDenied, Message: memstore.ErrNoDevice.Error()}
		}
		defer release()
		p, ok := protocol.DecodePeerPreview(raw)
		if !ok {
			return nil, invalidParams("expected workspace_id, id and a positive expected_version")
		}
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
		if q == nil || q.ID != p.ID || q.Version != p.ExpectedVersion || !s.peerDevice(ctx, member) || ctx.Err() != nil {
			return protocol.PeerPreviewResult{}, nil
		}
		return protocol.PeerPreviewResult{Quote: q}, nil
	}
}

func (s *Server) peerDevice(ctx context.Context, member domain.MemberID) bool {
	_, ok := s.peerDeviceLease(ctx, member)
	return ok
}

func (s *Server) peerDeviceContext(ctx context.Context, member domain.MemberID) (context.Context, context.CancelFunc, bool) {
	until, ok := s.peerDeviceLease(ctx, member)
	if until.IsZero() {
		return ctx, func() {}, ok
	}
	ctx, cancel := context.WithDeadline(ctx, until)
	return ctx, cancel, true
}

func (s *Server) peerDeviceLease(ctx context.Context, member domain.MemberID) (time.Time, bool) {
	id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	if _, ok := s.PersonPresent(ctx); !ok || id.member != member || id.device == "" || id.connectorClient != "" {
		return time.Time{}, false
	}
	ids, err := s.identityStore()
	if err != nil {
		return time.Time{}, false
	}
	dev, err := ids.GetDevice(ctx, id.device)
	if err != nil || dev.Member != member || dev.Status != domain.DeviceApproved || id.direct && leaseRunOut(dev) {
		return time.Time{}, false
	}
	if !id.direct {
		return time.Time{}, true
	}
	// leaseRunOut admits the instant exactly deviceLease after sign-in.
	return dev.SignedInAt.Add(deviceLease + time.Nanosecond), true
}
