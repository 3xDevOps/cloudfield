package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// woke is how a wake brought a sleeping session's container back.
type woke struct {
	// started is set once the wake tried to start the container, also on
	// a wake that then failed.
	started bool
	// restored is a VM restored with every process it had. running is one
	// that was never saved and still ran or was halted. held is a halted
	// one this server never let go of.
	restored bool
	running  bool
	held     bool
	// thawed is a kept Standard container a failed resume left frozen,
	// thawed with every process it had.
	thawed bool
	// restoreErr is why a VM's saved state could not be restored, so it
	// started again from its disks.
	restoreErr error
	// shell is why a Standard session started from the VM's disks runs a
	// login shell and no agent.
	shell   string
	resized bool
	// unproven is an agent started from the disks that is not known to
	// reopen its conversation: an Enhanced one that may not restore it in a
	// new process, or a Standard one whose conversation may be gone.
	unproven bool
}

func (w woke) notice() string {
	kept := "the conversation, files and checkout are kept."
	switch {
	case w.shell != "":
		kept = "the files and checkout are kept. No agent was started: " + w.shell + ". The agent's terminal runs a shell."
	case w.unproven:
		kept = "the files and checkout are kept, and the agent restores its conversation if it can."
	}
	switch {
	case w.running:
		return "Cloudfield had left this sleeping session's VM in memory, not saved to disk, and took it up again. Its processes, terminals and conversation carry on where they were; connections to outside the session may have dropped while it slept."
	case w.restored:
		return "Cloudfield had saved this session to disk and restored it. Its processes, terminals and conversation carry on where they were; connections to outside the session may have dropped while it slept."
	case w.resized:
		return "Cloudfield restarted this session’s VM to change its size. Running processes and terminals stopped, and " + kept
	case w.restoreErr != nil:
		return "Cloudfield could not restore this session's saved state, so it started the session again from its disk. Processes and terminals that were running were stopped; " + kept + " The restore failed: " + w.restoreErr.Error()
	}
	return "This session's sandbox had stopped, so Cloudfield started the session again from its disk. Processes and terminals that were running were stopped; " + kept
}

// saver is the runtime's SaveRuntime when it can save cid, which a session
// VM sleeps by instead of a stop.
func (s *Scheduler) saver(cid runtime.ID) (runtime.SaveRuntime, bool) {
	saver, ok := s.cfg.Runtime.(runtime.SaveRuntime)
	if !ok || cid == "" || !saver.Saves(cid) {
		return nil, false
	}
	return bookedSaver{SaveRuntime: saver, s: s}, true
}

// bookedSaver books the memory a VM holds in the disk ledger for as long as
// its save runs. A save the data filesystem has no room for above its
// reserve fails before it starts, and the VM runs on.
type bookedSaver struct {
	runtime.SaveRuntime
	s *Scheduler
}

func (b bookedSaver) Save(ctx context.Context, cid runtime.ID) error {
	release, err := b.s.bookSave(b.s.vmMemoryUse(ctx)[cid])
	if err != nil {
		return err
	}
	defer release()
	return b.SaveRuntime.Save(ctx, cid)
}

// bookSave books memory, the host memory a VM holds, on the data filesystem
// until release. That is what the save of a VM that never slept writes at
// most. The save of a woken VM writes less, a clone of its memory file and
// the pages it changed, which are part of what it holds, unless Cloud
// Hypervisor cannot clone the file and writes all of the guest's memory.
// A save of unknown size is refused: it could write anything. Every error
// is a saveRefused.
func (s *Scheduler) bookSave(memory uint64) (release func(), err error) {
	if memory == 0 {
		return nil, saveRefused{errors.New("scheduler: the memory the VM holds could not be read, so its save is not started")}
	}
	if release, err = s.cfg.Ledger.Book(disk.Save, memory, "a memory save"); err != nil {
		return nil, saveRefused{fmt.Errorf("scheduler: no room on disk to save the VM's memory: %w", err)}
	}
	return release, nil
}

// saveRefused is a save bookSave did not let start.
type saveRefused struct{ error }

func (e saveRefused) Unwrap() error { return e.error }

// stampSaveLocked records when entry's save ended in err. A refused save
// did not fail: the memory guard, which asks saveFits at every check, may
// still save the VM. Caller holds s.mu.
func stampSaveLocked(entry *supervised, err error) {
	if errors.As(err, new(saveRefused)) {
		entry.saveRefusedAt = time.Now().UTC()
		return
	}
	entry.saveFailedAt = time.Now().UTC()
}

