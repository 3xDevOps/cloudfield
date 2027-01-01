package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

func (s *Scheduler) warmWakeOnly(cid runtime.ID) bool {
	vms, ok := s.cfg.Runtime.(runtime.ResidentRuntime)
	return ok && vms.WarmWakeOnly(cid)
}

// haltLive halts an idle open session's VM in memory instead of saving it.
// The agent's session and the diff watch stay attached: a halted guest
// sends them nothing, and the wake only runs the guest again. The terminals
// are let go of as a save lets go of them, so a member who types in one
// reattaches it, which wakes the session. A halt that fails, or one the
// agent started a turn under, takes the terminals up again and the run
// stays awake. Caller holds entry.lifecycleMu, set sleeping and marked the
// run asleep.
func (s *Scheduler) haltLive(ctx context.Context, entry *supervised, vms runtime.HaltRuntime) error {
	if s.agentWorking(entry) {
		return errors.Join(errStayAwake, s.unmarkAsleep(entry))
	}
	s.mu.Lock()
	cid := entry.containerID
	enhanced := entry.acp && entry.launchMode == domain.LaunchACP
	// From here exec and terminal recovery treat the VM as frozen.
	entry.paused = true
	s.mu.Unlock()
	detachErrs, acpDriven := s.detachTerminals(ctx, entry)
	if acpDriven {
		if err := s.cfg.PTY.StopSession(ctx, ptyhost.RunSession(entry.runID)); err != nil && !errors.Is(err, ptyhost.ErrNoSession) {
			detachErrs = append(detachErrs, fmt.Errorf("let go of the agent's terminal: %w", err))
		}
	}
	detachErr := errors.Join(detachErrs...)
	err := vms.Halt(ctx, cid)
	// Nothing would run the VM again for a turn the agent started meanwhile.
	busy := (err == nil || errors.Is(err, runtime.ErrHaltPending)) && s.sessionFacts(entry.runID, enhanced, true, idleFacts{}).busy != ""
	if err == nil && busy {
		err = vms.Unhalt(context.WithoutCancel(ctx), cid)
		if !errors.Is(err, runtime.ErrHaltPending) {
			err = errors.Join(errStayAwake, err)
		}
	}
	// An unanswered pause or an outstanding disk export must be
	// settled before the guest can be used again.
	if err != nil && !errors.Is(err, runtime.ErrHaltPending) {
		s.mu.Lock()
		entry.paused = false
		if !errors.Is(err, errStayAwake) {
			entry.saveFailedAt = time.Now().UTC()
		}
		s.mu.Unlock()
		return errors.Join(err, detachErr, s.takeUpTerminals(context.WithoutCancel(ctx), entry), s.unmarkAsleep(entry))
	}
	// An unanswered call can have left the guest running. Count its
	// awake slot until a fresh observation confirms the pause.
	halted := err == nil || s.runHalted(ctx, entry.runID)
	card := len(s.ACPPending(entry.runID)) > 0
	s.mu.Lock()
	entry.asleepRunning, entry.asleepHeld, entry.asleepHalted = true, true, halted
	entry.asleepCard = card || len(entry.pendingInputs) > 0
	var recordErr error
	if entry.asleepCard {
		if recordErr = s.writeSidecar(entry.sidecar()); recordErr != nil {
			recordErr = fmt.Errorf("record the request the session sleeps with: %w", recordErr)
		}
	}
	since := entry.asleepSince
	s.mu.Unlock()
	s.endSleep(entry, true)
	if busy {
		s.goMove(func() { s.wakeRacingTurn(entry, since) })
	}
	return errors.Join(err, detachErr, recordErr)
}

// A turn that began during an unfinished pause has no incoming prompt
// to wake it. Retry that sleep alone while the worker settles the call.
func (s *Scheduler) wakeRacingTurn(entry *supervised, since time.Time) {
	ctx := context.WithValue(s.superCtx, autoWake{}, true)
	for attempt := 1; ctx.Err() == nil; attempt++ {
		s.mu.Lock()
		same := s.runs[entry.runID] == entry && entry.asleepSince.Equal(since) && entry.asleepHeld
		s.mu.Unlock()
		if !same {
			return
		}
		err := s.wake(ctx, entry)
		if err == nil {
			return
		}
		slog.Warn("scheduler: wake a turn that began during sleep", "run", entry.runID, "error", err)
		if !errors.Is(err, runtime.ErrHaltPending) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wakeRetryDelay(attempt)):
		}
	}
}

