package collab

import (
	"context"
	"errors"
	"log/slog"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// mayPostSteer is the permission a steer request needs: Steer on the
// session, which on a protected session only its owner and admins hold.
func mayPostSteer(run *domain.Run, actor *domain.Member, ws *domain.Workspace) error {
	return permissions.Check(permissions.Steer, permissions.ActorOf(actor), permissions.RunTarget(run, ws.SteerOthers))
}

// inControl reports whether actor's steer is delivered at once rather than
// held for moderation. The member in control sends at once, also while its
// lease waits to reconnect, as after a wake ends its stream; a stale session
// waits. A client that holds no lease (the assistant, cloudfield message,
// connectors) speaks for that member, or for the owner of a run nobody
// controls.
func inControl(in MessageInput, current control.Snapshot, hasController bool, actor *domain.Member, run *domain.Run) bool {
	session, generation := in.ControllerSessionID, in.ControllerGeneration
	return hasController && current.MemberID == actor.ID && (session == "" || current.SessionID == session && current.Generation == generation) ||
		!hasController && actor.ID == run.MemberID
}

// deliverNow sends msg, which waits behind the agent's running turn, into
// that turn for in.ActorID: its author, who repeated it with steer, or the
// member in control. It checks what a new steer from that member would need
// now; a member whose steer would be held for moderation is not let through.
// Nothing is sent unless the agent's session still holds msg queued, so it
// reaches the agent once. When nothing was sent the result is the stored
// row, with why it was not delivered now in Result.NotDelivered.
func (s *Service) deliverNow(ctx context.Context, in MessageInput, msg *store.RoomMessage) (Result, error) {
	var (
		outcome  string
		steerErr error
		refused  error
	)
	steer := func(current control.Snapshot, hasController bool) error {
		run, actor, ws, err := s.scope(ctx, in.WorkspaceID, in.RunID, in.ActorID)
		if errors.Is(err, ErrNotMember) || errors.Is(err, store.ErrNotFound) {
			refused = err
			return nil
		}
		if err != nil {
			return err
		}
		if refused = mayPostSteer(run, actor, ws); refused != nil {
			return nil
		}
		if !inControl(in, current, hasController, actor, run) {
			refused = errors.New("only the member in control of the session can deliver a queued message into the running turn")
			return nil
		}
		outcome, steerErr = s.cfg.SteerQueued(ctx, run.ID, msg.ID)
		if steerErr == nil && outcome == acphost.OutcomeInjected {
			// The session reports the delivery from its callback goroutine;
			// recorded here, a repeat waiting on this admission reads it.
			return s.agentDelivered(context.WithoutCancel(ctx), msg.ID, nil)
		}
		return nil
	}
	switch {
	case s.cfg.SteerQueued == nil:
		refused = errors.New("this server cannot deliver a queued message into the running turn")
	case s.cfg.Control != nil:
		if err := s.cfg.Control.AdmitSnapshotContext(ctx, string(msg.RunID), steer); err != nil {
			return Result{}, err
		}
	default:
		if err := steer(control.Snapshot{}, false); err != nil {
			return Result{}, err
		}
	}
	// The agent may have the message, so recording it must not depend on
	// the caller staying connected.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), agentDeliveryTimeout)
	defer cancel()
	var uncertain bool
	switch {
	case refused != nil:
	case steerErr == nil, errors.Is(steerErr, acphost.ErrNotQueued):
	case ClassifyReceipt(steerErr) == ReceiptNotSent:
		refused = steerErr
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
	if refused != nil {
		result, err := s.observeExisting(ctx, stored)
		result.NotDelivered = refused.Error()
		if errors.Is(refused, acphost.ErrNotTaken) {
			slog.Warn("collab: hand a message to the agent now", "message", msg.ID, "error", refused)
			result.NotDelivered = notHandedOver
		}
		return result, err
	}
	if uncertain {
		if err := s.publishMessage(ctx, stored); err != nil {
			return Result{}, err
		}
	}
	return Result{Message: stored, Receipt: receiptForState(stored.State), Outcome: outcome}, nil
}