func (s *Scheduler) entrySaver(entry *supervised) (runtime.SaveRuntime, bool) {
	s.mu.Lock()
	cid := entry.containerID
	s.mu.Unlock()
	return s.saver(cid)
}

// saveLive saves an idle open session's VM with every process in it. The
// agent, its terminals and the diff watch are only let go of, and the wake
// reattaches them. A save that fails reattaches them at once, and the run
// stays awake until it is idle again; a VM nothing could reattach to, or a
// server shutting down, stays running and marked asleep, and the wake or
// the next server's recovery takes it up. Caller holds entry.lifecycleMu,
// set sleeping and marked the run asleep.
func (s *Scheduler) saveLive(ctx context.Context, entry *supervised, saver runtime.SaveRuntime) error {
	// The agent may have started a turn of its own since the sweep looked;
	// once detached, nothing here would see it.
	if s.agentWorking(entry) {
		return errors.Join(errStayAwake, s.unmarkAsleep(entry))
	}
	// Asked before the session is detached: a save without room would
	// detach it, fail and reattach it at every sweep.
	s.mu.Lock()
	cid := entry.containerID
	s.mu.Unlock()
	if s.aboveSaved(ctx, cid) {
		defer s.endSleep(entry, true)
		return s.stopAboveSaved(ctx, entry, cid)
	}
	release, err := s.bookSave(s.vmMemoryUse(ctx)[cid])
	if err != nil {
		s.mu.Lock()
		stampSaveLocked(entry, err)
		s.mu.Unlock()
		return errors.Join(err, s.unmarkAsleep(entry))
	}
	release()
	return s.saveMarked(ctx, entry, saver, false)
}

// stopVMKeepingDisks stops entry's VM, keeping its disks, lets go of what this
// server holds in it, and notes why on the timeline. Its next wake starts
// it from its disks. Caller holds entry.lifecycleMu and marked the run
// asleep.
func (s *Scheduler) stopVMKeepingDisks(ctx context.Context, entry *supervised, why, note string) error {
	s.mu.Lock()
	cid := entry.containerID
	resizing := entry.resizing != nil
	// As for a save, exec and terminal recovery leave the VM alone from here.
	entry.paused, entry.asleepHeld = true, false
	s.mu.Unlock()
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), wakeTimeout)
	defer cancel()
	err := s.whileLettingGo(stopCtx, entry, func() error { return s.stopSandbox(stopCtx, entry, cid) })
	if s.cfg.ScopedSessions {
		// One whose stop failed holds an awake session until it stops.
		s.mu.Lock()
		entry.asleepUnstopped = err != nil
		s.mu.Unlock()
	}
	if err != nil {
		return fmt.Errorf("stop the idle session's VM, %s: %w", why, err)
	}
	if entry.scoped {
		// No stopped VM keeps its token: the next wake asks for a new one.
		if err := s.dropRepositoryToken(entry.runID); err != nil {
			slog.Warn("scheduler: remove a stopped session's repository token", "run", entry.runID, "error", err)
		}
	}
	state := vmStopped
	if s.cfg.StateObjects != nil && (resizing || s.aboveSaved(stopCtx, cid)) {
		state = vmStoppedForSize
	}
	if err := s.recordSaved(entry, state, nil); err != nil {
		return err
	}
	s.publishTimeline(ctx, entry.workspaceID, entry.runID, "", events.TimelineNote, note)
	return nil
}

// agentWorking reports whether entry's agent works, as a save of its VM
// sees it.
func (s *Scheduler) agentWorking(entry *supervised) bool {
	s.mu.Lock()
	enhanced := entry.acp && entry.launchMode == domain.LaunchACP
	facts := s.liveFactsLocked(entry)
	s.mu.Unlock()
	return s.sessionFacts(entry.runID, enhanced, true, facts).busy != ""
}

