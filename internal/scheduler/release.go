package scheduler

import (
	"context"
	"fmt"
	"os"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// Release removes the sandbox an ended session still has now, ahead of the
// drain: it starts the session's end that waits, or joins the one under
// way, and waits for it until the answer time. An ended session with no
// sandbox has nothing to release. A record that waits for recovery is taken
// up here when it owes a removal, and answered as still cleaning up when
// it does not.
func (s *Scheduler) Release(ctx context.Context, run domain.RunID, _ domain.MemberID) error {
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return err
	}
	if !r.Status.Terminal() {
		return fmt.Errorf("%w: release requires a finished session (%s)", ErrInvalidTransition, r.Status)
	}
	entry, _, err := s.reconcileRetainedSidecarForDelete(ctx, run)
	if err != nil {
		return err
	}
	s.mu.Lock()
	var done <-chan struct{}
	if entry != nil && entry.end != nil {
		done = s.goEndLocked(entry)
	}
	s.mu.Unlock()
	if done != nil {
		s.waitEnd(s.answering(ctx), done)
		return nil
	}
	if _, err = os.Stat(s.sidecarPath(run)); entry == nil && err == nil {
		return fmt.Errorf("%w: release cleanup still in progress", ErrInvalidTransition)
	}
	return nil
}
