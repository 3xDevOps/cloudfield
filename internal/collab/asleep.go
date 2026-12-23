package collab

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// wakeFirst tells the people msg mentions, wakes its sleeping session with
// nothing held, and then delivers msg, which is stored. One held for the
// member in control keeps its 45 seconds. One sent at once waits meanwhile
// as a message whose session has no sandbox does: protecting the session or
// its author can cancel it, and a server that starts after this one stopped
// or was killed wakes the session and sends it.
func (s *Service) wakeFirst(ctx context.Context, in MessageInput, msg *store.RoomMessage, actor *domain.Member, run *domain.Run) (Result, error) {
	// What becomes of a stored message must not depend on the caller staying
	// connected.
	ctx = context.WithoutCancel(ctx)
	waking := make(chan struct{})
	if _, under := s.waking.LoadOrStore(msg.ID, waking); under {
		return s.stored(ctx, msg.ID)
	}
	woken := func() {
		// A take back under way ends first, so what it took is not delivered.
		s.heldMu.Lock()
		defer s.heldMu.Unlock()
		s.waking.Delete(msg.ID)
		close(waking)
	}
	s.publishMentions(ctx, msg.Mentions)
	held := msg.DeliverAfter != nil
	var err error
	if !held {
		msg.State, msg.AgentDelivery, msg.Cause = store.RoomMessageSent, store.AgentQueued, store.CauseSandbox
		_, err = s.cfg.Store.MarkRoomMessageWaiting(ctx, msg.ID, s.now(), msg.Cause)
	}
	if err == nil {
		if pubErr := s.publishMessage(ctx, msg); pubErr != nil {
			slog.Warn("collab: announce a message whose session wakes", "message", msg.ID, "error", pubErr)
		}
		err = in.Wake(ctx)
		// A stop fails the wake and closes what the message would go
		// through: it is the next server's, as after a kill.
		if s.stops() {
			woken()
			return s.stored(ctx, msg.ID)
		}
	}
	if held {
		defer woken()
		if err == nil {
			return s.stored(ctx, msg.ID)
		}
		if claimed, claimErr := s.cfg.Store.ClaimRoomMessage(ctx, msg.ID, *msg.DeliverAfter, false, ""); claimErr != nil {
			return Result{}, claimErr
		} else if !claimed {
			// It was denied or cancelled meanwhile.
			return s.stored(ctx, msg.ID)
		}
	} else {
		woken()
	}
	if err != nil {
		return s.settleResult(ctx, msg, ReceiptNotSent, "", handoffFailure(msg.ID, fmt.Errorf("%w: %w", domain.ErrPromptNotSent, err)))
	}
	receipt, outcome, failure := s.deliver(ctx, msg, actor, run, s.deliveryAdmission(run.ID), in.Steer)
	return s.settleResult(ctx, msg, receipt, outcome, failure)
}

func (s *Service) stops() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.stopping:
		return true
	default:
		return false
	}
}

// leftToWake reports whether the overdue sweep leaves message id to the wake
// under way for it. An approval waits here for that wake to end, so that it
// does not wait in the control admission.
func (s *Service) leftToWake(ctx context.Context, id string, approver domain.MemberID) (bool, error) {
	waking, under := s.waking.Load(id)
	if !under || approver == "" {
		return under, nil
	}
	select {
	case <-waking.(chan struct{}):
		return false, nil
	case <-ctx.Done():
		return false, fmt.Errorf("collab: wait for the session to wake: %w", ctx.Err())
	}
}

func (s *Service) stored(ctx context.Context, id string) (Result, error) {
	msg, err := s.cfg.Store.GetRoomMessage(ctx, id)
	if err != nil {
		return Result{}, err
	}
	return Result{Message: msg, Receipt: receiptForState(msg.State)}, nil
}
