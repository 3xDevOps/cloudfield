package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// SlackService is the seam for the server's Slack bot. Satisfied by
// *slack.Service.
type SlackService interface {
	Status(ctx context.Context, member domain.MemberID) (protocol.SlackStatusResult, error)
	// Code mints a link code for grant, replacing any of its member's
	// not yet spent.
	Code(grant ConnectorGrant) (protocol.SlackLinkResult, error)
	// Unlink removes member's link and returns it, or returns
	// store.ErrNotFound.
	Unlink(ctx context.Context, member domain.MemberID) (protocol.SlackLink, error)
	// Farewell posts text to member's linked Slack user, only to a link
	// made from device when it is set; linked reports whether there was
	// such a link.
	Farewell(ctx context.Context, member domain.MemberID, device domain.DeviceID, text string) (linked bool, err error)
}

// slackFarewell is the last message a Slack link gets, saying why it ends
// and from where.
func (s *Server) slackFarewell(ctx context.Context, why string) string {
	return fmt.Sprintf("Slack is no longer linked to Cloudfield: %s, at %s from %s. Notices of sign-in exports and imports no longer arrive here.",
		why, time.Now().UTC().Format("2006-01-02 15:04 UTC"), s.callerText(ctx))
}

func init() {
	registerMethod(protocol.MethodSlackStatus, (*Server).slackStatus)
	registerMethod(protocol.MethodSlackLink, (*Server).slackLink)
	registerMethod(protocol.MethodSlackUnlink, (*Server).slackUnlink)
}

func (s *Server) slack(method string) (SlackService, *protocol.Error) {
	if s.cfg.Services.Slack == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: method +
			": Slack is not set up on this server; an admin sets it up with: sudo cloudfield-server slack setup (docs/slack.md)"}
	}
	return s.cfg.Services.Slack, nil
}

func (s *Server) slackStatus(ctx context.Context, member domain.MemberID, _ json.RawMessage) (any, *protocol.Error) {
	if s.cfg.Services.Slack == nil {
		return protocol.SlackStatusResult{}, nil
	}
	out, err := s.cfg.Services.Slack.Status(ctx, member)
	if err != nil {
		return nil, rpcError(err)
	}
	return out, nil
}

func (s *Server) slackLink(ctx context.Context, member domain.MemberID, _ json.RawMessage) (any, *protocol.Error) {
	const method = protocol.MethodSlackLink
	if perr := refuseEdgeSignIn(ctx, method); perr != nil {
		return nil, perr
	}
	if perr := s.requireApprovedCaller(ctx, method, false); perr != nil {
		return nil, perr
	}
	svc, perr := s.slack(method)
	if perr != nil {
		return nil, perr
	}
	id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	out, err := svc.Code(ConnectorGrant{Member: member, Device: id.device})
	if err != nil {
		return nil, rpcError(err)
	}
	slog.Info("sshd: slack link code minted", "member", member, "device", id.device)
	return out, nil
}

func (s *Server) slackUnlink(ctx context.Context, member domain.MemberID, _ json.RawMessage) (any, *protocol.Error) {
	const method = protocol.MethodSlackUnlink
	svc, perr := s.slack(method)
	if perr != nil {
		return nil, perr
	}
	// The last message goes before the link ends; one that cannot be sent
	// does not keep the link.
	linked, sendErr := svc.Farewell(ctx, member, "", s.slackFarewell(ctx, "you unlinked it"))
	link, err := svc.Unlink(ctx, member)
	if errors.Is(err, store.ErrNotFound) {
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf(
			"%s: you have no Slack account linked; cloudfield slack link links one", method)}
	}
	if err != nil {
		return nil, rpcError(err)
	}
	noteChange(ctx)
	slog.Info("sshd: slack unlinked", "member", member, "slack_user", link.UserID)
	out := protocol.SlackUnlinkResult{Link: link}
	if linked && sendErr != nil {
		out.LastMessageError = sendErr.Error()
	}
	return out, nil
}