// saveMarked is saveLive for a run whatever its agent is doing. A turn in
// flight carries on after the restore, as across a server restart. The
// guest of a frozen VM answers no detach, so its keeper is let go of as a
// server restart lets go of it, before the save ends its connection: the
// save goes ahead meanwhile and ends the wait. A wake that arrives while
// the sleep sweep saves a VM that still answers ends the save if its guest
// has yet to be paused, and the session stays awake. A VM that died instead
// of being saved is not left asleep: its run ends as that of any VM that
// died.
func (s *Scheduler) saveMarked(ctx context.Context, entry *supervised, saver runtime.SaveRuntime, frozen bool) error {
	s.mu.Lock()
	cid := entry.containerID
	// From here exec and terminal recovery treat the VM as frozen.
	entry.paused = true
	s.mu.Unlock()
	// A shutdown must not cut a save short: it would leave the VM half
	// detached.
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), wakeTimeout)
	defer cancel()
	var detachErr, saveErr error
	var staged *stagedWork
	aborted := false
	if frozen {
		saveErr = s.whileLettingGo(saveCtx, entry, func() error {
			err := saver.Save(saveCtx, cid)
			if err != nil {
				// The detach, and the reattach below, need the guest to answer.
				s.endFrozenSave(entry, cid)
			}
			return err
		})
	} else {
		s.mu.Lock()
		// A save the memory guard or admission makes is for memory the host
		// lacks: a wake waits for it, and is admitted like any other.
		pressure := entry.memorySaving != 0
		if !pressure {
			entry.abortSleep = cancel
			if entry.wakeWaits && s.superCtx.Err() == nil {
				cancel()
			}
		}
		s.mu.Unlock()
		detachErr = s.detachForSave(saveCtx, entry)
		if !pressure {
			staged = s.stageWork(saveCtx, entry, cid)
		}
		saveErr = saver.Save(saveCtx, cid)
		if saveErr != nil && staged != nil {
			s.thawStaged(context.WithoutCancel(ctx), entry.runID, cid)
			staged = nil
		}
		// A save cut short by a wake says so; one that failed otherwise
		// while a wake came in keeps its own error for the log.
		aborted = saveErr != nil && errors.Is(saveCtx.Err(), context.Canceled) && errors.Is(saveErr, context.Canceled)
		if aborted {
			saveErr = errors.Join(errStayAwake, saveErr)
		}
	}
	if saveErr == nil {
		recordErr := s.recordSaved(entry, vmSaved, staged)
		s.endSleep(entry, true)
		return errors.Join(detachErr, recordErr)
	}
	saveErr = errors.Join(fmt.Errorf("save the idle session: %w", saveErr), detachErr)
	s.mu.Lock()
	// A sleep a wake ended did not fail: the memory guard may still save
	// the VM, and the sleep sweep waits out a new idle time.
	if aborted {
		entry.quietFrom = time.Now().UTC()
	} else {
		stampSaveLocked(entry, saveErr)
	}
	entry.paused = false
	s.mu.Unlock()
	if info, err := s.cfg.Runtime.Inspect(context.WithoutCancel(ctx), cid); errors.Is(err, runtime.ErrNotFound) || err == nil && info.Exited {
		return errors.Join(saveErr, s.unmarkAsleep(entry))
	}
	if ctx.Err() != nil {
		s.endSleep(entry, true)
		return saveErr
	}
	if err := s.reattach(ctx, entry, true); err != nil {
		s.endSleep(entry, true)
		return errors.Join(saveErr, err)
	}
	return errors.Join(saveErr, s.unmarkAsleep(entry))
}

// whileLettingGo runs work, which saves entry's VM, while it lets go of
// everything this server holds in it without waiting for the guest, which
// answers no detach: the keeper is let go of as a server restart lets go of
// it, and work ends the wait for the rest.
func (s *Scheduler) whileLettingGo(ctx context.Context, entry *supervised, work func() error) error {
	agent := s.acp.letGo(entry.runID)
	detachCtx, done := context.WithCancel(ctx)
	detached := make(chan struct{})
	go func() {
		defer close(detached)
		_ = s.detachForSave(detachCtx, entry)
	}()
	err := work()
	done()
	<-detached
	if agent != nil {
		agent.release()
		// As detach does: a callback of the session still running would
		// report on the saved run, after a shutdown too.
		select {
		case <-agent.session.Done():
		case <-ctx.Done():
		}
	}
	return err
}

