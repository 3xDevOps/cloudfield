package scheduler

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// sizeUsage is the sessions whose VM the usage ledger counts as holding
// its size now. mu also orders the looks at the sessions, so an older look
// is never written after a newer one.
type sizeUsage struct {
	mu   sync.Mutex
	open map[domain.RunID]bool
	// removed is the sandbox of each session that was removed and that the
	// session's entry may still name.
	removed map[domain.RunID]runtime.ID
	// due is set once the size changes a restart cut short are settled;
	// recovered once the ledger's clocks were reconciled after it.
	due, recovered bool
}

// recordsSizes reports whether the usage ledger gets size changes and the
// time a session VM holds its size.
func (s *Scheduler) recordsSizes() bool {
	return s.cfg.AwakeChanged != nil && len(s.cfg.Sizes) > 0
}

// sizesHeld lists the sessions whose VM holds memory, each with that VM:
// one that runs, and one paused or asleep in memory. A VM saved to disk or
// stopped holds none, and a spare is no session yet.
func (s *Scheduler) sizesHeld() map[domain.RunID]runtime.ID {
	s.mu.Lock()
	defer s.mu.Unlock()
	held := map[domain.RunID]runtime.ID{}
	for run, e := range s.runs {
		if e.gone || e.spare != nil || e.status.Terminal() {
			continue
		}
		if _, vm := s.saver(e.containerID); vm && (e.asleepSince.IsZero() || e.asleepRunning || e.asleepHeld) {
			held[run] = e.containerID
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
// be written is written at the next look, as is the reconciliation a server
// start owes. The caller does not hold s.mu.
func (s *Scheduler) observeSizes(ctx context.Context) {
	u := &s.sizeUse
	u.mu.Lock()
	defer u.mu.Unlock()
	if !u.due {
		return
	}
	if u.recovered && !s.recordsSizes() {
		return
	}
	held := s.sizesHeld()
	for run, cid := range u.removed {
		if held[run] == cid {
			delete(held, run)
		} else {
			delete(u.removed, run)
		}
	}
	if !u.recovered {
		s.recoverSizeUsageLocked(ctx, held)
		return
	}
	now := s.cfg.Now()
	for run := range u.open {
		if _, holds := held[run]; holds {
			continue
		}
		if err := s.cfg.Store.RecordSizeHeld(ctx, run, "", now); err != nil {
			slog.Warn("scheduler: end the time a session held its size", "run", run, "error", err)
			continue
		}
		delete(u.open, run)
	}
	for run := range held {
		if u.open[run] {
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
		u.open[run] = true
	}
}

// sizeLost ends the size and its clock before run can get another sandbox.
// Caller holds the session's lifecycle lock.
func (s *Scheduler) sizeLost(ctx context.Context, run domain.RunID, cid runtime.ID) {
	s.returnSize(ctx, run, cid, true)
	if err := s.HideSizeRequests(ctx, run); err != nil {
		slog.Warn("scheduler: withdraw the size requests of a removed sandbox", "run", run, "error", err)
	}
	if !s.recordsSizes() {
		return
	}
	u := &s.sizeUse
	u.mu.Lock()
	if u.removed == nil {
		u.removed = map[domain.RunID]runtime.ID{}
	}
	u.removed[run] = cid
	u.mu.Unlock()
	s.observeSizes(ctx)
}

// recoverSizeUsage reconciles the ledger's clocks with the session VMs a
// server restart left holding memory, once the size changes it cut short
// are settled.
func (s *Scheduler) recoverSizeUsage(ctx context.Context) {
	s.sizeUse.mu.Lock()
	s.sizeUse.due = true
	s.sizeUse.mu.Unlock()
	s.observeSizes(ctx)
}

// recoverSizeUsageLocked is recoverSizeUsage for the VMs held. A server
// that does not record sizes ends every clock. Caller holds s.sizeUse.mu.
func (s *Scheduler) recoverSizeUsageLocked(ctx context.Context, held map[domain.RunID]runtime.ID) {
	var inventory map[domain.RunID]string
	open := map[domain.RunID]bool{}
	if s.recordsSizes() {
		inventory = map[domain.RunID]string{}
		for run := range held {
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
	s.sizeUse.open, s.sizeUse.recovered = open, true
}
