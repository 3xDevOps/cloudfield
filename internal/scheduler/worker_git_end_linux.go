package scheduler

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

type workerGitCapturer interface {
	CaptureGitOnly() bool
	TimedReleaseTarget(context.Context, domain.RunID) (store.WorkerCaptureIntent, error)
	CaptureWorkerGit(context.Context, store.WorkerCaptureIntent, func(context.Context, artifact.Point) error) error
}

func (s *Scheduler) workerGitCapturer() workerGitCapturer {
	if w, ok := s.cfg.WorkerSessions.(workerGitCapturer); ok && w.CaptureGitOnly() {
		return w
	}
	return nil
}

// holdWorkerGit intercepts both ordinary and timed ends before stopForEnd
// can change the guest's index. A recorded capture cannot fall through to
// a different end path after a restart with different settings.
func (s *Scheduler) holdWorkerGit(ctx context.Context, e *supervised, end *endIntent) bool {
	w := s.workerGitCapturer()
	if end.WorkerGit == nil && w == nil {
		return false
	}
	if end.gitStaged() {
		return true
	}
	if w == nil {
		s.retryEnd(e, store.ErrConflict)
		return true
	}
	r, err := s.cfg.Store.GetRun(ctx, e.runID)
	if err != nil {
		s.retryEnd(e, err)
		return true
	}
	if !elsewhere(r) && end.WorkerGit == nil {
		return false
	}
	if end.WorkerStopping || end.Step != protocol.SandboxStepSave {
		s.retryEnd(e, store.ErrConflict)
		return true
	}
	started := time.Now()
	var counts gitengine.CaptureBytes
	err = s.stageWorkerEnd(ctx, e, end, w, &counts)
	slog.Info("scheduler: worker Git capture", "git_read_bytes", counts.Read, "git_changed_bytes", counts.Changed,
		"duration_ms", time.Since(started).Milliseconds(), "staged", err == nil)
	if err != nil {
		s.retryEnd(e, err)
	}
	return true
}

func (s *Scheduler) stageWorkerEnd(ctx context.Context, e *supervised, end *endIntent, w workerGitCapturer, counts *gitengine.CaptureBytes) error {
	i, err := w.TimedReleaseTarget(ctx, e.runID)
	if err != nil {
		return err
	}
	if i.Run != e.runID || i.Wake == 0 || i.Generation < 1 || i.CreateID == "" {
		return store.ErrConflict
	}
	target := timedWorker{Intent: i, At: s.cfg.Now().UTC()}
	if t := end.Timed; t != nil {
		if t.Worker == nil || t.Worker.Intent != i {
			return store.ErrConflict
		}
		target = *t.Worker
	}
	if prev := end.WorkerGit; prev != nil {
		if prev.Intent != i || end.Timed != nil && !prev.At.Equal(target.At) {
			return store.ErrConflict
		}
		target = prev.timedWorker
	}
	checkLocked := func(ctx context.Context) error {
		if s.runs[e.runID] != e || e.end == nil || e.end.Kind != end.Kind || e.end.Step != protocol.SandboxStepSave ||
			e.end.Timed != end.Timed || e.end.StartAfter || e.diskHeld || s.heldLocked(e.runID) != nil ||
			e.end.WorkerEnd != nil || e.end.WorkerStopping || e.containerID == "" || e.gone ||
			e.spare != nil || e.helper != nil || e.sharesVMLocked() {
			return store.ErrConflict
		}
		return ctx.Err()
	}
	check := func(ctx context.Context) error {
		if end.Timed != nil {
			if err := s.checkTimedWorker(ctx, e, end.Timed, false); err != nil {
				return err
			}
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		return checkLocked(ctx)
	}
	if err = check(ctx); err != nil {
		return err
	}
	capture := workerCapture{s: s, intent: i, at: target.At, eligible: check}
	db, _, err := capture.storage()
	if err != nil {
		return err
	}
	if end.WorkerGit == nil {
		if err = s.persistEnd(e, func(next *endIntent) {
			next.WorkerGit = &workerGitEnd{timedWorker: target}
		}); err != nil {
			return err
		}
	}
	var pending workerGitEnd
	err = w.CaptureWorkerGit(ctx, i, func(ctx context.Context, p artifact.Point) error {
		if pending.State != (artifact.Digest{}) || p.Run != i.Run || p.Generation != i.Generation || p.Wake != i.Wake ||
			p.Live || p.Manifest == (artifact.Digest{}) || p.Disk == (artifact.Digest{}) || p.At.IsZero() {
			return store.ErrConflict
		}
		points, err := db.StatePoints(ctx, i.Run)
		if err != nil {
			return err
		}
		if len(points) == 0 || points[0] != p {
			return store.ErrConflict
		}
		pending = workerGitEnd{timedWorker: target, State: p.Manifest}
		if prev := end.WorkerGit; prev == nil || prev.State == (artifact.Digest{}) {
			// Keep the state selection before staging. A retry must not
			// combine an older tree with a different state point.
			record := pending
			if err := s.persistEnd(e, func(next *endIntent) { next.WorkerGit = &record }); err != nil {
				return err
			}
		} else if prev.State != p.Manifest {
			return store.ErrConflict
		}
		if s.cfg.NativeDir != "" && s.acp != nil && s.acp.current(i.Run) != nil {
			defer s.acp.lockOp(i.Run)()
		}
		c := artifact.Capture{Run: i.Run, Generation: i.Generation, Wake: i.Wake, At: target.At}
		return capture.stage(ctx, c, counts)
	})
	if err != nil {
		return err
	}
	if pending.State == (artifact.Digest{}) {
		return errors.New("scheduler: worker did not supply a frozen point")
	}
	if err = check(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = checkLocked(ctx); err != nil {
		return err
	}
	if e.end.WorkerGit == nil || *e.end.WorkerGit != pending {
		return store.ErrConflict
	}
	pending.Staged = true
	return s.persistEndLocked(e, func(next *endIntent) {
		next.WorkerGit = &pending
		next.RemoveError, next.RetryAt = "", time.Time{}
	})
}
