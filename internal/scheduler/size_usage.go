package scheduler

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// sizeUsage is the sessions whose VM the usage ledger counts as holding
// its size now.
type sizeUsage struct {
	mu   sync.Mutex
	open map[domain.RunID]bool
}

// recordsSizes reports whether the usage ledger gets size changes and the
// time a session VM holds its size.
func (s *Scheduler) recordsSizes() bool {
	return s.cfg.AwakeChanged != nil && len(s.cfg.Sizes) > 0
}

// sizesHeld lists the open sessions whose VM holds memory: one that runs,
// and one paused or asleep in memory. A VM saved to disk or stopped holds
// none.
func (s *Scheduler) sizesHeld() map[domain.RunID]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	held := map[domain.RunID]bool{}
	for run, e := range s.runs {
		if e.gone || !e.status.Live() {
			continue
		}
		if _, vm := s.saver(e.containerID); vm && (e.asleepSince.IsZero() || e.asleepRunning || e.asleepHeld) {
			held[run] = true
		}
	}
	return held
}

func (s *Scheduler) heldSize(ctx context.Context, run domain.RunID) (string, error) {
	op, err := s.cfg.Store.HeldSizeOp(ctx, run)
	if errors.Is(err, store.ErrNotFound) {
		return launchSize, nil
	}
	if err != nil {
		return "", err
	}
	return op.ToSize, nil
}

// observeSizes starts the ledger's clock of each session VM that came to
// hold memory and ends that of each that gave it up. A clock that could not
// be written is written at the next look.
func (s *Scheduler) observeSizes(ctx context.Context) {
	if !s.recordsSizes() {
		return
	}
	held := s.sizesHeld()
	s.sizeUse.mu.Lock()
	defer s.sizeUse.mu.Unlock()
	if s.sizeUse.open == nil {
		s.sizeUse.open = map[domain.RunID]bool{}
	}
	now := s.cfg.Now()
	for run := range s.sizeUse.open {
		if held[run] {
			continue
		}
		if err := s.cfg.Store.RecordSizeHeld(ctx, run, "", now); err != nil {
			slog.Warn("scheduler: end the time a session held its size", "run", run, "error", err)
			continue
		}
		delete(s.sizeUse.open, run)
	}
	for run := range held {
		if s.sizeUse.open[run] {
			continue
		}
		size, err := s.heldSize(ctx, run)
		if err == nil {
			err = s.cfg.Store.RecordSizeHeld(ctx, run, size, now)
		}
		if err != nil {
			slog.Warn("scheduler: start the time a session holds its size", "run", run, "error", err)
			continue
		}
		s.sizeUse.open[run] = true
	}
}

// recoverSizeUsage reconciles the ledger's clocks with the session VMs a
// server restart left holding memory, once the size changes it cut short
// are settled. A server that does not record sizes ends every clock.
func (s *Scheduler) recoverSizeUsage(ctx context.Context) {
	var inventory map[domain.RunID]string
	open := map[domain.RunID]bool{}
	if s.recordsSizes() {
		inventory = map[domain.RunID]string{}
		for run := range s.sizesHeld() {
			size, err := s.heldSize(ctx, run)
			if err != nil {
				slog.Warn("scheduler: read the size a session's VM holds", "run", run, "error", err)
				return
			}
			inventory[run], open[run] = size, true
		}
	}
	if err := s.cfg.Store.RecoverSizeUsage(ctx, inventory, s.cfg.Now()); err != nil {
		slog.Warn("scheduler: reconcile the time sessions held their sizes", "error", err)
		return
	}
	s.sizeUse.mu.Lock()
	s.sizeUse.open = open
	s.sizeUse.mu.Unlock()
}
