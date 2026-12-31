package collab

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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
		// The wake itself can be what lets the earlier messages replay.
		if err == nil {
			err = s.waitForReplay(ctx, run.ID)
		}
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
		return s.notWoken(ctx, msg, err)
	}
	woken()
	if err != nil {
		return s.notWoken(ctx, msg, err)
	}
	receipt, outcome, failure := s.deliver(ctx, msg, actor, run, s.deliveryAdmission(run.ID), in.Steer)
	return s.settleResult(ctx, msg, receipt, outcome, failure)
}

// notWoken settles msg, which its session did not wake for, as not sent with
// the wake's error. A decision made on a held one meanwhile stands.
func (s *Service) notWoken(ctx context.Context, msg *store.RoomMessage, wakeErr error) (Result, error) {
	if msg.State == store.RoomMessageQueued {
		due := s.now()
		if msg.DeliverAfter != nil {
			due = *msg.DeliverAfter
		}
		if claimed, err := s.cfg.Store.ClaimRoomMessage(ctx, msg.ID, due, false, ""); err != nil {
			return Result{}, err
		} else if !claimed {
			return s.stored(ctx, msg.ID)
		}
	}
	return s.settleResult(ctx, msg, ReceiptNotSent, "", wakeFailure(msg.ID, wakeErr))
}

func wakeFailure(id string, wakeErr error) *store.RoomMessageFailure {
	return handoffFailure(id, fmt.Errorf("%w: %w", domain.ErrPromptNotSent, wakeErr))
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

func (s *Service) asleep(run domain.RunID) bool {
	return s.cfg.Asleep != nil && s.cfg.Wake != nil && s.cfg.Asleep(run)
}

// wakeAsleep reports whether the worker leaves msg because its session is
// asleep. It then wakes the session beside the worker, with nothing held
// and once at a time: the worker delivers msg when it next looks after the
// wake. msg is not written before, so a server that stops meanwhile leaves
// it to the next one; a wake that fails settles it.
func (s *Service) wakeAsleep(ctx context.Context, msg *store.RoomMessage) bool {
	if _, under := s.wakes.Load(msg.RunID); under {
		return true
	}
	if !s.asleep(msg.RunID) {
		return false
	}
	s.wakes.Store(msg.RunID, true)
	s.wakers.Go(func() {
		defer s.wakes.Delete(msg.RunID)
		err := s.cfg.Wake(ctx, msg.RunID, msg.ActorID)
		if err == nil || s.stops() {
			return
		}
		if _, err = s.notWoken(ctx, msg, err); err != nil {
			s.recordOverdueError(fmt.Errorf("settle message %q, whose session did not wake: %w", msg.ID, err))
		}
	})
	return true
}

// wakeHeld has the session of msg, which is held for the member in control,
// woken before msg is claimed. The sweep leaves msg to the wake. An approval
// waits for it, with nothing held, and gets its error. left says msg is not
// delivered now.
func (s *Service) wakeHeld(ctx context.Context, msg *store.RoomMessage, approver domain.MemberID) (left bool, wakeErr error) {
	waking, under := s.waking.Load(msg.ID)
	switch {
	case approver == "":
		return under || msg.State == store.RoomMessageQueued && s.wakeAsleep(ctx, msg), nil
	case under:
		select {
		case <-waking.(chan struct{}):
		case <-ctx.Done():
			return true, nil
		}
	case s.asleep(msg.RunID):
		wakeErr = s.cfg.Wake(context.WithoutCancel(ctx), msg.RunID, msg.ActorID)
	}
	return s.stops(), wakeErr
}

func (s *Service) stored(ctx context.Context, id string) (Result, error) {
	msg, err := s.cfg.Store.GetRoomMessage(ctx, id)
	if err != nil {
		return Result{}, err
	}
	return Result{Message: msg, Receipt: receiptForState(msg.State)}, nil
}
