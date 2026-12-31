package scheduler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
)

// SteerQueued sends the room message messageID, queued behind the running
// turn of run's Enhanced session, into that turn now, as
// acphost.Session.SteerQueued says. A refusal before anything was sent
// wraps domain.ErrPromptNotSent or ptyhost.ErrNoSession, and the message
// stays where it waits.
func (s *Scheduler) SteerQueued(ctx context.Context, run domain.RunID, messageID string) (string, error) {
	s.mu.Lock()
	entry := s.runs[run]
	switch {
	case entry == nil || !entry.acp:
		s.mu.Unlock()
		return "", fmt.Errorf("%w: only an Enhanced session's agent takes a queued message into its running turn", domain.ErrPromptNotSent)
	case entry.switching != "":
		s.mu.Unlock()
		return "", fmt.Errorf("%w: %w", domain.ErrPromptNotSent, ErrSwitching)
	case entry.moving:
		s.mu.Unlock()
		return "", fmt.Errorf("%w: %w", domain.ErrPromptNotSent, s.movingError(ctx, run))
	case entry.paused && entry.asleepSince.IsZero():
		// A frozen agent cannot answer the steer; the message keeps its
		// place in the queue.
		s.mu.Unlock()
		return "", fmt.Errorf("%w: the session is paused; the message is delivered after it resumes and the turn ends", domain.ErrPromptNotSent)
	}
	s.mu.Unlock()
	awake, err := s.holdAwakeNow(run)
	if err != nil {
		return "", fmt.Errorf("%w: %w", domain.ErrPromptNotSent, err)
	}
	defer awake()
	return s.acp.steerQueued(ctx, run, messageID)
}

// QueuedBehindTurn lists the room messages queued behind the running turn of
// run's Enhanced session, in queue order. None is steerable while the run is
// paused: its frozen agent cannot answer a steer.
func (s *Scheduler) QueuedBehindTurn(run domain.RunID) []acphost.Behind {
	sess := s.acp.session(run)
	if sess == nil {
		return nil
	}
	return s.steerableUnlessPaused(run, sess.QueuedBehind())
}

// QueuedBehindTurns lists, by run, the room messages queued behind the
// running turns of live Enhanced sessions since before whose notice is not
// recorded yet.
func (s *Scheduler) QueuedBehindTurns(before time.Time) map[domain.RunID][]acphost.Behind {
	s.acp.mu.Lock()
	live := make(map[domain.RunID]*acphost.Session, len(s.acp.runs))
	for id, r := range s.acp.runs {
		if r.session != nil && !r.ended {
			live[id] = r.session
		}
	}
	s.acp.mu.Unlock()
	out := map[domain.RunID][]acphost.Behind{}
	for id, sess := range live {
		for _, b := range s.steerableUnlessPaused(id, sess.QueuedBehind()) {
			if !b.Noticed && b.QueuedAt.Before(before) {
				out[id] = append(out[id], b)
			}
		}
	}
	return out
}

func (s *Scheduler) steerableUnlessPaused(run domain.RunID, behind []acphost.Behind) []acphost.Behind {
	if len(behind) > 0 && s.StandsStill(run) {
		for i := range behind {
			behind[i].Steerable = false
		}
	}
	return behind
}

// NoticeQueued records n once in the history of run's live Enhanced session
// for the room message messageID while it is queued behind the running turn,
// as acphost.Session.NoticeQueued says.
func (s *Scheduler) NoticeQueued(run domain.RunID, messageID string, n acphost.Notice) (bool, error) {
	sess := s.acp.session(run)
	if sess == nil {
		return false, nil
	}
	return sess.NoticeQueued(messageID, n)
}

func (d *acpDriver) steerQueued(ctx context.Context, run domain.RunID, tag string) (string, error) {
	d.mu.Lock()
	saved, opening := len(d.behind[run]) > 0, d.opening[run] != nil
	d.mu.Unlock()
	switch {
	case saved:
		return "", fmt.Errorf("%w: the session was saved; its queued messages wait for the agent to come back", domain.ErrPromptNotSent)
	case opening:
		return "", fmt.Errorf("%w: the session is still opening; its queued messages wait for the agent", domain.ErrPromptNotSent)
	}
	sess, err, _ := d.liveNow(run)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ptyhost.ErrNoSession, err)
	}
	// As for any prompt, the caller leaving must not cut short a steer that
	// has begun.
	ctx, cancel := context.WithDeadline(context.WithoutCancel(ctx), time.Now().Add(acpSteerTimeout))
	defer cancel()
	receipt, err := sess.SteerQueued(ctx, tag)
	switch {
	case errors.Is(err, acphost.ErrNoSteering), errors.Is(err, acphost.ErrRequestOpen):
		err = fmt.Errorf("%w: %w", domain.ErrPromptNotSent, err)
	case errors.Is(err, acphost.ErrPromptUnsent):
		err = fmt.Errorf("%w: %w", ptyhost.ErrSessionEnded, err)
	}
	return receipt.Outcome, err
}
