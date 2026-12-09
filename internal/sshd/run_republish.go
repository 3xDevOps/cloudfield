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
}

// runRepublish publishes an ended session's unpublished branches again now.
// Whoever may close the session may, in person: connectorMethodScopes and
// the assistant's tools leave it out, and the run socket does not serve it.
func (s *Server) runRepublish(ctx context.Context, _ domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	const method = protocol.MethodRunRepublish
	if fromAssistant(ctx) {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: method + ": a person publishes a session's branches again, in person; the assistant cannot"}
	}
	id, perr := runIDParams(params)
	if perr != nil {
		return nil, perr
	}
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return nil, rpcError(err)
	}
	if run.Machine != "" {
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("%s: session %s is on machine %q, and this server cannot publish a session on another machine", method, id, run.Machine)}
	}
	if !run.Status.Terminal() {
		return nil, &protocol.Error{Code: protocol.CodeInvalidState, Message: fmt.Sprintf("%s: session %s is %s; Cloudfield publishes its branch as it ends", method, id, run.Status)}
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
