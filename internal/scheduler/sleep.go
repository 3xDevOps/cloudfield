package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// DefaultRunSleepAfter is cloudfield-server's --run-sleep-after default, and
// DefaultVMSleepAfter its default for session VMs. DefaultVMUnloadAfter is
// its --vm-unload-after default: on the host it was measured on, 64% of
// the wakes of a sleeping session VM came within an hour of its sleep.
const (
	DefaultRunSleepAfter = 30 * time.Minute
	DefaultVMSleepAfter  = 5 * time.Minute
	DefaultVMUnloadAfter = time.Hour
)

// wakeTimeout bounds one wake: the container start, its setup gate and the
// agent's restore. The wake of a saved VM also gets the time to read its
// saved memory back at restoreRate, the slowest read the VM runtime allows
// a restore. A wake runs for every caller waiting on it, so no caller's
// context cancels it; a server shutdown does.
const (
	wakeTimeout = 3 * time.Minute
	restoreRate = 20 << 20
)

// A wake that failed once its container had started is not made again for a
// caller with no member behind it, the coordination service's retry of an
// owed wake above all, until wakeRetryMin has passed, doubled for each
// failure in a row up to wakeRetryMax: every such wake restores, and saves
// again, a VM on a host that may be short of the CPU the wake failed for.
const (
	wakeRetryMin = 30 * time.Second
	wakeRetryMax = 10 * time.Minute
)

// unattendedWake marks the context of a wake no member asked for.
type unattendedWake struct{}

func wakeRetryDelay(failures int) time.Duration {
	return min(wakeRetryMin<<min(failures-1, 10), wakeRetryMax)
}

// SleepState is a live run's idle sleep: when its container was stopped or
// its VM halted or saved, whether the VM keeps every process, saved to disk
// or still in memory, halted or as a server restart left it, whether a wake
// is starting it, and the last wake's failure.
type SleepState struct {
	AsleepSince *time.Time
	Saved       bool
	InMemory    bool
	Waking      bool
	// WakingSince is when the wake under way began.
	WakingSince *time.Time
	WakeError   string
	// WakeErrorSince is when the wakes that failed without a break began,
	// nil when they began before this server started.
	WakeErrorSince *time.Time
	// ConversationError is why the run's conversation is not open, set,
	// asleep or awake, while none is for want of a person's choice: an
	// Enhanced agent did not restore it, or a Standard session's terminal
	// runs a shell and not the agent. ConversationResumable says Resume
	// can start a Standard session's agent on the recorded conversation.
	ConversationError     string
	ConversationResumable bool
	// Changing says the run is neither asleep nor awake: it is falling
	// asleep, or its wake is about to end.
	Changing bool
}

// Sleep reports run's sleep state; a run that is awake, or still falling
// asleep, has none but its ConversationError and Changing. One whose halted
// VM is being saved to disk stays asleep in memory meanwhile.
func (s *Scheduler) Sleep(run domain.RunID) SleepState {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	if entry == nil {
		return SleepState{}
	}
	if !entry.asleep() {
		return SleepState{ConversationError: entry.conversationErr, ConversationResumable: entry.resumable, Changing: entry.sleeping || entry.waking != nil}
	}
	since := entry.asleepSince
	state := SleepState{AsleepSince: &since, Saved: entry.asleepSaved || entry.asleepRunning, InMemory: entry.asleepRunning, Waking: entry.waking != nil || entry.sleeping && entry.wakeWaits, ConversationError: entry.conversationErr, ConversationResumable: entry.resumable}
	if waking := entry.wakingSince; state.Waking {
		state.WakingSince = &waking
	}
	if entry.wakeErr != nil {
		state.WakeError = entry.wakeErr.Error()
		if entry.wakeFailures > 0 {
			state.WakeError = fmt.Sprintf("%s. Failed wakes in a row: %d. Cloudfield does not wake the session on its own again before %s; a message, or a wake you ask for, tries at once.",
				strings.TrimSuffix(state.WakeError, "."), entry.wakeFailures, entry.wakeRetryAt.Format("15:04:05 MST"))
		}
		if since := entry.wakeErrSince; !since.IsZero() {
			state.WakeErrorSince = &since
		}
	}
	return state
}

// asleep is Sleep's predicate for an entry; the caller holds s.mu.
func (e *supervised) asleep() bool {
	return !e.asleepSince.IsZero() && (!e.sleeping || e.asleepRunning)
}

// NoteTyping records a member typing in run's composer, which keeps it awake
// and is a use.
func (s *Scheduler) NoteTyping(run domain.RunID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.runs[run]; entry != nil {
		entry.typedAt = time.Now().UTC()
		noteUseLocked(entry, entry.typedAt)
	}
}

// WakeRun starts run's container again if it is asleep, and returns once
// the agent has its conversation back, an Enhanced agent's waits for a
// person's choice, or the wake failed.
func (s *Scheduler) WakeRun(ctx context.Context, run domain.RunID, actor domain.MemberID) error {
	if actor == "" {
		ctx = context.WithValue(ctx, unattendedWake{}, true)
	} else if err := s.startDuringEnd(run, false); err != nil {
		return err
	}
	release, err := s.holdAwake(ctx, run)
	if err != nil {
		return err
	}
	release()
	return nil
}

// HoldRunAwake is holdAwake for one operation a member does in run's
// sandbox, as a Files write: its end counts as the run's last activity, and
// as a use.
func (s *Scheduler) HoldRunAwake(ctx context.Context, run domain.RunID) (func(), error) {
	return s.memberHold(ctx, run, false)
}

// HoldRunConnection is HoldRunAwake for a connection forwarded into run's
// sandbox, which holds off its sleep but not its release, and whose open
// and end are no use: only the bytes it carries are. It starts no sandbox
// for a session that has none.
func (s *Scheduler) HoldRunConnection(ctx context.Context, run domain.RunID) (func(), error) {
	return s.memberHold(ctx, run, true)
}

func (s *Scheduler) memberHold(ctx context.Context, run domain.RunID, conn bool) (func(), error) {
	release, err := s.holdSandbox(ctx, run, conn)
	if err != nil {
		return nil, err
	}
	return sync.OnceFunc(func() {
		release()
		s.mu.Lock()
		if entry := s.runs[run]; entry != nil {
			entry.execAt = time.Now().UTC()
			if !conn {
				noteUseLocked(entry, entry.execAt)
			}
		}
		s.mu.Unlock()
	}), nil
}

// SettleSleep waits for a sleep of run that is under way to finish, for a
// caller that must then act on the run inside control admission, which a
// wait must not hold. A session that sleeps with a request its agent waits
// on is woken, so that the caller's answer or interrupt reaches the agent.
func (s *Scheduler) SettleSleep(ctx context.Context, run domain.RunID) error {
	s.mu.Lock()
	entry := s.runs[run]
	var done chan struct{}
	if entry != nil && entry.sleeping {
		done = entry.sleepDone
	}
	s.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return fmt.Errorf("wait for the session to finish falling asleep: %w", ctx.Err())
		}
	}
	s.mu.Lock()
	card := entry != nil && s.runs[run] == entry && !entry.asleepSince.IsZero() && holdsCardLocked(entry)
	s.mu.Unlock()
	if !card {
		return nil
	}
	release, err := s.holdAwake(ctx, run)
	if err != nil {
		return err
	}
	defer release()
	// A session this wake reattached to holds the request again only once
	// its keeper has sent it again.
	_, err = s.acp.liveStarted(ctx, run)
	return err
}

