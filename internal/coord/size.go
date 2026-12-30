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
	// SetRunSize asks, for run's agent, to restart run's sandbox at size.
	SetRunSize(ctx context.Context, run domain.RunID, asker domain.MemberID, size, reason string) (protocol.RunSizeSetResult, error)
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

// SetSize answers run.size.set for run's own session, asked by its agent.
func (s *Service) SetSize(ctx context.Context, run domain.RunID, p protocol.RunSizeSetParams) (protocol.RunSizeSetResult, *protocol.Error) {
	const method = protocol.MethodRunSizeSet
	if !s.enterRun(run) {
		return protocol.RunSizeSetResult{}, runClosing(method)
	}
	defer s.leaveRun(run)
	if s.cfg.Sizes == nil {
		return protocol.RunSizeSetResult{}, &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "method not found: " + method}
	}
	out, err := s.cfg.Sizes.SetRunSize(ctx, run, "", p.Size, p.Reason)
	if err != nil {
		var refused *protocol.Error
		if errors.As(err, &refused) {
			return protocol.RunSizeSetResult{}, &protocol.Error{Code: refused.Code, Message: method + ": " + refused.Message}
		}
		return protocol.RunSizeSetResult{}, internalError(method, err)
	}
	return out, nil
}
