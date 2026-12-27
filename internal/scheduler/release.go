package scheduler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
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
	return s.release(ctx, run, actor, nil)
}

// ErrSandboxChanged refuses a release that names a sandbox the session no
// longer has.
var ErrSandboxChanged = fmt.Errorf("%w: the session's sandbox is not the one named", ErrInvalidTransition)

// ReleaseSandbox is Release of sandbox, an instance Sandbox reported: it
// frees nothing once the session has another sandbox, or none, which it
// asks under the lock the release takes.
func (s *Scheduler) ReleaseSandbox(ctx context.Context, run domain.RunID, actor domain.MemberID, sandbox string) error {
	return s.release(ctx, run, actor, &sandbox)
}

// A relaunch can replace the entry, and a new sandbox on the same entry
// can reuse its runtime ID. Removing the old sandbox advances sleepGen.
type releaseTarget struct {
	entry *supervised
	id    runtime.ID
	gen   uint64
}

func targetOf(entry *supervised) releaseTarget {
	if entry == nil {
		return releaseTarget{}
	}
	return releaseTarget{entry, entry.containerID, entry.sleepGen}
}

// release is Release, of only sandbox when it is set.
func (s *Scheduler) release(ctx context.Context, run domain.RunID, actor domain.MemberID, sandbox *string) error {
	s.mu.Lock()
	target := targetOf(s.runs[run])
	s.mu.Unlock()
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return err
	}
	if !r.Status.Terminal() {
		return s.releaseOpen(ctx, run, actor, sandbox, target)
	}
	entry, _, err := s.reconcileRetainedSidecarForDelete(ctx, run)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if !sandboxNamed(entry, sandbox) {
		s.mu.Unlock()
		return ErrSandboxChanged
	}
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
func (s *Scheduler) releaseOpen(ctx context.Context, run domain.RunID, actor domain.MemberID, sandbox *string, target releaseTarget) error {
	ctx = s.answering(ctx)
	s.mu.Lock()
	entry := s.runs[run]
	var done <-chan struct{}
	var refused error
	switch {
	case entry == nil:
		refused = fmt.Errorf("%w: session has no live sandbox", ErrInvalidTransition)
	case targetOf(entry) != target || !sandboxNamed(entry, sandbox):
		refused = ErrSandboxChanged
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
		still := func(*endIntent) error {
			if targetOf(entry) != target || !sandboxNamed(entry, sandbox) {
				return ErrSandboxChanged
			}
			return nil
		}
		if done, err = s.startRelease(entry, actor, still); done == nil {
			entry.lifecycleMu.Unlock()
		}
		if err != nil {
			return err
		}
		if done == nil && sandbox != nil {
			return ErrSandboxChanged
		}
	}
	if done != nil {
		s.waitEnd(ctx, done)
	}
	return nil
}

// sandboxNamed reports, under Scheduler.mu, whether entry is the sandbox
// a release names, which every sandbox is when it names none.
func sandboxNamed(entry *supervised, sandbox *string) bool {
	return sandbox == nil || entry != nil && *sandbox != "" && sandboxInstance(entry) == *sandbox
}

// sandboxInstance names entry's sandbox as Sandbox reports it, or is empty
// while it has none.
func sandboxInstance(entry *supervised) string {
	if entry.containerID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(entry.containerID))
	return hex.EncodeToString(sum[:16])
}
