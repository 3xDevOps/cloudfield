package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

const (
	// unscopedSandboxReason is why a sandbox planned before scoped sessions
	// were turned on is released as it sleeps and never woken.
	unscopedSandboxReason  = "this session's sandbox was built before scoped sessions were turned on and mounts the whole home, so it is released and not woken; message the session again once its sandbox is released"
	stoppedAtMarkNote      = "Stopped this idle session's VM and kept its disks: the processes it ran have stopped, and it starts again from its disk when it next wakes"
	stoppedFailedWakeNote  = "Stopped this session's VM, whose wake failed, and kept its disks: the processes it ran have stopped, and it starts again from its disk when it next wakes"
	stoppedForOperatorNote = "Stopped this session's VM and kept its disks, as the server's operator paused or is restarting it: the processes it ran have stopped, and it starts again from its disk when it next wakes"
)

// errScopedReboot refuses a restart of the server over a scoped session
// whose VM can neither be saved nor stopped without losing something.
var errScopedReboot = fmt.Errorf("%w save no memory to disk, and a stop of this session's VM would lose its agent's turn, its conversation or a request that waits for an answer; let the turn end and answer the request, or end the session, then prepare the reboot again", ErrScopedSessions)

// staysPausedLocked reports whether a scoped session's VM stays paused in
// memory past its stop mark: a stop would lose the conversation of an agent
// that does not resume one or has recorded none to resume, or the request a
// person has yet to answer.
// Caller holds s.mu.
func (s *Scheduler) staysPausedLocked(e *supervised) bool {
	conversation := e.agentSessionID != "" && (e.launchMode != domain.LaunchTUI || domain.ValidAgentSessionID(e.agentSessionID))
	return s.warmWakeOnly(e.containerID) || !s.resumes(e.harness) || !conversation || len(e.pendingInputs) > 0 || len(e.sudo) > 0
}

// turnPending reports whether e's agent is in a turn or has work of one
// under way, whatever pause its VM is in: a stop of the VM would end it.
// A compute pause pauses such a VM mid-turn, and its stop mark leaves it
// paused.
func (s *Scheduler) turnPending(e *supervised) bool {
	s.mu.Lock()
	enhanced := e.acp && e.launchMode == domain.LaunchACP
	working := e.activity == domain.ActivityWorking || e.activity == domain.ActivityWaitingTools || e.betweenTurns || s.worksUnderSuccessLocked(e)
	s.mu.Unlock()
	if working || !enhanced {
		return working
	}
	sess := s.acp.session(e.runID)
	if sess == nil {
		return false
	}
	st := sess.State()
	return st.TurnInFlight || st.Background || st.SubagentWorking || st.Queued > 0 || len(st.Pending) > 0 || st.ToolsOpen || st.Compacting
}

// pauseRecoveredAsleep pauses in memory the running VM of a scoped session
// recovery adopted asleep, where an unscoped one is saved to disk: no
// memory of a scoped session is written there. One a server left frozen
// stays frozen. The stop mark then stops it as it does any paused VM.
// Caller holds entry.lifecycleMu.
func (s *Scheduler) pauseRecoveredAsleep(ctx context.Context, entry *supervised, cid runtime.ID, frozen bool) {
	halted := false
	if vms, ok := s.cfg.Runtime.(runtime.HaltRuntime); ok && !frozen {
		err := vms.Halt(ctx, cid)
		if err != nil {
			slog.Warn("scheduler: pause a sleeping session's VM; it stays running", "run", entry.runID, "error", err)
		}
		halted = err == nil
	}
	s.mu.Lock()
	// One left running holds an awake session until it is seen halted or
	// stopped.
	entry.asleepRunning, entry.asleepHalted = true, halted
	s.mu.Unlock()
	s.publishSleep(entry)
}

