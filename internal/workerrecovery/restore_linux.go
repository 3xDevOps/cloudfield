package workerrecovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// Saves tells the point of the state disk that goes with the checkout
// RestoreGit restores, and the zero digest where that is of no save.
type Saves interface {
	SavedState(run *domain.Run) (artifact.Digest, error)
}

var _ Saves = (*gitengine.Engine)(nil)

// Restore calls install once, after verifying all the disks. The state disk
// is the one saves names, no other where that is lost, and else the newest
// that reads back. On failure the caller must discard any partial
// installation before retrying.
func (c *Controller) Restore(ctx context.Context, dst Target, saves Saves, install Install) (point artifact.Point, err error) {
	return c.restore(ctx, dst, saves, install, false)
}

func (c *Controller) restore(ctx context.Context, dst Target, saves Saves, install Install, frozen bool) (point artifact.Point, err error) {
	if install == nil {
		return point, errors.New("workerrecovery: missing installer")
	}
	run, err := c.target(ctx, dst)
	if err != nil {
		return point, err
	}
	dir, err := os.MkdirTemp(c.scratch, "recovery-")
	if err != nil {
		return point, err
	}
	defer func() {
		err = errors.Join(err, os.RemoveAll(dir))
		if err != nil {
			point = artifact.Point{}
		}
	}()
	points, err := c.db.StatePoints(ctx, dst.Source.Run)
	if err != nil {
		return point, err
	}
	if len(points) == 0 {
		return point, errors.New("workerrecovery: no recovery point")
	}
	parks, err := c.db.SelectedParks(ctx, dst.Source.Run)
	if err != nil {
		return point, err
	}
	if frozen {
		// A verified carry supersedes no park in its own generation.
		// Older selections remain available for their original point.
		for key, park := range parks {
			if park.Generation >= dst.Source.Generation {
				return point, store.ErrConflict
			}
			delete(parks, key)
		}
	}
	var disks Restore
	if len(parks) > 0 {
		park, ok := parks[dst.Source.Run]
		if !ok || len(parks) != 1 || !park.Readable || park.Live || park.Capture != points[0].Capture || park.Generation != dst.Source.Generation {
			return point, errors.New("workerrecovery: need a readable primary checkout from the stopped capture")
		}
		disks.Park = &park
	} else {
		saved, savedErr := saves.SavedState(run)
		if savedErr != nil {
			return point, savedErr
		}
		if saved != (artifact.Digest{}) {
			points = slices.DeleteFunc(points, func(p artifact.Point) bool { return p.Manifest != saved })
			if len(points) == 0 {
				return point, errors.New("workerrecovery: the state disk that goes with the saved checkout is not kept")
			}
		}
	}
	stateDir := filepath.Join(dir, "state")
	disks.Point, err = c.restoreState(ctx, dst.Source, points, stateDir)
	if err != nil {
		return point, err
	}
	raw, err := os.ReadFile(filepath.Join(stateDir, "dirs.json"))
	if err != nil {
		return point, err
	}
	if err = json.Unmarshal(raw, &disks.Dirs); err != nil {
		return point, err
	}
	if !validDirs(disks.Dirs) {
		return point, errors.New("workerrecovery: invalid state directories")
	}
	state, err := os.Open(filepath.Join(stateDir, "disk.img"))
	if err != nil {
		return point, err
	}
	defer func() { err = errors.Join(err, state.Close()) }()
	stateInput := &diskStream{file: state, left: disks.Point.Size}
	disks.State = stateInput
	var checkoutInput *diskStream
	if disks.Park != nil {
		path, restoreErr := c.objects.RestorePark(ctx, *disks.Park, dir)
		if restoreErr != nil {
			return point, fmt.Errorf("workerrecovery: restore checkout: %w", restoreErr)
		}
		checkout, openErr := os.Open(path)
		if openErr != nil {
			return point, openErr
		}
		defer func() { err = errors.Join(err, checkout.Close()) }()
		checkoutInput = &diskStream{file: checkout, left: disks.Park.Size}
		disks.Checkout = checkoutInput
	}
	if _, err = c.target(ctx, dst); err != nil {
		return point, err
	}
	if err = install(ctx, dst, disks); err != nil {
		return point, fmt.Errorf("workerrecovery: install: %w", err)
	}
	if !stateInput.complete || checkoutInput != nil && !checkoutInput.complete {
		return point, errors.New("workerrecovery: incomplete disk installation")
	}
	if _, err = c.target(ctx, dst); err != nil {
		return point, err
	}
	return disks.Point, nil
}

func (c *Controller) restoreState(ctx context.Context, src Session, points []artifact.Point, dir string) (artifact.Point, error) {
	defer c.objects.Hold()()
	var failures error
	for _, p := range points {
		if p.Generation < 1 || p.Generation > src.Generation || p.Wake == 0 {
			return artifact.Point{}, errors.New("workerrecovery: inconsistent state point")
		}
		err := c.objects.RestoreState(ctx, p, dir)
		if err == nil {
			return p, nil
		}
		if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, artifact.ErrCorrupt) {
			return artifact.Point{}, err
		}
		failures = errors.Join(failures, err)
	}
	return artifact.Point{}, fmt.Errorf("workerrecovery: no usable state: %w", failures)
}

// diskStream exposes neither a controller path nor a seekable descriptor.
type diskStream struct {
	file     *os.File
	left     int64
	complete bool
}

// ReadAt rereads requested blocks after the full image was consumed.
func (s *diskStream) ReadAt(p []byte, off int64) (int, error) {
	if !s.complete {
		return 0, io.ErrUnexpectedEOF
	}
	return s.file.ReadAt(p, off)
}

// SkipHole is linkwire.HoleSkipper: a restored disk is mostly holes.
func (s *diskStream) SkipHole(n int64) bool {
	at, err := s.file.Seek(0, io.SeekCurrent)
	if err != nil {
		return false
	}
	skipped := n <= s.left && disk.NextData(s.file, at) >= at+n
	to := at
	if skipped {
		to += n
		s.left -= n
	}
	// Where the file cannot go on from there, the next read says so.
	if _, err = s.file.Seek(to, io.SeekStart); err != nil {
		s.left = -1
	}
	return skipped
}

func (s *diskStream) Read(p []byte) (int, error) {
	n, err := s.file.Read(p)
	s.left -= int64(n)
	s.complete = err == io.EOF && s.left == 0
	return n, err
}
