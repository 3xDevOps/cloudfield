package sshd

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func init() {
	registerGuarded(protocol.MethodRunAdopt, permissions.View, runTarget, (*Server).runAdopt)
}

// runAdopt brings a session its owner received by handoff under their
// grants. Only the owner may, in person: a delegate adopting would widen
// its own reach. connectorMethodScopes leaves it out, so no connector
// reaches this.
func (s *Server) runAdopt(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	const method = protocol.MethodRunAdopt
	if fromAssistant(ctx) {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: method + ": only the session's owner adopts it, in person; the assistant cannot"}
	}
	p, perr := decodeParams[protocol.RunIDParams](params)
	if perr != nil {
		return nil, perr
	}
	if p.RunID == "" {
		return nil, invalidParams("run_id is required")
	}
	id := domain.RunID(p.RunID)
	s.authorizationMu.Lock()
	defer s.authorizationMu.Unlock()
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return nil, rpcError(err)
	}
	notOwner := &protocol.Error{Code: protocol.CodeDenied, Message: method + ": session " + p.RunID + " is not yours; only its owner can adopt it"}
	if run.MemberID != member {
		return nil, notOwner
	}
	if err = s.cfg.Store.AdoptRun(ctx, id, member); errors.Is(err, store.ErrNotFound) {
		return nil, notOwner
	} else if err != nil {
		return nil, rpcError(err)
	}
	noteChange(ctx)
	return struct{}{}, nil
}
