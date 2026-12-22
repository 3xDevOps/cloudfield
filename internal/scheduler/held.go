package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/codexapp"
	"github.com/3xDevOps/cloudfield/internal/contain"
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

// UseHoldChanged has f told which messages people sent a run the hold let
// go, or holds for another reason, so the room can say why each waits.
func (s *Scheduler) UseHoldChanged(f func(run domain.RunID, messages []string) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.holdChanged = f
}

// changedHold reports whether the room recorded why messages wait.
func (s *Scheduler) changedHold(run domain.RunID, messages ...string) bool {
	s.mu.Lock()
	f := s.holdChanged
	s.mu.Unlock()
	if f == nil || len(messages) == 0 {
		return false
	}
	if err := f(run, messages); err != nil {
		slog.Warn("scheduler: record why held messages wait", "run", run, "error", err)
		return false
	}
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
		s.goMove(func() {
			contain.Run("hand held messages to an agent", string(run), func() { s.deliverParked(run, p) }, func(err error) {
				s.parkedMu.Lock()
				p.draining = false
				s.parkedMu.Unlock()
				s.SessionUnhandled(run, "held messages", err)
			})
		})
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
	// Held messages wait for a started Codex agent's connection, which
	// starts no hold of its own.
	if s.codexWaits(run) {
		return store.CauseSandbox
	}
	return s.awaits(run)
}

