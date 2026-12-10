package scheduler

import (
	"cmp"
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
func (d *acpDriver) reopen(ctx context.Context, entry *supervised, actor domain.MemberID, anew bool) (bool, error) {
	defer d.lockOp(entry.runID)()
	if _, err, _ := d.liveNow(entry.runID); err == nil {
		return false, fmt.Errorf("%w: the session's conversation is open", ErrInvalidTransition)
	}
	var recorded string
	if anew {
		if err := d.s.forgetConversation(ctx, entry, actor); err != nil {
			return false, err
		}
	} else {
		run, err := d.s.cfg.Store.GetRun(ctx, entry.runID)
		if err != nil {
			return false, fmt.Errorf("load session: %w", err)
		}
		d.s.mu.Lock()
		recorded = cmp.Or(run.HarnessSessionID, entry.agentSessionID)
		d.s.mu.Unlock()
	}
	defer d.needGuest(entry)()
	d.connectLocked(ctx, entry, openRestore)
	if err := d.openError(entry.runID); err != nil {
		return false, err
	}
	d.s.mu.Lock()
	defer d.s.mu.Unlock()
	return recorded != "" && entry.agentSessionID == recorded, nil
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

// parked are the prompts sent to a run while its conversation waited for a
// person's choice, in the order they came.
type parked struct {
	prompts []parkedPrompt
	// draining says deliverParked is handing them to the agent.
	draining bool
}

type parkedPrompt struct {
	ctx       context.Context
	run       *domain.Run
	prompt    domain.AgentPrompt
	steer     bool
	delivered func(error)
}

// park keeps prompt for the conversation that opens next and reports
// whether it did: while the run's conversation waits for a person's choice,
// or behind prompts parked then that the agent does not have yet. The
// prompt reaches the agent after them; delivered then gets what became of
// it.
func (d *acpDriver) park(ctx context.Context, run *domain.Run, prompt domain.AgentPrompt, steer bool, delivered func(error)) bool {
	waits := d.s.conversationWaits(run.ID)
	d.mu.Lock()
	defer d.mu.Unlock()
	p := d.parked[run.ID]
	if p == nil {
		if r := d.runs[run.ID]; !waits || r != nil && r.session != nil {
			return false
		}
		p = &parked{}
		d.parked[run.ID] = p
	}
	p.prompts = append(p.prompts, parkedPrompt{ctx: context.WithoutCancel(ctx), run: run, prompt: prompt, steer: steer, delivered: delivered})
	return true
}

// unpark starts handing the prompts parked for run to the conversation that
// opened, unless that is under way.
func (d *acpDriver) unpark(run domain.RunID) {
	d.mu.Lock()
	p := d.parked[run]
	start := p != nil && !p.draining
	if start {
		p.draining = true
	}
	d.mu.Unlock()
	if start {
		d.s.goMove(func() { d.deliverParked(run, p) })
	}
}

// deliverParked hands p's prompts to run's agent in order. Those left when
// the conversation again waits for a person's choice, or a move to another
// account begins, stay parked.
func (d *acpDriver) deliverParked(run domain.RunID, p *parked) {
	for {
		waits := d.s.conversationWaits(run) || d.s.moving(run)
		d.mu.Lock()
		if len(p.prompts) == 0 || waits {
			p.draining = false
			if len(p.prompts) == 0 && d.parked[run] == p {
				delete(d.parked, run)
			}
			d.mu.Unlock()
			return
		}
		next := p.prompts[0]
		p.prompts = p.prompts[1:]
		d.mu.Unlock()
		d.deliverHeld(next.ctx, next.run, next.prompt, next.steer, next.delivered)
	}
}

// unsentParked tells the senders of the prompts parked for run that no
// agent took them. The caller holds the run's op lock.
func (d *acpDriver) unsentParked(run domain.RunID) {
	d.mu.Lock()
	var prompts []parkedPrompt
	if p := d.parked[run]; p != nil {
		prompts, p.prompts = p.prompts, nil
		delete(d.parked, run)
	}
	d.mu.Unlock()
	for _, q := range prompts {
		if q.delivered != nil {
			q.delivered(acphost.ErrClosed)
		}
		d.notice(run, "error", "Message not delivered: agent connection closed", q.prompt.Text)
	}
}

// deliverHeld sends a prompt kept while run had no session to take it to
// the one it has now; delivered gets what became of it.
func (d *acpDriver) deliverHeld(ctx context.Context, run *domain.Run, prompt domain.AgentPrompt, steer bool, delivered func(error)) {
	moving := d.s.moving(run.ID)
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
