package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/collab"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/ptyhost"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// parked are the prompts people sent to a run while its conversation was
// not open to take them, in the order they came: one whose session has no
// sandbox, an Enhanced one that waits for a person's choice, a Standard one
// whose agent is not running.
type parked struct {
	prompts []parkedPrompt
	// draining says deliverParked is handing them to the agent.
	draining bool
	// note is the line about a Standard session's new sandbox, typed in
	// front of the first prompt its agent takes from here.
	note string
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
	// note is typed in front of the prompt, from parked.note.
	note string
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

// UseHoldChanged has f told which messages people sent a run the hold let
// go, or holds for another reason, so the room can say why each waits.
func (s *Scheduler) UseHoldChanged(f func(run domain.RunID, messages []string) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.holdChanged = f
}

func (s *Scheduler) changedHold(run domain.RunID, messages ...string) {
	s.mu.Lock()
	f := s.holdChanged
	s.mu.Unlock()
	if f == nil || len(messages) == 0 {
		return
	}
	if err := f(run, messages); err != nil {
		slog.Warn("scheduler: record why held messages wait", "run", run, "error", err)
	}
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
// its session has no sandbox, it waits for a person, or a mode switch or a
// move to another account is replacing its agent.
func (s *Scheduler) shut(run domain.RunID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	return entry != nil && (entry.gone || entry.conversationErr != "" || entry.switching != "" || entry.moving)
}

// awaits is what run's session must get before its agent takes a person's
// message, as one of the store's causes; "" when nothing that lasts holds
// one back.
func (s *Scheduler) awaits(run domain.RunID) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	switch {
	case entry == nil:
		return ""
	case entry.gone || entry.releasingLocked():
		return store.CauseSandbox
	case entry.conversationErr == "":
		return ""
	case entry.launchMode == domain.LaunchTUI:
		return store.CauseAgentNotRunning
	}
	return store.CauseConversationNotOpen
}

// Awaiting is why room message message, which a person sent run, is still
// held here: one of the store's causes, or "" when it is not held or waits
// only for a change under way.
func (s *Scheduler) Awaiting(run domain.RunID, message string) string {
	s.parkedMu.Lock()
	q := s.parked[run]
	held := q != nil && slices.ContainsFunc(q.prompts, func(p parkedPrompt) bool { return p.prompt.MessageID == message })
	s.parkedMu.Unlock()
	if !held {
		return ""
	}
	return s.awaits(run)
}

// TakeBackHeld takes room message message out of what is held for run, for
// its author to change and send again, and reports whether it was still
// held: one already on its way to the agent is not.
func (s *Scheduler) TakeBackHeld(run domain.RunID, message string) bool {
	s.parkedMu.Lock()
	defer s.parkedMu.Unlock()
	q := s.parked[run]
	if q == nil {
		return false
	}
	i := slices.IndexFunc(q.prompts, func(p parkedPrompt) bool { return p.prompt.MessageID == message })
	if i < 0 {
		return false
	}
	q.prompts = slices.Delete(q.prompts, i, i+1)
	return true
}

// noteHeld has note typed in front of the first prompt held for run that
// its agent takes next.
func (s *Scheduler) noteHeld(run domain.RunID, note string) {
	s.parkedMu.Lock()
	defer s.parkedMu.Unlock()
	if q := s.parked[run]; q != nil && !q.draining && note != "" {
		q.note = note
	}
}

// heldFor reports whether prompts are held for run: a later one waits
// behind them.
func (s *Scheduler) heldFor(run domain.RunID) bool {
	s.parkedMu.Lock()
	defer s.parkedMu.Unlock()
	return s.parked[run] != nil
}

// heldPoll is how often the terminal of a Standard session is read again
// while it does not take the prompt held next.
const heldPoll = 500 * time.Millisecond

// deliverParked hands p's prompts to run's agent in order. Those left when
// the conversation is shut again stay parked, and so does one a terminal
// did not take. A prompt for a Standard terminal stays parked until the
// terminal takes typed input.
func (s *Scheduler) deliverParked(run domain.RunID, p *parked) {
	stop := func() {
		p.draining = false
		if len(p.prompts) == 0 && s.parked[run] == p {
			delete(s.parked, run)
		}
		var left []string
		for _, q := range p.prompts {
			left = append(left, q.prompt.MessageID)
		}
		s.parkedMu.Unlock()
		// What they wait for may have changed while they were held.
		s.changedHold(run, left...)
	}
	for {
		s.parkedMu.Lock()
		// Read under the hold's lock: the unpark that follows a change
		// after this read finds draining cleared.
		if len(p.prompts) == 0 || s.shut(run) {
			stop()
			return
		}
		typed := p.prompts[0].member != nil && !s.enhanced(run)
		s.parkedMu.Unlock()
		if typed {
			takes, err := s.heldTakes(run)
			if err != nil {
				slog.Info("scheduler: read whether a terminal takes a held message", "run", run, "error", err)
			}
			if !takes {
				select {
				case <-s.superCtx.Done():
					s.parkedMu.Lock()
					stop()
					return
				case <-time.After(heldPoll):
				}
				continue
			}
		}
		s.parkedMu.Lock()
		if len(p.prompts) == 0 || s.shut(run) {
			s.parkedMu.Unlock()
			continue
		}
		next := p.prompts[0]
		p.prompts = p.prompts[1:]
		next.note, p.note = p.note, ""
		s.startTransfer(run)
		s.parkedMu.Unlock()
		s.changedHold(run, next.prompt.MessageID)
		enhanced := s.enhanced(run)
		// The session's mode now, not when the prompt was held: after a
		// switch to Enhanced the terminal runs a login shell.
		if next.member == nil || enhanced {
			if next.member != nil {
				if err := s.endRunWaits(next.ctx, run, "a person sent a new prompt"); err != nil {
					if next.delivered != nil {
						next.delivered(err)
					}
					s.endTransfer(run)
					continue
				}
			}
			s.acp.deliverHeld(next.ctx, next.run, next.prompt, next.steer, next.delivered)
			s.endTransfer(run)
			continue
		}
		if s.typeHeld(next) {
			s.endTransfer(run)
			continue
		}
		s.parkedMu.Lock()
		p.note, next.note = next.note, ""
		p.prompts = append([]parkedPrompt{next}, p.prompts...)
		s.parkedMu.Unlock()
		s.endTransfer(run)
		select {
		case <-s.superCtx.Done():
		case <-time.After(heldPoll):
		}
	}
}

// enhanced reports whether run's session runs its agent on its ACP server
// now.
func (s *Scheduler) enhanced(run domain.RunID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	return entry != nil && entry.launchMode != domain.LaunchTUI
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
// it is done with it: written, or failed. The message is taken, the
// terminal read and the message typed under admit, the session's control
// admission, which protecting the session also holds. A terminal that runs a
// shell takes nothing: the message waits again and the prompt is the
// caller's to keep, once the record says so. The record is brought in step
// outside admit, which a mode switch takes while it holds the session's
// lifecycle lock.
//
// A held prompt is typed only while screenTakes says the terminal takes it,
// and is otherwise the caller's to keep, as is one whose write did not
// start. Its write starts within heldWriteWithin of that read. One the agent
// may not have, because the write failed after it started or the agent's
// command no longer runs once it is done, fails with
// acphost.ErrPromptUnaccepted.
func (s *Scheduler) typePrompt(ctx context.Context, entry *supervised, p parkedPrompt, admit func(func() error) error, held bool) (bool, error) {
	standard, err := s.settleTyped(ctx, entry)
	if err != nil {
		return false, fmt.Errorf("%w: %w", domain.ErrPromptNotSent, err)
	}
	id, typed, stale := p.prompt.MessageID, false, false
	err = admit(func() error {
		if takeErr := s.take(id); takeErr != nil {
			return takeErr
		}
		keep := func(why error) error {
			if id == "" {
				return why
			}
			return errors.Join(why, s.giveBack(id))
		}
		writeCtx := ctx
		if standard || held {
			readAt := time.Now()
			var runs, agrees bool
			var readErr error
			if held {
				runs, stale, readErr = s.screenTakes(ctx, entry)
				agrees = !stale
			} else {
				runs, agrees, readErr = s.readTyped(ctx, entry)
			}
			if readErr != nil || !runs {
				stale = readErr == nil && !agrees
				if held {
					if readErr != nil {
						slog.Info("scheduler: read whether a terminal takes a held message", "run", p.run.ID, "error", readErr)
					}
					return keep(nil)
				}
				if readErr != nil {
					readErr = fmt.Errorf("%w: %w", domain.ErrPromptNotSent, readErr)
				}
				return keep(readErr)
			}
			if held {
				var cancel context.CancelFunc
				writeCtx, cancel = context.WithDeadline(ctx, readAt.Add(heldWriteWithin))
				defer cancel()
			}
		}
		typed = true
		text := p.prompt.TextWithAttachments()
		if p.note != "" {
			text = p.note + "\n\n" + text
		}
		injectErr := s.cfg.PTY.Inject(writeCtx, ptyhost.RunSession(p.run.ID), p.member.DisplayName, p.member.Color, text, harness.SubmitSequence(p.run.Harness))
		switch {
		case injectErr == nil:
		case !held:
			return injectErr
		case collab.ClassifyReceipt(injectErr) == collab.ReceiptNotSent:
			typed = false
			slog.Info("scheduler: type a held message", "run", p.run.ID, "error", injectErr)
			return keep(nil)
		default:
			return fmt.Errorf("%w: %w", acphost.ErrPromptUnaccepted, injectErr)
		}
		if held {
			if runs, _, readErr := s.readTyped(ctx, entry); readErr == nil && !runs {
				return acphost.ErrPromptUnaccepted
			}
		}
		s.confirm(id)
		return nil
	})
	if err == nil && stale {
		if _, err = s.syncTerminalNow(ctx, entry); err != nil {
			err = fmt.Errorf("%w: %w", domain.ErrPromptNotSent, err)
		}
	}
	return typed || err != nil, err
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
		// The room delivers it under the session's control admission.
		if typed, err := s.typePrompt(ctx, entry, p, func(f func() error) error { return f() }, false); typed || err != nil {
			return "", err
		}
	}
}

// typeHeld types a prompt held while its Standard session's agent was not
// running, and reports whether the hold is done with it: its sender has
// been told what became of it, or the session is gone. A terminal that
// does not take it, or a sandbox that may not stay awake for the write,
// keeps it held.
func (s *Scheduler) typeHeld(p parkedPrompt) bool {
	s.mu.Lock()
	entry := s.runs[p.run.ID]
	s.mu.Unlock()
	err := acphost.ErrClosed
	if entry != nil {
		awake, awakeErr := s.holdAwakeNow(p.run.ID)
		if awakeErr != nil {
			return false
		}
		defer awake()
		if err = s.endRunWaits(p.ctx, p.run.ID, "a person sent a new prompt"); err == nil {
			var typed bool
			if typed, err = s.typePrompt(p.ctx, entry, p, s.admit(p.run.ID), true); err == nil && !typed {
				return false
			}
		}
	}
	if p.delivered != nil {
		p.delivered(err)
	}
	return true
}
