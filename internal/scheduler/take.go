package scheduler

import (
	"context"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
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

// giveBack has room message id, which take let through and the agent did
// not get, wait for the agent again; store.ErrProtected once its session is
// protected.
func (s *Scheduler) giveBack(id string) error {
	ctx, cancel := context.WithTimeout(context.Background(), takeTimeout)
	defer cancel()
	waits, err := s.cfg.Store.GiveBackRoomMessage(ctx, id)
	switch {
	case err != nil:
		return fmt.Errorf("%w: %w", acphost.ErrNotTaken, err)
	case !waits:
		return fmt.Errorf("%w: %w", acphost.ErrNotTaken, store.ErrProtected)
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

// LetGoMessages takes the messages people sent run out of what its session
// holds for the agent: queued behind the agent's turn, kept while the
// session was saved, or kept for its sandbox or conversation. Each sender's
// callback is told none reached the agent. Protecting a session calls it
// once their rows are cancelled, so that nothing waits on them.
func (s *Scheduler) LetGoMessages(run domain.RunID) {
	if sess := s.acp.session(run); sess != nil {
		sess.LetGo()
	}
	for _, q := range s.acp.letGoBehind(run) {
		q.NotTaken()
	}
	for _, p := range s.letGoParked(run) {
		if p.delivered != nil {
			p.delivered(acphost.ErrNotTaken)
		}
	}
}

// letGoParked takes the messages people sent run out of the prompts parked
// for it.
func (s *Scheduler) letGoParked(run domain.RunID) []parkedPrompt {
	s.parkedMu.Lock()
	defer s.parkedMu.Unlock()
	q := s.parked[run]
	if q == nil {
		return nil
	}
	var taken, kept []parkedPrompt
	for _, p := range q.prompts {
		if p.prompt.MessageID != "" {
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

// letGoBehind takes the messages people sent run out of the prompts a save
// took off its queue.
func (d *acpDriver) letGoBehind(run domain.RunID) []acphost.Queued {
	d.mu.Lock()
	defer d.mu.Unlock()
	var taken, kept []acphost.Queued
	for _, q := range d.behind[run] {
		if q.Tag() != "" {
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
