package scheduler

import (
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// CurrentTurn is when the turn run's agent is in started; ok is false while
// the session is in none: not live, asleep, or between turns.
func (s *Scheduler) CurrentTurn(run domain.RunID) (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.runs[run]
	if e == nil || !e.status.Live() || e.asleep() || e.turnStartedAt.IsZero() {
		return time.Time{}, false
	}
	switch e.activity {
	case domain.ActivityWorking, domain.ActivityWaitingTools, domain.ActivityNeedsYou:
		return e.turnStartedAt, true
	}
	return time.Time{}, false
}