// runHalted reports whether run's VM is halted in memory, so its guest
// answers nothing. One the brake also froze is not asked: a frozen monitor
// answers nothing until the call times out.
func (s *Scheduler) runHalted(ctx context.Context, run domain.RunID) bool {
	s.mu.Lock()
	entry := s.runs[run]
	var cid runtime.ID
	if entry != nil {
		cid = entry.containerID
	}
	s.mu.Unlock()
	vms, ok := s.cfg.Runtime.(runtime.HaltRuntime)
	return ok && entry != nil && !s.vmFrozen(cid) && vms.Halted(ctx, cid)
}

// takeUpTerminals takes up the agent's terminal of entry's VM, which a halt
// let go of, and has the development terminals reattach behind it: they
// also reattach on their next use.
func (s *Scheduler) takeUpTerminals(ctx context.Context, entry *supervised) error {
	s.mu.Lock()
	cid, acpDriven := entry.containerID, entry.acp && !entry.appServer
	s.mu.Unlock()
	att, err := s.cfg.Runtime.Attach(ctx, cid)
	if err != nil {
		return err
	}
	if acpDriven {
		err = s.cfg.PTY.StartSession(ctx, ptyhost.RunSession(entry.runID), att)
	} else {
		err = s.entryDriver(entry).Resume(ctx, entry, att)
	}
	if err != nil {
		_ = att.Close()
		return fmt.Errorf("take up the agent's terminal: %w", err)
	}
	s.goMove(func() {
		if err := s.RecoverDevelopmentTerminals(s.superCtx, entry.runID); err != nil {
			slog.Warn("scheduler: reattach to the terminals of a session that woke", "run", entry.runID, "error", err)
		}
	})
	return nil
}

// wakeHeld runs entry's halted VM again and records the run awake. The
// agent's session never left it, so nothing in the guest is started, and
// no memory is admitted: the VM held it all along. Only the diff watch may
// need starting, after a take-up. A wake that fails lets go of the agent,
// and the caller wakes the VM as one a server restart left in memory, or
// starts it from its disk if it is gone.
// Caller holds entry.lifecycleMu.
func (s *Scheduler) wakeHeld(ctx context.Context, entry *supervised) (err error) {
	s.mu.Lock()
	cid, running := entry.containerID, entry.asleepRunning
	s.mu.Unlock()
	defer s.needGuest(cid)()
	defer func() {
		if err == nil || errors.Is(err, runtime.ErrHaltPending) {
			return
		}
		s.mu.Lock()
		entry.paused, entry.asleepRunning, entry.asleepHeld = true, running, false
		entry.captureAttached = false
		s.mu.Unlock()
		letGoCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), acpStopGrace)
		defer cancel()
		_ = s.whileLettingGo(letGoCtx, entry, func() error { return nil })
	}()
	if err = s.cfg.Runtime.(runtime.HaltRuntime).Unhalt(ctx, cid); err != nil {
		// Syncing the clock can fail after the CPUs have resumed.
		halted := s.runHalted(ctx, entry.runID)
		s.mu.Lock()
		entry.asleepHalted = halted
		s.mu.Unlock()
		return err
	}
	runtime.Step(ctx, "resume")
	s.mu.Lock()
	entry.paused, entry.asleepHalted = false, false
	attached := entry.captureAttached
	entry.captureAttached = false
	s.mu.Unlock()
	if attached {
		return s.recordAwake(entry)
	}
	// Still attached after haltLive; a take-up after a restart starts none.
	err = s.cfg.Git.StartDiffWatch(ctx, entry.workspaceID, entry.runID)
	runtime.Part(ctx, "diff_watch")
	if err != nil {
		return err
	}
	if err = s.takeUpTerminals(ctx, entry); err != nil {
		return err
	}
	runtime.Step(ctx, "terminal")
	return s.recordAwake(entry)
}

