package sshd

import (
	"context"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// SizeRequests records a member's answer to a request to allow a session's
// size change. *scheduler.Scheduler implements it.
type SizeRequests interface {
	AnswerSizeRequest(ctx context.Context, run domain.RunID, request string, member domain.MemberID, allow bool) error
}

// decideSize answers a request to allow a session's size change with
// option. Only a person answers, and only the member it asks.
func (s *Server) decideSize(ctx context.Context, member domain.MemberID, run domain.RunID, request, option string) *protocol.Error {
	if s.cfg.Sizes == nil {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: "this server does not change a session's size"}
	}
	if option != domain.SudoAllow && option != domain.SudoDeny {
		return invalidParams(fmt.Sprintf("a request to change a session's size is answered %s or %s, not %q", domain.SudoAllow, domain.SudoDeny, option))
	}
	if !carryCaller(ctx, member).Person {
		return &protocol.Error{Code: protocol.CodeDenied, Message: protocol.MethodRunInputRespond + ": a person answers this in Cloudfield, not a connector or the Assistant"}
	}
	if err := s.cfg.Sizes.AnswerSizeRequest(ctx, run, request, member, option == domain.SudoAllow); err != nil {
		return rpcError(err)
	}
	return nil
}
