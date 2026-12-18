package scheduler

import (
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type AwakeChange = store.AwakeChange

// UsageAwake is the set to reconcile after recovery has adopted surviving
// sandboxes. The owner of a session can differ from its mounted home.
func (s *Scheduler) UsageAwake() []domain.RunID {
	s.mu.Lock()
	defer s.mu.Unlock()
	var live []domain.RunID
	for id, e := range s.runs {
		if e.containerID != "" && e.spare == nil && !e.gone && !e.paused && e.asleepSince.IsZero() && !e.status.Terminal() {
			live = append(live, id)
		}
	}
	return live
}
