package scheduler

import (
	"cmp"
	"context"
	"log/slog"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// adoptEnding installs session r's record sc, which an earlier server left,
// with its end due: the end recorded there, from the step it reached, or
// for an ended session that recorded none, one that saves its sandbox's
// work and removes it. The end owns the capture and the removal a record
// still owes. Nothing runs here; drainOne starts it. The caller holds s.mu
// and found no record of r installed.
func (s *Scheduler) adoptEnding(r *domain.Run, sc sidecar) *supervised {
	if sc.Ending == nil {
		sc.Ending = &endIntent{Kind: endKindEnding, Outcome: r.Status, Reason: r.Reason, Prefix: commitPrefix(r.Status), Step: protocol.SandboxStepSave, Left: r.Status.Terminal()}
	}
	sc.RunID, sc.WorkspaceID, sc.Mode = string(r.ID), string(r.WorkspaceID), cmp.Or(sc.Mode, r.Mode)
	sc.Starting, sc.EndedBefore = nil, nil
	sc.DestroyPending, sc.EvidencePending = false, false
	entry := s.entryFromSidecar(r, sc)
	s.runs[r.ID] = entry
	s.syncRunUserReservationsLocked()
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		slog.Warn("scheduler: recovery: record the end that waits", "run", r.ID, "error", err)
	}
	return entry
}

// drainOne starts, off the supervisor loop, one end that waits: one an
// earlier server left, or one whose boot or sandbox removal is to be tried
// again. It starts none while an end runs, so ends go one at a time and a
// person's end never waits behind them, nor at a poll where a server
// update applies: an end's boot is a start that would put it back, and the
// next server goes on with the drain. An open session's end goes first,
// then the end whose last try failed longest ago or that never ran, then
// the largest measured sandbox, then the session that started first.
func (s *Scheduler) drainOne(ctx context.Context) {
	s.mu.Lock()
	next, updates := s.nextEndLocked(nil), s.updates
	s.mu.Unlock()
	if next == nil || updates != nil && updates.Waiting(ctx) {
		return
	}
	var size map[runtime.ID]runtime.DiskParts
	if vms, ok := s.cfg.Runtime.(runtime.DiskUseRuntime); ok {
		var err error
		if size, err = vms.DiskUse(ctx); err != nil {
			slog.Warn("scheduler: measure the sandboxes that wait to end", "error", err)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if next = s.nextEndLocked(size); next != nil {
		s.goEndLocked(next)
	}
}

// nextEndLocked is the end that waits and is due that drainOne starts
// next, or nil while an end runs. The caller holds s.mu.
func (s *Scheduler) nextEndLocked(size map[runtime.ID]runtime.DiskParts) *supervised {
	var next *supervised
	for _, e := range s.runs {
		switch {
		case e.endDone != nil:
			return nil
		case e.end == nil || s.cfg.Now().Before(e.end.RetryAt):
		case e.end.WorkerGit != nil && (e.end.WorkerGit.Exited || e.end.gitStaged() && !e.end.StartAfter):
		case next == nil || e.status.Terminal() != next.status.Terminal():
			if next == nil || next.status.Terminal() {
				next = e
			}
		case !e.end.RetryAt.Equal(next.end.RetryAt):
			if e.end.RetryAt.Before(next.end.RetryAt) {
				next = e
			}
		case size[e.containerID].Total() > size[next.containerID].Total() ||
			size[e.containerID].Total() == size[next.containerID].Total() && e.startedAt.Before(next.startedAt):
			next = e
		}
	}
	return next
}

// goEndLocked starts the job of entry's end unless one runs, and returns
// what closes as the job stops; nil when none can start. The caller holds
// s.mu.
func (s *Scheduler) goEndLocked(entry *supervised) <-chan struct{} {
	if entry.endDone != nil {
		return entry.endDone
	}
	if s.superCtx.Err() != nil {
		return nil
	}
	done := s.claimEndLocked(entry)
	if done == nil {
		return nil
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.endJob(entry, done)
		// Disk reclaim below the reclaim line waits for these ends, so the
		// next starts as one finishes; one that did not finish waits for a
		// pass.
		s.mu.Lock()
		finished := s.runs[entry.runID] != entry
		s.mu.Unlock()
		if !finished || s.cfg.MinFreeBytes < 0 {
			return
		}
		if level, ok := s.reclaimLevel(s.superCtx, 100); ok && level.low {
			s.drainOne(s.superCtx)
		}
	}()
	return done
}

// logDrain says once, before any end starts, how many sandboxes and
// checkouts of ended sessions an earlier server left, and what becomes of
// them.
func (s *Scheduler) logDrain(checkouts int) {
	saver, _ := s.cfg.Runtime.(runtime.SaveRuntime)
	var vms, containers int
	s.mu.Lock()
	for _, e := range s.runs {
		switch {
		case e.end == nil || !e.status.Terminal() || e.containerID == "":
		case saver != nil && saver.Saves(e.containerID):
			vms++
		default:
			containers++
		}
	}
	s.mu.Unlock()
	if vms+containers+checkouts == 0 {
		return
	}
	slog.Info("scheduler: recovery: ended sessions left sandboxes and checkouts; each sandbox's work is saved before it is removed, one at a time, and a checkout goes only once its work is on its branch",
		"sandboxes", vms+containers, "vms", vms, "containers", containers, "checkouts", checkouts)
}
