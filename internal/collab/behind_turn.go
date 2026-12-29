package collab

import (
	"context"
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// noticesPerPass bounds the notices one worker tick records, so a batch of
// steers crossing QueuedBehindTurnAfter together does not hold up the
// worker's other duties; the rest are told on the next ticks.
const noticesPerPass = 8

// noticeBehindTurn tells the session of each steer that has waited behind
// its agent's running turn for QueuedBehindTurnAfter, and whether its sender
// can deliver it now, then publishes the steer so open views read it again.
// The session records each steer's notice once while it is queued; one
// that failed to record is tried again on a later tick.
func (s *Service) noticeBehindTurn(ctx context.Context) error {
	if s.cfg.BehindTurns == nil || s.cfg.NoticeQueued == nil {
		return nil
	}
	told := 0
	var errs []error
	for run, behind := range s.cfg.BehindTurns(s.now().Add(-QueuedBehindTurnAfter)) {
		for _, b := range behind {
			if told == noticesPerPass {
				return errors.Join(errs...)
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
			told++
			name := msg.ActorDisplayName
			if name == "" {
				name = string(msg.ActorID)
			}
			sender := domain.Sender(name, msg.Via)
			next := "It is delivered when the turn ends."
			if b.Steerable {
				next = "Deliver now sends it into the turn."
			}
			recorded, err := s.cfg.NoticeQueued(run, msg.ID, acphost.Notice{
				Severity: "info", Title: "Message queued behind the turn",
				Description: fmt.Sprintf("A message from %s has been queued behind a turn running since %s. %s", sender, b.TurnStartedAt.UTC().Format("2006-01-02 15:04 UTC"), next),
			})
			if err != nil {
				errs = append(errs, fmt.Errorf("collab: tell session %s of message %s queued behind its turn: %w", run, msg.ID, err))
				continue
			}
			if !recorded {
				continue
			}
			if err := s.publishMessage(ctx, msg); err != nil {
				errs = append(errs, fmt.Errorf("collab: publish message %s queued behind its turn: %w", msg.ID, err))
			}
		}
	}
	return errors.Join(errs...)
}
