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

// Persist capture-only mode with the first end record. A failed lookup
// must not turn into a release on a different server configuration.
func (s *Scheduler) markWorkerGitLocked(e *supervised, end *endIntent) {
	if end.WorkerGit != nil || s.workerGitCapturer() == nil || e.gone || e.helper != nil || e.containerID == "" {
		return
	}
	if end.Timed != nil {
		if end.Timed.Worker != nil {
			end.WorkerGit = &workerGitEnd{timedWorker: *end.Timed.Worker}
		}
		return
	}
	i := store.WorkerCaptureIntent{Run: e.runID}
	if r, err := s.cfg.Store.GetRun(s.superCtx, e.runID); err == nil {
		if !elsewhere(r) {
			return
		}
		i.Worker, i.Generation = r.Machine, r.VMGeneration
	}
	end.WorkerGit = &workerGitEnd{timedWorker: timedWorker{Intent: i}, Exited: e.exitObserved}
}

// holdWorkerGit runs before stopForEnd can change the guest's index.
// The second result requests the wake queued during a timed capture.
func (s *Scheduler) holdWorkerGit(ctx context.Context, e *supervised, end *endIntent) (bool, bool) {
	if end.WorkerGit == nil {
		return false, false
	}
	if end.WorkerGit.Exited || end.gitStaged() && !end.StartAfter {
		return true, false
	}
	if end.WorkerStopping || end.Step != protocol.SandboxStepSave {
		s.retryEnd(e, store.ErrConflict)
		return true, false
	}
	w := s.workerGitCapturer()
	var err error
	switch {
	case end.StartAfter:
		err = store.ErrConflict
	case w == nil:
		s.retryEnd(e, store.ErrConflict)
		return true, false
	default:
		started := time.Now()
		var counts gitengine.CaptureBytes
		err = s.stageWorkerEnd(ctx, e, end, w, &counts)
		slog.Info("scheduler: worker Git capture", "git_read_bytes", counts.Read, "git_changed_bytes", counts.Changed,
			"duration_ms", time.Since(started).Milliseconds(), "staged", err == nil)
	}
	if err != nil {
		db, _ := s.cfg.StatePoints.(*store.DB)
		if t := end.Timed; db != nil && end.Kind == endKindReleasing && (t == nil || t.Worker != nil && *t.Worker == end.WorkerGit.timedWorker) {
			return true, s.returnWorkerGuest(ctx, db, e, t, end.WorkerGit.Intent, err)
		}
		s.retryEnd(e, err)
	}
	return true, false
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
	prev := end.WorkerGit
	if prev.Intent.ID == "" {
		if prev.Intent.Run != i.Run || prev.Intent.Worker != "" && (prev.Intent.Worker != i.Worker || prev.Intent.Generation != i.Generation) {
			return store.ErrConflict
		}
	} else {
		if prev.Intent != i || end.Timed != nil && !prev.At.Equal(target.At) {
			return store.ErrConflict
		}
		// A disconnect can append a controller notice after staging. A
		// fresh attempt binds that history and the Git work together,
		// still under the original wake and frozen state selection.
		if s.cfg.NativeDir == "" || !target.At.After(prev.At) {
			target = prev.timedWorker
		}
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
			if timedErr := s.checkTimedWorker(ctx, e, end.Timed, false); timedErr != nil {
				return timedErr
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
	if prev.timedWorker != target {
		if err = s.persistEnd(e, func(next *endIntent) {
			next.WorkerGit = &workerGitEnd{timedWorker: target, State: prev.State}
		}); err != nil {
			return err
		}
	}
	var pending workerGitEnd
	var selection artifact.Digest
	err = w.CaptureWorkerGit(ctx, i, func(ctx context.Context, p artifact.Point) error {
		if pending.State != (artifact.Digest{}) || p.Run != i.Run || p.Generation != i.Generation || p.Wake != i.Wake ||
			p.Live || p.Manifest == (artifact.Digest{}) || p.Disk == (artifact.Digest{}) || p.At.IsZero() {
			return store.ErrConflict
		}
		points, readErr := db.StatePoints(ctx, i.Run)
		if readErr != nil {
			return readErr
		}
		if len(points) == 0 || points[0] != p {
			return store.ErrConflict
		}
		pending = workerGitEnd{timedWorker: target, State: p.Manifest}
		if prev.State == (artifact.Digest{}) {
			// Keep the state selection before staging. A retry must not
			// combine an older tree with a different state point.
			record := pending
			if recordErr := s.persistEnd(e, func(next *endIntent) { next.WorkerGit = &record }); recordErr != nil {
				return recordErr
			}
		} else if prev.State != p.Manifest {
			return store.ErrConflict
		}
		if s.cfg.NativeDir != "" && s.acp != nil && s.acp.current(i.Run) != nil {
			defer s.acp.lockOp(i.Run)()
		}
		c := artifact.Capture{Run: i.Run, Generation: i.Generation, Wake: i.Wake, At: target.At}
		if stageErr := capture.stage(ctx, c, counts, p); stageErr != nil {
			return stageErr
		}
		if s.cfg.NativeDir == "" {
			return nil
		}
		ref, proofErr := db.WorkerNative(ctx, i, artifact.Digest{})
		if proofErr != nil {
			return proofErr
		}
		if ref.Scope.CodexVM && !p.Clean {
			return nil
		}
		proof, proofErr := db.FrozenWorker(ctx, i, target.At, p.Manifest)
		if proofErr != nil {
			return proofErr
		}
		selection, proofErr = frozenSelection(proof)
		return proofErr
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
	pending.Selection = selection
	return s.persistEndLocked(e, func(next *endIntent) {
		next.WorkerGit = &pending
		next.RemoveError, next.RetryAt = "", time.Time{}
	})
}
