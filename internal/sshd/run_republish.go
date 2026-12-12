package sshd

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func init() {
	registerGuarded(protocol.MethodRunRepublish, permissions.Kill, runTarget, (*Server).runRepublish)
	registerGuarded(protocol.MethodRunDiscard, permissions.Kill, runTarget, (*Server).runDiscard)
}

// runRepublish publishes the unpublished branches of a session with no
// sandbox again now. Whoever may close the session may, in person:
// connectorMethodScopes and the assistant's tools leave it out, and the run
// socket does not serve it.
func (s *Server) runRepublish(ctx context.Context, _ domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	const method = protocol.MethodRunRepublish
	if fromAssistant(ctx) {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: method + ": a person publishes a session's branches again, in person; the assistant cannot"}
	}
	run, perr := s.keptRun(ctx, method, params)
	if perr != nil {
		return nil, perr
	}
	refusals, err := s.cfg.Runs.RetryPublish(ctx, run)
	noteChange(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	if refusals == nil {
		refusals = []protocol.PublishRefusal{}
	}
	return protocol.RunRepublishResult{PublishRefusals: refusals}, nil
}

// runDiscard deletes the checkouts Cloudfield keeps for a session with no
// sandbox, and the work only they hold. Whoever may close the session may;
// the assistant only once the member approves its card, and no connector.
func (s *Server) runDiscard(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	run, perr := s.keptRun(ctx, protocol.MethodRunDiscard, params)
	if perr != nil {
		return nil, perr
	}
	if err := s.cfg.Runs.DiscardKept(ctx, run.ID, member); err != nil {
		return nil, rpcError(err)
	}
	return struct{}{}, nil
}

// keptRun is the session params names, refused when it is on another
// machine, whose checkouts this server does not hold.
func (s *Server) keptRun(ctx context.Context, method string, params json.RawMessage) (*domain.Run, *protocol.Error) {
	id, perr := runIDParams(params)
	if perr != nil {
		return nil, perr
	}
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return nil, rpcError(err)
	}
	if run.Machine != "" {
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("%s: session %s is on machine %q, and this server keeps no checkout of a session on another machine", method, id, run.Machine)}
	}
	return run, nil
}