var (
	errAsleep        = fmt.Errorf("%w: the session is asleep; wake it first", ErrInvalidTransition)
	errFallingAsleep = fmt.Errorf("%w: the session is falling asleep; try again", ErrInvalidTransition)
)

// holdAwakeNow is holdAwake for a caller inside control admission: it never
// waits, and refuses a run that is asleep or falling asleep.
func (s *Scheduler) holdAwakeNow(run domain.RunID) (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.runs[run]
	if entry == nil {
		return func() {}, nil
	}
	if err := entry.notAwakeLocked(); err != nil {
		return nil, err
	}
	entry.awake++
	return func() {
		s.mu.Lock()
		entry.awake--
		s.mu.Unlock()
	}, nil
}

// notAwakeLocked is why entry cannot be used as it is now, without waking
// or building it: ending, asleep or falling asleep, starting, or with no
// sandbox.
func (entry *supervised) notAwakeLocked() error {
	switch {
	case entry.endingLocked():
		return entry.endingErrLocked()
	case entry.sleeping || entry.resizing != nil:
		return errFallingAsleep
	case !entry.asleepSince.IsZero():
		return errAsleep
	case entry.starting != nil:
		return errStarting
	case entry.gone:
		return errNoSandbox
	}
	return nil
}

// awakeNow refuses run, without waking it or keeping it awake, when it is
// not awake now.
func (s *Scheduler) awakeNow(run domain.RunID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.runs[run]; entry != nil {
		return entry.notAwakeLocked()
	}
	return nil
}

// holdAwake wakes run if it is asleep, builds its sandbox if it has none,
// and keeps it from falling asleep until release. A run with no live entry
// is left to the caller's own lookup to refuse.
func (s *Scheduler) holdAwake(ctx context.Context, run domain.RunID) (release func(), err error) {
	return s.holdSandbox(ctx, run, false)
}

// holdSandbox is holdAwake, which counts a connection in conns too when conn
// is set. A connection waits for a build under way but starts none.
func (s *Scheduler) holdSandbox(ctx context.Context, run domain.RunID, conn bool) (release func(), err error) {
	for {
		s.mu.Lock()
		entry := s.runs[run]
		if entry == nil {
			s.mu.Unlock()
			return func() {}, nil
		}
		if entry.endingLocked() {
			err = entry.endingErrLocked()
			s.mu.Unlock()
			return nil, err
		}
		if conn && entry.gone && entry.waking == nil {
			err = entry.noSandboxRefusal()
			s.mu.Unlock()
			return nil, err
		}
		if !entry.sleeping && entry.asleepSince.IsZero() && entry.waking == nil && !entry.gone && entry.resizing == nil {
			entry.awake++
			if conn {
				entry.conns++
			}
			s.mu.Unlock()
			return func() {
				s.mu.Lock()
				entry.awake--
				if conn {
					entry.conns--
				}
				s.mu.Unlock()
			}, nil
		}
		s.mu.Unlock()
		if err := s.wake(ctx, entry); err != nil {
			return nil, err
		}
	}
}

// wake starts entry's stopped container, once however many callers ask at
// the same time: the first runs the wake and the others wait for its result.
func (s *Scheduler) wake(ctx context.Context, entry *supervised) error {
	timed := runtime.WithParts(runtime.WithSteps(s.superCtx))
	// Callers that ask while this wake runs share it and its counter.
	if ctx.Value(autoWake{}) != nil {
		timed = context.WithValue(timed, autoWake{}, true)
	}
	if ctx.Value(shellWake{}) != nil {
		timed = context.WithValue(timed, shellWake{}, true)
	}
	if ctx.Value(unattendedWake{}) != nil {
		timed = context.WithValue(timed, unattendedWake{}, true)
	}
	if ctx.Value(sizeWake{}) != nil {
		timed = context.WithValue(timed, sizeWake{}, true)
	}
	waited := false
	for {
		if err := s.checkCompute(); err != nil {
			return err
		}
		s.mu.Lock()
		switch {
		case s.runs[entry.runID] != entry:
			s.mu.Unlock()
			return fmt.Errorf("%w: the session ended while it was asleep", ErrNoLiveEnvironment)
		case entry.endingLocked():
			refused := entry.endingErrLocked()
			s.mu.Unlock()
			return refused
		// A build let in before the hold goes on: the hold freezes the
		// sandbox it starts.
		case entry.starting == nil && s.heldForLocked(ctx, entry.runID) != nil:
			refused := s.heldForLocked(ctx, entry.runID)
			s.mu.Unlock()
			return refused
		case entry.resizing != nil && ctx.Value(sizeWake{}) == nil:
			done := entry.resizing
			s.mu.Unlock()
			select {
			case <-done:
			case <-ctx.Done():
				return fmt.Errorf("wait for the session to change size: %w", ctx.Err())
			}
			continue
		case entry.sleeping:
			done := entry.sleepDone
			// The wait for the save is the wake's first step.
			if !entry.wakeWaits {
				entry.wakingSince = time.Now().UTC()
			}
			entry.wakeWaits, waited = true, true
			// A shutdown lets a save finish, so the VM survives it.
			if entry.abortSleep != nil && s.superCtx.Err() == nil {
				entry.abortSleep()
			}
			s.mu.Unlock()
			select {
			case <-done:
			case <-ctx.Done():
				return fmt.Errorf("wait for the session to finish falling asleep: %w", ctx.Err())
			}
			continue
		// A wake clears asleepSince before it posts its notice and lets its
		// callers go after: one let in on asleepSince alone could deliver a
		// prompt ahead of the notice.
		case entry.waking != nil:
			done := entry.waking
			s.mu.Unlock()
			select {
			case <-done:
			case <-ctx.Done():
				return fmt.Errorf("wait for the session to wake: %w", ctx.Err())
			}
			s.mu.Lock()
			failed := entry.wakeErr
			asleep := !entry.asleepSince.IsZero()
			if entry.gone && entry.startErr != "" {
				failed, asleep = fmt.Errorf("start the session's sandbox: %s", entry.startErr), true
			}
			s.mu.Unlock()
			if asleep && failed != nil {
				return failed
			}
			continue
		case entry.gone && ctx.Value(noSandboxBuild{}) != nil:
			s.mu.Unlock()
			return errSandboxNotLive
		case entry.gone:
			// A new sandbox has its whole time from its start, so a release
			// does not take it before the turn it was started for begins.
			noteUseLocked(entry, time.Now().UTC())
			return s.buildLocked(ctx, entry)
		case entry.asleepSince.IsZero():
			s.mu.Unlock()
			return nil
		case entry.wakeErr != nil && ctx.Value(unattendedWake{}) != nil && time.Now().Before(entry.wakeRetryAt):
			failed, at := entry.wakeErr, entry.wakeRetryAt
			s.mu.Unlock()
			return fmt.Errorf("the session's last wake failed, and Cloudfield does not wake it on its own again before %s: %w", at.Format("15:04:05 MST"), failed)
		}
		done := make(chan struct{})
		entry.waking = done
		if !waited || entry.wakingSince.IsZero() {
			entry.wakingSince = time.Now().UTC()
		}
		entry.wakeTries++
		cid, try := entry.containerID, entry.wakeTries
		s.mu.Unlock()
		s.publishSleep(entry)

		limit := wakeTimeout
		if saver, ok := s.saver(cid); ok {
			saved, _ := saver.SavedMemory(timed, cid)
			limit += time.Duration(saved/restoreRate) * time.Second
		}
		wakeCtx, cancel := context.WithTimeout(timed, limit)
		s.mu.Lock()
		entry.wakeBy, _ = wakeCtx.Deadline()
		s.mu.Unlock()
		runtime.Step(wakeCtx, "wait_for_save")
		cpu := s.markCPU(wakeCtx, cid)
		how, err := s.wakeLive(wakeCtx, entry)
		cancel()
		if errors.Is(err, errSandboxMissing) {
			s.mu.Lock()
			entry.waking, entry.wakingSince, entry.wakeBy = nil, time.Time{}, time.Time{}
			close(done)
			terminal := entry.launchMode == domain.LaunchTUI
			s.mu.Unlock()
			if terminal && ctx.Value(unattendedWake{}) != nil && !s.bootStartsAgent(entry) {
				return fmt.Errorf("%w: the session's sandbox was removed while it slept, and a new one would start a shell, not its agent; resume the session to start one", ErrNoLiveEnvironment)
			}
			continue
		}
		steps := append([]any{"run", entry.runID, "attempt", try}, cpuAttrs(wakeCtx, cpu)...)
		if err != nil {
			err = fmt.Errorf("wake the session: %w", err)
		} else {
			s.noteWake(ctx, entry.runID, how)
		}
		s.mu.Lock()
		failedBefore, failing := entry.wakeErr != nil, entry.wakeErrSince
		drain := entry.drainAfterCapture
		entry.waking, entry.wakingSince, entry.wakeBy = nil, time.Time{}, time.Time{}
		// A wake a shutdown cut short has not failed, and leaves the failure
		// before it standing: the next server wakes the session.
		if err == nil || s.superCtx.Err() == nil {
			entry.wakeErr = err
		}
		switch {
		case err == nil:
			entry.drainAfterCapture = false
			entry.wakeTries, entry.wakeFailures, entry.wakeRetryAt = 0, 0, time.Time{}
			s.clearGuestStoppedLocked(ctx, entry)
		case how.started && s.superCtx.Err() == nil:
			entry.wakeFailures++
			entry.wakeRetryAt = time.Now().UTC().Add(wakeRetryDelay(entry.wakeFailures))
		}
		firstFailure := entry.wakeErr != nil && !failedBefore
		// A failure recovered from before this server started keeps no time:
		// when its wakes began to fail is not known.
		switch {
		case entry.wakeErr == nil:
			entry.wakeErrSince = time.Time{}
		case firstFailure:
			entry.wakeErrSince = time.Now().UTC()
		}
		if err != nil && s.runs[entry.runID] == entry && !entry.finalizing {
			if werr := s.writeSidecar(entry.sidecar()); werr != nil {
				err = errors.Join(err, fmt.Errorf("record the failed wake: %w", werr))
			}
		}
		close(done)
		s.mu.Unlock()
		s.publishSleep(entry)
		if err != nil {
			// The coordination service asks for an owed wake every 30
			// seconds without a bound; wakeRetryAt holds those back.
			level, msg := slog.LevelDebug, "scheduler: wake a sleeping session"
			if firstFailure {
				level, msg = slog.LevelInfo, "scheduler: a wake of a sleeping session failed; later failures log at debug until one succeeds"
			}
			runtime.LogStepsAt(wakeCtx, level, msg, append(steps, "error", err)...)
			return err
		}
		if failedBefore {
			attrs := []any{"run", entry.runID}
			if !failing.IsZero() {
				attrs = append(attrs, "failing_since", failing)
			}
			slog.Info("scheduler: a sleeping session woke after its wakes failed", attrs...)
		}
		runtime.LogSteps(wakeCtx, "scheduler: wake steps", steps...)
		s.noteAwake("woke")
		if drain {
			s.acp.afterOpening(entry.runID, func() { s.unpark(entry.runID) })
		}
		return nil
	}
}

