package workerrecovery

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

var ErrTooSoon = errors.New("live capture too soon")

type Session struct {
	Team, Worker string
	Run          domain.RunID
	Generation   int64
}

// State is an immutable, authenticated export. The caller owns Data.
type State struct {
	Capture artifact.Capture
	Dirs    []string
	Size    int64
	Disk    artifact.Digest
	Data    io.Reader
}

type Target struct {
	Source     Session
	Worker     string
	Generation int64
}

type Restore struct {
	Point    artifact.Point
	Dirs     []string
	State    io.Reader
	Park     *artifact.Park
	Checkout io.Reader
	// CheckoutBlocks is the artifact.BlocksDigest of Checkout, where it was
	// asked for.
	CheckoutBlocks artifact.Digest
}

// Install must consume both supplied streams through EOF before returning.
// It stages disks only. A failed install never authorizes a handover.
type Install func(context.Context, Target, Restore) error

type Controller struct {
	team    string
	db      *store.DB
	objects *artifact.Folder
	scratch string
}

// New binds trusted resources of one controller. The team, database,
// artifact key and private scratch root must all come from its configuration.
func New(team string, db *store.DB, objects *artifact.Folder, scratch string) (*Controller, error) {
	if team == "" || db == nil || objects == nil || !filepath.IsAbs(scratch) {
		return nil, errors.New("workerrecovery: incomplete controller")
	}
	return &Controller{team, db, objects, scratch}, nil
}

func (c *Controller) current(ctx context.Context, src Session) (*domain.Run, error) {
	if src.Team != c.team || src.Run == "" || src.Worker == "" || src.Generation < 1 {
		return nil, errors.New("workerrecovery: invalid source placement")
	}
	r, err := c.db.GetRun(ctx, src.Run)
	if err != nil {
		return nil, err
	}
	if r.Machine != src.Worker || r.VMGeneration != src.Generation || r.Spare || len(r.Extras) != 0 {
		return nil, errors.New("workerrecovery: source must match the session's only checkout and placement")
	}
	return r, nil
}

func (c *Controller) target(ctx context.Context, dst Target) (*domain.Run, error) {
	if dst.Worker == "" || dst.Worker == dst.Source.Worker || dst.Generation <= dst.Source.Generation {
		return nil, errors.New("workerrecovery: expected a different worker and a newer generation")
	}
	return c.current(ctx, dst.Source)
}

func validDirs(dirs []string) bool {
	seen := make(map[string]bool, len(dirs))
	for _, dir := range dirs {
		if !fs.ValidPath(dir) || dir == "." || strings.ContainsRune(dir, 0) || seen[dir] {
			return false
		}
		seen[dir] = true
	}
	return len(dirs) > 0
}

// CheckState is nil when the manifest and every block of the kept point p
// read back whole. A lost object wraps fs.ErrNotExist and a damaged one
// artifact.ErrCorrupt.
func (c *Controller) CheckState(ctx context.Context, p artifact.Point) error {
	defer c.objects.Hold()()
	return c.objects.CheckState(ctx, p)
}

// Known is the blocks kept of the point p, the zero digest for one that
// does not read back, and what reads one.
func (c *Controller) Known(ctx context.Context, p artifact.Point) ([]artifact.Digest, func(artifact.Digest) ([]byte, error), error) {
	defer c.objects.Hold()()
	blocks, err := c.objects.KeptBlocks(ctx, p)
	return blocks, func(id artifact.Digest) ([]byte, error) { return c.objects.Get(ctx, id) }, err
}

// SaveState accepts a running clone or a mandatory quiescent image. For a
// stopped release with a parked checkout, workercapture.Capture saves both.
func (c *Controller) SaveState(ctx context.Context, src Session, state State) (artifact.Point, error) {
	if _, err := c.current(ctx, src); err != nil {
		return artifact.Point{}, err
	}
	cap := state.Capture
	if cap.Run != src.Run || cap.Generation != src.Generation || cap.Wake == 0 || cap.At.IsZero() ||
		!time.Unix(0, cap.At.UnixNano()).Equal(cap.At) || cap.Live && cap.Clean ||
		state.Size <= 0 || state.Disk == (artifact.Digest{}) || state.Data == nil || !validDirs(state.Dirs) {
		return artifact.Point{}, errors.New("workerrecovery: incomplete or inconsistent state export")
	}
	points, err := c.db.StatePoints(ctx, src.Run)
	if err != nil {
		return artifact.Point{}, err
	}
	if len(points) > 0 {
		last := points[0]
		if last.Generation > cap.Generation || last.Generation == cap.Generation && (last.Wake > cap.Wake || cap.At.Before(last.At)) {
			return artifact.Point{}, errors.New("workerrecovery: stale state export")
		}
		// Same-time retries must pass the store's exact manifest comparison.
		if cap.Live && !cap.At.Equal(last.At) && cap.At.Sub(last.At) < 2*time.Minute {
			return artifact.Point{}, ErrTooSoon
		}
	}
	return c.db.CaptureState(ctx, c.objects, cap, state.Dirs, artifact.VerifiedDisk(state.Data, state.Disk, state.Size))
}
