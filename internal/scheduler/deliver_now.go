package scheduler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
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
	}
	s.mu.Unlock()
	awake, err := s.holdAwakeNow(run)
	if err != nil {
		return "", fmt.Errorf("%w: %w", domain.ErrPromptNotSent, err)
	}
	defer awake()
	return s.acp.steerQueued(ctx, run, messageID)
}

// QueuedBehindTurn reports when the running turn started that the room
// message messageID waits behind in run's Enhanced session.
func (s *Scheduler) QueuedBehindTurn(run domain.RunID, messageID string) (time.Time, bool) {
	sess := s.acp.session(run)
	if sess == nil {
		return time.Time{}, false
	}
	return sess.QueuedBehind(messageID)
}

// RoomNotice records a notice in the history of run's live Enhanced session.
func (s *Scheduler) RoomNotice(run domain.RunID, severity, title, description string) error {
	sess := s.acp.session(run)
	if sess == nil {
		return fmt.Errorf("scheduler: record a notice: %w", ErrACPNotRunning)
	}
	return sess.Notice(severity, title, description)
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
	case errors.Is(err, acphost.ErrNoSteering):
		err = fmt.Errorf("%w: %w", domain.ErrPromptNotSent, err)
	case errors.Is(err, acphost.ErrPromptUnsent):
		err = fmt.Errorf("%w: %w", ptyhost.ErrSessionEnded, err)
	}
	return receipt.Outcome, err
}