// unloadIdle saves to disk a sleeping session's VM that has held its memory
// for VMUnloadAfter. It runs the guest again first, so the save syncs and
// trims it as the save of any idle VM does, and a wake that arrives before
// the guest is paused again ends the save. A VM this server is not attached
// to, as a restart left it, is halted again when its save fails. A save
// without room on disk is not started, and the VM stays halted, as does one
// the memory brake froze, which the memory guard saves as it stands. One
// whose agent waits on a request stays halted with it. Every scoped
// session's is stopped instead, but one that staysPausedLocked or whose
// turn a compute pause paused (turnPending).
// One that died holds no memory any more: its next wake starts it from its
// disk.
func (s *Scheduler) unloadIdle(ctx context.Context, entry *supervised) error {
	entry.lifecycleMu.Lock()
	defer entry.lifecycleMu.Unlock()
	s.mu.Lock()
	cid := entry.containerID
	s.mu.Unlock()
	saver, saves := s.saver(cid)
	vms, halts := s.cfg.Runtime.(runtime.HaltRuntime)
	if !saves || !halts || s.vmFrozen(cid) || s.warmWakeOnly(cid) {
		return errStayAwake
	}
	if info, inspectErr := s.cfg.Runtime.Inspect(ctx, cid); errors.Is(inspectErr, runtime.ErrNotFound) || inspectErr == nil && info.Exited {
		s.mu.Lock()
		entry.asleepRunning = false
		s.mu.Unlock()
		s.publishSleep(entry)
		return nil
	}
	above := s.aboveSaved(ctx, cid)
	scoped := s.cfg.ScopedSessions || above
	// A compute pause paused it mid-turn: a stop would end the turn.
	if scoped && s.turnPending(entry) {
		return errStayAwake
	}
	var err error
	if !scoped {
		var release func()
		if release, err = s.bookSave(s.vmMemoryUse(ctx)[cid]); err != nil {
			s.mu.Lock()
			stampSaveLocked(entry, err)
			s.mu.Unlock()
			return err
		}
		release()
	}
	s.mu.Lock()
	held := entry.asleepHeld
	if s.runs[entry.runID] != entry || !entry.asleepRunning || entry.asleepCard || entry.sleeping || entry.waking != nil || entry.memorySaving > 0 || entry.memorySaved > 0 ||
		entry.killRequested || entry.finalizing || s.guestsNeeded[cid] > 0 || scoped && s.staysPausedLocked(entry) {
		s.mu.Unlock()
		return errStayAwake
	}
	// The save runs the guest again first, as does the stop, which a hold
	// set since this VM was chosen does not allow.
	if s.heldLocked(entry.runID) != nil {
		s.mu.Unlock()
		return errStayAwake
	}
	if scoped {
		s.mu.Unlock()
		defer s.publishSleep(entry)
		if above {
			return s.stopAboveSaved(ctx, entry, cid)
		}
		return s.stopVMKeepingDisks(ctx, entry, "which reached its stop mark", stoppedAtMarkNote)
	}
	if held {
		entry.sleeping = true
		entry.sleepDone = make(chan struct{})
	}
	s.mu.Unlock()
	if !held {
		defer s.markSaving(entry)()
	}
	if err = s.clearForeignPack(ctx, entry); err != nil {
		if held {
			s.endSleep(entry, true)
		}
		return err
	}
	if err = vms.Unhalt(ctx, cid); err != nil {
		s.mu.Lock()
		entry.saveFailedAt = time.Now().UTC()
		s.mu.Unlock()
		if held {
			s.endSleep(entry, true)
		}
		return err
	}
	s.mu.Lock()
	entry.asleepHeld, entry.asleepHalted = false, false
	s.mu.Unlock()
	if !held {
		if err = s.saveRecoveredAsleep(ctx, entry, saver); err != nil {
			haltErr := vms.Halt(context.WithoutCancel(ctx), cid)
			s.mu.Lock()
			entry.asleepHalted = haltErr == nil
			s.mu.Unlock()
			return errors.Join(err, haltErr)
		}
		s.publishSleep(entry)
		return nil
	}
	defer s.countBackgroundSave(entry, causeIdleSleep, s.agentTasksAlive(entry.runID))
	return s.saveMarked(ctx, entry, saver, false)
}
