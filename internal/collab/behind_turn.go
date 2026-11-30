package collab

import (
	"context"
	"errors"
	"fmt"
)

// noticeBehindTurn tells the session of each steer that has waited behind
// its agent's running turn for QueuedBehindTurnAfter that its sender can
// deliver it now, and publishes the steer so open views read it again.
// told holds the steers told before; it returns those still queued, so
// each is told once while this process runs.
func (s *Service) noticeBehindTurn(ctx context.Context, told map[string]bool) (map[string]bool, error) {
	if s.cfg.BehindTurn == nil || s.cfg.Notice == nil {
		return told, nil
	}
	queued, err := s.cfg.Store.ListAgentQueuedRoomMessages(ctx, s.now().Add(-QueuedBehindTurnAfter))
	if err != nil {
		return told, fmt.Errorf("collab: list messages queued behind a turn: %w", err)
	}
	still := make(map[string]bool, len(told))
	var errs []error
	for _, msg := range queued {
		if told[msg.ID] {
			still[msg.ID] = true
			continue
		}
		since, ok := s.cfg.BehindTurn(msg.RunID, msg.ID)
		if !ok {
			continue
		}
		still[msg.ID] = true
		sender := msg.ActorDisplayName
		if sender == "" {
			sender = string(msg.ActorID)
		}
		description := fmt.Sprintf("A message from %s has been queued behind a turn running since %s. Deliver now sends it into the turn.", sender, since.UTC().Format("2006-01-02 15:04 UTC"))
		if err := s.cfg.Notice(msg.RunID, "info", "Message queued behind the turn", description); err != nil {
			errs = append(errs, fmt.Errorf("collab: tell session %s of message %s queued behind its turn: %w", msg.RunID, msg.ID, err))
		}
		if err := s.publishMessage(ctx, msg); err != nil {
			errs = append(errs, fmt.Errorf("collab: publish message %s queued behind its turn: %w", msg.ID, err))
		}
	}
	return still, errors.Join(errs...)
}
