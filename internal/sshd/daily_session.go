package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

// currentTurn is run.get's turn_started_at for run.
func (s *Server) currentTurn(run domain.RunID) *string {
	at, ok := s.cfg.Runs.CurrentTurn(run)
	if !ok {
		return nil
	}
	started := at.UTC().Format(time.RFC3339Nano)
	return &started
}

// turnStill refuses a run.interrupt whose turn is not the one current: the
// Assistant's always names the turn its card showed, and stops only that
// one.
func (s *Server) turnStill(ctx context.Context, run domain.RunID, turn string) *protocol.Error {
	const method = protocol.MethodRunInterrupt
	if turn == "" {
		if fromAssistant(ctx) {
			return invalidParams(method + ": turn is required from the Assistant: it stops only the turn its card showed")
		}
		return nil
	}
	current := s.currentTurn(run)
	if current == nil {
		return &protocol.Error{Code: protocol.CodeInvalidState, Message: method + ": session " + string(run) + " is in no turn now; the turn started " + turn + " has ended"}
	}
	if *current != turn {
		return &protocol.Error{Code: protocol.CodeConflict, Message: method + ": session " + string(run) + " is in a turn that started " + *current + ", not the turn started " + turn}
	}
	return nil
}

// assistantLaunchCancel refuses the Assistant another member's waiting
// launch: the super admin's cancel of any launch is a person's.
func assistantLaunchCancel(ctx context.Context, member domain.MemberID, in *domain.LaunchIntent) *protocol.Error {
	if !fromAssistant(ctx) || in.MemberID == member {
		return nil
	}
	return &protocol.Error{Code: protocol.CodeDenied, Message: protocol.MethodLaunchWaitingCancel + ": the Assistant cancels only your own waiting launches"}
}

// assistantRelease releases the sandbox params names for the Assistant,
// which holds no control: it is refused while another member holds the
// session's control, as run.interrupt is, and frees nothing once the
// session has another sandbox than its card showed. The release itself
// waits outside control admission, which a sandbox slow to save must not
// hold.
func (s *Server) assistantRelease(ctx context.Context, member domain.MemberID, params json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunReleaseParams](params)
	switch {
	case perr != nil:
		return nil, perr
	case p.RunID == "":
		return nil, invalidParams("run_id is required")
	case p.Sandbox == "":
		return nil, invalidParams(protocol.MethodRunRelease + ": sandbox is required from the Assistant: it frees only the sandbox its card showed")
	}
	id := domain.RunID(p.RunID)
	if perr = s.admitWithoutLease(ctx, member, id, protocol.MethodRunRelease, "its sandbox is theirs to release", func() error { return nil }); perr != nil {
		return nil, perr
	}
	err := s.cfg.Runs.ReleaseSandbox(ctx, id, member, p.Sandbox)
	if errors.Is(err, scheduler.ErrSandboxChanged) {
		return nil, &protocol.Error{Code: protocol.CodeConflict, Message: protocol.MethodRunRelease + ": session " + p.RunID + " has another sandbox than the card showed; nothing was freed"}
	}
	if err != nil {
		return nil, rpcError(err)
	}
	return struct{}{}, nil
}

// retryPublish publishes run's branches again: for the Assistant, only the
// branches its card showed, as run.republish's branches name them.
func (s *Server) retryPublish(ctx context.Context, run *domain.Run, params json.RawMessage) ([]protocol.PublishRefusal, error) {
	if !fromAssistant(ctx) {
		return s.cfg.Runs.RetryPublish(ctx, run)
	}
	p, perr := decodeParams[protocol.RunRepublishParams](params)
	if perr != nil {
		return nil, perr
	}
	if p.Branches == nil {
		return nil, invalidParams(protocol.MethodRunRepublish + ": branches is required from the Assistant: it publishes only the branches its card showed")
	}
	return s.cfg.Runs.RetryPublishAsShown(ctx, run, p.Branches)
}
