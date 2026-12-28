package workerrecovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
)

// Releases is the part of *workerrelease.Deliveries a return reads. It
// sends nothing: a return never asks a worker about a release again.
type Releases interface {
	Delivered(id string) (workerrelease.Operation, workerrelease.Confirmation, error)
}

var _ Releases = (*workerrelease.Deliveries)(nil)

// Released is a session whose sandbox its worker confirmed it removed,
// and the create that brings it back. Every field is set, from the
// controller's own records: none comes from a worker.
type Released struct {
	// Source is the removed sandbox, on the worker that removed it.
	Source Session
	// Controller and Create are those of the create statement Source was
	// first admitted with.
	Controller, Create string
	// Operation and Wake are those of the release the session's record
	// keeps as the one it returns from (store.WorkerReturn).
	Operation string
	Wake      uint64
	// Worker and Generation are of the create the session is placing
	// with now. The worker may be Source's own.
	Worker     string
	Generation int64
	// Kept is the controller's record of its release operations.
	Kept Releases
	// Blocks has the checkout proved by its CheckoutBlocks, which its
	// receiver checks, in place of its SHA-256.
	Blocks bool
}

// stored is what a confirmed release left on the controller.
type stored struct {
	point artifact.Point
	park  artifact.Park
}

// RestoreReleased calls install once with the state disk and the parked
// checkout that the confirmed release of dst.Source stored, and no other:
// it never gives an older point, a state disk alone or a fresh checkout.
// Its caller holds the session's exclusion, has reserved dst.Generation
// and has not sent its create. The destination may be the worker that
// removed the sandbox: nothing here takes that worker to be lost.
//
// The session's row, its placement, the release its record returns from,
// that operation with its stored confirmation, the newest point and the
// selected park are read before install and again after it, and must say
// the same both times. Any error leaves every record and every stored
// object as it was. An error that wraps workerrelease.ErrUnconfirmed is a
// release whose outcome is not known here. On failure the caller discards
// any partial installation before retrying.
func (c *Controller) RestoreReleased(ctx context.Context, dst Released, install Install) (point artifact.Point, err error) {
	if install == nil {
		return point, errors.New("workerrecovery: missing installer")
	}
	saved, err := c.released(ctx, dst)
	if err != nil {
		return point, err
	}
	dir, err := os.MkdirTemp(c.scratch, "return-")
	if err != nil {
		return point, err
	}
	defer func() {
		err = errors.Join(err, os.RemoveAll(dir))
		if err != nil {
			point = artifact.Point{}
		}
	}()
	stateDir := filepath.Join(dir, "state")
	if _, err = c.restoreState(ctx, dst.Source, []artifact.Point{saved.point}, stateDir); err != nil {
		return point, err
	}
	disks := Restore{Point: saved.point, Park: &saved.park}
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
	var path string
	if dst.Blocks {
		path, disks.CheckoutBlocks, err = c.objects.RestoreParkBlocks(ctx, saved.park, dir)
	} else {
		path, err = c.objects.RestorePark(ctx, saved.park, dir)
	}
	if err != nil {
		return point, fmt.Errorf("workerrecovery: restore checkout: %w", err)
	}
	checkout, err := os.Open(path)
	if err != nil {
		return point, err
	}
	defer func() { err = errors.Join(err, checkout.Close()) }()
	stateInput := &diskStream{file: state, left: saved.point.Size}
	checkoutInput := &diskStream{file: checkout, left: saved.park.Size}
	disks.State, disks.Checkout = stateInput, checkoutInput

	if err = c.unchanged(ctx, dst, saved); err != nil {
		return point, err
	}
	to := Target{Source: dst.Source, Worker: dst.Worker, Generation: dst.Generation}
	if err = install(ctx, to, disks); err != nil {
		return point, fmt.Errorf("workerrecovery: install: %w", err)
	}
	if !stateInput.complete || !checkoutInput.complete {
		return point, errors.New("workerrecovery: incomplete disk installation")
	}
	if err = c.unchanged(ctx, dst, saved); err != nil {
		return point, err
	}
	return saved.point, nil
}

// unchanged is nil while the records still say what was read as saved.
func (c *Controller) unchanged(ctx context.Context, dst Released, saved stored) error {
	again, err := c.released(ctx, dst)
	if err == nil && again != saved {
		err = errors.New("workerrecovery: what the release stored changed during the return")
	}
	return err
}

