package scheduler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

func (s *Scheduler) checkCompute() error {
	if s.rebooting.Load() {
		return errors.New("server preparing to reboot")
	}
	return s.cfg.Operator.CheckStart()
}

// PrepareReboot keeps admission closed until restart on success. An
// incomplete save leaves the session recoverable and the caller can retry.
// With scoped sessions nothing is saved: stopForOperator.
func (s *Scheduler) PrepareReboot(ctx context.Context) error {
	if !s.rebooting.CompareAndSwap(false, true) {
		return errors.New("already preparing to reboot")
	}
	if err := s.SleepForOperator(ctx); err != nil {
		s.rebooting.Store(false)
		return err
	}
	return nil
}

func (s *Scheduler) SleepForOperator(ctx context.Context) error {
	select {
	case <-s.RecoveryReady():
	case <-ctx.Done():
		return ctx.Err()
	}
	reboot := s.rebooting.Load()
	if reboot {
		if busy := s.Busy(ctx); busy.Unknown || busy.Starting > 0 {
			return errors.New("cannot confirm all starts finished")
		}
	}
	s.dropSpares(ctx, true, nil)
	s.mu.Lock()
	entries := make([]*supervised, 0, len(s.runs))
	for _, e := range s.runs {
		entries = append(entries, e)
	}
	s.mu.Unlock()
	memory := s.vmMemoryUse(ctx)
	var failures []error
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !reboot {
			if !s.cfg.Operator.Paused() {
				break
			}
			s.mu.Lock()
			_, vm := s.saver(e.containerID)
			paused := e.personPaused || e.gone || e.asleepSaved || !vm && (e.paused || !e.asleepSince.IsZero())
			s.mu.Unlock()
			if paused {
				continue
			}
			if !vm {
				if err := s.Pause(ctx, e.runID, ""); err != nil {
					failures = append(failures, fmt.Errorf("pause session %s: %w", e.runID, err))
				}
				continue
			}
		}
		if err := s.saveForOperator(ctx, e, memory); err != nil {
			failures = append(failures, fmt.Errorf("save session %s: %w", e.runID, err))
		}
	}
	return errors.Join(failures...)
}

func (s *Scheduler) saveForOperator(ctx context.Context, e *supervised, memory map[runtime.ID]uint64) error {
	if !e.lifecycleMu.TryLock() {
		return errStayAwake
	}
	defer e.lifecycleMu.Unlock()
	s.mu.Lock()
	cid := e.containerID
	if s.runs[e.runID] != e || e.gone {
		s.mu.Unlock()
		return nil
	}
	if e.sleeping || e.waking != nil || e.endingLocked() || e.finalizing || s.captureJobRunningLocked(e.runID) || s.guestsNeeded[cid] > 0 {
		s.mu.Unlock()
		return errStayAwake
	}
	if e.asleepSaved {
		// A failed sidecar write can leave the saved flag set only in memory.
		var err error
		if s.rebooting.Load() {
			err = s.writeSidecar(e.sidecar())
		}
		s.mu.Unlock()
		return err
	}
	asleep := !e.asleepSince.IsZero()
	running := e.asleepRunning
	if !s.rebooting.Load() && time.Since(e.saveFailedAt) < 30*time.Second {
		s.mu.Unlock()
		return errStayAwake
	}
	s.mu.Unlock()
	if asleep && !running {
		info, err := s.cfg.Runtime.Inspect(ctx, cid)
		if errors.Is(err, runtime.ErrNotFound) || err == nil && info.Exited {
			return nil
		}
		if err != nil {
			return err
		}
	}
	if s.cfg.ScopedSessions {
		return s.stopForOperator(ctx, e, asleep)
	}
	saver, ok := s.saver(cid)
	if !ok {
		return errors.New("runtime cannot save a session VM")
	}
	if n := memory[cid]; n > 0 && !s.saveFits(memoryCandidate{e: e, memory: n}) {
		return errors.New("no space to save VM")
	}
	if asleep {
		if err := s.saveAsleepRunning(ctx, e); err != nil {
			return err
		}
		s.mu.Lock()
		saved := e.asleepSaved
		s.mu.Unlock()
		if !saved {
			return errStayAwake
		}
		return nil
	}
	s.mu.Lock()
	if s.runs[e.runID] != e || e.waking != nil || e.sleeping || s.guestsNeeded[cid] > 0 || e.endingLocked() || s.captureJobRunningLocked(e.runID) {
		s.mu.Unlock()
		return errStayAwake
	}
	e.sleeping = true
	e.sleepDone = make(chan struct{})
	s.mu.Unlock()
	if err := s.markAsleep(e, time.Now().UTC()); err != nil {
		s.endSleep(e, false)
		return err
	}
	// Unlike a memory-pressure save this sets no automatic wake marker.
	frozen := s.freezeToSave(e, cid)
	defer s.endFrozenSave(e, cid)
	return s.saveMarked(ctx, e, saver, frozen)
}
