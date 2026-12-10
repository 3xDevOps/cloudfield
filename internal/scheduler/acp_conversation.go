package scheduler

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
)

// notRestored reports an open that failed because the agent did not restore
// the conversation the session records.
func notRestored(err error) bool {
	var lost *acphost.RestoreError
	return errors.As(err, &lost)
}

// hadTurn reports whether run's item log records a turn.
func (s *Scheduler) hadTurn(run domain.RunID) (bool, error) {
	log, err := s.openItemLog(run)
	if err != nil || log == nil {
		return false, err
	}
	defer func() { _ = log.Close() }()
	return log.TurnStartSeq() != 0, nil
}

// reopen is OpenConversation for an Enhanced session.
func (d *acpDriver) reopen(ctx context.Context, entry *supervised, actor domain.MemberID, anew bool) error {
	defer d.lockOp(entry.runID)()
	if _, err, _ := d.liveNow(entry.runID); err == nil {
		return fmt.Errorf("%w: the session's conversation is open", ErrInvalidTransition)
	}
	if anew {
		if err := d.s.forgetConversation(ctx, entry, actor); err != nil {
			return err
		}
	}
	defer d.needGuest(entry)()
	d.connectLocked(ctx, entry, openRestore)
	return d.openError(entry.runID)
}

// claimBrief takes the brief the conversation sess opened still owes its
// first prompt. settle gives it back when that prompt never reached the
// agent; only its first call counts.
func (d *acpDriver) claimBrief(run domain.RunID, sess *acphost.Session) (string, func(error)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	r := d.runs[run]
	if r == nil || r.session != sess || r.brief == "" {
		return "", func(error) {}
	}
	brief := r.brief
	r.brief = ""
	var once sync.Once
	return brief, func(err error) {
		once.Do(func() {
			if err == nil {
				return
			}
			d.mu.Lock()
			defer d.mu.Unlock()
			if d.runs[run] == r {
				r.brief = brief
			}
		})
	}
}

// park keeps prompt for the conversation that opens next and reports
// whether it did: while the run's conversation waits for a person's choice,
// or behind prompts parked then that the agent does not have yet.
func (d *acpDriver) park(ctx context.Context, run *domain.Run, prompt domain.AgentPrompt, steer bool, delivered func(error)) bool {
	return d.s.park(parkedPrompt{ctx: context.WithoutCancel(ctx), run: run, prompt: prompt, steer: steer, delivered: delivered}, func() bool {
		if !d.s.conversationWaits(run.ID) {
			return false
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		r := d.runs[run.ID]
		return r == nil || r.session == nil
	})
}

// deliverHeld sends a prompt kept while run had no session to take it to
// the one it has now; delivered gets what became of it.
func (d *acpDriver) deliverHeld(ctx context.Context, run *domain.Run, prompt domain.AgentPrompt, steer bool, delivered func(error)) {
	d.s.mu.Lock()
	entry := d.s.runs[run.ID]
	moving := entry != nil && entry.moving
	d.s.mu.Unlock()
	sess, err, _ := d.liveNow(run.ID)
	var outcome string
	switch {
	case moving:
		err = d.s.movingError(ctx, run.ID)
	case err == nil:
		outcome, err = d.prompt(ctx, sess, run, prompt, steer, delivered)
	default:
		err = fmt.Errorf("%w: %w", ptyhost.ErrNoSession, err)
	}
	// A prompt queued behind a turn reports through prompt's callback.
	if delivered != nil && (err != nil || outcome != acphost.OutcomeQueued) {
		delivered(err)
	}
}
