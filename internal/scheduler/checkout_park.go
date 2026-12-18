package scheduler

import (
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
)

type checkoutImages interface {
	RemoveParkedCheckouts(context.Context, domain.RunID, []domain.RunID) error
	FlattenVMCheckout(context.Context, domain.RunID, string) (gitengine.FlatDisk, error)
	RestoreVMCheckoutDisk(ctx context.Context, key domain.RunID, raw, digest, resetAfter, agent string) error
}

// parkIndex reads the saved checkout images a session's next sandbox
// takes. The database answers it whether or not recovery storage is on.
type parkIndex interface {
	SelectedParks(context.Context, domain.RunID) (map[domain.RunID]artifact.Park, error)
}

var errRecoveryOff = errors.New("this session's checkout is in a saved image, which the server restores only with carry-git-work and durable-commits enabled")

type checkoutParks interface {
	ForgetPark(context.Context, domain.RunID, domain.RunID, artifact.Digest) error
	ParkCheckout(context.Context, *artifact.Folder, artifact.Park, io.Reader) (artifact.Receipt, error)
	SelectParks(context.Context, domain.RunID, int64, uint64, []domain.RunID, []artifact.Receipt) error
	SelectedParks(context.Context, domain.RunID) (map[domain.RunID]artifact.Park, error)
}

type parkRequest struct {
	Reason     string    `json:"reason,omitempty"`
	Generation int64     `json:"generation"`
	At         time.Time `json:"at"`
}

func checkoutKeys(r *domain.Run) []domain.RunID {
	keys := []domain.RunID{r.ID}
	for _, repo := range r.Extras {
		keys = append(keys, repo.Key)
	}
	return keys
}

// The runtime keeps the VM stopped until all receipts are durable.
// At comes from the recorded intent so retries produce the same manifests.
func (s *Scheduler) parkCheckouts(ctx context.Context, r *domain.Run, req parkRequest, wake uint64, clean bool) error {
	if s.images == nil || s.parks == nil || r.VMGeneration != req.Generation || elsewhere(r) || wake == 0 {
		return errors.New("scheduler: cannot park the recorded sandbox")
	}
	keys := checkoutKeys(r)
	c := artifact.Capture{Run: r.ID, Generation: req.Generation, At: req.At, Wake: wake, Clean: clean}
	var receipts []artifact.Receipt
	for _, key := range keys {
		if parent, _ := domain.ParentRun(key); parent != r.ID {
			return errors.New("scheduler: checkout does not belong to this session")
		}
		receipt, err := s.parkCheckout(ctx, key, c, req.Reason)
		if err != nil {
			return fmt.Errorf("scheduler: park checkout %s: %w", key, err)
		}
		receipts = append(receipts, receipt)
	}
	return s.parks.SelectParks(ctx, r.ID, req.Generation, wake, keys, receipts)
}

func (s *Scheduler) parkCheckout(ctx context.Context, key domain.RunID, c artifact.Capture, reason string) (artifact.Receipt, error) {
	dir, err := os.MkdirTemp(s.cfg.StateDir, ".park-")
	if err != nil {
		return artifact.Receipt{}, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "disk.raw")
	flat, err := s.images.FlattenVMCheckout(ctx, key, path)
	if err != nil {
		return artifact.Receipt{}, err
	}
	var digest artifact.Digest
	if err = digest.UnmarshalText([]byte(flat.Digest)); err != nil {
		return artifact.Receipt{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return artifact.Receipt{}, err
	}
	candidate := artifact.Park{
		Point:    artifact.Point{Capture: c, Disk: digest, Size: flat.Size},
		Checkout: key, Reason: cmp.Or(reason, "The server could not verify all the Git work in this sandbox."), Readable: true,
	}
	receipt, err := s.parks.ParkCheckout(ctx, s.cfg.StateObjects, candidate, f)
	return receipt, errors.Join(err, f.Close())
}

// restoreCheckoutParks makes the disk of each checkout reopened made new
// from the image the session's release saved of it, all at once, and
// returns reopened with those marked Restored, also beside an error: a
// start that fails keeps them. resetAfter is ReopenRunCheckout's. A
// server that cannot read the images refuses with errRecoveryOff rather
// than start the session on a new disk.
func (s *Scheduler) restoreCheckoutParks(ctx context.Context, run *domain.Run, reopened gitengine.Reopened, resetAfter string) (gitengine.Reopened, error) {
	index := s.parkIndex
	if s.parks != nil {
		index = s.parks
	}
	if index == nil || elsewhere(run) {
		return reopened, nil
	}
	selected, err := index.SelectedParks(ctx, run.ID)
	if err != nil {
		return reopened, err
	}
	out := slices.Clone(reopened)
	errs := make([]error, len(out)+1)
	var wg sync.WaitGroup
	for i, checkout := range out {
		p, ok := selected[checkout.Key]
		if !ok {
			continue
		}
		delete(selected, checkout.Key)
		if checkout.How == gitengine.ReopenReused || !p.Readable {
			continue
		}
		if s.parks == nil || s.images == nil || s.cfg.StateObjects == nil {
			// No restore has started: this holds for every checkout or none.
			return reopened, errRecoveryOff
		}
		if p.Generation > run.VMGeneration {
			errs[i] = errors.New("scheduler: cannot restore this parked checkout")
			continue
		}
		wg.Go(func() {
			path, restoreErr := s.cfg.StateObjects.RestorePark(ctx, p, s.cfg.StateDir)
			if restoreErr != nil {
				errs[i] = restoreErr
				return
			}
			restoreErr = s.images.RestoreVMCheckoutDisk(ctx, checkout.Key, path, hex.EncodeToString(p.Disk[:]), resetAfter, run.Harness)
			out[i].Restored = restoreErr == nil
			errs[i] = errors.Join(restoreErr, os.Remove(path))
		})
	}
	wg.Wait()
	if len(selected) != 0 {
		errs[len(out)] = errors.New("scheduler: parked checkout missing from session")
	}
	return out, errors.Join(errs...)
}

func (s *Scheduler) checkParkSelection(ctx context.Context, id domain.RunID, req parkRequest) error {
	r, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return err
	}
	parks, err := s.parks.SelectedParks(ctx, id)
	if err != nil {
		return err
	}
	keys := checkoutKeys(r)
	if r.VMGeneration != req.Generation || elsewhere(r) || len(parks) != len(keys) {
		return errors.New("scheduler: waiting for the complete set of parked checkouts")
	}
	wake := parks[id].Wake
	for _, key := range keys {
		p := parks[key]
		if p.Run != id || p.Checkout != key || p.Generation != req.Generation || wake == 0 || p.Wake != wake || !p.At.Equal(req.At) {
			return errors.New("scheduler: parked checkout does not match this release")
		}
	}
	return nil
}
