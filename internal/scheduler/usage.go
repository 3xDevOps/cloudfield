package scheduler

import (
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type AwakeChange = store.AwakeChange

// Capture short transitions even when admission has no limit to enforce.
// Observing usage must not dispatch waiting starts.
func (s *Scheduler) noteUsage(cause string) {
	if s.cfg.AwakeChanged != nil {
		s.observeAwake(cause)
	}
}

func (s *Scheduler) inactiveState(id domain.RunID) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.runs[id]
	if e != nil && !e.gone && !e.status.Terminal() && (e.paused || !e.asleepSince.IsZero()) {
		return "asleep"
	}
	return "none"
}