// released reads what the confirmed release of dst.Source stored, and
// refuses unless every record names that one sandbox and the session is
// placing at dst.Generation with nothing made since.
func (c *Controller) released(ctx context.Context, dst Released) (stored, error) {
	src := dst.Source
	if src.Team != c.team || src.Run == "" || src.Worker == "" || src.Generation < 1 ||
		dst.Controller == "" || dst.Create == "" || dst.Operation == "" || dst.Wake == 0 ||
		dst.Worker == "" || dst.Generation <= src.Generation || dst.Kept == nil {
		return stored{}, errors.New("workerrecovery: incomplete return of a released session")
	}
	r, err := c.db.GetRun(ctx, src.Run)
	if err != nil {
		return stored{}, err
	}
	if r.Machine != store.WorkersNone || r.VMGeneration != dst.Generation || r.Spare || len(r.Extras) != 0 {
		return stored{}, errors.New("workerrecovery: the session is not without a sandbox at the returning generation, with its only checkout")
	}
	placement, err := c.db.WorkerPlacement(ctx, src.Run)
	if err != nil {
		return stored{}, err
	}
	if placement.State != store.WorkerPlacing || placement.Generation != dst.Generation {
		return stored{}, fmt.Errorf("workerrecovery: the session is %s at generation %d, not placing at %d", placement.State, placement.Generation, dst.Generation)
	}
	made, err := c.db.WorkerGenerationMade(ctx, src.Run)
	if err != nil {
		return stored{}, err
	}
	if made != src.Generation {
		return stored{}, fmt.Errorf("workerrecovery: the newest sandbox made was of generation %d, not the released %d", made, src.Generation)
	}

	record, err := c.db.WorkerReturnOf(ctx, src.Run)
	if err != nil {
		return stored{}, fmt.Errorf("workerrecovery: the release session %s returns from: %w", src.Run, err)
	}
	if record.Generation != src.Generation || record.Worker != src.Worker || record.Operation != dst.Operation || record.Wake != dst.Wake {
		return stored{}, errors.New("workerrecovery: the session's record keeps another release as the one it returns from")
	}

	op, confirmation, err := dst.Kept.Delivered(dst.Operation)
	if err != nil {
		return stored{}, fmt.Errorf("workerrecovery: the release of session %s: %w", src.Run, err)
	}
	q := op.Request
	if confirmation != (workerrelease.Confirmation{ID: record.Operation, OperationDigest: record.Digest}) ||
		op.Wake != dst.Wake ||
		q.Team != src.Team || q.Controller != dst.Controller || q.Worker != src.Worker ||
		q.Run != src.Run || q.Generation != src.Generation || q.CreateID != dst.Create {
		return stored{}, errors.New("workerrecovery: the confirmed release is of another sandbox or another wake")
	}

	points, err := c.db.StatePoints(ctx, src.Run)
	if err != nil {
		return stored{}, err
	}
	parks, err := c.db.SelectedParks(ctx, src.Run)
	if err != nil {
		return stored{}, err
	}
	park, ok := parks[src.Run]
	if len(points) == 0 || !ok || len(parks) != 1 {
		return stored{}, errors.New("workerrecovery: the release's point or its parked checkout is not kept")
	}
	head := points[0]
	if head.Run != src.Run || head.Generation != src.Generation || head.Wake != dst.Wake || head.Live ||
		park.Capture != head.Capture || park.Checkout != src.Run || !park.Readable {
		return stored{}, errors.New("workerrecovery: the session's newest point and readable parked checkout are not of the released sandbox")
	}
	want := []artifact.Receipt{
		{
			Run: head.Run, Generation: head.Generation, Wake: head.Wake, Kind: "state",
			Manifest: head.Manifest, Size: head.Size, At: head.At, Clean: head.Clean, Disk: head.Disk,
		},
		{
			Run: park.Run, Generation: park.Generation, Wake: park.Wake, Checkout: park.Checkout, Kind: "park",
			Manifest: park.Manifest, Size: park.Size, At: park.At, Clean: park.Clean,
		},
	}
	if !slices.EqualFunc(q.Receipts, want, sameReceipt) {
		return stored{}, errors.New("workerrecovery: the kept point and parked checkout are not the ones the release's receipts name")
	}
	return stored{point: head, park: park}, nil
}

// sameReceipt compares the time as an instant: a stored one comes back
// in another location.
func sameReceipt(a, b artifact.Receipt) bool {
	same := a.At.Equal(b.At)
	a.At = b.At
	return same && a == b
}
