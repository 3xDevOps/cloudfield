package collab

import (
	"context"
	"errors"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/permissions"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// ErrNotDelivered means a repeated steer was not delivered into the running
// turn and nothing was sent; the message stays as it was.
var ErrNotDelivered = errors.New("collab: the queued message was not delivered into the running turn")

// mayPostSteer is the protection and permission a steer request needs.
func mayPostSteer(run *domain.Run, actor *domain.Member, ws *domain.Workspace) error {
	if run.Protected {
		return fmt.Errorf("%w: protected sessions do not accept steering requests", permissions.ErrDenied)
	}
	return permissions.Check(permissions.Steer,
		permissions.ActorOf(actor),
		permissions.Target{Workspace: ws.ID, Extra: run.ExtraWorkspaces(), Owner: run.MemberID, Protected: run.Protected, SteerOthers: ws.SteerOthers})
}

// inControl reports whether actor's steer is delivered at once rather than
// held for moderation. The member in control sends at once, also while its
// lease waits to reconnect, as after a wake ends its stream; a stale session
// waits. A client that holds no lease (the assistant, aether message,
// connectors) speaks for that member, or for the owner of a run nobody
// controls.
func inControl(in MessageInput, current control.Snapshot, hasController bool, actor *domain.Member, run *domain.Run) bool {
	session, generation := in.ControllerSessionID, in.ControllerGeneration
	return hasController && current.MemberID == actor.ID && (session == "" || current.SessionID == session && current.Generation == generation) ||
		!hasController && actor.ID == run.MemberID
}

// deliverNow sends msg, which its author repeated with steer while it waits
// behind the agent's running turn, into that turn. It checks what a new
// steer from the author would need now; a member whose steer would be held
// for moderation is refused. Nothing is sent unless the agent's session
// still holds msg queued, so it reaches the agent once. A refusal before
// anything was sent leaves msg as it was.
func (s *Service) deliverNow(ctx context.Context, in MessageInput, msg *store.RoomMessage) (Result, error) {
	if s.cfg.SteerQueued == nil {
		return Result{}, fmt.Errorf("%w: %w", ErrNotDelivered, ErrNoInjector)
	}
	var (
		outcome  string
		steerErr error
	)
	steer := func(current control.Snapshot, hasController bool) error {
		run, actor, ws, err := s.scope(ctx, in.WorkspaceID, in.RunID, in.ActorID)
		if err != nil {
			return err
		}
		if err := mayPostSteer(run, actor, ws); err != nil {
			return err
		}
		if !inControl(in, current, hasController, actor, run) {
			return fmt.Errorf("%w: only the member in control of the session can deliver a queued message into the running turn", permissions.ErrDenied)
		}
		outcome, steerErr = s.cfg.SteerQueued(ctx, run.ID, msg.ID)
		if steerErr == nil && outcome == acphost.OutcomeInjected {
			// The session reports the delivery from its callback goroutine;
			// recorded here, a repeat waiting on this admission reads it.
			return s.agentDelivered(context.WithoutCancel(ctx), msg.ID, nil)
		}
		return nil
	}
	if s.cfg.Control != nil {
		if err := s.cfg.Control.AdmitSnapshot(string(msg.RunID), steer); err != nil {
			return Result{}, err
		}
	} else if err := steer(control.Snapshot{}, false); err != nil {
		return Result{}, err
	}
	// The agent may have the message, so recording it must not depend on
	// the caller staying connected.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), agentDeliveryTimeout)
	defer cancel()
	var uncertain bool
	switch {
	case steerErr == nil, errors.Is(steerErr, acphost.ErrNotQueued):
	case ClassifyReceipt(steerErr) == ReceiptNotSent:
		return Result{}, fmt.Errorf("%w: %w", ErrNotDelivered, steerErr)
	default:
		var err error
		uncertain, err = s.cfg.Store.MarkRoomMessageAgentUncertain(ctx, msg.ID, &store.RoomMessageFailure{Code: "write_uncertain", Message: "deliver now: " + steerErr.Error()})
		if err != nil {
			return Result{}, err
		}
	}
	stored, err := s.cfg.Store.GetRoomMessage(ctx, msg.ID)
	if err != nil {
		return Result{}, err
	}
	if uncertain {
		if err := s.publishMessage(ctx, stored); err != nil {
			return Result{}, err
		}
	}
	return Result{Message: stored, Receipt: receiptForState(stored.State), Outcome: outcome}, nil
}
