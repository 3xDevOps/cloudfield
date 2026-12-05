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

const lostMemoryWarning = "the saved memory of this session cannot be loaded and will be discarded; work not committed in it is lost. The load failed: "

// bootError is the session's boot error a close acknowledges to discard
// the save: what is lost, then the first line of the restore's error, which
// carries the VM's log tail on the lines after it.
func (f *saveLoadFailure) bootError() string {
	load, _, _ := strings.Cut(f.load.Error(), "\n")
	return lostMemoryWarning + load
}

// lockToEnd takes entry's lifecycle lock for a kill or close. A session
// asleep in a VM is woken first, so its processes end and its work is
// committed in a running VM as in any running session. The saved state is
// discarded only once the runtime holds none of it, or when the close
// acknowledged the session's loadErr; otherwise a failed wake refuses the
// kill or close. A session that fell asleep again before the lock is woken
// again.
func (s *Scheduler) lockToEnd(ctx context.Context, entry *supervised, actor domain.MemberID, acknowledged string) error {
	for {
		if err := s.wakeToEnd(ctx, entry, actor, acknowledged); err != nil {
			return err
		}
		if err := entry.lockLifecycle(ctx); err != nil {
			return err
		}
		if !s.keepsAsleep(ctx, entry, acknowledged) {
			return nil
		}
		entry.lifecycleMu.Unlock()
	}
}

// endsAsleep reports whether entry is a session VM asleep that a kill or
// close must wake, unless acknowledged is its loadErr.
func (s *Scheduler) endsAsleep(entry *supervised, acknowledged string) bool {
	s.mu.Lock()
	asleep := s.runs[entry.runID] == entry && !entry.asleepSince.IsZero() && !entry.retained && !entry.status.Terminal()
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
// its answer time (answering), then answers that the wake goes on. A wake
// that failed backs off: until wakeRetryAt the caller is refused at once.
func (s *Scheduler) wakeToEnd(ctx context.Context, entry *supervised, actor domain.MemberID, acknowledged string) error {
	if !s.endsAsleep(entry, acknowledged) {
		return nil
	}
	ctx = s.answering(ctx)
	at, _ := ctx.Value(answerKey{}).(time.Time)
	s.mu.Lock()
	failed, backoff := entry.wakeErr, entry.waking == nil && time.Now().Before(entry.wakeRetryAt)
	s.mu.Unlock()
	if failed != nil && backoff {
		return s.endRefused(ctx, entry, at, failed)
	}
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
		woke <- s.WakeRun(s.superCtx, entry.runID, actor)
	}()
	answer := time.NewTimer(time.Until(at))
	defer answer.Stop()
	select {
	case err := <-woke:
		if err == nil {
			return nil
		}
		return s.endRefused(ctx, entry, at, err)
	case <-ctx.Done():
		return fmt.Errorf("scheduler: wake session %s to end it: %w", entry.runID, ctx.Err())
	case <-answer.C:
	}
	select {
	case err := <-woke:
		if err == nil {
			return nil
		}
		return s.endRefused(ctx, entry, at, err)
	default:
	}
	s.mu.Lock()
	since, by := entry.wakingSince, entry.wakeBy
	s.mu.Unlock()
	msg := "Cloudfield is waking the VM to end it"
	if !since.IsZero() {
		msg = "Cloudfield has been waking the VM since " + since.Format(time.RFC3339) + " to end it"
	}
	if !by.IsZero() {
		msg += ", and gives up by " + by.UTC().Format(time.RFC3339)
	}
	return fmt.Errorf("scheduler: session %s is asleep: %s", entry.runID, msg)
}

// endRefused is the answer to a kill or close of entry after its wake
// failed with err: nil once the runtime holds none of its state, so the
// session ends without it, and otherwise the refusal that keeps it.
func (s *Scheduler) endRefused(ctx context.Context, entry *supervised, at time.Time, err error) error {
	held, cancel := context.WithTimeout(ctx, max(time.Until(at), time.Second))
	defer cancel()
	if !s.stateHeld(held, entry) {
		slog.Warn("scheduler: wake a sleeping session to end it; its VM holds no saved state, so it ends without it", "run", entry.runID, "error", err)
		return nil
	}
	s.mu.Lock()
	loadErr, retry := entry.loadErr, entry.wakeRetryAt
	s.mu.Unlock()
	if loadErr != "" {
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