// detachForSave lets go of everything this server holds in entry's VM: the
// agent's session and terminal, the development terminals and the diff
// watch. What they connect to keeps running, and is saved with the VM, so
// the save goes ahead whatever this returns: a keeper or terminal left
// attached is preempted by the next generation that attaches after the
// restore.
func (s *Scheduler) detachForSave(ctx context.Context, entry *supervised) error {
	run := entry.runID
	s.cfg.Git.StopDiffWatch(run)
	errs, acpDriven := s.detachTerminals(ctx, entry)
	if acpDriven {
		if err := s.acp.detach(ctx, run); err != nil {
			errs = append(errs, fmt.Errorf("let go of the agent: %w", err))
		}
		if err := s.cfg.PTY.StopSession(ctx, ptyhost.RunSession(run)); err != nil && !errors.Is(err, ptyhost.ErrNoSession) {
			errs = append(errs, fmt.Errorf("let go of the agent's terminal: %w", err))
		}
	}
	return errors.Join(errs...)
}

// detachTerminals lets go of entry's development terminals and, for a
// Standard driver, which only holds the terminal and the bridge, of the
// agent. A halt already let go of them. It reports whether the agent is an
// ACP session, which it leaves attached.
func (s *Scheduler) detachTerminals(ctx context.Context, entry *supervised) (errs []error, acpDriven bool) {
	run := entry.runID
	if err := s.detachDevelopmentTerminals(ctx, run); err != nil {
		errs = append(errs, fmt.Errorf("let go of the terminals: %w", err))
	}
	s.cfg.PTY.StopSessionsWithPrefix(ctx, string(ptyhost.RunShellSession(run, "")))
	s.mu.Lock()
	acpDriven = entry.acp && !entry.appServer
	s.mu.Unlock()
	if !acpDriven {
		if err := s.entryDriver(entry).Stop(ctx, run); err != nil && !errors.Is(err, ptyhost.ErrNoSession) {
			errs = append(errs, fmt.Errorf("let go of the agent: %w", err))
		}
	}
	return errs, acpDriven
}

// reattach takes up the session in entry's running container again: its
// agent, terminal and diff watch, and the development terminals a save kept
// running, or reopens them after a start ended them.
func (s *Scheduler) reattach(ctx context.Context, entry *supervised, restored bool) error {
	s.mu.Lock()
	cid, workspace := entry.containerID, entry.workspaceID
	s.mu.Unlock()
	att, err := s.cfg.Runtime.Attach(ctx, cid)
	runtime.Part(ctx, "attach")
	if err != nil {
		return err
	}
	// An agent started from the disks got the pack in its command.
	if restored {
		if err = s.packStandardSurviving(ctx, entry); err != nil {
			_ = att.Close()
			return err
		}
	}
	if err = s.entryDriver(entry).Resume(ctx, entry, att); err != nil {
		_ = att.Close()
		return fmt.Errorf("restore the agent's conversation (if this keeps failing, launch a new session on this session's branch, which is kept with its checkout): %w", err)
	}
	err = s.cfg.Git.StartDiffWatch(ctx, workspace, entry.runID)
	runtime.Part(ctx, "diff_watch")
	if err != nil {
		return err
	}
	if restored {
		if err = s.RecoverDevelopmentTerminals(ctx, entry.runID); err != nil {
			return fmt.Errorf("reattach to the terminals: %w", err)
		}
		return nil
	}
	return s.reopenDevelopment(ctx, entry.runID)
}

// resupplyCacheMount gives a resuming session VM the run cache mount the
// scheduler builds for it from the session's own member, the same mount launch
// builds: the host path is the member's pool runCachePool names, and an isolated run keeps its
// cache overlay so a stop does not promote its cache to the pool. The runtime
// adds the mount when the record has none, as a migrated record does, and
// overwrites one already present. It is best effort: when it cannot derive a
// pool the VM is left mount-less and performs no cache operation, and a failure
// logs and does not fail the wake. It holds the member's cache lock while
// setting the mount, as the launch path does.
func (s *Scheduler) resupplyCacheMount(ctx context.Context, run *domain.Run, cid runtime.ID) {
	cr, ok := s.cfg.Runtime.(runtime.CacheRuntime)
	if !ok || s.cfg.Homes == nil || run == nil || cid == "" {
		return
	}
	member := run.HomeMember()
	if member == "" {
		return
	}
	unlock := s.cfg.Homes.LockCaches(member)
	defer unlock()
	mount := runtime.Mount{
		HostPath:      filepath.Join(s.cfg.Homes.CacheRoot(), string(member), s.runCachePool(run.ID, run.WorkspaceID), "data"),
		ContainerPath: "/cloudfield-cache",
		Kind:          runtime.MountCache,
	}
	if run.Permission == domain.PermissionIsolated {
		overlay, err := s.ensureOverlay(run.ID, "cache", s.sandboxConfined(run.ID))
		if err != nil {
			slog.Warn("scheduler: build a waking isolated session's cache overlay", "run", run.ID, "error", err)
			return
		}
		mount.Overlay = overlay
	}
	if err := cr.SetCacheMount(ctx, cid, mount); err != nil {
		slog.Warn("scheduler: set a waking session's cache pool from its member", "run", run.ID, "member", member, "error", err)
	}
}

