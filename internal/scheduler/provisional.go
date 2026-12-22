package scheduler

import (
	"context"
	"log/slog"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// provisionalGrace is how long a child run's turn end waits for the next
// turn, such as one its unread mail wakes, before its last message is
// forwarded.
var provisionalGrace = 15 * time.Second

// TurnEnded hands a child run's last message to coordination, which
// forwards it to the parent as a provisional report unless the turn
// reported. A turn that started within provisionalGrace or a waiting outcome
// keeps it back; an answered one does not, so the parent hears from a child
// that stays open. A Headless run's turn end also ends the time its agent
// may name its branch.
func (s *Scheduler) TurnEnded(run domain.RunID, message string) {
	s.mu.Lock()
	entry := s.runs[run]
	if entry == nil {
		s.mu.Unlock()
		return
	}
	started := entry.turnStartedAt
	s.queueLivePointLocked(entry, time.Now(), true)
	// A Headless agent's turn ends with its result, which no report
	// carries, and its process exits after it: the branch is named now,
	// while the checkout is there, and finalize waits for it.
	naming := entry.launchMode == domain.LaunchHeadless && !entry.acp && s.superCtx.Err() == nil
	if naming {
		s.wg.Add(1)
	}
	s.mu.Unlock()
	if naming {
		func() {
			defer s.wg.Done()
			s.nameBranchAtTurnEnd(entry)
		}()
	}
	s.forwardTurnEnd(entry, started, message)
}

const forwardTurnEndWork = "forward a turn's last message to the parent session"

// forwardTurnEnd is TurnEnded for the turn of entry that started at started.
func (s *Scheduler) forwardTurnEnd(entry *supervised, started time.Time, message string) {
	run := entry.runID
	if !s.hasParent(run) {
		return
	}
	forward := func() {
		s.mu.Lock()
		current := s.runs[run] == entry && entry.turnStartedAt.Equal(started) && (!entry.waits() || entry.answered())
		s.mu.Unlock()
		c := s.coordinationSeam()
		if !current || c == nil || s.superCtx.Err() != nil {
			return
		}
		ctx, cancel := context.WithTimeout(s.superCtx, 30*time.Second)
		defer cancel()
		if err := c.svc.ProvisionalReport(ctx, run, started, message); err != nil {
			slog.Warn("scheduler: forward the child's last message to its parent", "run", run, "error", err)
		}
	}
	time.AfterFunc(provisionalGrace, func() { s.handle(forwardTurnEndWork, run, "report", forward) })
}

// hasParent reports whether run is a child run.
func (s *Scheduler) hasParent(run domain.RunID) bool {
	r, err := s.cfg.Store.GetRun(s.superCtx, run)
	return err == nil && r.ParentRunID != ""
}
