package scheduler

import (
	"context"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
)

// parked are the prompts people sent to a run while its conversation was
// not open to take them, in the order they came: an Enhanced one that waits
// for a person's choice, a Standard one whose agent is not running.
type parked struct {
	prompts []parkedPrompt
	// draining says deliverParked is handing them to the agent.
	draining bool
}

type parkedPrompt struct {
	ctx context.Context
	run *domain.Run
	// member is who a Standard session's terminal names as the sender; an
	// Enhanced session's prompt has none.
	member    *domain.Member
	prompt    domain.AgentPrompt
	steer     bool
	delivered func(error)
}

// park keeps p for the conversation that opens next and reports whether it
// did: while shut, read under the hold's lock, says the run's conversation
// is not open, or behind prompts parked then that the agent does not have
// yet. The prompt reaches the agent after them; p.delivered then gets what
// became of it. shut must not take the hold's lock.
func (s *Scheduler) park(p parkedPrompt, shut func() bool) bool {
	s.parkedMu.Lock()
	defer s.parkedMu.Unlock()
	q := s.parked[p.run.ID]
	if q == nil {
		if !shut() {
			return false
		}
		q = &parked{}
		s.parked[p.run.ID] = q
	}
	q.prompts = append(q.prompts, p)
	return true
}

// unpark starts handing the prompts parked for run to the conversation that
// opened, unless that is under way. Its caller has made the change that
// opened it.
func (s *Scheduler) unpark(run domain.RunID) {
	s.parkedMu.Lock()
	p := s.parked[run]
	start := p != nil && !p.draining
	if start {
		p.draining = true
	}
	s.parkedMu.Unlock()
	if start {
		s.goMove(func() { s.deliverParked(run, p) })
	}
}

// shut reports whether run's conversation is not open to a parked prompt:
// it waits for a person, or a mode switch or a move to another account is
// replacing its agent.
func (s *Scheduler) shut(run domain.RunID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	return entry != nil && (entry.conversationErr != "" || entry.switching != "" || entry.moving)
}

// deliverParked hands p's prompts to run's agent in order. Those left when
// the conversation is shut again stay parked, and so does one a terminal
// did not take.
func (s *Scheduler) deliverParked(run domain.RunID, p *parked) {
	for {
		s.parkedMu.Lock()
		// Read under the hold's lock: the unpark that follows a change
		// after this read finds draining cleared.
		if len(p.prompts) == 0 || s.shut(run) {
			p.draining = false
			if len(p.prompts) == 0 && s.parked[run] == p {
				delete(s.parked, run)
			}
			s.parkedMu.Unlock()
			return
		}
		next := p.prompts[0]
		p.prompts = p.prompts[1:]
		s.parkedMu.Unlock()
		s.mu.Lock()
		entry := s.runs[run]
		enhanced := entry != nil && entry.launchMode != domain.LaunchTUI
		s.mu.Unlock()
		// The session's mode now, not when the prompt was held: after a
		// switch to Enhanced the terminal runs a login shell.
		if next.member == nil || enhanced {
			if next.member != nil {
				if err := s.endRunWaits(next.ctx, run, "a person sent a new prompt"); err != nil {
					if next.delivered != nil {
						next.delivered(err)
					}
					continue
				}
			}
			s.acp.deliverHeld(next.ctx, next.run, next.prompt, next.steer, next.delivered)
			continue
		}
		if !s.typeHeld(next) {
			s.parkedMu.Lock()
			p.prompts = append([]parkedPrompt{next}, p.prompts...)
			s.parkedMu.Unlock()
		}
	}
}

// unsentParked tells the senders of the prompts parked for run that no
// agent took them, and returns those prompts.
func (s *Scheduler) unsentParked(run domain.RunID) []parkedPrompt {
	s.parkedMu.Lock()
	var prompts []parkedPrompt
	if p := s.parked[run]; p != nil {
		prompts, p.prompts = p.prompts, nil
		delete(s.parked, run)
	}
	s.parkedMu.Unlock()
	for _, q := range prompts {
		if q.delivered != nil {
			q.delivered(acphost.ErrClosed)
		}
	}
	return prompts
}

// typePrompt types p into its Standard session's terminal as the agent's
// next prompt, once the terminal may take typed input, and reports whether
// it wrote it. A terminal that runs a shell takes nothing: the prompt is
// the caller's to keep.
func (s *Scheduler) typePrompt(ctx context.Context, entry *supervised, p parkedPrompt) (bool, error) {
	takes, err := s.takesTyped(ctx, entry)
	if err != nil {
		return false, fmt.Errorf("%w: %w", domain.ErrPromptNotSent, err)
	}
	if !takes {
		return false, nil
	}
	return true, s.cfg.PTY.Inject(ctx, ptyhost.RunSession(p.run.ID), p.member.DisplayName, p.member.Color, p.prompt.TextWithAttachments(), harness.SubmitSequence(p.run.Harness))
}

// typeOrHold types p into its Standard session's terminal, or holds it,
// answered as queued, while the session's agent is not running or behind
// prompts held then.
func (s *Scheduler) typeOrHold(ctx context.Context, p parkedPrompt) (string, error) {
	s.mu.Lock()
	entry := s.runs[p.run.ID]
	s.mu.Unlock()
	if entry == nil {
		return "", fmt.Errorf("%w: the session has no live sandbox", ptyhost.ErrNoSession)
	}
	for {
		if s.park(p, func() bool { return s.agentNotRunning(p.run.ID) }) {
			return acphost.OutcomeQueued, nil
		}
		if typed, err := s.typePrompt(ctx, entry, p); typed || err != nil {
			return "", err
		}
	}
}

// typeHeld types a prompt held while its Standard session's agent was not
// running, and reports whether the hold is done with it: its sender has
// been told what became of it, or the session is gone. A terminal that
// runs a shell again keeps it held.
func (s *Scheduler) typeHeld(p parkedPrompt) bool {
	s.mu.Lock()
	entry := s.runs[p.run.ID]
	s.mu.Unlock()
	err := acphost.ErrClosed
	if entry != nil {
		if err = s.endRunWaits(p.ctx, p.run.ID, "a person sent a new prompt"); err == nil {
			var typed bool
			if typed, err = s.typePrompt(p.ctx, entry, p); err == nil && !typed {
				return false
			}
		}
	}
	if p.delivered != nil {
		p.delivered(err)
	}
	return true
}
