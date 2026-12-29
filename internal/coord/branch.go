package coord

import (
	"context"
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// BranchNamer renames a session's branch and returns its new name. A
// refusal is a *protocol.Error whose message says why.
type BranchNamer interface {
	NameBranch(ctx context.Context, run domain.RunID, name string, source domain.BranchSource) (string, error)
}

// NameBranch answers run.branch.name: run's agent names run's branch.
func (s *Service) NameBranch(ctx context.Context, run domain.RunID, p protocol.RunBranchNameParams) (protocol.RunBranchNameResult, *protocol.Error) {
	const method = protocol.MethodRunBranchName
	if !s.enterRun(run) {
		return protocol.RunBranchNameResult{}, runClosing(method)
	}
	defer s.leaveRun(run)
	if s.cfg.Branches == nil {
		return protocol.RunBranchNameResult{}, &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "method not found: " + method}
	}
	branch, err := s.cfg.Branches.NameBranch(ctx, run, p.Name, domain.BranchByAgent)
	if err != nil {
		var refused *protocol.Error
		if errors.As(err, &refused) {
			return protocol.RunBranchNameResult{}, &protocol.Error{Code: refused.Code, Message: method + ": " + refused.Message}
		}
		return protocol.RunBranchNameResult{}, internalError(method, err)
	}
	return protocol.RunBranchNameResult{Branch: branch}, nil
}