// codexWaits reports whether run's Codex agent runs within the wait for its
// connection that began at its start.
func (s *Scheduler) codexWaits(run domain.RunID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	return entry != nil && entry.conversationErr == "" && entry.appServer && time.Now().Before(entry.agentStartedAt.Add(heldCodexWait))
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

// bootPrompt takes the oldest message held for run's Standard session out
// of the hold, to ride as the prompt of the command its new sandbox boots,
// and returns its room message id and text. The message is taken for the
// agent first, which its row then says; one the take refuses is told why
// and the next is tried.
// settle is told once whether the agent's command took it: it then counts
// as delivered, and otherwise is given back to the front of the hold, which
// its row says again, or told why the give-back was refused. It reports
// false while the row of a given-back message does not say why it waits.
func (s *Scheduler) bootPrompt(run domain.RunID) (message, text string, settle func(rode bool) bool) {
	for {
		s.parkedMu.Lock()
		q := s.parked[run]
		// No command can carry a NUL byte: such a message waits for the agent's
		// terminal, as one sent while it runs does.
		if q == nil || q.draining || len(q.prompts) == 0 || strings.ContainsRune(q.prompts[0].prompt.TextWithAttachments(), 0) {
			s.parkedMu.Unlock()
			return "", "", func(bool) bool { return true }
		}
		p := q.prompts[0]
		q.prompts = q.prompts[1:]
		s.parkedMu.Unlock()
		id := p.prompt.MessageID
		s.changedHold(run, id)
		if err := s.take(id); err != nil {
			s.dropEmptyHold(run)
			if p.delivered != nil {
				p.delivered(err)
			}
			continue
		}
		s.changedHold(run, id)
		var (
			once  sync.Once
			saved bool
		)
		return id, p.prompt.TextWithAttachments(), func(rode bool) bool {
			once.Do(func() { saved = s.settleBoot(run, p, rode) })
			return saved
		}
	}
}

// settleBoot settles p, which bootPrompt took for the command of run's new
// agent, once that command took it or not, and reports what settle does.
func (s *Scheduler) settleBoot(run domain.RunID, p parkedPrompt, rode bool) bool {
	id := p.prompt.MessageID
	var refused error
	switch {
	case rode:
		s.confirm(id)
	case id != "":
		refused = s.giveBack(id)
	}
	if rode || refused != nil {
		s.dropEmptyHold(run)
		if p.delivered != nil {
			p.delivered(refused)
		}
		return true
	}
	s.parkedMu.Lock()
	if q := s.parked[run]; q == nil {
		s.parked[run] = &parked{prompts: []parkedPrompt{p}}
	} else {
		q.prompts = append([]parkedPrompt{p}, q.prompts...)
	}
	s.parkedMu.Unlock()
	return s.changedHold(run, id)
}

// dropEmptyHold removes run's hold once nothing is left in it: an empty hold
// left behind would keep every later prompt.
func (s *Scheduler) dropEmptyHold(run domain.RunID) {
	s.parkedMu.Lock()
	defer s.parkedMu.Unlock()
	if q := s.parked[run]; q != nil && len(q.prompts) == 0 && !q.draining {
		delete(s.parked, run)
	}
}

// deliverParked hands p's prompts to run's agent in order. Those left when
// the conversation is shut again stay parked, and so does one a terminal
// did not take.
func (s *Scheduler) deliverParked(run domain.RunID, p *parked) {
	waited := false
	for {
		s.parkedMu.Lock()
		// Read under the hold's lock: the unpark that follows a change
		// after this read finds draining cleared.
		if len(p.prompts) == 0 || s.shut(run) {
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
			return
		}
		next := p.prompts[0]
		s.mu.Lock()
		entry := s.runs[run]
		enhanced := entry != nil && entry.launchMode != domain.LaunchTUI
		codex := entry != nil && !enhanced && entry.appServer && next.member != nil
		var deadline time.Time
		if codex {
			deadline = entry.agentStartedAt.Add(heldCodexWait)
		}
		s.mu.Unlock()
		// The message stays held, and can be taken back, while Codex's
		// connection comes up.
		if codex && !waited {
			s.parkedMu.Unlock()
			s.appServer.awaitConversation(entry, deadline, func() bool { return s.shut(run) })
			waited = true
			continue
		}
		// A stopping server leaves them held: the next one holds them again
		// from their rows.
		if codex && s.superCtx.Err() != nil {
			p.draining = false
			s.parkedMu.Unlock()
			return
		}
		p.prompts = p.prompts[1:]
		s.startTransfer(run)
		s.parkedMu.Unlock()
		func() {
			defer s.endTransfer(run)
			s.changedHold(run, next.prompt.MessageID)
			switch {
			case codex:
				s.appServer.deliverHeld(next, deadline)
			// The session's mode now, not when the prompt was held: after a
			// switch to Enhanced the terminal runs a login shell.
			case next.member == nil || enhanced:
				if next.member != nil {
					if err := s.endRunWaits(next.ctx, run, "a person sent a new prompt"); err != nil {
						if next.delivered != nil {
							next.delivered(err)
						}
						return
					}
				}
				s.acp.deliverHeld(next.ctx, next.run, next.prompt, next.steer, next.delivered)
			case !s.typeHeld(next):
				s.parkedMu.Lock()
				p.prompts = append([]parkedPrompt{next}, p.prompts...)
				s.parkedMu.Unlock()
			}
		}()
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
// it is done with it: written, or failed. The message is taken, the
// terminal read and the message typed under admit, the session's control
// admission, which protecting the session also holds. A terminal that runs a
// shell takes nothing: the message waits again and the prompt is the
// caller's to keep, once the record says so. While the agent reports a
// request open in the terminal, the message is refused: typed there, it
// would answer the request. The record is brought in step
// outside admit, which a mode switch takes while it holds the session's
// lifecycle lock.
func (s *Scheduler) typePrompt(ctx context.Context, entry *supervised, p parkedPrompt, admit func(func() error) error) (bool, error) {
	standard, err := s.settleTyped(ctx, entry)
	if err != nil {
		return false, fmt.Errorf("%w: %w", domain.ErrPromptNotSent, err)
	}
	id, typed, stale := p.prompt.MessageID, false, false
	err = admit(func() error {
		s.mu.Lock()
		codex := entry.appServer
		s.mu.Unlock()
		if codex {
			return codexapp.ErrNoConversation
		}
		if takeErr := s.take(id); takeErr != nil {
			return takeErr
		}
		if standard {
			runs, agrees, readErr := s.readTyped(ctx, entry)
			if readErr != nil || !runs {
				stale = readErr == nil && !agrees
				if readErr != nil {
					readErr = fmt.Errorf("%w: %w", domain.ErrPromptNotSent, readErr)
				}
				if id == "" {
					return readErr
				}
				return errors.Join(readErr, s.giveBack(id))
			}
			s.mu.Lock()
			asks := len(entry.pendingInputs) != 0
			s.mu.Unlock()
			if asks {
				if id == "" {
					return errWaitsInTerminal
				}
				return errors.Join(errWaitsInTerminal, s.giveBack(id))
			}
		}
		typed = true
		if injectErr := s.cfg.PTY.Inject(ctx, ptyhost.RunSession(p.run.ID), p.member.DisplayName, p.member.Color, p.prompt.TextWithAttachments(), harness.SubmitSequence(p.run.Harness)); injectErr != nil {
			return injectErr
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
		if typed, err := s.typePrompt(ctx, entry, p, func(f func() error) error { return f() }); typed || err != nil {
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
			if typed, err = s.typePrompt(p.ctx, entry, p, s.admit(p.run.ID)); err == nil && !typed {
				return false
			}
		}
	}
	if p.delivered != nil {
		p.delivered(err)
	}
	return true
}
