package coord

import (
	"context"
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// SizeReader reads a session's size, the sizes its server has and the
// limits the session ran into. A refusal is a *protocol.Error whose message
// says why.
type SizeReader interface {
	RunSize(ctx context.Context, run domain.RunID) (protocol.RunSizeResult, error)
}

// Size answers run.size for run's own session.
func (s *Service) Size(ctx context.Context, run domain.RunID) (protocol.RunSizeResult, *protocol.Error) {
	const method = protocol.MethodRunSize
	if !s.enterRun(run) {
		return protocol.RunSizeResult{}, runClosing(method)
	}
	defer s.leaveRun(run)
	if s.cfg.Sizes == nil {
		return protocol.RunSizeResult{}, &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "method not found: " + method}
	}
	size, err := s.cfg.Sizes.RunSize(ctx, run)
	if err != nil {
		var refused *protocol.Error
		if errors.As(err, &refused) {
			return protocol.RunSizeResult{}, &protocol.Error{Code: refused.Code, Message: method + ": " + refused.Message}
		}
		return protocol.RunSizeResult{}, internalError(method, err)
	}
	return size, nil
}