// errLeftMemory is the wake of a VM taken to be halted in memory that has
// stopped since: its start from disk is admitted as any other.
var errLeftMemory = errors.New("the session's VM is no longer in memory")

// restoreAsleep restores entry's saved VM under a fresh wait. A VM with no
// saved state, as one that stopped before its save leaves it, starts from
// its disks, and so does one whose saved state cannot be restored. Caller
// holds entry.lifecycleMu and has reserved capacity.
func (s *Scheduler) restoreAsleep(ctx context.Context, entry *supervised, saver runtime.SaveRuntime, inMemory bool) (woke, error) {
	s.mu.Lock()
	cid, halted, saved := entry.containerID, entry.asleepHalted, entry.asleepSaved
	s.mu.Unlock()
	if run, runErr := s.cfg.Store.GetRun(ctx, entry.runID); runErr == nil {
		s.resupplyCacheMount(ctx, run, cid)
	} else {
		slog.Warn("scheduler: load the waking session to set its cache pool", "run", entry.runID, "error", runErr)
	}
	if err := s.clearForeignPack(ctx, entry); err != nil {
		return woke{}, fmt.Errorf("clear the instructions file before the session runs again: %w", err)
	}
	// Recovery can precede the worker link. Even a guest we have not
	// seen paused may owe a numbered call or a frozen disk export.
	if s.warmWakeOnly(cid) {
		if err := s.cfg.Runtime.(runtime.HaltRuntime).Unhalt(ctx, cid); err != nil {
			// A lost resume reply invalidates the pause seen at recovery.
			paused := s.runHalted(ctx, entry.runID)
			s.mu.Lock()
			entry.asleepRunning, entry.asleepHalted = true, paused
			s.mu.Unlock()
			return woke{}, err
		}
		s.superviseWoken(entry)
		return woke{restored: true, running: true}, nil
	}
	// Reusing a place permits taking up an existing guest only. A save
	// can commit its snapshot before reporting a late stop error.
	restoreErr := runtime.ErrNotSaved
	if !inMemory || halted {
		restoreErr = saver.Restore(ctx, cid)
	}
	if restoreErr == nil {
		// As below: only a session saved with its processes frozen in the
		// guest comes back frozen, and resuming any other fails.
		_ = s.cfg.Runtime.Resume(ctx, cid)
		runtime.Part(ctx, "vm_resume")
		s.superviseWoken(entry)
		return woke{restored: true}, nil
	}
	if errors.Is(restoreErr, runtime.ErrNotFound) {
		return woke{}, restoreErr
	}
	// A save that failed, or a restore that failed once the guest was
	// restored, left the VM up with every process: it is taken up as it is.
	// One the restore left paused runs again; resuming a running one fails,
	// which is harmless, and the reattach that follows proves it runs.
	// One whose state cannot be read is not started over, which would end
	// any process it runs.
	inspectCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	info, inspectErr := s.cfg.Runtime.Inspect(inspectCtx, cid)
	cancel()
	if inspectErr != nil {
		return woke{}, errors.Join(restoreErr, fmt.Errorf("inspect the session's VM: %w", inspectErr))
	}
	// A VM that runs a capture's stand-in holds nothing to take up.
	if !info.Exited && !s.runsCapture(cid) {
		_ = s.cfg.Runtime.Resume(ctx, cid)
		s.superviseWoken(entry)
		return woke{restored: true, running: errors.Is(restoreErr, runtime.ErrNotSaved)}, nil
	}
	if inMemory {
		// A capture stand-in holds its place until it actually stops.
		if !info.Exited {
			if err := s.cfg.Runtime.(runtime.ColdCaptureRuntime).StopCold(ctx, cid, s.cfg.StopGrace); err != nil {
				return woke{}, fmt.Errorf("stop the capture VM before starting from disk: %w", err)
			}
		}
		return woke{}, errLeftMemory
	}
	// A shutdown cut the restore short before the guest ran: its saved state
	// stays for the next server's wake.
	if s.superCtx.Err() != nil {
		return woke{}, restoreErr
	}
	if info.Exited {
		s.sandboxExit(ctx, entry, info.ExitCode)
	}
	how := woke{restoreErr: restoreErr}
	if ctx.Value(sizeWake{}) != nil && errors.Is(restoreErr, runtime.ErrNotSaved) {
		how = woke{resized: true}
	} else {
		slog.Warn("scheduler: restore a sleeping session; starting it from its disk", "run", entry.runID, "error", restoreErr)
	}
	// A VM that died, or whose memory is never saved as a scoped session's,
	// has none to restore: its start from the disk is the wake, not a failure.
	if !saved && errors.Is(restoreErr, runtime.ErrNotSaved) {
		how.restoreErr = nil
	}
	// Stop discards the saved state and a half-restored VM alike.
	if err := s.stopSandbox(ctx, entry, cid); err != nil {
		return woke{}, errors.Join(how.restoreErr, fmt.Errorf("discard the saved state: %w", err))
	}
	if err := s.MarkDevelopmentContainerEnded(ctx, entry.runID); err != nil {
		return woke{}, fmt.Errorf("record the terminals the cold start ended: %w", err)
	}
	// The browser in the VM did not survive; the next Browser call starts
	// another.
	if err := s.removeDevelopmentBrowser(ctx, entry.runID); err != nil {
		s.mu.Lock()
		entry.browserLeft = true
		s.mu.Unlock()
	}
	open, err := s.setBootCommand(ctx, entry, saver, &how)
	if err != nil {
		return woke{}, errors.Join(how.restoreErr, fmt.Errorf("set what the session starts from its disk: %w", err))
	}
	err = s.cfg.Runtime.Start(ctx, cid)
	started := err
	if err == nil && how.shell == "" {
		s.agentStarted(entry)
	}
	if err == nil && open.carried() {
		started = s.harnessStarted(ctx, cid, tuiSettle)
	}
	s.finishStandard(ctx, entry, open, started)
	if err != nil {
		return woke{}, errors.Join(how.restoreErr, err)
	}
	if how.restoreErr != nil {
		// The error carries the VM's log tail on the lines after its first.
		note, _, _ := strings.Cut(how.notice(), "\n")
		s.publishTimeline(context.WithoutCancel(ctx), entry.workspaceID, entry.runID, "", events.TimelineNote, note)
	}
	s.mu.Lock()
	// The agent and its keeper did not survive, so the open restores the
	// conversation rather than trying to reattach.
	entry.agentExec, entry.agentKeeper = nil, nil
	s.mu.Unlock()
	s.superviseWoken(entry)
	return how, nil
}

