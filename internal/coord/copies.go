package coord

import (
	"context"
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// Copies serves a session's working copies: clones of its checkout on the
// checkout's own disk. A refusal is a *protocol.Error whose message says
// why.
type Copies interface {
	// CanCopy reports whether run's live sandbox can make copies.
	CanCopy(ctx context.Context, run domain.RunID) bool
	AddCopy(ctx context.Context, run domain.RunID, p protocol.RunCopyAddParams) (protocol.RunCopy, error)
	ListCopies(ctx context.Context, run domain.RunID) (protocol.RunCopyListResult, error)
	RemoveCopy(ctx context.Context, run domain.RunID, p protocol.RunCopyRemoveParams) (protocol.RunCopyRemoveResult, error)
}

// copyCall answers method, one of run.copy.*, for run's own session.
func copyCall[T any](s *Service, run domain.RunID, method string, call func(Copies) (T, error)) (T, *protocol.Error) {
	var none T
	if !s.enterRun(run) {
		return none, runClosing(method)
	}
	defer s.leaveRun(run)
	if s.cfg.Copies == nil {
		return none, &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "method not found: " + method}
	}
	result, err := call(s.cfg.Copies)
	if err != nil {
		var refused *protocol.Error
		if errors.As(err, &refused) {
			return none, &protocol.Error{Code: refused.Code, Message: method + ": " + refused.Message}
		}
		return none, internalError(method, err)
	}
	return result, nil
}
