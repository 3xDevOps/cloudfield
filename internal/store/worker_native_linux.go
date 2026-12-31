package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness/native/binding"
)

func checkNativeRun(ctx context.Context, tx *sql.Tx, i WorkerCaptureIntent, ref binding.Ref) error {
	var ok bool
	n := ref.Scope
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM visible_runs WHERE id=? AND harness=? AND harness_session_id=? AND mode=? AND acp=?
		AND (SELECT seq=? AND op='pause' AND state=? FROM worker_calls WHERE run_id=? AND generation=? ORDER BY seq DESC LIMIT 1))`,
		i.Run, n.Adapter, n.NativeID, n.Mode, n.Mode == "acp", n.Attempt, HostOpDone, i.Run, i.Generation).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return ErrConflict
	}
	return nil
}

// A reservation for the next generation advances the placement before
// boot. Read the last decision by run, then match its confirmed return.
func readNativeCapture(ctx context.Context, tx *sql.Tx, run domain.RunID) (workerCapture, error) {
	var raw []byte
	var gen int64
	var w workerCapture
	err := tx.QueryRowContext(ctx, `SELECT generation,capture FROM worker_captures WHERE run_id=?`, run).Scan(&gen, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return w, nil
	}
	if err != nil {
		return w, err
	}
	if err = json.Unmarshal(raw, &w); err != nil {
		return w, err
	}
	if w.Intent.Run != run || w.Intent.Generation != gen {
		return w, ErrConflict
	}
	return w, w.verify()
}

func (w workerCapture) latestNative() *binding.Ref {
	if w.Digest != (artifact.Digest{}) {
		return w.Native
	}
	return w.Prior
}

// NativeSelection returns the current candidate or decision and the last
// committed profile, even after placement advances to the next generation.
func (d *DB) NativeSelection(ctx context.Context, run domain.RunID) (*binding.Ref, *binding.Ref, error) {
	var current, committed *binding.Ref
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		w, err := readNativeCapture(ctx, tx, run)
		if err == nil {
			current, committed = w.Native, w.latestNative()
		}
		return err
	})
	return current, committed, err
}

// A zero digest asks for the reservation while the worker is stopped.
// A nonzero digest names the exact committed operation on the copied volume.
func (d *DB) WorkerNative(ctx context.Context, i WorkerCaptureIntent, digest artifact.Digest) (binding.Ref, error) {
	ref, _, err := d.WorkerNativePair(ctx, i, digest)
	return ref, err
}

// WorkerNativePair reads the selection and the preceding recovery point
// from the same decision.
func (d *DB) WorkerNativePair(ctx context.Context, i WorkerCaptureIntent, digest artifact.Digest) (binding.Ref, *binding.Ref, error) {
	var ref binding.Ref
	var previous *binding.Ref
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		w, _, err := loadWorkerCapture(ctx, tx, i.Run)
		if err != nil {
			return err
		}
		if w.Intent == i && w.Digest == digest && w.Native == nil {
			return ErrNotFound
		}
		if w.Intent != i || w.Native == nil || w.Digest != digest {
			return ErrConflict
		}
		ref = *w.Native
		previous = w.Prior
		return checkNativeRun(ctx, tx, i, ref)
	})
	return ref, previous, err
}

func (d *DB) ReturningNative(ctx context.Context, run domain.RunID, src WorkerReturn) (WorkerCaptureIntent, binding.Ref, artifact.Point, error) {
	var i WorkerCaptureIntent
	var ref binding.Ref
	var point artifact.Point
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		w, err := readNativeCapture(ctx, tx, run)
		if err != nil {
			return err
		}
		i = w.Intent
		if w.Native == nil || w.Digest == (artifact.Digest{}) || w.Digest != src.Digest || i.ID != src.Operation || i.Generation != src.Generation || i.Worker != src.Worker || i.Wake != src.Wake {
			return ErrConflict
		}
		ref = *w.Native
		r := w.State
		point = artifact.Point{Capture: artifact.Capture{Run: r.Run, Generation: r.Generation, Wake: r.Wake, At: r.At, Clean: r.Clean}, Manifest: r.Manifest, Size: r.Size, Disk: r.Disk}
		return matchStatePoint(ctx, tx, r, true)
	})
	return i, ref, point, err
}
