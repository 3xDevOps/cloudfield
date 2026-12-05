package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// saveLoadFailure is a wake that could not load a sleeping VM's saved
// memory, which the runtime kept: load is the restore's own error.
type saveLoadFailure struct{ load, err error }

func (f *saveLoadFailure) Error() string { return f.err.Error() }
func (f *saveLoadFailure) Unwrap() error { return f.err }

const (
	lostMemoryWarning    = "the saved memory of this session cannot be loaded and will be discarded; work not committed in it is lost. The load failed: "
	unwokenMemoryWarning = "the saved memory of this session could not be woken and will be discarded; work not committed in it is lost. The wake failed: "
)

// keptSaveError is the boot error of a sleeping VM whose wake failed with
// err while the runtime kept its state: what is lost, then the first line
// of the error, which carries the VM's log tail on the lines after it.
func keptSaveError(err error) string {
	warning := unwokenMemoryWarning
	if load := new(saveLoadFailure); errors.As(err, &load) {
		warning, err = lostMemoryWarning, load.load
	}
	first, _, _ := strings.Cut(err.Error(), "\n")
	return warning + first
}

// noteKeptSave records, as entry's loadErr, the boot error of a wake that
// failed with err while the runtime still holds the sleeping VM's state,
// and clears it when the runtime holds none. Caller holds
// entry.lifecycleMu, so a close sees the error of the last wake that ran.
func (s *Scheduler) noteKeptSave(ctx context.Context, entry *supervised, err error) {
	s.mu.Lock()
	open := s.runs[entry.runID] == entry && !entry.asleepSince.IsZero() && !entry.retained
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

// endWake marks the context of a wake a kill or close asked for, which a
// wake that failed holds back until wakeRetryAt.
type endWake struct{}

// errWakeAgain sends lockToEnd back to waking a session that a wait for
// its lifecycle lock found asleep or falling asleep.
var errWakeAgain = errors.New("scheduler: the session is asleep")

// lockToEnd takes entry's lifecycle lock for a kill or close. A session
// asleep in a VM is woken first, so its processes end and its work is
// committed in a running VM as in any running session. The saved state is
// discarded only once the runtime holds none of it, or when the close
// acknowledged the session's loadErr; otherwise a failed wake refuses the
// kill or close. A session that fell asleep again before the lock is woken
// again.
func (s *Scheduler) lockToEnd(ctx context.Context, entry *supervised, actor domain.MemberID, acknowledged string) error {
	ctx = s.answering(ctx)
	for again := true; ; {
		if err := s.wakeToEnd(ctx, entry, actor, acknowledged); err != nil {
			return err
		}
		err := s.lockToEndBy(ctx, entry, acknowledged, again)
		if errors.Is(err, errWakeAgain) {
			again = false
			continue
		}
		if err != nil {
			return err
		}
		if !s.keepsAsleep(ctx, entry, acknowledged) {
			return nil
		}
		entry.lifecycleMu.Unlock()
	}
}

// lockToEndBy takes entry's lifecycle lock, waiting until the call's answer
// time while a sleep, a save or a wake may hold it for minutes: it then
// answers the wake under way, once errWakeAgain for a session asleep or
// falling asleep, and after that, or for a close that acknowledged its
// boot error, that it waited. Any other holder is waited for as before.
func (s *Scheduler) lockToEndBy(ctx context.Context, entry *supervised, acknowledged string, again bool) error {
	at, _ := ctx.Value(answerKey{}).(time.Time)
	by, cancel := context.WithDeadline(ctx, at)
	err := entry.lockLifecycle(by)
	cancel()
	if err == nil || ctx.Err() != nil {
		return err
	}
	s.mu.Lock()
	waking := entry.waking != nil
	s.mu.Unlock()
	switch {
	case waking:
		return s.wakingAnswer(entry)
	case again && s.endsAsleep(entry, acknowledged):
		return errWakeAgain
	case s.endsAsleep(entry, ""):
		return fmt.Errorf("scheduler: session %s is asleep: %w", entry.runID, err)
	}
	return entry.lockLifecycle(ctx)
}

// endsAsleep reports whether entry is a session VM asleep, or falling
// asleep, that a kill or close must wake, unless acknowledged is its
// loadErr.
func (s *Scheduler) endsAsleep(entry *supervised, acknowledged string) bool {
	s.mu.Lock()
	asleep := s.runs[entry.runID] == entry && (!entry.asleepSince.IsZero() || entry.sleeping) && !entry.retained && !entry.status.Terminal()
	acked := entry.loadErr != "" && acknowledged == entry.loadErr
	cid := entry.containerID
	s.mu.Unlock()
	_, saving := s.saver(cid)
	return saving && asleep && !acked
}

// keepsAsleep reports whether entry, whose lifecycle lock the caller holds,
// is asleep with state the runtime still holds that a kill or close must
// not discard.
func (s *Scheduler) keepsAsleep(ctx context.Context, entry *supervised, acknowledged string) bool {
	return s.endsAsleep(entry, acknowledged) && s.stateHeld(ctx, entry)
}

// wakeToEnd wakes entry for a kill or close if it is asleep. The wake runs
// on the server and joins one under way; the caller waits for it until
// its answer time, then answers that the wake goes on. A wake that failed
// backs off: until wakeRetryAt the caller is answered with its failure.
func (s *Scheduler) wakeToEnd(ctx context.Context, entry *supervised, actor domain.MemberID, acknowledged string) error {
	if !s.endsAsleep(entry, acknowledged) {
		return nil
	}
	at, _ := ctx.Value(answerKey{}).(time.Time)
	s.mu.Lock()
	if err := s.superCtx.Err(); err != nil {
		s.mu.Unlock()
		return fmt.Errorf("scheduler: wake session %s to end it; the server is stopping: %w", entry.runID, err)
	}
	s.wg.Add(1)
	s.mu.Unlock()
	woke := make(chan error, 1)
	go func() {
		defer s.wg.Done()
		woke <- s.WakeRun(context.WithValue(s.superCtx, endWake{}, true), entry.runID, actor)
	}()
	answer := time.NewTimer(time.Until(at))
	defer answer.Stop()
	select {
	case err := <-woke:
		return s.endRefused(ctx, entry, at, err, acknowledged)
	case <-ctx.Done():
		return fmt.Errorf("scheduler: wake session %s to end it: %w", entry.runID, ctx.Err())
	case <-answer.C:
	}
	select {
	case err := <-woke:
		return s.endRefused(ctx, entry, at, err, acknowledged)
	default:
	}
	return s.wakingAnswer(entry)
}

// wakingAnswer is the answer to a kill or close of entry while its wake
// goes on: since when it runs and when it gives up.
func (s *Scheduler) wakingAnswer(entry *supervised) error {
	s.mu.Lock()
	since, by := entry.wakingSince, entry.wakeBy
	s.mu.Unlock()
	msg := "Cloudfield is waking the VM to end it"
	if !since.IsZero() {
		msg = "Cloudfield has been waking the VM since " + since.UTC().Format(time.RFC3339) + " to end it"
	}
	switch {
	case by.IsZero():
	case time.Now().Before(by):
		msg += ", and gives up by " + by.UTC().Format(time.RFC3339)
	default:
		msg += "; it gave up at " + by.UTC().Format(time.RFC3339) + " and is putting the VM back to sleep"
	}
	return fmt.Errorf("scheduler: session %s is asleep: %s", entry.runID, msg)
}

// endRefused is the answer to a kill or close of entry after its wake
// ended with err: nil once it woke, once the runtime holds none of its
// state, so the session ends without it, or once the close acknowledged
// the wake's boot error; otherwise the refusal that keeps the state.
func (s *Scheduler) endRefused(ctx context.Context, entry *supervised, at time.Time, err error, acknowledged string) error {
	if err == nil {
		return nil
	}
	held, cancel := context.WithTimeout(ctx, max(time.Until(at), time.Second))
	defer cancel()
	if !s.stateHeld(held, entry) {
		slog.Warn("scheduler: wake a sleeping session to end it; its VM holds no saved state, so it ends without it", "run", entry.runID, "error", err)
		return nil
	}
	s.mu.Lock()
	loadErr, retry := entry.loadErr, entry.wakeRetryAt
	s.mu.Unlock()
	switch {
	case loadErr != "" && loadErr == acknowledged:
		return nil
	case loadErr != "":
		return fmt.Errorf("scheduler: session %s: %s; close it acknowledging this to end it without its saved memory", entry.runID, loadErr)
	}
	again := "a close wakes it again"
	if time.Now().Before(retry) {
		again = "a close after " + retry.UTC().Format(time.RFC3339) + " wakes it again"
	}
	return fmt.Errorf("scheduler: wake session %s to end it: %w; its saved state is kept, and %s", entry.runID, err, again)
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
