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
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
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
	HasParkedCheckouts(context.Context, domain.RunID) (bool, error)
	ParkCheckout(context.Context, *artifact.Folder, artifact.Park, io.Reader) (artifact.Receipt, error)
	SelectParks(context.Context, domain.RunID, int64, uint64, []domain.RunID, []artifact.Receipt) error
	SelectedParks(context.Context, domain.RunID) (map[domain.RunID]artifact.Park, error)
	SupersedeParks(context.Context, domain.RunID, []domain.RunID) error
	UnselectParks(context.Context, domain.RunID, []domain.RunID) error
}

// Wake, when set, is the wake a rescue VM read the stopped VM at: the
// park takes the checkouts only of the VM still stopped at it.
type parkRequest struct {
	Unreadable []domain.RunID `json:"unreadable,omitempty"`
	Reason     string         `json:"reason,omitempty"`
	Generation int64          `json:"generation"`
	At         time.Time      `json:"at"`
	Wake       uint64         `json:"wake,omitempty"`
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
	if s.images == nil || s.parks == nil || r.VMGeneration != req.Generation || elsewhere(r) || wake == 0 || req.Wake != 0 && wake != req.Wake {
		return errors.New("scheduler: cannot park the recorded sandbox")
	}
	keys := checkoutKeys(r)
	c := artifact.Capture{Run: r.ID, Generation: req.Generation, At: req.At, Wake: wake, Clean: clean}
	var receipts []artifact.Receipt
	for _, key := range keys {
		if parent, _ := domain.ParentRun(key); parent != r.ID {
			return errors.New("scheduler: checkout does not belong to this session")
		}
		receipt, err := s.parkCheckout(ctx, key, c, req)
		if err != nil {
			return fmt.Errorf("scheduler: park checkout %s: %w", key, err)
		}
		receipts = append(receipts, receipt)
	}
	return s.parks.SelectParks(ctx, r.ID, req.Generation, wake, keys, receipts)
}

func (s *Scheduler) parkCheckout(ctx context.Context, key domain.RunID, c artifact.Capture, req parkRequest) (artifact.Receipt, error) {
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
		Checkout: key, Reason: cmp.Or(req.Reason, "The server could not verify all the Git work in this sandbox."),
		Readable: !slices.Contains(req.Unreadable, key),
	}
	receipt, err := s.parks.ParkCheckout(ctx, s.cfg.StateObjects, candidate, f)
	return receipt, errors.Join(err, f.Close())
}

func (s *Scheduler) selectedParks(ctx context.Context, id domain.RunID) (map[domain.RunID]artifact.Park, error) {
	if s.parks != nil {
		return s.parks.SelectedParks(ctx, id)
	}
	if s.parkIndex != nil {
		return s.parkIndex.SelectedParks(ctx, id)
	}
	return nil, nil
}

// A failed start keeps completed disks. Return their status even when
// another image fails, without changing the sidecar's copy in place.
func (s *Scheduler) restoreCheckoutParks(ctx context.Context, run *domain.Run, reopened gitengine.Reopened, resetAfter string) (gitengine.Reopened, error) {
	if elsewhere(run) {
		return reopened, nil
	}
	selected, err := s.selectedParks(ctx, run.ID)
	if err != nil || len(selected) == 0 {
		return reopened, err
	}
	out := slices.Clone(reopened)
	// Give one disk at a time the full bandwidth. Splitting it can leave
	// every disk unfinished when the start times out, even on retry.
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
			return out, errors.New("scheduler: cannot restore this parked checkout")
		}
		path, restoreErr := s.cfg.StateObjects.RestorePark(ctx, p, s.cfg.StateDir)
		if restoreErr != nil {
			return out, restoreErr
		}
		restoreErr = s.images.RestoreVMCheckoutDisk(ctx, checkout.Key, path, hex.EncodeToString(p.Disk[:]), resetAfter, run.Harness)
		out[i].Restored = restoreErr == nil
		if err = errors.Join(restoreErr, os.Remove(path)); err != nil {
			return out, err
		}
	}
	if len(selected) != 0 {
		err = errors.New("scheduler: parked checkout missing from session")
	}
	return out, err
}

var errIncompletePark = errors.New("scheduler: waiting for the complete set of parked checkouts for this release")

func (s *Scheduler) checkParkSelection(ctx context.Context, id domain.RunID, req parkRequest) error {
	r, err := s.cfg.Store.GetRun(ctx, id)
	if err != nil {
		return err
	}
	parks, err := s.selectedParks(ctx, id)
	if err != nil {
		return err
	}
	keys := checkoutKeys(r)
	if r.VMGeneration != req.Generation || elsewhere(r) {
		return errors.New("scheduler: session no longer matches this release")
	}
	if len(parks) != len(keys) {
		return errIncompletePark
	}
	wake := parks[id].Wake
	if req.Wake != 0 && wake != req.Wake {
		return errIncompletePark
	}
	for _, key := range keys {
		p := parks[key]
		if p.Run != id || p.Checkout != key || p.Generation != req.Generation || wake == 0 || p.Wake != wake || !p.At.Equal(req.At) ||
			p.Readable == slices.Contains(req.Unreadable, key) {
			return errIncompletePark
		}
	}
	return nil
}

// A checkout still on disk passed the carry check. An older image must
// not replace it on reopen. A failed start may already have dropped a
// checkout, in which case its selected image is still needed.
func (s *Scheduler) retireCheckoutSelection(ctx context.Context, r *domain.Run) error {
	selected, err := s.selectedParks(ctx, r.ID)
	if err != nil || len(selected) == 0 {
		return err
	}
	var here []domain.RunID
	for _, key := range checkoutKeys(r) {
		if _, ok := selected[key]; !ok {
			continue
		}
		kept, keptErr := s.cfg.Git.KeptCheckoutOf(key)
		if keptErr != nil {
			return fmt.Errorf("scheduler: read session %s's checkout %s: %w", r.ID, key, keptErr)
		}
		if kept.Kept {
			here = append(here, key)
		}
	}
	if len(here) == 0 {
		return nil
	}
	if s.parks == nil {
		return errors.New("scheduler: keeping the newer checkout while recovery storage is off")
	}
	return s.parks.UnselectParks(ctx, r.ID, here)
}
