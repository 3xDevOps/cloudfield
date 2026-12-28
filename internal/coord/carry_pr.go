package coord

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// CarryPR answers a confined session's carry.pr methods on the server, with
// its home member's GitHub login. The run is always the socket's.
type CarryPR interface {
	SessionPR(ctx context.Context, run domain.Run, method string, params json.RawMessage) (any, error)
}

func isCarryMethod(method string) bool { return slices.Contains(protocol.CarryPRMethods, method) }

func (s *Service) handleCarry(ctx context.Context, run domain.RunID, method string, params json.RawMessage) (any, *protocol.Error) {
	if s.cfg.Carry == nil {
		return nil, &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "method not found: " + method}
	}
	if !s.enterRun(run) {
		return nil, runClosing(method)
	}
	defer s.leaveRun(run)
	self, rpcErr := s.resolveRun(ctx, method, run)
	if rpcErr != nil {
		return nil, rpcErr
	}
	result, err := s.cfg.Carry.SessionPR(ctx, *self, method, params)
	return result, rpcError(method, err)
}
