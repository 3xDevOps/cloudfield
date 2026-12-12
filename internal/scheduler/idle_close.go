package scheduler

import (
	"context"
	"log/slog"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// idleCloseAfter is how long a live session goes without activity before the
// server closes it.
const idleCloseAfter = 7 * 24 * time.Hour

// finishedCloseAfter is the same for an attached subsession that shows its
// reported success.
const finishedCloseAfter = 24 * time.Hour

const (
	idleClosedNote     = "Closed after 7 days without activity, as its owner's Close would: its work is committed and published to its branch, and its sandbox is removed. Resume starts a new sandbox on the branch."
	finishedClosedNote = "Closed 24 hours after it reported success, with no activity since, as its owner's Close would: its work is committed and published to its branch, and its sandbox is removed. Resume starts a new sandbox on the branch."
)

// goCloseIdleRuns runs closeIdleRuns off the supervisor loop, which closing
// many sessions one after another would hold up for minutes, and never two
// at once.
func (s *Scheduler) goCloseIdleRuns() {
	if !s.idleCloseMu.TryLock() {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer s.idleCloseMu.Unlock()
		s.closeIdleRuns(s.superCtx, time.Now().UTC())
	}()
}

// closeIdleRuns closes every live interactive session that nothing happened
// in for idleCloseAfter, and every finished subsession idle for
// finishedCloseAfter, through the end job, which saves a sleeping VM's work
// without waking its agent. Each is judged just before its close.
func (s *Scheduler) closeIdleRuns(ctx context.Context, now time.Time) {
	var runs []*supervised
	s.mu.Lock()
	for _, e := range s.runs {
		runs = append(runs, e)
	}
	s.mu.Unlock()
	for _, e := range runs {
		if ctx.Err() != nil {
			return
		}
		note := s.idleToClose(ctx, e, now)
		if note == "" {
			continue
		}
		if err := s.closeRun(ctx, e.runID, closeSpec{outcome: domain.RunCompleted, reason: "closed", note: note}); err != nil {
			slog.Warn("scheduler: close an idle session", "run", e.runID, "error", err)
		}
	}
}

// idleToClose returns the timeline note of the close e is due, empty when it
// is due none. A live interactive session is due one once its last activity
// is idleCloseAfter old. Only what happened counts: a question waiting for
// its owner, a pause or a turn that made no progress is no activity, and
// a sleep is the last activity of a session asleep. An operation in flight
// or a change of mode or account keeps it open, and so does a VM the memory
// guard saved while it worked: its turn waits for memory, not its owner.
//
// A finished subsession is due one after finishedCloseAfter unless a close
// would cut something short. A VM asleep counts as running nothing: the
// background shell it was saved with is not known without waking it.
func (s *Scheduler) idleToClose(ctx context.Context, e *supervised, now time.Time) string {
	s.mu.Lock()
	if s.runs[e.runID] != e || !e.status.Live() || !e.launchMode.Interactive() || e.finalizing || e.killRequested ||
		e.destroyPending || e.sleeping || e.waking != nil || e.memorySaved > 0 ||
		e.awake > 0 || e.switching != "" || e.switchIntent != nil || e.moving || e.accountSwap != nil {
		s.mu.Unlock()
		return ""
	}
	_, saving := s.saver(e.containerID)
	enhanced := e.acp && e.launchMode == domain.LaunchACP
	asleep := !e.asleepSince.IsZero()
	finished := e.activity == domain.ActivityFinished
	// The sleep time is kept across a server restart, which resets the
	// rest.
	facts := idleFacts{active: []time.Time{e.asleepSince}}
	if !asleep {
		facts = s.liveFactsLocked(e)
	}
	s.mu.Unlock()
	if !asleep {
		facts = s.sessionFacts(e.runID, enhanced, saving, facts)
	}
	quiet := facts.busy == ""
	// The sleep sweep leaves out a VM's background shells and a container's
	// pending wakeup. A close would end both.
	if sess := s.acp.session(e.runID); sess != nil && (len(sess.State().Tasks) > 0 || sess.State().WakeupPending) {
		quiet = false
	}
	facts.busy = ""
	last, _ := idleSince(facts)
	if idle := now.Sub(last); idle >= idleCloseAfter {
		return idleClosedNote
	} else if !finished || !quiet || idle < finishedCloseAfter {
		return ""
	}
	run, err := s.cfg.Store.GetRun(ctx, e.runID)
	if err != nil {
		slog.Warn("scheduler: read a finished session to close it; trying again at the next sweep", "run", e.runID, "error", err)
		return ""
	}
	if !run.OutcomeHeld() {
		return ""
	}
	return finishedClosedNote
}
