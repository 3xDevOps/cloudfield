package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// reviveInterval is how long after a revive a second death of the VM ends
// the session: what killed it once may kill it at every start.
const reviveInterval = time.Hour

const (
	vmDiedNote   = "This session's VM stopped while the session ran: %s. Its disks, checkout and files are kept; the processes it ran have stopped. The session's next message starts it again from its disks."
	vmDiedNotice = `Message from Cloudfield: this session's VM stopped while the session ran, and was started again from its disks.
Cause: %s.
Every process, terminal and background task it ran has ended. A command that was running may or may not have finished, and the last seconds of file writes may be missing. Cloudfield ran nothing again.
Check the files before you repeat a command, and change what may have stopped the VM. If it stops again within an hour of the first stop, the session ends.
Then continue your work, or keep waiting if you were waiting for a person.`
)

// revive puts an awake session whose VM died to sleep on its disks, in place
// of its end, and mails its agent, which wakes it as any mail does. It
// reports false for an exit that ends the session or is a sleep's. cid and
// gen are those of the wait that saw the exit. Caller holds
// entry.lifecycleMu.
func (s *Scheduler) revive(ctx context.Context, entry *supervised, cid runtime.ID, gen uint64, code int) bool {
	if _, saves := s.saver(cid); !saves {
		return false
	}
	// As the end of an exited session, a shutdown does not cut it short.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), wakeTimeout)
	defer cancel()
	// Only the runtime that owns the VM names a cause, once it has recorded
	// the VM as lost.
	failure := s.sandboxFailure(ctx, entry.runID, cid, code)
	if failure.Reason == "" || failure.CodeOnly {
		return false
	}
	// Mail, which starts the session again, wakes no protected session.
	if run, err := s.cfg.Store.GetRun(ctx, entry.runID); err != nil || run.Protected {
		return false
	}
	since := time.Now().UTC()
	s.mu.Lock()
	if s.runs[entry.runID] != entry || entry.containerID != cid || entry.sleepGen != gen || entry.sleeping || !entry.asleepSince.IsZero() ||
		notItsOwnLocked(entry) != "" || s.heldLocked(entry.runID) != nil || !entry.launchMode.Interactive() ||
		entry.scoped || s.cfg.ScopedSessions || since.Sub(entry.revivedAt) < reviveInterval {
		s.mu.Unlock()
		return false
	}
	finished := entry.idleShown && reportedIdleReason(entry.idleReason)
	entry.sleeping, entry.sleepDone = true, make(chan struct{})
	entry.revivedAt, entry.waitStarted = since, false
	s.mu.Unlock()

	// The death cut a prompt's turn off, which ends the turns the provider
	// refused in a row: the notice below wakes the session again.
	if sess := s.acp.session(entry.runID); sess != nil && sess.State().TurnInFlight && !acphost.LastItem(sess.Log(), acphost.KindTurnStart).Autonomous {
		s.endRefusals(entry)
	}

	// Before the sleep is on disk: a server that stops in between, or a
	// notice that is not stored, ends the session, and never leaves it
	// asleep with nothing to wake it.
	var err error
	if !finished {
		key := fmt.Sprintf("vm-stopped:%s:%s", entry.runID, since.Format(time.RFC3339Nano))
		err = (carrySessions{s}).Message(ctx, entry.runID, fmt.Sprintf(vmDiedNotice, failure.Reason), key)
	}
	if err == nil {
		err = s.markAsleep(entry, since)
	}
	if err != nil {
		slog.Warn("scheduler: end a session whose VM died", "run", entry.runID, "error", err)
		s.endSleep(entry, false)
		return true
	}
	if err := s.stopVMKeepingDisks(ctx, entry, "which died", fmt.Sprintf(vmDiedNote, failure.Reason)); err != nil {
		slog.Warn("scheduler: put a session whose VM died to sleep", "run", entry.runID, "error", err)
	}
	s.acp.abandon(entry.runID)
	s.endSleep(entry, true)
	return true
}

// endFailedRevive takes back the sleep of a revive whose wake failed and
// left the VM dead, so that the wait on the VM ends the session. Caller
// holds entry.lifecycleMu.
func (s *Scheduler) endFailedRevive(ctx context.Context, entry *supervised) {
	s.mu.Lock()
	cid := entry.containerID
	// A VM that lives while its agent does not open was saved again.
	revive := !entry.asleepSince.IsZero() && entry.asleepSince.Equal(entry.revivedAt) && !entry.asleepSaved
	s.mu.Unlock()
	if !revive || s.superCtx.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if info, err := s.cfg.Runtime.Inspect(ctx, cid); err != nil || !info.Exited {
		return
	}
	s.mu.Lock()
	// The hour starts over, or a wake that came later than that would leave
	// this end to another revive.
	entry.revivedAt = time.Now().UTC()
	entry.asleepSince, entry.asleepRunning, entry.paused = time.Time{}, false, false
	err := s.writeSidecar(entry.sidecar())
	s.mu.Unlock()
	if err != nil {
		slog.Warn("scheduler: end a session whose VM died again", "run", entry.runID, "error", err)
	}
	s.startSupervision(entry)
}
