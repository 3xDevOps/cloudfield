package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// takeTimeout bounds the store write that hands a person's message to the
// agent, which some hand-overs make under a session's lock.
const takeTimeout = 10 * time.Second

// take records that room message id is handed to its session's agent now,
// right before the write to the agent: a person's message reaches the agent
// only once this returns nil. An empty id is the server's own prompt.
func (s *Scheduler) take(id string) error {
	if id == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), takeTimeout)
	defer cancel()
	taken, err := s.cfg.Store.TakeRoomMessage(ctx, id)
	switch {
	case err != nil:
		return fmt.Errorf("%w: %w", acphost.ErrNotTaken, err)
	case !taken:
		return acphost.ErrNotTaken
	}
	return nil
}

// confirm records that the write handing room message id to its agent is
// done. One left taken reads uncertain after a server exit.
func (s *Scheduler) confirm(id string) {
	if id == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), takeTimeout)
	defer cancel()
	err := s.cfg.Store.ConfirmRoomMessage(ctx, id)
	// Only the receipt is retried. A committed write no longer matches
	// the store's taken-message condition.
	if err != nil && ctx.Err() == nil {
		err = s.cfg.Store.ConfirmRoomMessage(ctx, id)
	}
	if err != nil {
		slog.Warn("scheduler: record a message written to its agent", "message", id, "error", err)
	}
}

// giveBack has room message id, which take let through and the agent did
// not get, wait for the agent again; store.ErrProtected once its session is
// protected and its sender may not reach it.
func (s *Scheduler) giveBack(id string) error {
	ctx, cancel := context.WithTimeout(context.Background(), takeTimeout)
	defer cancel()
	waits, err := s.cfg.Store.GiveBackRoomMessage(ctx, id)
	switch {
	case err != nil:
		return fmt.Errorf("%w: %w", acphost.ErrNotTaken, err)
	case !waits:
		return acphost.ErrNotTaken
	}
	return nil
}

// admit runs a hand-over under run's control admission, which protecting
// the session also holds.
func (s *Scheduler) admit(run domain.RunID) func(func() error) error {
	if s.cfg.Control == nil {
		return func(f func() error) error { return f() }
	}
	return func(f func() error) error { return s.cfg.Control.Admit(string(run), f) }
}

// transfer is the hand-overs of a run's prompts under way: n of them, and
// the messages LetGoMessages let go of meanwhile.
type transfer struct {
	n     int
	letGo []string
}

// startTransfer records that a hand-over of run's prompts from one of its
// holders to the next begins. The caller holds the lock of the holder the
// prompts leave, so LetGoMessages finds each in that holder or the
// hand-over.
func (s *Scheduler) startTransfer(run domain.RunID) {
	s.transferMu.Lock()
	defer s.transferMu.Unlock()
	if s.transfers == nil {
		s.transfers = map[domain.RunID]*transfer{}
	}
	t := s.transfers[run]
	if t == nil {
		t = &transfer{}
		s.transfers[run] = t
	}
	t.n++
}

// endTransfer records that a hand-over startTransfer began put its prompts
// in their next holder, and lets go there of the messages LetGoMessages let
// go of meanwhile. The caller holds no holder's lock.
func (s *Scheduler) endTransfer(run domain.RunID) {
	s.transferMu.Lock()
	t := s.transfers[run]
	t.n--
	s.transfersEnded++
	letGo := t.letGo
	if t.n == 0 {
		delete(s.transfers, run)
	}
	s.transferMu.Unlock()
	if len(letGo) > 0 {
		s.LetGoMessages(run, letGo)
	}
}

// LetGoMessages takes the room messages ids names out of what run's session
// holds for the agent: queued behind the agent's turn, kept while the
// session was saved or its launch opens it, or kept for its sandbox or
// conversation. Each sender's callback is told it did not reach the agent.
// Protecting a session calls it once their rows are cancelled, so that
// nothing waits on them. A message on its way between two holders is let
// go once it reaches the second. It reports whether it found any in a
// holder.
func (s *Scheduler) LetGoMessages(run domain.RunID, ids []string) bool {
	tags := map[string]bool{}
	for _, id := range ids {
		tags[id] = true
	}
	found := false
	for {
		s.transferMu.Lock()
		ended := s.transfersEnded
		s.transferMu.Unlock()
		for _, q := range s.acp.letGoBehind(run, tags) {
			q.NotTaken()
			found = true
		}
		for _, h := range s.acp.letGoOpening(run, tags) {
			if h.drop != nil {
				h.drop(acphost.ErrNotTaken)
			}
			found = true
		}
		for _, p := range s.letGoParked(run, tags) {
			if p.delivered != nil {
				p.delivered(acphost.ErrNotTaken)
			}
			found = true
		}
		if sess := s.acp.session(run); sess != nil && sess.LetGo(tags) {
			found = true
		}
		// A hand-over under way lets go of them at its end; one that ended
		// since the first holder was read may have put them in a holder read
		// before then, so the holders are read again.
		s.transferMu.Lock()
		again := s.transfersEnded != ended
		if t := s.transfers[run]; t != nil && !again {
			t.letGo = append(t.letGo, ids...)
		}
		s.transferMu.Unlock()
		if !again {
			return found
		}
	}
}

// letGoParked takes the messages tags names out of the prompts parked for
// run.
func (s *Scheduler) letGoParked(run domain.RunID, tags map[string]bool) []parkedPrompt {
	s.parkedMu.Lock()
	defer s.parkedMu.Unlock()
	q := s.parked[run]
	if q == nil {
		return nil
	}
	var taken, kept []parkedPrompt
	for _, p := range q.prompts {
		if p.prompt.MessageID != "" && tags[p.prompt.MessageID] {
			taken = append(taken, p)
		} else {
			kept = append(kept, p)
		}
	}
	q.prompts = kept
	// An empty hold left behind would keep every later prompt.
	if len(kept) == 0 && !q.draining {
		delete(s.parked, run)
	}
	return taken
}

// letGoOpening takes the messages tags names out of the prompts held while
// run's launch opens its session.
func (d *acpDriver) letGoOpening(run domain.RunID, tags map[string]bool) []heldOpen {
	d.mu.Lock()
	defer d.mu.Unlock()
	o := d.opening[run]
	if o == nil {
		return nil
	}
	var taken []heldOpen
	o.held = slices.DeleteFunc(o.held, func(h heldOpen) bool {
		if h.tag == "" || !tags[h.tag] {
			return false
		}
		taken = append(taken, h)
		return true
	})
	return taken
}

// letGoBehind takes the messages tags names out of the prompts a save took
// off run's queue.
func (d *acpDriver) letGoBehind(run domain.RunID, tags map[string]bool) []acphost.Queued {
	d.mu.Lock()
	defer d.mu.Unlock()
	var taken, kept []acphost.Queued
	for _, q := range d.behind[run] {
		if q.Tag() != "" && tags[q.Tag()] {
			taken = append(taken, q)
		} else {
			kept = append(kept, q)
		}
	}
	if len(kept) == 0 {
		delete(d.behind, run)
	} else {
		d.behind[run] = kept
	}
	return taken
}
