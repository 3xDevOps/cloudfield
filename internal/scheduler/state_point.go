package scheduler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

type StatePointStore interface {
	RecoveryManifests(context.Context) ([]artifact.Digest, error)
	CaptureState(context.Context, *artifact.Folder, artifact.Capture, []string, io.Reader) (artifact.Point, error)
	StatePoints(context.Context, domain.RunID) ([]artifact.Point, error)
}

type stoppedState interface {
	WithStoppedState(context.Context, runtime.ID, func(*os.File, uint64, bool) error) error
}

func (s *Scheduler) captureStoppedState(ctx context.Context, run domain.RunID, cid runtime.ID, staged *stagedWork) error {
	if s.cfg.StateObjects == nil {
		return nil
	}
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return err
	}
	if r.Spare || elsewhere(r) {
		return nil
	}
	vm, ok := s.cfg.Runtime.(stoppedState)
	if !ok {
		return errors.New("scheduler: runtime cannot capture state disks")
	}
	return vm.WithStoppedState(ctx, cid, func(disk *os.File, wake uint64, clean bool) error {
		at := time.Now().UTC()
		var point artifact.Point
		if disk != nil {
			var err error
			if point, err = s.saveStatePoint(ctx, r, at, disk, wake, clean); err != nil {
				return err
			}
		}
		if err := s.acceptStaged(ctx, r, staged, point, wake); err != nil {
			slog.Info("scheduler: the stopped sandbox's work was not captured; a release boots it", "run", r.ID, "wake", wake, "error", err)
		}
		return nil
	})
}

type stateDestroyer interface {
	DestroyWithState(context.Context, runtime.ID, func(*os.File, uint64, bool) error) error
}

func (s *Scheduler) destroyWithState(ctx context.Context, run domain.RunID, cid runtime.ID) error {
	s.mu.Lock()
	var req *parkRequest
	var captured *capturedRelease
	if entry := s.runs[run]; entry != nil && entry.end != nil {
		req, captured = entry.end.Park, entry.end.Captured
	}
	s.mu.Unlock()
	if req != nil && (s.cfg.StateObjects == nil || s.parks == nil || s.images == nil) {
		return errors.New("scheduler: checkout parking is unavailable")
	}
	if captured != nil && (s.cfg.StateObjects == nil || !s.capturing()) {
		return errors.New("scheduler: captured work is unavailable")
	}
	if s.cfg.StateObjects == nil {
		return s.cfg.Runtime.Destroy(ctx, cid)
	}
	vm, ok := s.cfg.Runtime.(stateDestroyer)
	if !ok {
		return errors.New("scheduler: runtime cannot capture state disks on removal")
	}
	err := vm.DestroyWithState(ctx, cid, func(disk *os.File, wake uint64, clean bool) error {
		if disk == nil && req == nil && captured == nil {
			return nil
		}
		r, err := s.cfg.Store.GetRun(ctx, run)
		if err != nil {
			return err
		}
		if r.Spare {
			return nil
		}
		if elsewhere(r) {
			return errors.New("scheduler: cannot capture local state for a session on another machine")
		}
		if captured != nil && (wake != captured.Wake || r.VMGeneration != captured.Generation) {
			return errors.New("scheduler: the sandbox ran since its work was captured")
		}
		var point artifact.Point
		if disk != nil {
			at := time.Now().UTC()
			switch {
			case req != nil:
				// Retrying the same stopped disk must not evict the previous recovery point.
				at = req.At
			case captured != nil:
				// Record the stopped disk again as the point it already
				// has: a reclaim can record one later than the capture's.
				_, head, headErr := s.checkCaptured(ctx, r, *captured)
				if headErr != nil {
					return headErr
				}
				at = captured.At
				if !head.At.IsZero() {
					at = head.At
				}
			}
			if point, err = s.saveStatePoint(ctx, r, at, disk, wake, clean); err != nil {
				return err
			}
		}
		if captured != nil {
			// Captured work no publish could take is parked whole,
			// still under the capture's checks.
			if err = s.capturedRemoval(ctx, r, *captured, wake, point.Disk); err != nil || req == nil {
				return err
			}
		}
		if req != nil {
			return s.parkCheckouts(ctx, r, *req, wake, clean)
		}
		return nil
	})
	if req == nil {
		return err
	}
	if err != nil && !errors.Is(err, runtime.ErrNotFound) {
		return err
	}
	// A restart can find the VM gone. Only the complete selection made
	// for this intent lets checkout cleanup proceed.
	return s.checkParkSelection(ctx, run, *req)
}

