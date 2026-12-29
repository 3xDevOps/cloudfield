package scheduler

import (
	"context"
	"errors"
	"log/slog"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// recoverAsleep adopts an open run whose sidecar says it is asleep, and
// reports false when its container is gone, which the caller handles as
// for any run.
func (s *Scheduler) recoverAsleep(ctx context.Context, r *domain.Run, sc sidecar) bool {
	cid := runtime.ID(sc.ContainerID)
	info, err := s.cfg.Runtime.Inspect(ctx, cid)
	if errors.Is(err, runtime.ErrNotFound) {
		return false
	}
	// An open session's VM the last server halted in memory stays there: a
	// wake resumes it and reattaches, and the sleep sweep or the memory guard
	// saves it. One the brake also froze is not asked: a frozen monitor
	// answers nothing until the call times out.
	running := err == nil && !info.Exited && sc.MemorySaved == 0
	vms, halts := s.cfg.Runtime.(runtime.HaltRuntime)
	halted := running && halts && !sc.Retained && !s.vmFrozen(cid) && vms.Halted(ctx, cid)
	// A restart during the take-up of a VM that sleeps with a request found
	// it running: a save would end the connection the request is pending on.
	if sc.AsleepCard && running && halts && !halted && !sc.Retained && !s.vmFrozen(cid) {
		halted = vms.Halt(ctx, cid) == nil
	}
	// Installed without waiting on or attaching to the container.
	entry := s.installAsleep(r, sc, halted, false)
	// Started by hand while the server was down, or a VM whose save the
	// restart interrupted: this process holds none of its streams. A VM the
	// memory guard marked to wake, one it was saving or the brake left
	// frozen, is the guard's to save frozen or wake: a save here would let
	// it run first.
	if entry != nil && running && !halted {
		s.stopRecoveredAsleep(ctx, entry)
	}
	return true
}

// installAsleep makes this server the owner of a session asleep, and
// returns nil when it has one already. With hold the caller gets the owner
// with its lifecycleMu locked.
func (s *Scheduler) installAsleep(r *domain.Run, sc sidecar, halted, hold bool) *supervised {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs[r.ID] != nil || s.pending[r.ID] != nil {
		return nil
	}
	entry := s.entryFromSidecar(r, sc)
	entry.paused, entry.asleepRunning, entry.asleepHalted = true, halted, halted
	entry.asleepCard = sc.AsleepCard
	if hold {
		entry.lifecycleMu.Lock()
	}
	s.runs[r.ID] = entry
	s.syncRunUserReservationsLocked()
	return entry
}

// stopRecoveredAsleep stops the running container of a run recovery adopted
// asleep, or saves its VM, as it stands if a server left it frozen: the
// brake thaws a VM whose lifecycle lock is held. A VM whose memory does not
// fit on the data disk, as saveFits rules, stays as it is, for the memory
// guard to save or a wake to resume, as does one whose save fails. A
// Standard container with no saver is frozen instead, as startAsleep thaws
// it. A wake or Relaunch that won the lifecycle lock first
// and started the container on purpose keeps it running.
func (s *Scheduler) stopRecoveredAsleep(ctx context.Context, entry *supervised) {
	s.mu.Lock()
	cid := entry.containerID
	s.mu.Unlock()
	frozen := s.vmFrozen(cid)
	entry.lifecycleMu.Lock()
	defer entry.lifecycleMu.Unlock()
	s.mu.Lock()
	asleep, standard := s.runs[entry.runID] == entry && !entry.asleepSince.IsZero(), entry.launchMode == domain.LaunchTUI
	s.mu.Unlock()
	if !asleep {
		return
	}
	saver, saves := s.entrySaver(entry)
	if s.cfg.ScopedSessions && (frozen || saves) {
		s.pauseRecoveredAsleep(ctx, entry, cid, frozen)
		return
	}
	if frozen || saves {
		err := errors.New("its memory is unknown or does not fit on the data disk; the memory guard saves it once it fits and the host is short of memory, and a wake resumes it")
		if saving, fits := s.recoveredSaveFits(ctx, entry); fits {
			if frozen {
				err = s.saveAsleepRunning(ctx, entry)
			} else {
				err = s.saveRecoveredAsleep(ctx, entry, saver)
			}
			saving()
		}
		if err != nil {
			slog.Warn("scheduler: save a sleeping session's VM; it stays running", "run", entry.runID, "error", err)
		}
		s.mu.Lock()
		entry.asleepRunning = !entry.asleepSaved
		s.mu.Unlock()
		// Until here the run read as asleep with its processes stopped.
		s.publishSleep(entry)
		return
	}
	if standard {
		info, err := s.cfg.Runtime.Inspect(ctx, cid)
		if err == nil && !info.Paused {
			err = s.cfg.Runtime.Pause(ctx, cid)
		}
		if err != nil {
			slog.Warn("scheduler: freeze a sleeping session's container", "run", entry.runID, "error", err)
		}
		return
	}
	if err := s.stopLeftoverAsleep(ctx, entry); err != nil {
		slog.Warn("scheduler: stop a sleeping session's container", "run", entry.runID, "error", err)
	}
}

// stopLeftoverAsleep finishes a sleep a crash interrupted: it removes the
// browser companion and stops the container. Caller holds
// entry.lifecycleMu.
func (s *Scheduler) stopLeftoverAsleep(ctx context.Context, entry *supervised) error {
	s.mu.Lock()
	cid := entry.containerID
	entry.sleepGen++
	s.mu.Unlock()
	// A companion left behind holds no agent: the container still stops,
	// and the next Browser call removes the companion or reports why not.
	if err := s.removeDevelopmentBrowser(ctx, entry.runID); err != nil {
		s.mu.Lock()
		entry.browserLeft = true
		s.mu.Unlock()
	}
	return s.stopSandbox(ctx, entry, cid)
}