// setBootCommand replaces the command entry's VM runs when it next starts
// from its disk, which was its launch command with the task: a bare shell
// for an Enhanced session, whose agent the server starts, and for a Standard
// one what terminalBoot chooses. It notes in how what becomes of the
// conversation, and on entry whether that terminal loads an idle wake. The
// agent's terminal is an open: its command carries the one pack it
// resolves, which the caller finishes once the VM starts.
func (s *Scheduler) setBootCommand(ctx context.Context, entry *supervised, saver runtime.SaveRuntime, how *woke) (_ *standardOpen, err error) {
	s.mu.Lock()
	cid, mode := entry.containerID, entry.launchMode
	s.mu.Unlock()
	run, err := s.cfg.Store.GetRun(ctx, entry.runID)
	if err != nil {
		return nil, err
	}
	dir := coordtransport.MountDir
	if mode != domain.LaunchTUI {
		how.unproven = !s.resumes(run.Harness)
		return nil, s.setSupervisor(ctx, entry.runID, cid, saver, wrapTUICommand(nil))
	}
	_, profile, _, err := s.command(ctx, run.WorkspaceID, run.MemberID, run.AccountMember(), run.Harness, domain.LaunchTUI, false, "", run.Model, run.Effort)
	if err != nil {
		return nil, err
	}
	argv, opened, shell, err := s.terminalBoot(ctx, entry, run, profile, nil)
	if err != nil {
		return nil, err
	}
	if shell != "" {
		s.mu.Lock()
		how.shell = entry.conversationErr
		s.mu.Unlock()
		return nil, s.setSupervisor(ctx, entry.runID, cid, saver, wrapShell(shell))
	}
	defer func() {
		if err != nil {
			s.finishStandard(ctx, entry, opened, err)
		}
	}()
	how.unproven = true
	// As a launch without coordination, which adds nothing to the command.
	boot := nextCommand("", dir, argv, nil)
	var idleWake bool
	if c := s.coordinationSeam(); c != nil {
		unlock := s.lockPackFiles(entry.runID)
		defer unlock()
		if err = s.standingPack(ctx, opened); err != nil {
			return nil, err
		}
		sw := modeSwitch{s: s, c: c, entry: entry, run: run, profile: profile, cid: cid}
		var files map[string][]byte
		if boot, files, _, idleWake, err = sw.terminalScript(ctx, opened, "", argv, run.Model); err != nil {
			return nil, err
		}
		if err = c.writeFiles(entry.runID, files); err != nil {
			return nil, fmt.Errorf("write the agent's launch files: %w", err)
		}
	}
	if err = s.setSupervisor(ctx, entry.runID, cid, saver, wrapTUICommand([]string{"/bin/sh", "-c", string(boot)})); err != nil {
		return nil, err
	}
	s.mu.Lock()
	entry.idleWake = idleWake
	s.mu.Unlock()
	return opened, nil
}

