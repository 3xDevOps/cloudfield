package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func init() {
	registerGuarded(carry.MethodLift, permissions.Steer, runTarget, (*Server).carryLift)
	registerGuarded(carry.MethodLiftUndo, permissions.Steer, runTarget, (*Server).carryLiftUndo)
}

var errCarryUnavailable = &protocol.Error{Code: protocol.CodeUnavailable, Message: "carried sessions are not available on this server"}

// carryCaller is who calls: a person unless the call is the Assistant's or
// a connector's.
func carryCaller(ctx context.Context, member domain.MemberID) carry.Caller {
	id, _ := ctx.Value(connIdentityKey{}).(connIdentity)
	return carry.Caller{Member: member, Device: id.device, Person: !fromAssistant(ctx) && id.connector == ""}
}

// carryViewer is who reads a carried session's text on this call: the
// person carryCaller names, else member's agent.
func carryViewer(ctx context.Context, member domain.MemberID) carry.Viewer {
	if carryCaller(ctx, member).Person {
		return carry.Person(member)
	}
	return carry.Viewer{Member: member}
}

// carrySearcher is the member whose agent searches on this call, "" for a
// person (store.RunFilter.Searcher).
func carrySearcher(ctx context.Context, member domain.MemberID) domain.MemberID {
	if carryCaller(ctx, member).Person {
		return ""
	}
	return member
}

func (s *Server) carryLift(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	return s.carryLiftCall(ctx, member, raw, s.cfg.Carry.Lift)
}

func (s *Server) carryLiftUndo(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	return s.carryLiftCall(ctx, member, raw, s.cfg.Carry.Undo)
}

func (s *Server) carryLiftCall(ctx context.Context, member domain.MemberID, raw json.RawMessage,
	call func(context.Context, domain.RunID, carry.Caller, *int) error) (any, *protocol.Error) {
	if s.cfg.Carry == nil {
		return nil, errCarryUnavailable
	}
	p, perr := decodeParams[protocol.CarryLiftParams](raw)
	if perr != nil {
		return nil, perr
	}
	run := domain.RunID(p.RunID)
	err := call(ctx, run, carryCaller(ctx, member), p.ExpectedVersion)
	if trees, ok := s.cfg.Store.(carriedTrees); ok && errors.Is(err, store.ErrCarryChanged) {
		return nil, carryConflict(ctx, trees, member, run, s.carryRoot(ctx, run))
	}
	if err != nil {
		return nil, carryError(err)
	}
	return struct{}{}, nil
}

// carryRoot is the root of run's tree, run itself when it cannot be read.
func (s *Server) carryRoot(ctx context.Context, run domain.RunID) domain.RunID {
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return run
	}
	return treeRoot(r)
}

// transcriptRefusal refuses run's transcripts and live streams to an agent
// of member's that reads the line in their place, with the line as its
// message; a person is never refused.
func (s *Server) transcriptRefusal(ctx context.Context, member domain.MemberID, run domain.RunID) *protocol.Error {
	if line := s.cfg.Carry.Reads(carryViewer(ctx, member)).Line(ctx, run); line != "" {
		return &protocol.Error{Code: protocol.CodeDenied, Message: line}
	}
	return nil
}

// decideCarry answers a carried session's request with option.
func (s *Server) decideCarry(ctx context.Context, member domain.MemberID, run domain.RunID, request, option string) *protocol.Error {
	if s.cfg.Carry == nil {
		return errCarryUnavailable
	}
	if option != domain.SudoAllow && option != domain.SudoDeny {
		return invalidParams(fmt.Sprintf("a carried session's request is answered %s or %s, not %q", domain.SudoAllow, domain.SudoDeny, option))
	}
	if _, err := s.cfg.Carry.Decide(ctx, run, request, option == domain.SudoAllow, carryCaller(ctx, member)); err != nil {
		return carryError(err)
	}
	return nil
}

func carryError(err error) *protocol.Error {
	var refusal *carry.RefusedError
	switch {
	case errors.As(err, &refusal) && errors.Is(err, carry.ErrNotWaiting):
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: refusal.Message}
	case errors.As(err, &refusal):
		return &protocol.Error{Code: protocol.CodeDenied, Message: refusal.Message}
	case errors.Is(err, store.ErrNotFound):
		return &protocol.Error{Code: protocol.CodeNotFound, Message: err.Error()}
	}
	return rpcError(err)
}