// noteWake tells the session's terminal and conversation how it woke. A VM
// halted with its agent attached, or a thawed container, only ran on, which
// is not noted.
func (s *Scheduler) noteWake(ctx context.Context, run domain.RunID, how woke) {
	if how.held || how.thawed {
		return
	}
	text := how.notice()
	if err := s.cfg.PTY.Annotate(context.WithoutCancel(ctx), ptyhost.RunSession(run), "Cloudfield", "", text); err != nil {
		slog.Warn("scheduler: note the wake in the terminal", "run", run, "error", err)
	}
	if sess := s.acp.session(run); sess != nil {
		severity, title := "info", "Woke from sleep"
		if how.restoreErr != nil {
			severity = "warning"
		}
		if how.resized {
			title = "Restarted at another size"
		}
		if err := sess.Notice(severity, title, text); err != nil {
			slog.Warn("scheduler: note the wake in the session", "run", run, "error", err)
		}
	}
}

// wakeLive starts or restores an open session's container and takes up its
// agent again. A failure puts the run back to sleep, with nothing half
// started.
func (s *Scheduler) wakeLive(ctx context.Context, entry *supervised) (how woke, err error) {
	if err = s.checkCompute(); err != nil {
		return woke{}, err
	}
	if err = entry.lockLifecycle(ctx); err != nil {
		return woke{}, err
	}
	defer entry.lifecycleMu.Unlock()
	s.mu.Lock()
	if s.runs[entry.runID] != entry || entry.asleepSince.IsZero() || entry.finalizing || entry.killRequested || entry.destroyPending {
		s.mu.Unlock()
		return woke{}, fmt.Errorf("%w: the session is ending", ErrNoLiveEnvironment)
	}
	cid := entry.containerID
	// The boot error a close may acknowledge is the one of the wake that
	// ran last: an older one could name a state this wake replaces.
	if loadErr := entry.loadErr; loadErr != "" {
		entry.loadErr = ""
		if err = s.writeSidecar(entry.sidecar()); err != nil {
			entry.loadErr = loadErr
			s.mu.Unlock()
			return woke{}, fmt.Errorf("record the wake: %w", err)
		}
	}
	s.mu.Unlock()
	defer func() {
		if err != nil {
			s.noteKeptSave(ctx, entry, err)
			if how.started {
				s.endFailedRevive(ctx, entry)
			}
		}
	}()
	run, err := s.cfg.Store.GetRun(ctx, entry.runID)
	if err != nil {
		return woke{}, err
	}
	if err = s.checkWakeLogin(ctx, entry, run); err != nil {
		return woke{}, err
	}
	if err = s.settleOwedSize(ctx, entry, cid); err != nil {
		return woke{}, err
	}
	s.mu.Lock()
	unscoped := s.cfg.ScopedSessions && !entry.scoped
	s.mu.Unlock()
	if unscoped {
		return woke{}, fmt.Errorf("%w: %s", ErrNoLiveEnvironment, unscopedSandboxReason)
	}
	// Before anything in the sandbox runs again.
	if tokenErr := s.freshRepositoryToken(ctx, run.ID); tokenErr != nil {
		s.publishTimeline(ctx, run.WorkspaceID, run.ID, "", events.TimelineNote, fmt.Sprintf("This session woke with no GitHub token: %v", tokenErr))
	}
	s.mu.Lock()
	held, resident := entry.asleepHeld, entry.asleepRunning && entry.asleepHalted
	acpDriven := entry.acp && !entry.appServer
	s.mu.Unlock()
	if held {
		if err = s.clearForeignPack(ctx, entry); err != nil {
			return woke{}, err
		}
		if err = s.packStandardSurviving(ctx, entry); err != nil {
			return woke{}, err
		}
		// The VM run again keeps its conversation: see packSurviving.
		if err = s.acp.packSurviving(ctx, entry, notGivenAt(openWake)); err != nil {
			return woke{}, err
		}
		if err = s.wakeHeld(ctx, entry); err == nil {
			// One halted with no agent session starts its agent again, as
			// a start from its disk does; a failure leaves it awake.
			if acpDriven && s.acp.session(entry.runID) == nil {
				if openErr := s.acp.openWoken(ctx, entry); openErr != nil {
					s.acp.fail(entry, openErr)
				}
			}
			return woke{held: true}, nil
		}
		if errors.Is(err, runtime.ErrHaltPending) {
			return woke{}, err
		}
		slog.Warn("scheduler: run a halted session VM again; waking it as one this server is not attached to", "run", entry.runID, "error", err)
	}
	// A wake from memory is never refused an awake session, nor the memory
	// of a start: the one above, and that of a VM a server restart left
	// halted in memory. One found gone by then starts from its disk as any
	// other does, with an awake session and the memory of a start.
	var awake awakeHold
	defer func() { awake.release() }()
	err = errLeftMemory
	if resident && s.runHalted(ctx, entry.runID) {
		awake = s.countAwake(run)
		stop := s.needGuest(cid)
		how, err = s.startAsleep(ctx, entry, true)
		stop()
		if errors.Is(err, errLeftMemory) {
			awake.release()
		}
	}
	if errors.Is(err, errLeftMemory) {
		ask := domain.StartAsk{
			Run: entry.runID, Member: run.HomeMember(), Unattended: ctx.Value(unattendedWake{}) != nil || ctx.Value(autoWake{}) != nil,
		}
		if awake, err = s.admitWake(ctx, ask); err != nil {
			return woke{}, err
		}
		s.mu.Lock()
		entry.admitting = true
		s.mu.Unlock()
		var release func()
		if s.cfg.Machines != nil && run.ChosenMachine != "" {
			release, err = s.admitStart(ctx)
		} else {
			release, err = s.reserveWake(ctx, entry.runID, cid, false)
		}
		if err == nil {
			defer release()
			defer s.needGuest(cid)()
		}
		s.mu.Lock()
		entry.admitting = false
		counted := entry.asleepRunning && !entry.asleepHalted
		s.mu.Unlock()
		if err != nil {
			if IsCapacityRefusal(err) {
				awake.wait()
			}
			return woke{}, err
		}
		runtime.Step(ctx, "admission")
		how, err = s.startAsleep(ctx, entry, counted)
		if errors.Is(err, errLeftMemory) {
			// The retry reused the running VM's place. Its exit means
			// a cold start must compete for a place of its own.
			s.mu.Lock()
			entry.asleepRunning, entry.asleepHeld = false, false
			s.mu.Unlock()
			awake.release()
			if awake, err = s.admitWake(ctx, ask); err != nil {
				return woke{}, err
			}
			how, err = s.startAsleep(ctx, entry, false)
		}
	}
	if err != nil {
		if errors.Is(err, runtime.ErrNotFound) {
			if endErr := s.MarkDevelopmentContainerEnded(ctx, entry.runID); endErr != nil {
				slog.Warn("scheduler: record the terminals of a sandbox removed while it slept", "run", entry.runID, "error", endErr)
			}
			s.removeSandboxFiles(entry.runID)
			s.sizeLost(context.WithoutCancel(ctx), entry.runID, cid)
			s.sandboxGone(entry, nil)
			return woke{}, errSandboxMissing
		}
		return woke{started: true}, err
	}
	how.started = true
	up, stop := s.untilExit(ctx, cid)
	if how.thawed {
		err = s.checkMountedCodex(up, run, cid, entry.home)
	}
	if err == nil {
		err = s.reattach(up, entry, how.restored)
	}
	s.endStartPriority(cid)
	runtime.Step(ctx, "reattach")
	exited := context.Cause(up)
	stop()
	if err != nil {
		// The exit ended the reattach, not the caller: its error must not
		// read as a canceled context.
		if exited != nil && ctx.Err() == nil {
			err = fmt.Errorf("%w: %v", exited, err)
		}
		if how.restoreErr != nil {
			// The restore's error carries the VM's log tail on the lines after its first.
			restore, _, _ := strings.Cut(how.restoreErr.Error(), "\n")
			err = fmt.Errorf("%w; the session had started again from its disk without its processes, as its restore failed: %s", err, restore)
		}
		return woke{started: true}, errors.Join(err, s.stopAsleep(context.WithoutCancel(ctx), entry))
	}
	if err = s.recordAwake(entry); err != nil {
		return woke{started: true}, errors.Join(err, s.stopAsleep(context.WithoutCancel(ctx), entry))
	}
	s.syncWoken(ctx, entry)
	return how, nil
}