func (s *Scheduler) setSupervisor(ctx context.Context, run domain.RunID, cid runtime.ID, saver runtime.SaveRuntime, command []string) error {
	command, err := s.superviseFromFile(run, command)
	if err != nil {
		return err
	}
	return saver.SetCommand(ctx, cid, command)
}

// superviseWoken waits on entry's container again after a wake started or
// restored it.
func (s *Scheduler) superviseWoken(entry *supervised) {
	s.mu.Lock()
	// The ACP driver will not exec into a container it thinks is frozen.
	entry.paused = false
	entry.asleepSaved, entry.asleepRunning, entry.asleepHeld = false, false, false
	entry.sleepGen++
	entry.waitStarted = true
	s.goWaitLocked(entry)
	s.mu.Unlock()
}

type sleepingVMState int

const (
	vmSaved sleepingVMState = iota
	vmStopped
	vmStoppedForSize
)

// recordSaved records whether entry's sleeping VM holds its saved memory,
// and keeps staged, the work read before the save, only as of the wake
// the save kept.
func (s *Scheduler) recordSaved(entry *supervised, state sleepingVMState, staged *stagedWork) error {
	s.mu.Lock()
	entry.asleepSaved, entry.asleepRunning, entry.asleepHeld = state == vmSaved, false, false
	entry.loadErr = ""
	cid := entry.containerID
	err := s.writeSidecar(entry.sidecar())
	s.mu.Unlock()
	if err != nil {
		return fmt.Errorf("record whether the sleeping session is saved: %w", err)
	}
	if len(s.cfg.Sizes) > 0 {
		s.observeSizes(context.WithoutCancel(s.superCtx))
	}
	if s.cfg.StateObjects == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(s.superCtx), wakeTimeout)
	defer cancel()
	if state == vmStoppedForSize {
		limits, ok := s.resizable(cid)
		if !ok {
			return fmt.Errorf("scheduler: the sandbox of %s takes no memory limit", entry.runID)
		}
		if err := limits.FinishSizeStop(ctx, cid); err != nil {
			return fmt.Errorf("finish the stop before capturing the session's state: %w", err)
		}
	}
	return s.captureStoppedState(ctx, entry.runID, cid, staged)
}

// resaveAsleep saves an open session's VM again after a failed wake
// reattached part of it. A VM that cannot be saved stays up, for the next
// wake to take up. Caller holds entry.lifecycleMu.
func (s *Scheduler) resaveAsleep(ctx context.Context, entry *supervised, saver runtime.SaveRuntime) error {
	s.mu.Lock()
	cid := entry.containerID
	entry.paused = true
	s.mu.Unlock()
	defer s.markSaving(entry)()
	detachErr := s.detachForSave(ctx, entry)
	if err := saver.Save(ctx, cid); err != nil {
		s.mu.Lock()
		entry.asleepRunning, entry.asleepHalted = true, false
		s.mu.Unlock()
		return errors.Join(fmt.Errorf("save the session again: %w", err), detachErr)
	}
	return errors.Join(detachErr, s.recordSaved(entry, vmSaved, nil))
}

