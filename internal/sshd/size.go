package sshd

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// SizeRequests takes a member's ask to change a session's size and records
// a member's answer to a request to allow one. *scheduler.Scheduler
// implements it.
type SizeRequests interface {
	SetRunSize(ctx context.Context, run domain.RunID, asker domain.MemberID, size, reason string) (protocol.RunSizeSetResult, error)
	AnswerSizeRequest(ctx context.Context, run domain.RunID, request string, member domain.MemberID, allow bool) error
}

func init() {
	registerGuarded(protocol.MethodRunSizeRequest, permissions.Steer, runTarget, (*Server).runSizeRequest)
}

// Asking for a size never counts as consent to restart.
func (s *Server) runSizeRequest(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	if s.cfg.Sizes == nil {
		return nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: protocol.MethodRunSizeRequest + ": " + protocol.SessionSizesOff}
	}
	var p protocol.RunSizeRequestParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, invalidParams("invalid params: " + err.Error())
	}
	if !carryCaller(ctx, member).Person {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: protocol.MethodRunSizeRequest + ": a person asks this in Cloudfield, not a connector or the Assistant"}
	}
	if refusal := s.transcriptRefusal(ctx, member, domain.RunID(p.RunID)); refusal != nil {
		return nil, refusal
	}
	out, err := s.cfg.Sizes.SetRunSize(ctx, domain.RunID(p.RunID), member, p.Size, p.Reason)
	if err != nil {
		return nil, rpcError(err)
	}
	return out, nil
}

// decideSize answers a request to allow a session's size change with
// option. Only a person answers, and only the member it asks.
func (s *Server) decideSize(ctx context.Context, member domain.MemberID, run domain.RunID, request, option string) *protocol.Error {
	if s.cfg.Sizes == nil {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: protocol.SessionSizesOff}
	}
	if option != domain.SudoAllow && option != domain.SudoDeny {
		return invalidParams(fmt.Sprintf("a request to change a session's size is answered %s or %s, not %q", domain.SudoAllow, domain.SudoDeny, option))
	}
	if !carryCaller(ctx, member).Person {
		return &protocol.Error{Code: protocol.CodeDenied, Message: protocol.MethodRunInputRespond + ": a person answers this in Cloudfield, not a connector or the Assistant"}
	}
	if refusal := s.transcriptRefusal(ctx, member, run); refusal != nil {
		return refusal
	}
	if err := s.cfg.Sizes.AnswerSizeRequest(ctx, run, request, member, option == domain.SudoAllow); err != nil {
		return rpcError(err)
	}
	return nil
}
