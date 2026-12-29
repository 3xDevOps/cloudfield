package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

// acpOptionTimeout bounds a config option change, which waits for the
// agent's answer while the run's admission lock is held.
const acpOptionTimeout = 15 * time.Second

func init() {
	registerGuarded(protocol.MethodRunInputAnswer, permissions.Steer, runTarget, (*Server).runInputAnswer)
	registerGuarded(protocol.MethodRunACPCancel, permissions.Steer, runTarget, (*Server).runACPCancel)
	registerGuarded(protocol.MethodRunACPSetOption, permissions.Steer, runTarget, (*Server).runACPSetOption)
	registerGuarded(protocol.MethodRunACPHistory, permissions.View, runTarget, (*Server).runACPHistory)
	registerGuarded(protocol.MethodRunACPItem, permissions.View, runTarget, (*Server).runACPItem)
}

func (s *Server) runInputAnswer(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunInputAnswerParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.RequestID == "" || p.OptionID == "" {
		return nil, invalidParams("request_id and option_id are required")
	}
	run, perr := s.acpRun(ctx, p.RunID)
	if perr != nil {
		return nil, perr
	}
	if perr = s.transcriptRefusal(ctx, member, run); perr != nil {
		return nil, perr
	}
	// A wake ends the caller's stream of a session with no agent attached,
	// and its lease is not connected again until the caller resubscribes.
	asleep := s.cfg.Control != nil && s.cfg.Runs.Sleep(run).AsleepSince != nil &&
		s.cfg.Control.ValidateMember(string(run), member, p.ControlSessionID, p.ControlGeneration) == nil
	// Outside control admission, which a sleep's surface revocation waits for.
	if err := s.cfg.Runs.SettleSleep(ctx, run); err != nil {
		return nil, rpcError(err)
	}
	always, perr := s.checkAlways(ctx, member, run, protocol.MethodRunInputAnswer, p.RequestID, p.OptionID, p.Always, p.Client)
	if perr != nil {
		return nil, perr
	}
	acted := false
	admit := func() error {
		return s.admitLease(ctx, member, run, p.ACPLease, func() error {
			acted = true
			if err := s.admitAlways(ctx, member, run, protocol.MethodRunInputAnswer, always); err != nil {
				return err
			}
			if err := s.cfg.Runs.ACPAnswer(run, p.RequestID, p.OptionID, p.Values); err != nil {
				if errors.Is(err, acphost.ErrAlreadyAnswered) {
					s.revealAnswered(ctx, run, p.RequestID)
				}
				return err
			}
			s.revealRequest(ctx, member, run, p.RequestID, p.OptionID, always != nil)
			return s.applyAlways(ctx, member, run, always)
		})
	}
	err := admit()
	if asleep && !acted && errors.Is(err, control.ErrStale) && s.leaseBack(ctx, run, p.ACPLease) {
		err = admit()
	}
	return struct{}{}, acpError(err)
}

// leaseBack waits for the holder of lease, whose stream ended, to connect
// again before the lease's reconnect deadline, and reports false once the
// lease is released, replaced or expired.
func (s *Server) leaseBack(ctx context.Context, run domain.RunID, lease protocol.ACPLease) bool {
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	var deadline time.Time
	for {
		current, ok := s.cfg.Control.Status(string(run))
		if !ok || current.SessionID != lease.ControlSessionID || current.Generation != lease.ControlGeneration {
			return false
		}
		if current.Connected {
			return true
		}
		if deadline.IsZero() {
			deadline = current.ExpiresAt
		}
		if !current.ExpiresAt.Equal(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-tick.C:
		}
	}
}

func (s *Server) runACPCancel(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunACPCancelParams](raw)
	if perr != nil {
		return nil, perr
	}
	run, perr := s.acpRun(ctx, p.RunID)
	if perr != nil {
		return nil, perr
	}
	if err := s.cfg.Runs.SettleSleep(ctx, run); err != nil {
		return nil, rpcError(err)
	}
	return struct{}{}, s.admitACP(ctx, member, run, p.ACPLease, func() error {
		return s.cfg.Runs.ACPCancel(ctx, run)
	})
}

func (s *Server) runACPSetOption(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunACPSetOptionParams](raw)
	if perr != nil {
		return nil, perr
	}
	var value any
	if err := json.Unmarshal(p.Value, &value); err != nil || p.OptionID == "" {
		return nil, invalidParams("option_id and value are required")
	}
	switch value.(type) {
	case string, bool:
	default:
		return nil, invalidParams("value must be a string or a boolean")
	}
	run, perr := s.acpRun(ctx, p.RunID)
	if perr != nil {
		return nil, perr
	}
	if perr = s.needSandbox(run, member, protocol.MethodRunACPSetOption); perr != nil {
		return nil, perr
	}
	// A model choice wakes the session, outside control admission.
	if err := s.cfg.Runs.WakeRun(ctx, run, member); err != nil {
		return nil, rpcError(err)
	}
	return struct{}{}, s.admitACP(ctx, member, run, p.ACPLease, func() error {
		optionCtx, cancel := context.WithTimeout(ctx, acpOptionTimeout)
		defer cancel()
		return s.cfg.Runs.ACPSetOption(optionCtx, run, p.OptionID, value)
	})
}