// saveRecoveredAsleep finishes the save of the VM of a run recorded asleep
// that still runs, which this server holds nothing in: one a server restart
// caught falling asleep or left frozen, or whose save failed. One that
// cannot be saved stays running, for the next wake to take up. Caller holds
// entry.lifecycleMu.
func (s *Scheduler) saveRecoveredAsleep(ctx context.Context, entry *supervised, saver runtime.SaveRuntime) error {
	s.mu.Lock()
	cid := entry.containerID
	s.mu.Unlock()
	if err := saver.Save(ctx, cid); err != nil {
		s.mu.Lock()
		stampSaveLocked(entry, err)
		s.mu.Unlock()
		return fmt.Errorf("save the sleeping session: %w", err)
	}
	return s.recordSaved(entry, vmSaved, nil)
}

// saveAsleepRunning is saveRecoveredAsleep for the memory guard: the VM is
// frozen first and saved as it stands. A halted VM this server is still
// attached to is let go of meanwhile, and stays let go of when the save
// fails: its next wake reattaches. Caller holds entry.lifecycleMu.
func (s *Scheduler) saveAsleepRunning(ctx context.Context, entry *supervised) error {
	s.mu.Lock()
	cid := entry.containerID
	asleep := s.runs[entry.runID] == entry && !entry.asleepSince.IsZero() && !entry.asleepSaved && !entry.killRequested && !entry.finalizing && s.guestsNeeded[cid] == 0
	saver, ok := s.saver(cid)
	held := asleep && ok && entry.asleepHeld
	if held {
		entry.asleepHeld = false
	}
	s.mu.Unlock()
	if !asleep || !ok {
		return nil
	}
	defer s.endFrozenSave(entry, cid)
	s.freezeToSave(entry, cid)
	save := func() error { return s.saveRecoveredAsleep(ctx, entry, saver) }
	var err error
	if held {
		// As saveMarked bounds it: the guard's ctx ends only with the server.
		letGoCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), wakeTimeout)
		defer cancel()
		err = s.whileLettingGo(letGoCtx, entry, save)
	} else {
		err = save()
	}
	if err != nil {
		return err
	}
	s.publishSleep(entry)
	return nil
}

const unwokenMemoryWarning = "the saved memory of this session could not be woken and will be discarded; work not committed in it is lost. The wake failed: "

// keptSaveError is the boot error of a sleeping VM whose wake failed with
// err while the runtime kept its state: what is lost, then the first line
// of the error, which carries the VM's log tail on the lines after it.
func keptSaveError(err error) string {
	first, _, _ := strings.Cut(err.Error(), "\n")
	return unwokenMemoryWarning + first
}

// noteKeptSave records, as entry's loadErr, the boot error of a wake that
// failed with err while the runtime still holds the sleeping VM's state,
// and clears it when the runtime holds none. Caller holds
// entry.lifecycleMu.
func (s *Scheduler) noteKeptSave(ctx context.Context, entry *supervised, err error) {
	s.mu.Lock()
	open := s.runs[entry.runID] == entry && !entry.asleepSince.IsZero()
	s.mu.Unlock()
	if !open || s.superCtx.Err() != nil {
		return
	}
	heldCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	loadErr := ""
	if s.stateHeld(heldCtx, entry) {
		loadErr = keptSaveError(err)
	}
	s.mu.Lock()
	entry.loadErr = loadErr
	s.mu.Unlock()
}

// stateHeld reports whether the runtime still holds entry's sleeping VM's
// state: a VM that runs keeps its memory, and a stopped one may keep its
// save. One it cannot tell counts as held.
func (s *Scheduler) stateHeld(ctx context.Context, entry *supervised) bool {
	s.mu.Lock()
	cid := entry.containerID
	s.mu.Unlock()
	saver, ok := s.saver(cid)
	if !ok {
		return false
	}
	info, err := s.cfg.Runtime.Inspect(ctx, cid)
	switch {
	case errors.Is(err, runtime.ErrNotFound):
		return false
	case err != nil || !info.Exited:
		return true
	}
	saved, err := saver.SavedMemory(ctx, cid)
	return err != nil || saved > 0
}