// syncWoken reads the terminal of a Standard session whose sandbox runs
// again: a start from its disk ran the agent or a shell, and a call from
// its supervisor may have been lost while it slept. Caller holds
// entry.lifecycleMu.
func (s *Scheduler) syncWoken(ctx context.Context, entry *supervised) {
	s.mu.Lock()
	standard := entry.launchMode == domain.LaunchTUI
	s.mu.Unlock()
	if !standard {
		return
	}
	if _, err := s.syncTerminal(ctx, entry); err != nil {
		slog.Warn("scheduler: read the terminal of a session that runs again", "run", entry.runID, "error", err)
	}
}

// recordAwake records that entry woke, and leaves it asleep when the record
// cannot be written.
func (s *Scheduler) recordAwake(entry *supervised) error {
	defer s.noteUsage("woke")
	s.mu.Lock()
	defer s.mu.Unlock()
	asleepSince, memorySaved, loadErr, endedBefore := entry.asleepSince, entry.memorySaved, entry.loadErr, entry.endedBefore
	entry.asleepSince = time.Time{}
	entry.quietFrom = time.Now().UTC()
	entry.memorySaved = 0
	entry.loadErr = ""
	entry.endedBefore = nil
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		entry.asleepSince, entry.memorySaved, entry.loadErr, entry.endedBefore = asleepSince, memorySaved, loadErr, endedBefore
		return fmt.Errorf("record the wake: %w", err)
	}
	entry.asleepRunning, entry.asleepHeld, entry.asleepHalted = false, false, false
	if !entry.memorySavedAt.IsZero() && !asleepSince.After(entry.memorySavedAt) {
		entry.lastMemorySave = domain.HeldSpan{From: entry.memorySavedAt, To: entry.quietFrom}
		entry.memorySavedAt = time.Time{}
	}
	return nil
}

// checkWakeLogin validates the mounted login against the launcher, whose
// home stays mounted across a handoff. Caller holds entry.lifecycleMu.
func (s *Scheduler) checkWakeLogin(ctx context.Context, entry *supervised, run *domain.Run) error {
	if err := s.operatorLogin(runLauncher(run), run.Account(), run.Harness); err != nil {
		return err
	}
	revoked, err := s.accountRevoked(ctx, run)
	if err != nil {
		return err
	}
	if revoked {
		s.goMove(func() { s.stopRevokedRun(entry) })
		return fmt.Errorf("%w: the launcher lost workspace access, so the session stops", ErrNoLiveEnvironment)
	}
	if run.Harness == "codex" && run.AccountLogin.Added() {
		return s.checkCodexReuse(ctx, run)
	}
	return nil
}

