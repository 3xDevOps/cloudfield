package sshd

import (
	"context"
	"encoding/json"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func init() {
	registerGuarded(protocol.MethodRunStartElsewhere, permissions.Steer, runTarget, (*Server).runStartElsewhere)
}

// runStartElsewhere starts a session whose machine was removed again on this
// server, from its last save: a resume with every check of one, which first
// makes it this server's.
func (s *Server) runStartElsewhere(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunStartElsewhereParams](params)
	if perr != nil {
		return nil, perr
	}
	resume, err := json.Marshal(protocol.RunResumeParams{RunID: p.RunID})
	if err != nil {
		return nil, rpcError(err)
	}
	res, perr := s.resume(ctx, member, resume, protocol.MethodRunStartElsewhere)
	// The session can have moved here also where its start is refused.
	noteChange(ctx)
	return res, perr
}