// haltAsleep is stopAsleep for a scoped session that sleeps with a request
// its agent waits on: a stop would lose the request, and no memory of a
// scoped session is saved. Its VM, which the failed wake left running, is
// let go of and halted in memory again, as a server restart leaves one,
// and the next wake takes it up with the request. Caller holds
// entry.lifecycleMu.
func (s *Scheduler) haltAsleep(ctx context.Context, entry *supervised, cid runtime.ID) error {
	vms, ok := s.cfg.Runtime.(runtime.HaltRuntime)
	if !ok {
		return errors.New("runtime cannot pause a session VM in memory")
	}
	s.mu.Lock()
	entry.paused, entry.asleepHeld = true, false
	s.mu.Unlock()
	// A detach would wait for the keeper's answer, which the session the
	// failed wake attached may no longer take.
	letGoCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), acpStopGrace)
	defer cancel()
	_ = s.whileLettingGo(letGoCtx, entry, func() error { return nil })
	// That session reports no request until its keeper has sent the
	// agent's again, which letting go did not wait for. The item log still
	// has them.
	s.mu.Lock()
	session := entry.agentSessionID
	s.mu.Unlock()
	var kept []domain.RunInputRequest
	for _, r := range s.ACPPending(entry.runID) {
		in := domain.RunInputRequest{ID: r.ID, SessionID: session, Kind: "question"}
		if r.Kind == acphost.RequestPermission {
			in.Kind = "permission"
		}
		kept = append(kept, in)
	}
	var keepErr error
	if len(kept) > 0 {
		if _, keepErr = s.applyAgentReport(ctx, entry.runID, agentstatus.Report{InputUpdates: []domain.RunInputUpdate{{Operation: "replace", Requests: kept}}}); keepErr != nil {
			keepErr = fmt.Errorf("keep the request of a session whose wake failed: %w", keepErr)
		}
	}
	halted := vms.Halted(ctx, cid)
	var haltErr error
	if !halted {
		haltErr = vms.Halt(ctx, cid)
		halted = haltErr == nil
	}
	s.mu.Lock()
	// One left running holds an awake session until it is seen halted or
	// stopped, and a stop that failed before this wake holds none beside it.
	entry.asleepRunning, entry.asleepHalted, entry.asleepUnstopped = true, halted, false
	s.mu.Unlock()
	if haltErr != nil {
		haltErr = fmt.Errorf("pause the session's VM again, whose wake failed: %w", haltErr)
	}
	return errors.Join(keepErr, haltErr)
}

// stopForOperator is saveForOperator for a scoped session, no memory of
// which is written to disk: its VM is stopped with its disks kept, as at
// its stop mark. One whose agent works, or that staysPausedLocked, would
// lose that to a stop: a compute pause pauses it in memory, one asleep
// that still runs included, and a reboot, which no paused VM outlives, is
// refused. One the operator holds is not stopped either: leaveHeld. asleep
// says the run is marked asleep, its VM still there. Caller holds
// e.lifecycleMu.
func (s *Scheduler) stopForOperator(ctx context.Context, e *supervised, asleep bool) error {
	// A sleeping VM reads as held awake by its own pause.
	working := s.turnPending(e)
	if !asleep {
		working = s.agentWorking(e)
	}
	s.mu.Lock()
	cid := e.containerID
	if s.runs[e.runID] != e || e.waking != nil || e.sleeping || e.memorySaving > 0 || s.guestsNeeded[cid] > 0 || e.endingLocked() || e.finalizing || s.captureJobRunningLocked(e.runID) {
		s.mu.Unlock()
		return errStayAwake
	}
	if held := s.heldLocked(e.runID); held != nil {
		// A stop runs the guest again first, which a hold does not allow.
		frozen := e.paused && !e.pausing
		if asleep {
			frozen = e.asleepRunning && e.asleepHalted
		}
		s.mu.Unlock()
		return s.leaveHeld(ctx, cid, held, frozen)
	}
	keep := working || s.staysPausedLocked(e)
	if keep && (asleep || s.rebooting.Load()) {
		running := asleep && !e.asleepHalted && (e.asleepRunning || s.warmWakeOnly(cid))
		s.mu.Unlock()
		if s.rebooting.Load() {
			return errScopedReboot
		}
		if !running {
			return nil
		}
		return s.haltSleepingVM(ctx, e, cid)
	}
	if !asleep {
		e.sleeping = true
		e.sleepDone = make(chan struct{})
	}
	s.mu.Unlock()
	if asleep {
		defer s.publishSleep(e)
		return s.stopVMKeepingDisks(ctx, e, "which the operator paused", stoppedForOperatorNote)
	}
	if err := s.markAsleep(e, time.Now().UTC()); err != nil {
		s.endSleep(e, false)
		return err
	}
	if !keep {
		defer s.endSleep(e, true)
		return s.stopVMKeepingDisks(ctx, e, "which the operator paused", stoppedForOperatorNote)
	}
	return s.haltForOperator(ctx, e, cid)
}

