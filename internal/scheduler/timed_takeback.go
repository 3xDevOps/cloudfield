package scheduler

import (
	"context"
	"errors"
	"log/slog"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// putBackTaken returns entry's sandbox cid to sleep once its timed release
// was taken back, before the end lets go of its capture boot. The end
// stopped the agent and the terminals, so this server is attached to
// nothing in the sandbox, and made the branch's name final, which wasFinal
// says it was before. A VM the end booted holds its memory again: the
// restore of its saved memory, or the start of its halted vCPUs, ran its
// guest with the session frozen. It is halted and recorded asleep in
// memory, which the host's memory counts, and which the unload sweep saves
// once no operator hold keeps it halted. A VM the end started from its
// disks runs none of the session's processes: it is stopped, and the next
// wake starts it from its disks. Caller holds entry.lifecycleMu.
func (s *Scheduler) putBackTaken(ctx context.Context, entry *supervised, cid runtime.ID, wasFinal bool) {
	run := entry.runID
	s.mu.Lock()
	taken := s.runs[run] == entry && entry.end == nil
	s.mu.Unlock()
	if !taken {
		return
	}
	entry.branchMu.Lock()
	entry.branchFinal = wasFinal
	entry.branchMu.Unlock()
	saver, vm := s.saver(cid)
	if !vm {
		return
	}
	info, err := s.cfg.Runtime.Inspect(ctx, cid)
	if errors.Is(err, runtime.ErrNotFound) {
		return
	}
	if err != nil {
		slog.Warn("scheduler: read the VM of a timed release taken back", "run", run, "error", err)
		return
	}
	if cold, ok := s.cfg.Runtime.(runtime.ColdCaptureRuntime); ok && !info.Exited && cold.CaptureCold(cid) {
		if err = s.cfg.Runtime.Stop(ctx, cid, s.cfg.StopGrace); err != nil {
			slog.Warn("scheduler: stop the VM a timed release started from its disks", "run", run, "error", err)
		} else {
			info.Exited = true
		}
	}
	inMemory, halted, saved := !info.Exited, false, false
	if inMemory {
		halted = s.haltTaken(ctx, entry, cid)
	} else {
		n, savedErr := saver.SavedMemory(ctx, cid)
		if savedErr != nil {
			slog.Warn("scheduler: read the saved memory of a timed release taken back", "run", run, "error", savedErr)
			return
		}
		saved = n > 0
	}
	s.mu.Lock()
	if s.runs[run] == entry && entry.end == nil {
		entry.asleepSaved, entry.asleepRunning, entry.asleepHalted, entry.asleepHeld = saved, inMemory, halted, false
		if inMemory {
			entry.paused = true
		}
		if err = s.writeSidecar(entry.sidecar()); err != nil {
			slog.Warn("scheduler: record the sleep of a timed release taken back", "run", run, "error", err)
		}
	}
	s.mu.Unlock()
	s.publishSleep(entry)
}

// haltTaken stops the vCPUs of entry's running VM cid, and reports whether
// they are stopped. One the memory brake froze is not asked: a frozen
// monitor answers nothing until the call times out.
func (s *Scheduler) haltTaken(ctx context.Context, entry *supervised, cid runtime.ID) bool {
	vms, ok := s.cfg.Runtime.(runtime.HaltRuntime)
	if !ok || s.vmFrozen(cid) {
		return false
	}
	if vms.Halted(ctx, cid) {
		return true
	}
	if err := vms.Halt(ctx, cid); err != nil {
		slog.Warn("scheduler: halt the VM of a timed release taken back", "run", entry.runID, "error", err)
		return false
	}
	return true
}
