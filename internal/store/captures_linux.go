package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// RecordCapture replaces run's captured work with receipts, which must
// prove every checkout in keys at generation and wake and, when disk is
// set, match the state point already recorded for that disk. A
// candidate becomes a receipt only once this commit is durable.
func (d *DB) RecordCapture(ctx context.Context, run domain.RunID, generation int64, wake uint64, keys []domain.RunID, disk artifact.Digest, receipts []artifact.Receipt) error {
	for _, r := range receipts {
		if r.Kind != "tree" && r.Kind != "carry" && r.Kind != "state" {
			return fmt.Errorf("store: a capture holds no %q receipt", r.Kind)
		}
	}
	if err := artifact.VerifyDelete(run, generation, wake, disk, keys, receipts); err != nil {
		return err
	}
	return d.inTx(ctx, func(tx *sql.Tx) error {
		if err := requireDurableWriter(ctx, tx); err != nil {
			return err
		}
		var current bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM visible_runs WHERE id = ? AND vm_generation = ?)",
			run, generation).Scan(&current); err != nil {
			return err
		}
		if !current {
			return ErrConflict
		}
		for _, r := range receipts {
			if r.Kind == "state" {
				if err := matchStatePoint(ctx, tx, r); err != nil {
					return err
				}
			}
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM captured_work WHERE run_id = ?", run); err != nil {
			return err
		}
		for _, r := range receipts {
			raw, err := json.Marshal(r)
			if err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO captured_work (run_id, checkout, kind, generation, wake, manifest, receipt)
				VALUES (?, ?, ?, ?, ?, ?, ?)`, r.Run, r.Checkout, r.Kind, r.Generation, r.Wake, r.Manifest[:], raw); err != nil {
				return err
			}
		}
		return nil
	})
}

func matchStatePoint(ctx context.Context, tx *sql.Tx, r artifact.Receipt) error {
	var raw []byte
	err := tx.QueryRowContext(ctx, "SELECT point FROM state_points WHERE run_id = ? AND generation = ? AND manifest = ?",
		r.Run, r.Generation, r.Manifest[:]).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	var p artifact.Point
	if err = json.Unmarshal(raw, &p); err != nil {
		return err
	}
	if p.Run != r.Run || p.Wake != r.Wake || p.Disk != r.Disk || p.Size != r.Size || !p.At.Equal(r.At) || p.Clean != r.Clean || p.Live {
		return ErrConflict
	}
	return nil
}

// CapturedWork returns run's captured work that no release used yet, none
// when it has none.
func (d *DB) CapturedWork(ctx context.Context, run domain.RunID) ([]artifact.Receipt, error) {
	return capturedWork(ctx, d.db, run, "released = 0")
}

func capturedWork(ctx context.Context, q queryer, run domain.RunID, which string) ([]artifact.Receipt, error) {
	rows, err := q.QueryContext(ctx, `SELECT checkout, kind, manifest, receipt FROM captured_work
		WHERE run_id = ? AND `+which+` ORDER BY kind, checkout`, run)
	if err != nil {
		return nil, fmt.Errorf("store: read captured work: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var receipts []artifact.Receipt
	for rows.Next() {
		var key domain.RunID
		var kind string
		var manifest, raw []byte
		if err = rows.Scan(&key, &kind, &manifest, &raw); err != nil {
			return nil, err
		}
		var r artifact.Receipt
		if err = json.Unmarshal(raw, &r); err != nil {
			return nil, fmt.Errorf("store: decode captured work: %w", err)
		}
		if r.Run != run || r.Checkout != key || r.Kind != kind || !bytes.Equal(r.Manifest[:], manifest) {
			return nil, errors.New("store: captured work does not match its record")
		}
		receipts = append(receipts, r)
	}
	return receipts, rows.Err()
}

// ReleasedTree returns the tree receipt of run's own checkout that the
// release of its sandbox kept, false when that release used no captured
// work. The next sandbox created for run forgets it.
func (d *DB) ReleasedTree(ctx context.Context, run domain.RunID) (artifact.Receipt, bool, error) {
	all, err := capturedWork(ctx, d.db, run, "1")
	if err != nil {
		return artifact.Receipt{}, false, err
	}
	released, err := capturedWork(ctx, d.db, run, "released = 1")
	switch {
	case err != nil:
		return artifact.Receipt{}, false, err
	case len(released) == 0:
		return artifact.Receipt{}, false, nil
	case len(released) != len(all):
		return artifact.Receipt{}, false, errors.New("store: released work is incomplete")
	}
	for _, r := range released {
		if r.Kind == "tree" && r.Checkout == run {
			return r, true, nil
		}
	}
	return artifact.Receipt{}, false, errors.New("store: released work has no tree of the session's checkout")
}

// ReleaseCapture marks run's captured work as what its sandbox's release
// kept of it. The work must be the complete set taken at generation and
// wake for every checkout in keys; marking it again is a no-op.
func (d *DB) ReleaseCapture(ctx context.Context, run domain.RunID, generation int64, wake uint64, keys []domain.RunID) error {
	return d.inTx(ctx, func(tx *sql.Tx) error {
		if err := requireDurableWriter(ctx, tx); err != nil {
			return err
		}
		receipts, err := capturedWork(ctx, tx, run, "1")
		if err != nil {
			return err
		}
		var disk artifact.Digest
		for _, r := range receipts {
			if r.Kind == "state" {
				disk = r.Disk
			}
		}
		if err = artifact.VerifyDelete(run, generation, wake, disk, keys, receipts); err != nil {
			return errors.Join(ErrConflict, err)
		}
		_, err = tx.ExecContext(ctx, "UPDATE captured_work SET released = 1 WHERE run_id = ?", run)
		return err
	})
}

// ForgetCapture drops run's captured work before a new sandbox is
// created, which counts its wakes from the start again. With released it
// drops the work a release kept too, once that sandbox exists.
func (d *DB) ForgetCapture(ctx context.Context, run domain.RunID, released bool) error {
	which := "released = 0"
	if released {
		which = "1"
	}
	return d.inTx(ctx, func(tx *sql.Tx) error {
		if err := requireDurableWriter(ctx, tx); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM captured_work WHERE run_id = ? AND "+which, run)
		return err
	})
}
