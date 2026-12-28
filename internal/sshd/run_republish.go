package sshd

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func init() {
	registerGuarded(protocol.MethodRunRepublish, permissions.Kill, runTarget, (*Server).runRepublish)
	registerGuarded(protocol.MethodRunDiscard, permissions.Kill, runTarget, (*Server).runDiscard)
}

// runRepublish publishes the unpublished branches of a session with no
// sandbox again now. Whoever may close the session may, or their Assistant
// as the call of a card they approved: connectorMethodScopes leaves it
// out, and the run socket does not serve it.
func (s *Server) runRepublish(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	const method = protocol.MethodRunRepublish
	if perr := s.cardCall(ctx, member, method, params); perr != nil {
		return nil, perr
	}
	run, perr := s.keptRun(ctx, method, params)
	if perr != nil {
		return nil, perr
	}
	refusals, err := s.retryPublish(ctx, run, params)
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