// untilExit is ctx ending once cid's container exits, with the exit as its
// cause: nothing a wake still waits on in that container will answer.
func (s *Scheduler) untilExit(ctx context.Context, cid runtime.ID) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(ctx)
	go func() {
		if st, err := s.cfg.Runtime.Wait(ctx, cid); err == nil {
			cancel(fmt.Errorf("the session's container exited with status %d while the session woke", st.Code))
		}
	}()
	return ctx, func() { cancel(nil) }
}

// startAsleep starts entry's stopped container, or restores its saved VM,
// under a fresh wait. With inMemory it only takes up a VM halted in memory,
// and returns errLeftMemory for one that is gone. Caller holds
// entry.lifecycleMu and, without inMemory, has reserved capacity.
func (s *Scheduler) startAsleep(ctx context.Context, entry *supervised, inMemory bool) (woke, error) {
	s.mu.Lock()
	cid, standard := entry.containerID, entry.launchMode == domain.LaunchTUI
	s.mu.Unlock()
	if saver, ok := s.saver(cid); ok {
		return s.restoreAsleep(ctx, entry, saver, inMemory)
	}
	info, err := s.cfg.Runtime.Inspect(ctx, cid)
	if err != nil {
		return woke{}, err
	}
	// A Standard container never sleeps without a saver, as its start runs
	// its first task again: this is one an older server kept after its
	// session ended, which a failed resume in it left frozen, or up.
	if standard && !info.Exited {
		if info.Paused {
			if err = s.cfg.Runtime.Resume(ctx, cid); err != nil {
				return woke{}, err
			}
		}
		s.superviseWoken(entry)
		return woke{thawed: true}, nil
	}
	// A sleep a crash interrupted left the container frozen or running,
	// which docker start refuses, and its terminals unrecorded.
	if !info.Exited {
		if err = s.stopLeftoverAsleep(ctx, entry); err != nil {
			return woke{}, err
		}
	}
	if err = s.MarkDevelopmentContainerEnded(ctx, entry.runID); err != nil {
		return woke{}, fmt.Errorf("record the terminals the sleep ended: %w", err)
	}
	s.mu.Lock()
	s.sandboxStoppedLocked(ctx, entry)
	s.mu.Unlock()
	if err := s.cfg.Runtime.Start(ctx, cid); err != nil {
		return woke{}, err
	}
	s.superviseWoken(entry)
	return woke{}, nil
}

// stopAsleep puts entry back to sleep after a failed wake: it stops the
// container, or saves the VM again. A server shutting down leaves it as it
// is, recorded asleep, for the next server's recovery to take up. Caller
// holds entry.lifecycleMu.
func (s *Scheduler) stopAsleep(ctx context.Context, entry *supervised) error {
	if s.superCtx.Err() != nil {
		return nil
	}
	s.mu.Lock()
	cid, standard := entry.containerID, entry.launchMode == domain.LaunchTUI
	s.mu.Unlock()
	if saver, saving := s.saver(cid); saving {
		if s.cfg.ScopedSessions {
			s.mu.Lock()
			card := holdsCardLocked(entry)
			keep := card || s.staysPausedLocked(entry)
			s.mu.Unlock()
			if keep {
				err := s.haltAsleep(ctx, entry, cid)
				s.mu.Lock()
				// One with no card the pause left running is stopped, as it was
				// before a failed wake paused any: a later hold skips sleepers.
				stop := err != nil && !card && !entry.asleepHalted && !s.warmWakeOnly(cid)
				if stop {
					entry.asleepRunning = false
				}
				s.mu.Unlock()
				if stop {
					return errors.Join(err, s.stopVMKeepingDisks(ctx, entry, "whose wake failed", stoppedFailedWakeNote))
				}
				return err
			}
			return s.stopVMKeepingDisks(ctx, entry, "whose wake failed", stoppedFailedWakeNote)
		}
		return s.resaveAsleep(ctx, entry, saver)
	}
	_ = s.entryDriver(entry).Stop(ctx, entry.runID)
	s.cfg.Git.StopDiffWatch(entry.runID)
	s.mu.Lock()
	entry.paused = true
	entry.sleepGen++
	entry.agentExec, entry.agentKeeper = nil, nil
	s.mu.Unlock()
	// Frozen again, as startAsleep found it.
	if standard {
		return s.cfg.Runtime.Pause(ctx, cid)
	}
	return s.stopSandbox(ctx, entry, cid)
}

func (s *Scheduler) publishSleep(entry *supervised) { s.publishSleepAgent(entry, "", false) }

// publishSleepAgent is publishSleep with the Standard agent's state the
// event records, which a stopped agent sets by itself, and whether it is
// one history leaves out (events.RunSleepPayload.Reread).
func (s *Scheduler) publishSleepAgent(entry *supervised, agent string, reread bool) {
	state, sandbox := s.Sleep(entry.runID), s.Sandbox(entry.runID)
	if s.agentNotRunning(entry.runID) {
		agent = events.AgentStopped
	}
	s.publish(context.Background(), events.Event{
		WorkspaceID: entry.workspaceID,
		RunID:       entry.runID,
		Payload:     events.RunSleepPayload{AsleepSince: state.AsleepSince, AsleepSaved: state.Saved, AsleepInMemory: state.InMemory, Waking: state.Waking, WakeError: state.WakeError, WakeErrorSince: state.WakeErrorSince, ConversationError: state.ConversationError, ConversationResumable: state.ConversationResumable, Agent: agent, Sandbox: &sandbox, Reread: reread},
	})
}

// idleFacts are what the sleep sweep knows of one run.
type idleFacts struct {
	// busy names what keeps the run awake however long it has been quiet,
	// empty when nothing does.
	busy string
	// active are the times something last happened in the run.
	active []time.Time
}

// idleSince is when the run last saw activity; ok is false while something
// keeps it awake.
func idleSince(f idleFacts) (time.Time, bool) {
	if f.busy != "" {
		return time.Time{}, false
	}
	var last time.Time
	for _, t := range f.active {
		if t.After(last) {
			last = t
		}
	}
	return last, true
}

// resumes reports whether agent's conversation is known to survive a
// container restart, and no administrator definition replaces the command
// that showed it.
func (s *Scheduler) resumes(agent string) bool {
	return s.cfg.sleepAnyAgent || s.shippedCapabilities(agent).Sleep
}

// reopens reports whether agent is known to go on with its conversation in
// a new sandbox once its own was removed, and no administrator definition
// replaces the command that showed it.
func (s *Scheduler) reopens(agent string) bool {
	return s.cfg.sleepAnyAgent || s.shippedCapabilities(agent).Reopens
}

// shippedCapabilities are agent's, none for one an administrator defined
// or redefined.
func (s *Scheduler) shippedCapabilities(agent string) harness.Capabilities {
	if _, overridden := s.harnesses[agent]; overridden {
		return harness.Capabilities{}
	}
	profile, _ := harness.Lookup(agent)
	return profile.Capabilities
}

// liveFactsLocked reads an open Enhanced run's state. A run that yields to
// a start that waits is not held awake by its open connections. Caller
// holds s.mu.
func (s *Scheduler) liveFactsLocked(e *supervised) idleFacts {
	holds := e.awake
	if e.yielding {
		holds -= e.conns
	}
	return s.factsLocked(e, holds)
}