// A lost reply or recovery before a worker reconnects can leave an
// asleep session running. Caller holds e.lifecycleMu.
func (s *Scheduler) haltSleepingVM(ctx context.Context, e *supervised, cid runtime.ID) error {
	vms, ok := s.cfg.Runtime.(runtime.HaltRuntime)
	if !ok {
		return errors.New("runtime cannot pause a session VM in memory")
	}
	if !vms.Halted(ctx, cid) {
		if err := vms.Halt(ctx, cid); err != nil {
			return fmt.Errorf("pause the VM of a sleeping session, which still runs: %w", err)
		}
	}
	s.mu.Lock()
	e.asleepRunning, e.asleepHalted = true, true
	s.mu.Unlock()
	return nil
}

// leaveHeld is stopForOperator for a session the operator holds, whose VM
// is left as it stands. A compute pause passes over one that is frozen and
// comes back for one the hold has yet to freeze. A reboot, which no paused
// VM outlives, is refused with the hold unless the VM has stopped already.
func (s *Scheduler) leaveHeld(ctx context.Context, cid runtime.ID, held *HeldError, frozen bool) error {
	if !s.rebooting.Load() {
		if frozen {
			return nil
		}
		return errStayAwake
	}
	if info, err := s.cfg.Runtime.Inspect(ctx, cid); errors.Is(err, runtime.ErrNotFound) || err == nil && info.Exited {
		return nil
	}
	return held
}

// haltForOperator is haltLive for a compute pause, whatever the agent is
// doing: a turn in flight carries on once a wake runs the guest again.
// Caller holds e.lifecycleMu, set sleeping and marked the run asleep.
func (s *Scheduler) haltForOperator(ctx context.Context, e *supervised, cid runtime.ID) error {
	vms, ok := s.cfg.Runtime.(runtime.HaltRuntime)
	if !ok {
		return errors.Join(errors.New("runtime cannot pause a session VM in memory"), s.unmarkAsleep(e))
	}
	s.mu.Lock()
	e.paused = true
	s.mu.Unlock()
	detachErrs, acpDriven := s.detachTerminals(ctx, e)
	if acpDriven {
		if err := s.cfg.PTY.StopSession(ctx, ptyhost.RunSession(e.runID)); err != nil && !errors.Is(err, ptyhost.ErrNoSession) {
			detachErrs = append(detachErrs, fmt.Errorf("let go of the agent's terminal: %w", err))
		}
	}
	detachErr := errors.Join(detachErrs...)
	err := vms.Halt(ctx, cid)
	if err != nil && !errors.Is(err, runtime.ErrHaltPending) {
		s.mu.Lock()
		e.paused = false
		e.saveFailedAt = time.Now().UTC()
		s.mu.Unlock()
		return errors.Join(err, detachErr, s.takeUpTerminals(context.WithoutCancel(ctx), e), s.unmarkAsleep(e))
	}
	halted := err == nil || s.runHalted(ctx, e.runID)
	s.mu.Lock()
	e.asleepRunning, e.asleepHeld, e.asleepHalted = true, true, halted
	s.mu.Unlock()
	s.endSleep(e, true)
	return errors.Join(err, detachErr)
}
