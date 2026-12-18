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

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

type StatePointStore interface {
	CaptureState(context.Context, *artifact.Folder, artifact.Capture, []string, io.Reader) (artifact.Point, error)
	StatePoints(context.Context, domain.RunID) ([]artifact.Point, error)
}

type stoppedState interface {
	WithStoppedState(context.Context, runtime.ID, func(*os.File, uint64, bool) error) error
}

func (s *Scheduler) captureStoppedState(ctx context.Context, run domain.RunID, cid runtime.ID) error {
	if s.cfg.StateObjects == nil {
		return nil
	}
	r, err := s.cfg.Store.GetRun(ctx, run)
	if err != nil {
		return err
	}
	if elsewhere(r) {
		return nil
	}
	vm, ok := s.cfg.Runtime.(stoppedState)
	if !ok {
		return errors.New("scheduler: runtime cannot capture state disks")
	}
	return vm.WithStoppedState(ctx, cid, func(disk *os.File, wake uint64, clean bool) error {
		dir := filepath.Join(s.vmDatabasesRoot(), string(run))
		if disk.Name() != filepath.Join(dir, "disk.img") {
			return errors.New("scheduler: state disk does not belong to session")
		}
		dirs, err := readStateDirs(dir)
		if err != nil {
			return err
		}
		c := artifact.Capture{Run: run, Generation: r.VMGeneration, Wake: wake, At: time.Now().UTC(), Clean: clean}
		_, err = s.cfg.StatePoints.CaptureState(ctx, s.cfg.StateObjects, c, dirs, disk)
		return err
	})
}

// Restore only into a missing session directory. The current disk can have
// newer writes than the most recent recovery point.
func (s *Scheduler) restoreMissingState(ctx context.Context, run *domain.Run) error {
	if s.cfg.StateObjects == nil || elsewhere(run) {
		return nil
	}
	root := s.vmDatabasesRoot()
	dir := filepath.Join(root, string(run.ID))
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