// saveStatePoint records disk as r's recovery point. The confined
// sandbox's scratch disk is discarded with the sandbox: it gives the zero
// point.
func (s *Scheduler) saveStatePoint(ctx context.Context, r *domain.Run, at time.Time, disk *os.File, wake uint64, clean bool) (artifact.Point, error) {
	if disk.Name() == filepath.Join(s.vmStateDir(r.ID, true), "disk.img") {
		return artifact.Point{}, nil
	}
	dir := s.vmStateDir(r.ID, false)
	if disk.Name() != filepath.Join(dir, "disk.img") {
		return artifact.Point{}, errors.New("scheduler: state disk does not belong to session")
	}
	dirs, err := readStateDirs(dir)
	if err != nil {
		return artifact.Point{}, err
	}
	c := artifact.Capture{Run: r.ID, Generation: r.VMGeneration, Wake: wake, At: at, Clean: clean}
	return s.cfg.StatePoints.CaptureState(ctx, s.cfg.StateObjects, c, dirs, disk)
}

// Restore only into a missing session directory. The current disk can have
// newer writes than the most recent recovery point.
func (s *Scheduler) restoreMissingState(ctx context.Context, run *domain.Run) error {
	if s.cfg.StateObjects == nil || run.Spare || elsewhere(run) {
		return nil
	}
	root := s.vmDatabasesRoot()
	dir := s.vmStateDir(run.ID, false)
	info, statErr := os.Lstat(dir)
	if statErr == nil {
		if !info.IsDir() {
			return fmt.Errorf("scheduler: expected a state directory at %s", dir)
		}
		disk, diskErr := os.Lstat(filepath.Join(dir, "disk.img"))
		if diskErr == nil {
			if !disk.Mode().IsRegular() || disk.Size() == 0 {
				return fmt.Errorf("scheduler: invalid state disk in %s", dir)
			}
			_, listErr := readStateDirs(dir)
			return listErr
		}
		if !errors.Is(diskErr, os.ErrNotExist) {
			return diskErr
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	}
	defer s.cfg.StateObjects.Hold()()
	points, err := s.cfg.StatePoints.StatePoints(ctx, run.ID)
	if err != nil || len(points) == 0 {
		return err
	}
	if statErr == nil {
		return fmt.Errorf("scheduler: missing disk.img in %s, preserve this directory and move it aside before restoring a recovery point", dir)
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	var failed error
	for _, p := range points {
		if p.Run != run.ID || p.Generation > run.VMGeneration {
			return errors.New("scheduler: recovery point does not belong to this session generation")
		}
		if err := s.cfg.StateObjects.RestoreState(ctx, p, dir); err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		if failed != nil {
			slog.Warn("scheduler: recovered an earlier state disk", "run", run.ID, "captured", p.At, "err", failed)
		}
		return nil
	}
	return fmt.Errorf("scheduler: restore session state disk: %w", failed)
}

const (
	livePointInterval = 10 * time.Minute
	minPointInterval  = 2 * time.Minute
)

type runningState interface {
	CloneRunningState(context.Context, runtime.ID, string) (*os.File, uint64, error)
}

func (s *Scheduler) queueLivePoints(now time.Time) {
	if s.cfg.StateObjects == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, entry := range s.runs {
		s.queueLivePointLocked(entry, now, false)
	}
}

func (e *supervised) canCloneState() bool {
	return e.spare == nil && !e.confined.Confined && e.status.Live() && e.containerID != "" && !e.paused && !e.sleeping &&
		e.waking == nil && e.asleepSince.IsZero() && !e.killRequested
}

func (s *Scheduler) queueLivePointLocked(entry *supervised, now time.Time, turnEnded bool) {
	if s.cfg.StateObjects == nil || entry.pointPending || !entry.canCloneState() || s.superCtx.Err() != nil {
		return
	}
	if entry.nextPoint.IsZero() {
		entry.nextPoint = entry.startedAt.Add(livePointInterval)
	}
	if !turnEnded && now.Before(entry.nextPoint) {
		return
	}
	entry.pointPending = true
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		next, err := s.takeLivePoint(s.superCtx, entry)
		if err != nil && s.superCtx.Err() == nil {
			slog.Warn("scheduler: capture live state disk", "run", entry.runID, "err", err)
		}
		s.mu.Lock()
		entry.pointPending = false
		entry.nextPoint = next
		s.mu.Unlock()
	}()
}

// Serialize background disk reads. A mandatory stopped capture never waits
// for this queue and supersedes a late live point at the database boundary.
func (s *Scheduler) takeLivePoint(ctx context.Context, entry *supervised) (time.Time, error) {
	if err := s.livePoints.LockContext(ctx); err != nil {
		return time.Time{}, err
	}
	defer s.livePoints.Unlock()
	ctx, cancel := context.WithTimeout(ctx, minPointInterval)
	defer cancel()
	retry := time.Now().Add(minPointInterval)
	if err := entry.lockLifecycle(ctx); err != nil {
		return retry, err
	}
	s.mu.Lock()
	current := s.runs[entry.runID] == entry && entry.canCloneState()
	cid := entry.containerID
	s.mu.Unlock()
	if !current {
		entry.lifecycleMu.Unlock()
		return retry, nil
	}
	disk, dirs, c, err := s.cloneState(ctx, entry.runID, cid)
	entry.lifecycleMu.Unlock()
	if err != nil {
		return retry, err
	}
	if disk != nil {
		defer func() { _ = disk.Close() }()
		if _, err = s.cfg.StatePoints.CaptureState(ctx, s.cfg.StateObjects, c, dirs, disk); err != nil {
			return retry, err
		}
	}
	return c.At.Add(livePointInterval), nil
}

func (s *Scheduler) cloneState(ctx context.Context, run domain.RunID, cid runtime.ID) (*os.File, []string, artifact.Capture, error) {
	c := artifact.Capture{Run: run, At: time.Now().UTC(), Live: true}
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil || r.Spare || elsewhere(r) {
		return nil, nil, c, err
	}
	c.Generation = r.VMGeneration
	points, err := s.cfg.StatePoints.StatePoints(ctx, run)
	if err != nil {
		return nil, nil, c, err
	}
	if len(points) > 0 && c.At.Sub(points[0].At) < minPointInterval {
		c.At = points[0].At
		return nil, nil, c, nil
	}
	vm, ok := s.cfg.Runtime.(runningState)
	if !ok {
		return nil, nil, c, errors.New("scheduler: runtime cannot clone state disks")
	}
	dir := s.vmStateDir(run, false)
	disk, wake, err := vm.CloneRunningState(ctx, cid, filepath.Join(dir, "disk.img"))
	if err != nil || disk == nil {
		return nil, nil, c, err
	}
	c.Wake = wake
	dirs, err := readStateDirs(dir)
	if err != nil {
		_ = disk.Close()
		return nil, nil, c, err
	}
	return disk, dirs, c, nil
}

func (s *Scheduler) sweepRecovery() {
	if s.cfg.StateObjects == nil {
		return
	}
	s.goMove(func() {
		if err := s.cfg.StateObjects.Sweep(s.superCtx, time.Now(), s.cfg.StatePoints.RecoveryManifests); err != nil && s.superCtx.Err() == nil {
			slog.Warn("scheduler: sweep recovery blocks", "err", err)
		}
	})
}
