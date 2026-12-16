package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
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
	if err := s.cfg.Store.ConfirmRoomMessage(ctx, id); err != nil {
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

// LetGoMessages takes the room messages ids names out of what run's session
// holds for the agent: queued behind the agent's turn, kept while the
// session was saved or its launch opens it, or kept for its sandbox or
// conversation. Each sender's callback is told it did not reach the agent.
// Protecting a session calls it once their rows are cancelled, so that
// nothing waits on them. It reports whether it found any.
func (s *Scheduler) LetGoMessages(run domain.RunID, ids []string) bool {
	tags := map[string]bool{}
	for _, id := range ids {
		tags[id] = true
	}
	found := false
	if sess := s.acp.session(run); sess != nil {
		found = sess.LetGo(tags)
	}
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
	return found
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