// factsLocked is liveFactsLocked with holds as the operations that hold e
// awake. Caller holds s.mu.
func (s *Scheduler) factsLocked(e *supervised, holds int) idleFacts {
	busy := heldLocked(e, s.keepsCardLocked(e))
	if holds == 0 && e.awake > 0 && busy == heldInFlight {
		busy = ""
	}
	switch {
	case busy != "":
	case e.activity == domain.ActivityWorking || e.activity == domain.ActivityWaitingTools || s.worksUnderSuccessLocked(e):
		busy = "working"
	case e.betweenTurns:
		busy = "background tasks run"
	}
	return idleFacts{busy: busy, active: []time.Time{
		e.startedAt, e.quietFrom, e.lastWorking, e.turnStartedAt, e.typedAt, e.browsedAt, e.execAt,
	}}
}

// heldAwakeLocked names what keeps an open run awake however long it is
// quiet and whatever the host is short of, empty when nothing does: a sleep
// would break a transition, a request or an operation in flight. Caller
// holds s.mu.
func heldAwakeLocked(e *supervised) string { return heldLocked(e, false) }

// heldLocked is heldAwakeLocked, which with keepsCard leaves out an agent's
// request that a halt in memory keeps (keepsCardLocked).
func heldLocked(e *supervised, keepsCard bool) string {
	if other := notItsOwnLocked(e); other != "" {
		return other
	}
	switch {
	case len(e.sudo) > 0 || len(e.pendingInputs) > 0 && !keepsCard:
		return "a request waits for an answer"
	case e.awake > 0:
		return heldInFlight
	}
	return ""
}

// notItsOwnLocked names what makes a sleep of e's VM not e's alone to
// decide, whether or not the VM still runs, empty when nothing does. Caller
// holds s.mu.
func notItsOwnLocked(e *supervised) string {
	switch {
	case e.spare != nil:
		return "a spare session"
	case e.helper != nil:
		return "runs beside its session, in that session's VM"
	case e.sharesVMLocked():
		return "a subsession runs beside it, in its VM"
	case e.status != domain.RunRunning && e.status != domain.RunNeedsAttention:
		return "not running"
	case e.paused || e.destroyPending || e.finalizing || e.killRequested || e.exitObserved:
		return "paused or ending"
	case e.switching != "" || e.switchIntent != nil || e.moving || e.accountSwap != nil || e.usageLimit != "":
		return "changing mode or account"
	}
	return ""
}

const heldInFlight = "a delivery, exec or browser operation is in flight"

// sessionFacts adds what the agent session of an Enhanced run, the terminals
// and the checkout recorded to f, every activity time even when it finds the
// run busy. A background shell nothing waits for, such
// as a dev server, keeps only a container awake, since a VM's save keeps it.
// Work the agent waits for keeps a VM awake too, as nothing would wake the
// VM when it ends, and so does a subagent that still works. So does a wakeup the agent set: its timer counts only time
// the VM runs, so a save would make it fire late. A command in a terminal
// whose exit the agent waits on keeps either awake.
func (s *Scheduler) sessionFacts(run domain.RunID, enhanced, saving bool, f idleFacts) idleFacts {
	if enhanced {
		if sess := s.acp.session(run); sess == nil {
			if !saving || !s.sleepsDisconnected(run) {
				f.busy = agentNotOpen
			}
		} else {
			st := sess.State()
			// A turn that only waits for a kept request's answer is not work.
			waits := sess.WaitsOnRequests() && s.keepsCard(run)
			switch {
			case st.Background || st.SubagentWorking || !saving && len(st.Tasks) > 0 || st.Queued > 0 || st.Compacting,
				!waits && (st.TurnInFlight || len(st.Pending) > 0 || st.ToolsOpen):
				f.busy = "the agent is working"
			case saving && st.WakeupPending:
				f.busy = "a wakeup the agent set is pending"
			}
			f.active = append(f.active, st.LastProgress, st.TurnStartedAt, st.OpenedAt)
		}
	}
	if f.busy == "" && s.waitsOnTerminal(run) {
		f.busy = "the agent waits for a command in a terminal"
	}
	keys := append(s.cfg.PTY.ActiveSessions(string(ptyhost.RunShellSession(run, ""))), ptyhost.RunSession(run))
	for _, key := range keys {
		if t, ok := s.cfg.PTY.LastOutput(key); ok {
			f.active = append(f.active, t)
		}
		if t, ok := s.cfg.PTY.LastInput(key); ok {
			f.active = append(f.active, t)
		}
	}
	if t, ok := s.cfg.Git.LastFileChange(run); ok {
		f.active = append(f.active, t)
	}
	return f
}

func (s *Scheduler) vmUnloadAfter() time.Duration {
	if seconds := s.cfg.Operator.Current().Settings.VMUnloadSeconds; seconds.Set {
		return time.Duration(seconds.Value) * time.Second
	}
	return s.cfg.VMUnloadAfter
}

// sleepIdle puts to sleep every open run quiet for its sleep delay, each in
// its own goroutine, but none that is ending: Enhanced runs in containers,
// and Standard and Enhanced runs in session VMs. It saves to disk every
// sleeping VM that has held its memory for VMUnloadAfter.
func (s *Scheduler) sleepIdle(ctx context.Context) {
	if s.cfg.RunSleepAfter <= 0 && s.cfg.VMSleepAfter <= 0 {
		return
	}
	now := time.Now().UTC()
	s.mu.Lock()
	var live []sleepCandidate
	var unload []*supervised
	for _, e := range s.runs {
		if e.endingLocked() || e.finalizing {
			continue
		}
		_, saving := s.saver(e.containerID)
		after := s.cfg.RunSleepAfter
		if saving {
			after = s.cfg.VMSleepAfter
		}
		// One the memory guard marked to wake is the guard's.
		// A save runs the guest again first, which a hold does not allow.
		if e.asleepRunning && !e.asleepSince.IsZero() && !e.sleeping && e.waking == nil && e.memorySaving == 0 && e.memorySaved == 0 && now.Sub(e.asleepSince) >= s.vmUnloadAfter() && s.heldLocked(e.runID) == nil &&
			now.Sub(e.saveFailedAt) >= after && now.Sub(e.saveRefusedAt) >= min(after, saveRefusedRetry) {
			unload = append(unload, e)
		}
		c, ok := s.sleepsLocked(e, now)
		if !ok {
			continue
		}
		if last, ok := idleSince(s.liveFactsLocked(e)); ok && now.Sub(last) >= c.after {
			live = append(live, c)
		}
	}
	s.mu.Unlock()
	for _, c := range live {
		if s.stillIdle(ctx, c, now, c.after) {
			s.goSleep(c.e, s.sleepLive)
		}
	}
	for _, e := range unload {
		s.goSleep(e, s.unloadIdle)
	}
}

// sleepCandidate is an open run the idle sleep may put to sleep, once it has
// been quiet for after.
type sleepCandidate struct {
	e        *supervised
	after    time.Duration
	saving   bool
	enhanced bool
}

// sleepsLocked reports whether e is an awake run of a kind that sleeps and
// no failed or refused save holds it back. Caller holds s.mu.
func (s *Scheduler) sleepsLocked(e *supervised, now time.Time) (sleepCandidate, bool) {
	_, saving := s.saver(e.containerID)
	c := sleepCandidate{e: e, after: s.cfg.RunSleepAfter, saving: saving, enhanced: e.acp && e.launchMode == domain.LaunchACP}
	if saving {
		c.after = s.cfg.VMSleepAfter
	}
	sleeps := c.enhanced || saving && e.launchMode == domain.LaunchTUI
	if e.sizeAsk != nil || e.resizing != nil || e.endingLocked() || e.finalizing || c.after <= 0 || !sleeps || e.sleeping || !e.asleepSince.IsZero() || e.containerID == "" ||
		now.Sub(e.saveFailedAt) < c.after || now.Sub(e.saveRefusedAt) < min(c.after, saveRefusedRetry) {
		return c, false
	}
	return c, true
}

