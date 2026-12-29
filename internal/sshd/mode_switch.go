package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

func init() {
	registerGuarded(protocol.MethodRunModeSwitch, permissions.Steer, runTarget, (*Server).runModeSwitch)
	registerGuarded(protocol.MethodRunHarnessSwitch, permissions.Steer, runTarget, (*Server).runHarnessSwitch)
}

func (s *Server) runModeSwitch(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunModeSwitchParams](raw)
	if perr != nil {
		return nil, perr
	}
	if perr = assistantLease(ctx, protocol.MethodRunModeSwitch, p.ACPLease); perr != nil {
		return nil, perr
	}
	mode := domain.LaunchMode(p.Mode)
	if mode != domain.LaunchTUI && mode != domain.LaunchACP {
		return nil, invalidParams(`mode must be "tui" (Standard) or "acp" (Enhanced)`)
	}
	run := domain.RunID(p.RunID)
	err := s.cfg.Runs.SwitchMode(ctx, run, member, mode, func(begin func() error) error {
		return s.admitControl(ctx, member, run, p.ACPLease, begin)
	})
	return s.switchResult(ctx, member, run, err)
}

func (s *Server) runHarnessSwitch(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	if fromAssistant(ctx) {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: "switch agents from the session menu"}
	}
	p, perr := decodeParams[protocol.RunHarnessSwitchParams](raw)
	if perr != nil {
		return nil, perr
	}
	target := strings.TrimSpace(p.Harness)
	if target == "" {
		return nil, invalidParams("harness is required")
	}
	id := domain.RunID(p.RunID)
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return nil, rpcError(err)
	}
	if run.MemberID != member {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: "only the session owner can switch agents"}
	}
	err = s.cfg.Runs.SwitchHarness(ctx, id, member, target, p.CarryContext, func(begin func() error) error {
		return s.admitControl(ctx, member, id, p.ACPLease, begin)
	})
	return s.switchResult(ctx, member, id, err)
}

func (s *Server) switchResult(ctx context.Context, member domain.MemberID, run domain.RunID, err error) (any, *protocol.Error) {
	if err != nil {
		return nil, modeSwitchError(err)
	}
	fresh, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return nil, rpcError(err)
	}
	return protocol.RunResult{Run: s.runSnapshot(ctx, member, fresh)}, nil
}

// admitControl runs act with Steer rechecked under the run's admission lock:
// for the lease holder when lease is set, and otherwise only while nobody
// holds the run's control.
func (s *Server) admitControl(ctx context.Context, member domain.MemberID, run domain.RunID, lease protocol.ACPLease, act func() error) error {
	admitted := func() error {
		if err := checkSteer(ctx, s.cfg.Store, member, run); err != nil {
			return err
		}
		return act()
	}
	if s.cfg.Control == nil {
		return admitted()
	}
	if lease.ControlSessionID != "" || lease.ControlGeneration != 0 {
		return s.cfg.Control.AdmitMember(string(run), member, lease.ControlSessionID, lease.ControlGeneration, admitted)
	}
	return s.cfg.Control.AdmitSnapshot(string(run), func(holder control.Snapshot, held bool) error {
		if held {
			return fmt.Errorf("%w: member %s holds the session's control; use that session, or take control first", control.ErrOccupied, holder.MemberID)
		}
		return admitted()
	})
}

func modeSwitchError(err error) *protocol.Error {
	reason := ""
	switch {
	case errors.Is(err, scheduler.ErrNotSwitchable):
		reason = protocol.ErrorReasonNotSwitchable
	case errors.Is(err, scheduler.ErrSessionNotReported):
		reason = protocol.ErrorReasonSessionNotReported
	case errors.Is(err, scheduler.ErrAdapterNotInstalled):
		reason = protocol.ErrorReasonAdapterNotInstalled
	}
	if reason != "" {
		data, _ := json.Marshal(map[string]string{"reason": reason})
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: err.Error(), Data: data}
	}
	if errors.Is(err, control.ErrOccupied) {
		return &protocol.Error{Code: protocol.CodeConflict, Message: err.Error()}
	}
	return acpError(err)
}