func (s *Server) runACPHistory(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunACPHistoryParams](raw)
	if perr != nil {
		return nil, perr
	}
	if p.Limit <= 0 || p.Limit > protocol.ACPHistoryMaxLimit {
		p.Limit = protocol.ACPHistoryMaxLimit
	}
	run, err := s.cfg.Store.GetRun(ctx, domain.RunID(p.RunID))
	if err != nil {
		return nil, rpcError(err)
	}
	if perr = s.transcriptRefusal(ctx, member, run.ID); perr != nil {
		return nil, perr
	}
	page, err := s.cfg.Runs.ACPHistory(run.ID, p.BeforeSeq, p.Limit)
	if err != nil {
		return nil, acpError(err)
	}
	// A session whose agent no longer runs over ACP, as one resumed from
	// Background, still has the conversation it recorded over it.
	if !run.ACP && p.BeforeSeq <= 0 && len(page.Items) == 0 {
		return nil, notOverACP(p.RunID)
	}
	frames := make([]protocol.ACPFrame, len(page.Items))
	for i, it := range page.Items {
		b, truncated, err := it.Wire(protocol.ACPWireItemBytes)
		if err != nil {
			return nil, rpcError(err)
		}
		frames[i] = protocol.ACPFrame{Seq: it.Seq, Item: b, Truncated: truncated}
	}
	return protocol.RunACPHistoryResult{Frames: frames, OldestSeq: page.OldestSeq, TruncatedBefore: page.TruncatedBefore}, nil
}

func (s *Server) runACPItem(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunACPItemParams](raw)
	if perr != nil {
		return nil, perr
	}
	run, err := s.cfg.Store.GetRun(ctx, domain.RunID(p.RunID))
	if err != nil {
		return nil, rpcError(err)
	}
	if perr = s.transcriptRefusal(ctx, member, run.ID); perr != nil {
		return nil, perr
	}
	it, err := s.cfg.Runs.ACPItem(run.ID, p.Seq)
	if err != nil {
		return nil, acpError(err)
	}
	b, err := json.Marshal(it)
	if err != nil {
		return nil, rpcError(err)
	}
	return protocol.RunACPItemResult{Item: b}, nil
}

func (s *Server) acpRun(ctx context.Context, id string) (domain.RunID, *protocol.Error) {
	run, err := s.cfg.Store.GetRun(ctx, domain.RunID(id))
	if err != nil {
		return "", rpcError(err)
	}
	if !run.ACP {
		return "", notOverACP(id)
	}
	return run.ID, nil
}

func notOverACP(id string) *protocol.Error {
	return invalidParams(fmt.Sprintf("session %s does not run its agent over ACP", id))
}

// admitACP runs act for the holder of the run's control lease, with Steer
// rechecked under the same admission lock a takeover takes.
func (s *Server) admitACP(ctx context.Context, member domain.MemberID, run domain.RunID, lease protocol.ACPLease, act func() error) *protocol.Error {
	return acpError(s.admitLease(ctx, member, run, lease, act))
}

func (s *Server) admitLease(ctx context.Context, member domain.MemberID, run domain.RunID, lease protocol.ACPLease, act func() error) error {
	admitted := func() error {
		if err := checkSteer(ctx, s.cfg.Store, member, run); err != nil {
			return err
		}
		return act()
	}
	if s.cfg.Control == nil {
		return admitted()
	}
	if lease.ControlSessionID == "" || lease.ControlGeneration == 0 {
		return invalidParams("control_session_id and control_generation are required: take the session's control first")
	}
	return s.cfg.Control.AdmitMember(string(run), member, lease.ControlSessionID, lease.ControlGeneration, admitted)
}

func acpError(err error) *protocol.Error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, acphost.ErrAlreadyAnswered):
		data, _ := json.Marshal(map[string]string{"reason": protocol.ErrorReasonAlreadyAnswered})
		return &protocol.Error{Code: protocol.CodeConflict, Message: err.Error(), Data: data}
	case errors.Is(err, acphost.ErrHistoryExpired):
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: "earlier agent conversation history has expired"}
	case errors.Is(err, acphost.ErrUnknownRequest), errors.Is(err, scheduler.ErrACPItemNotFound):
		return &protocol.Error{Code: protocol.CodeNotFound, Message: err.Error()}
	case errors.Is(err, acphost.ErrUnknownOption), errors.Is(err, scheduler.ErrNoSuchOption):
		return invalidParams(err.Error())
	case errors.Is(err, scheduler.ErrACPNotRunning), errors.Is(err, scheduler.ErrAppServerUnavailable), errors.Is(err, acphost.ErrClosed):
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: err.Error()}
	case errors.Is(err, control.ErrStale), errors.Is(err, control.ErrOccupied), errors.Is(err, control.ErrInvalidSession):
		code, message := attachControlError(err)
		return &protocol.Error{Code: code, Message: message}
	}
	return rpcError(err)
}