// stillIdle reads again, with the agent session and the terminals, whether
// c's run may sleep and has been quiet for quiet.
func (s *Scheduler) stillIdle(ctx context.Context, c sleepCandidate, now time.Time, quiet time.Duration) bool {
	if !s.mayRunSleep(ctx, c.e.runID, c.saving) || !c.saving && !s.launchedEnhanced(ctx, c.e) {
		return false
	}
	s.mu.Lock()
	facts := s.liveFactsLocked(c.e)
	s.mu.Unlock()
	session, _ := s.sleepFacts(c.e.runID, c.enhanced, c.saving, facts)
	last, ok := idleSince(session)
	return ok && now.Sub(last) >= quiet
}

// mayRunSleep checks the run row for the agent, which any VM keeps through
// a save.
func (s *Scheduler) mayRunSleep(ctx context.Context, id domain.RunID, saving bool) bool {
	run, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return false
	}
	return saving || s.resumes(run.Harness)
}

// launchedEnhanced reports a container created for an Enhanced launch, whose
// main process is a bare shell. One created for Standard and switched to
// Enhanced since would run its launch command, with the task, again on start.
func (s *Scheduler) launchedEnhanced(ctx context.Context, e *supervised) bool {
	s.mu.Lock()
	cid := e.containerID
	s.mu.Unlock()
	info, err := s.cfg.Runtime.Inspect(ctx, cid)
	return err == nil && slices.Contains(info.Env, coordtransport.EnhancedEnv+"=1")
}

// foregroundJobScript prints the command of a process that holds a
// terminal's foreground, such as a dev server, an editor or a REPL started
// in a shell tab. A shell waiting at its prompt holds its own terminal and
// is not one. Fields after the command in /proc/<pid>/stat: state, ppid,
// pgrp, session, tty_nr, tpgid.
const foregroundJobScript = `for stat in /proc/[0-9]*/stat; do
	read -r line 2>/dev/null <"$stat" || continue
	comm=${line#*(}
	comm=${comm%)*}
	set -- ${line##*) }
	[ "$6" -gt 0 ] 2>/dev/null && [ "$3" = "$6" ] || continue
	case $comm in
	bash | sh | dash | zsh | fish | ash | ksh | mksh) ;;
	*) printf '%s\n' "$comm"; exit 0 ;;
	esac
done`

// foregroundJob reports a command running in the foreground of one of the
// container's terminals, which keeps the session awake.
func (s *Scheduler) foregroundJob(ctx context.Context, cid runtime.ID) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	code, stdout, stderr, err := s.cfg.Runtime.Exec(ctx, cid, []string{"/bin/sh", "-c", foregroundJobScript}, "")
	if err == nil && code != 0 {
		err = fmt.Errorf("exit %d: %s", code, strings.TrimSpace(stderr))
	}
	if err != nil {
		return false, fmt.Errorf("look for a terminal's foreground command: %w", err)
	}
	return strings.TrimSpace(stdout) != "", nil
}

// guestCPUScript prints the guest's CPU use over one second in percent of
// one core, so 200 is two busy cores. /proc/stat's first line: cpu user
// nice system idle iowait irq softirq steal; one cpuN line follows per core.
const guestCPUScript = `read -r _ u1 n1 s1 i1 w1 q1 f1 _ </proc/stat
sleep 1
read -r _ u2 n2 s2 i2 w2 q2 f2 _ </proc/stat
cpus=0
while read -r name _; do case $name in cpu[0-9]*) cpus=$((cpus + 1)) ;; esac; done </proc/stat
busy=$(( u2 + n2 + s2 + q2 + f2 - u1 - n1 - s1 - q1 - f1 ))
idle=$(( i2 + w2 - i1 - w1 ))
echo $(( busy * 100 * cpus / (busy + idle + 1) ))`

// guestBusyPercent is the CPU use, in percent of one core, above which a VM
// counts as working: an idle agent, shell or dev server stays well below
// half a core, a build or a test run, even a single-threaded one, above.
const guestBusyPercent = 50

// guestBusy reports whether entry's VM cid still works on something, such
// as a build or a test run the agent or a terminal left running without
// output, and records the answer (noteGuestProbe).
func (s *Scheduler) guestBusy(ctx context.Context, entry *supervised, cid runtime.ID) (bool, error) {
	busy, err := s.readGuestCPU(ctx, cid)
	s.noteGuestProbe(entry, err)
	return busy, err
}

func (s *Scheduler) readGuestCPU(ctx context.Context, cid runtime.ID) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	code, stdout, stderr, err := s.cfg.Runtime.Exec(ctx, cid, []string{"/bin/sh", "-c", guestCPUScript}, "")
	if err == nil && code != 0 {
		err = fmt.Errorf("exit %d: %s", code, strings.TrimSpace(stderr))
		// The guest's helper answers 127 for a program it could not find,
		// and 126 for any other failed start, one too slow among them.
		if code == 127 {
			err = fmt.Errorf("%w: %w", errGuestCannotStart, err)
		}
	}
	if err != nil {
		return false, fmt.Errorf("read the session's CPU use: %w", err)
	}
	percent, err := strconv.Atoi(strings.TrimSpace(stdout))
	if err != nil {
		return false, fmt.Errorf("read the session's CPU use: %q: %w", stdout, err)
	}
	return percent > guestBusyPercent, nil
}

func (s *Scheduler) goSleep(entry *supervised, sleep func(context.Context, *supervised) error) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ctx, cancel := context.WithTimeout(s.superCtx, wakeTimeout)
		defer cancel()
		if err := sleep(ctx, entry); err != nil && !errors.Is(err, errStayAwake) {
			slog.Warn("scheduler: put an idle session to sleep", "run", entry.runID, "error", err)
		}
		s.noteAwake("asleep")
	}()
}

var errStayAwake = errors.New("scheduler: the session is no longer idle")

