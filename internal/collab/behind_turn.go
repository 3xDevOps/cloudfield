package collab

import (
	"context"
	"errors"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/store"
)

// noticeBehindTurn tells the session of each steer that has waited behind
// its agent's running turn for QueuedBehindTurnAfter, and whether its sender
// can deliver it now, then publishes the steer so open views read it again.
// told holds the steers told before; it returns those still queued, so each
// is told once while this process runs. A notice that failed to record is
// tried again on the next call.
func (s *Service) noticeBehindTurn(ctx context.Context, told map[string]bool) (map[string]bool, error) {
	if s.cfg.BehindTurns == nil || s.cfg.Notice == nil {
		return told, nil
	}
	still := make(map[string]bool, len(told))
	var errs []error
	for run, behind := range s.cfg.BehindTurns(s.now().Add(-QueuedBehindTurnAfter)) {
		for _, b := range behind {
			if told[b.Tag] {
				still[b.Tag] = true
				continue
			}
			msg, err := s.cfg.Store.GetRoomMessage(ctx, b.Tag)
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("collab: read message %s queued behind a turn: %w", b.Tag, err))
				continue
			}
			if msg.State != store.RoomMessageSent || msg.AgentDelivery != store.AgentQueued {
				continue
			}
			sender := msg.ActorDisplayName
			if sender == "" {
				sender = string(msg.ActorID)
			}
			next := "It is delivered when the turn ends."
			if b.Steerable {
				next = "Deliver now sends it into the turn."
			}
			description := fmt.Sprintf("A message from %s has been queued behind a turn running since %s. %s", sender, b.TurnStartedAt.UTC().Format("2006-01-02 15:04 UTC"), next)
			if err := s.cfg.Notice(run, "info", "Message queued behind the turn", description); err != nil {
				errs = append(errs, fmt.Errorf("collab: tell session %s of message %s queued behind its turn: %w", run, msg.ID, err))
				continue
			}
			still[msg.ID] = true
			if err := s.publishMessage(ctx, msg); err != nil {
				errs = append(errs, fmt.Errorf("collab: publish message %s queued behind its turn: %w", msg.ID, err))
			}
		}
	}
	return still, errors.Join(errs...)
}
