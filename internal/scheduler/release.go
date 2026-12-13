package scheduler

import (
	"context"
	"fmt"
	"os"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// Release removes the sandbox a session has now. An open session's release
// saves its work, removes the sandbox and leaves the session open where it
// was; one runs already is joined. An ended session's end that waits is
// started, or the one under way joined, ahead of the drain. Either is waited
// for until the answer time. A session with no sandbox has nothing to
// release. A record of an ended session that waits for recovery is taken up
// here when it owes a removal, and answered as still cleaning up when it
// does not.
func (s *Scheduler) Release(ctx context.Context, run domain.RunID, actor domain.MemberID) error {
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return err
	}
	if !r.Status.Terminal() {
		return s.releaseOpen(ctx, run, actor)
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

// releaseOpen is Release of run's open session, which actor asked for.
func (s *Scheduler) releaseOpen(ctx context.Context, run domain.RunID, actor domain.MemberID) error {
	ctx = s.answering(ctx)
	s.mu.Lock()
	entry := s.runs[run]
	var done <-chan struct{}
	var refused error
	switch {
	case entry == nil:
		refused = fmt.Errorf("%w: session has no live sandbox", ErrInvalidTransition)
	case entry.releasingLocked():
		done = s.goEndLocked(entry)
	case entry.end != nil:
		refused = errEnding
	case entry.starting != nil:
		refused = errStarting
	}
	s.mu.Unlock()
	if refused != nil {
		return refused
	}
	if done == nil {
		if err := entry.lockLifecycle(ctx); err != nil {
			return err
		}
		var err error
		if done, err = s.startRelease(entry, actor, nil); done == nil {
			entry.lifecycleMu.Unlock()
		}
		if err != nil {
			return err
		}
	}
	if done != nil {
		s.waitEnd(ctx, done)
	}
	return nil
}