// sleepLive stops an idle open session's agent, terminals and container.
// Once sleeping is set, every delivery, exec or attach that holds the run
// awake waits for the sleep to finish and then wakes it. A sandbox marked
// for release at its next sleep is released instead, once this lets go of
// the lifecycle lock.
func (s *Scheduler) sleepLive(ctx context.Context, entry *supervised) error {
	entry.lifecycleMu.Lock()
	defer entry.lifecycleMu.Unlock()
	run := entry.runID
	s.mu.Lock()
	facts := s.liveFactsLocked(entry)
	if s.runs[run] != entry || entry.sizeAsk != nil || entry.resizing != nil || entry.sleeping || !entry.asleepSince.IsZero() || facts.busy != "" {
		// A sleep under way keeps its own mark.
		entry.yielding = entry.yielding && entry.sleeping
		s.mu.Unlock()
		return errStayAwake
	}
	entry.sleeping = true
	entry.sleepDone = make(chan struct{})
	since := time.Now().UTC()
	cid := entry.containerID
	enhanced := entry.acp && entry.launchMode == domain.LaunchACP
	yielding := entry.yielding
	s.mu.Unlock()
	saver, saving := s.saver(cid)
	after := s.cfg.RunSleepAfter
	switch {
	case yielding:
		after = 0
	case saving:
		after = s.cfg.VMSleepAfter
	}
	// Activity since the sweep read the run, an autonomous turn included,
	// keeps it awake.
	session, agentClosed := s.sleepFacts(run, enhanced, saving, facts)
	if last, ok := idleSince(session); !ok || time.Since(last) < after {
		s.endSleep(entry, false)
		return errStayAwake
	}
	// Work that still runs keeps the session awake: in a container a command
	// in a terminal's foreground, which the stop would end, and in a VM, whose
	// save keeps every process, anything that uses the CPU.
	var busy bool
	var probeErr error
	if saving {
		busy, probeErr = s.guestBusy(ctx, entry, cid)
	} else {
		busy, probeErr = s.foregroundJob(ctx, cid)
	}
	failingSince, unusable := s.guestUnusable(entry)
	if !unusable && (agentClosed || probeErr != nil || busy) {
		if s.timedOn() && (probeErr != nil || busy) {
			s.mu.Lock()
			s.noteWorkLocked(entry, time.Now().UTC())
			s.mu.Unlock()
		}
		s.endSleep(entry, false)
		if probeErr != nil {
			slog.Warn("scheduler: keep a session awake whose work could not be read", "run", run, "error", probeErr)
		}
		return errStayAwake
	}
	vms, pauses := s.cfg.Runtime.(runtime.HaltRuntime)
	pauses = pauses && saving && s.vmUnloadAfter() > 0
	if s.cfg.ScopedSessions && saving && !pauses && !unusable {
		// No memory of a scoped session is saved to disk.
		s.endSleep(entry, false)
		return errStayAwake
	}
	if err := s.markAsleep(entry, since); err != nil {
		s.endSleep(entry, false)
		return err
	}
	if unusable {
		defer s.endSleep(entry, true)
		return s.stopUnusable(ctx, entry, failingSince, probeErr)
	}
	if pauses {
		return s.haltLive(ctx, entry, vms)
	}
	if saving {
		defer s.countBackgroundSave(entry, causeIdleSleep, s.agentTasksAlive(run))
		return s.saveLive(ctx, entry, saver)
	}
	undo := func(cause error) error {
		undoCtx := context.WithoutCancel(ctx)
		return errors.Join(cause, s.reopenDevelopment(undoCtx, run), s.resumeDevelopmentBrowser(undoCtx, run, cid), s.unmarkAsleep(entry))
	}
	if err := s.prepareDevelopmentClose(ctx, run); err != nil {
		return undo(err)
	}
	// The agent may have started a turn of its own while the terminals
	// stopped; the container stop below would end it.
	s.mu.Lock()
	facts = s.liveFactsLocked(entry)
	s.mu.Unlock()
	if s.sessionFacts(run, enhanced, saving, facts).busy != "" {
		return undo(errStayAwake)
	}
	// A companion left paused would come back in the network namespace of
	// the stopped container, where nothing answers.
	if err := s.removeDevelopmentBrowser(ctx, run); err != nil {
		return undo(fmt.Errorf("remove the browser companion: %w", err))
	}
	s.cfg.Git.StopDiffWatch(run)
	// The container stop below ends an agent this could not stop.
	if err := s.entryDriver(entry).Stop(ctx, run); err != nil {
		slog.Warn("scheduler: stop the agent of a session falling asleep", "run", run, "error", err)
	}
	s.cfg.PTY.StopSessionsWithPrefix(ctx, string(ptyhost.RunShellSession(run, "")))
	return s.stopSleeping(ctx, entry)
}

// markAsleep records the sleep durably before anything stops, so a server
// that restarts from here on recovers the run asleep rather than finishing
// it on the container's exit.
func (s *Scheduler) markAsleep(entry *supervised, since time.Time) error {
	s.sampleSleepingWork(entry)
	s.mu.Lock()
	defer s.mu.Unlock()
	entry.asleepSince = since
	entry.wakeErr, entry.wakeErrSince, entry.loadErr = nil, time.Time{}, ""
	entry.wakeTries, entry.wakeFailures, entry.wakeRetryAt = 0, 0, time.Time{}
	entry.asleepSaved, entry.asleepRunning, entry.asleepHeld, entry.asleepHalted, entry.asleepUnstopped = false, false, false, false, false
	entry.asleepCard = false
	entry.memorySaved = 0
	if err := s.writeSidecar(entry.sidecar()); err != nil {
		entry.asleepSince = time.Time{}
		return fmt.Errorf("record the sleep: %w", err)
	}
	return nil
}

// unmarkAsleep takes back a sleep that stopped nothing.
func (s *Scheduler) unmarkAsleep(entry *supervised) error {
	s.mu.Lock()
	entry.asleepSince = time.Time{}
	entry.asleepRunning, entry.asleepHeld = false, false
	entry.memorySaved = 0
	err := s.writeSidecar(entry.sidecar())
	s.mu.Unlock()
	s.endSleep(entry, false)
	if err != nil {
		return fmt.Errorf("take back the sleep: %w", err)
	}
	return nil
}

// stopSleeping stops the container of a run marked asleep. A container the
// stop could not reach stays marked asleep: its agent is gone, and a wake
// starts it the same way.
func (s *Scheduler) stopSleeping(ctx context.Context, entry *supervised) error {
	s.mu.Lock()
	cid := entry.containerID
	entry.sleepGen++
	s.mu.Unlock()
	stopErr := s.stopSandbox(ctx, entry, cid)
	s.mu.Lock()
	entry.agentExec, entry.agentKeeper = nil, nil
	entry.asleepUnstopped = stopErr != nil
	s.mu.Unlock()
	s.endSleep(entry, true)
	if stopErr != nil {
		return fmt.Errorf("stop the sleeping session's container: %w", stopErr)
	}
	return nil
}

// A stop or halt can complete after the caller gave up. Check only
// those sleepers, outside admission, and never across another wake.
func (s *Scheduler) settleUnstopped(ctx context.Context) {
	s.mu.Lock()
	var unstopped []*supervised
	for _, e := range s.runs {
		if e.sleepingButRunningLocked() {
			unstopped = append(unstopped, e)
		}
	}
	s.mu.Unlock()
	for _, e := range unstopped {
		if !e.lifecycleMu.TryLock() {
			continue
		}
		s.mu.Lock()
		check := s.runs[e.runID] == e && e.sleepingButRunningLocked()
		cid, vm := e.containerID, e.asleepRunning
		s.mu.Unlock()
		if check {
			info, err := s.cfg.Runtime.Inspect(ctx, cid)
			exited := errors.Is(err, runtime.ErrNotFound) || err == nil && info.Exited
			halted := vm && err == nil && !exited && s.runHalted(ctx, e.runID)
			s.mu.Lock()
			if exited {
				e.asleepUnstopped, e.asleepRunning, e.asleepHeld = false, false, false
			} else if halted {
				e.asleepHalted = true
			}
			s.mu.Unlock()
			if exited && vm {
				s.publishSleep(e)
			}
		}
		e.lifecycleMu.Unlock()
	}
}

// endSleep settles a sleep: asleep once the container stopped, else awake
// as before. markAsleep already recorded the sleep; recovery adopts a
// sleeping run paused.
func (s *Scheduler) endSleep(entry *supervised, asleep bool) {
	s.mu.Lock()
	entry.sleeping, entry.abortSleep, entry.wakeWaits, entry.yielding = false, nil, false, false
	if asleep {
		entry.paused = true
	}
	close(entry.sleepDone)
	s.mu.Unlock()
	if asleep {
		s.noteUsage("asleep")
		s.publishSleep(entry)
		return
	}
	// A container that really exited while the sleep was under way ended
	// the wait, which left the exit to the sleep.
	s.startSupervision(entry)
}
