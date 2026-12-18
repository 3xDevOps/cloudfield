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
	"time"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
)

type checkoutImages interface {
	RemoveParkedCheckouts(context.Context, domain.RunID, []domain.RunID) error
	FlattenVMCheckout(context.Context, domain.RunID, string) (gitengine.FlatDisk, error)
	RestoreVMCheckoutDisk(context.Context, domain.RunID, string, string) error
}

type checkoutParks interface {
	ParkCheckout(context.Context, *artifact.Folder, artifact.Park, io.Reader) (artifact.Receipt, error)
	SelectParks(context.Context, domain.RunID, int64, uint64, []domain.RunID, []artifact.Receipt) error
	SelectedParks(context.Context, domain.RunID) (map[domain.RunID]artifact.Park, error)
	SupersedeParks(context.Context, domain.RunID, []domain.RunID) error
	UnselectParks(context.Context, domain.RunID, []domain.RunID) error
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

func (s *Scheduler) restoreCheckoutParks(ctx context.Context, run *domain.Run, reopened gitengine.Reopened) error {
	if s.parks == nil || elsewhere(run) {
		return nil
	}
	selected, err := s.parks.SelectedParks(ctx, run.ID)
	if err != nil {
		return err
	}
	for _, checkout := range reopened {
		p, ok := selected[checkout.Key]
		if !ok {
			continue
		}
		delete(selected, checkout.Key)
		if checkout.How == gitengine.ReopenReused || !p.Readable {
			continue
		}
		if s.images == nil || p.Generation > run.VMGeneration {
			return errors.New("scheduler: cannot restore this parked checkout")
		}
		path, err := s.cfg.StateObjects.RestorePark(ctx, p, s.cfg.StateDir)
		if err != nil {
			return err
		}
		err = s.images.RestoreVMCheckoutDisk(ctx, checkout.Key, path, hex.EncodeToString(p.Disk[:]))
		if err = errors.Join(err, os.Remove(path)); err != nil {
			return err
		}
	}
	if len(selected) != 0 {
		return errors.New("scheduler: parked checkout missing from session")
	}
	return nil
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
