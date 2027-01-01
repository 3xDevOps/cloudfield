package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness/native/binding"
)

type workerCapture struct {
	Intent     WorkerCaptureIntent
	Capture    artifact.Capture
	Candidates []artifact.Receipt
	State      artifact.Receipt
	Digest     artifact.Digest
	Native     *binding.Ref `json:",omitempty"`
	Prior      *binding.Ref `json:",omitempty"`
}

func (w workerCapture) verify() error {
	i, c := w.Intent, w.Capture
	if i.ID == "" || i.Team == "" || i.Controller == "" || i.Worker == "" || i.Worker == WorkersNone ||
		i.CreateID == "" || i.Generation < 1 || i.Epoch < 1 || i.Run != c.Run || i.Generation != c.Generation ||
		i.Wake != c.Wake || c.Live || len(w.Candidates) != 2 {
		return ErrConflict
	}
	if w.Native != nil {
		n := w.Native.Scope
		if n.Run != i.Run || n.Team != i.Team || n.Worker != i.Worker || n.Generation != i.Generation || n.Wake != i.Wake ||
			n.ControllerRevision != i.Epoch || n.Attempt < 1 || n.Profile == (artifact.Digest{}) || n.Image == (artifact.Digest{}) ||
			!domain.ValidAgentSessionID(n.NativeID) || (w.Digest != (artifact.Digest{}) || !n.CodexVM) && w.Native.Pin == (artifact.Digest{}) {
			return ErrConflict
		}
		var previous artifact.Digest
		if p := w.Prior; p != nil {
			if p.Scope.Run != i.Run || p.Scope.Team != i.Team || p.Scope.Generation >= i.Generation || p.Pin == (artifact.Digest{}) {
				return ErrConflict
			}
			previous = p.Pin
		}
		if w.Native.Previous != previous {
			return ErrConflict
		}
	} else if w.Prior != nil {
		return ErrConflict
	}
	for _, r := range w.Candidates {
		if (r.Kind != "tree" && r.Kind != "carry") || !r.At.Equal(c.At) || r.Clean != c.Clean {
			return ErrConflict
		}
	}
	receipts := w.Candidates
	if w.Digest != (artifact.Digest{}) {
		if w.State.Kind != "state" || !w.State.At.Equal(c.At) {
			return ErrConflict
		}
		receipts = append(slices.Clone(receipts), w.State)
	} else if w.State != (artifact.Receipt{}) {
		return ErrConflict
	}
	return artifact.VerifyDelete(i.Run, i.Generation, i.Wake, w.State.Disk, []domain.RunID{i.Run}, receipts)
}

func sameWorkerReceipt(a, b artifact.Receipt) bool {
	a.At, b.At = a.At.UTC(), b.At.UTC()
	return a == b
}

// A wake can supersede an undecided capture. A decision might have
// reached the worker even when no answer made it back.
func (w workerCapture) supersededBy(i WorkerCaptureIntent) bool {
	if w.Intent.ID == "" {
		return true
	}
	old := w.Intent
	if w.Digest != (artifact.Digest{}) || i.ID == old.ID || i.Wake <= old.Wake {
		return false
	}
	old.ID, old.Wake = i.ID, i.Wake
	return old == i
}

func (w workerCapture) write(ctx context.Context, tx *sql.Tx) error {
	raw, err := json.Marshal(w)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO worker_captures (run_id, generation, capture) VALUES (?, ?, ?)
		ON CONFLICT(run_id) DO UPDATE SET generation = excluded.generation, capture = excluded.capture`,
		w.Intent.Run, w.Intent.Generation, raw)
	return err
}

// StageWorkerCapture keeps the guest's frozen checkout before stopping
// the VM. Only a decision can turn these candidates into captured work.
func (d *DB) StageWorkerCapture(ctx context.Context, i WorkerCaptureIntent, c artifact.Capture, keys []domain.RunID, candidates []artifact.Receipt) error {
	return d.StageWorkerProfile(ctx, i, c, keys, candidates, nil)
}

func (d *DB) StageWorkerProfile(ctx context.Context, i WorkerCaptureIntent, c artifact.Capture, keys []domain.RunID, candidates []artifact.Receipt, ref *binding.Ref) error {
	w := workerCapture{Intent: i, Capture: c, Candidates: candidates, Native: ref}
	if len(keys) != 1 || keys[0] != i.Run {
		return ErrConflict
	}
	return d.inTx(ctx, func(tx *sql.Tx) error {
		if err := requireDurableWriter(ctx, tx); err != nil {
			return err
		}
		prev, p, err := loadWorkerCapture(ctx, tx, i.Run)
		if err != nil {
			return err
		}
		if p.State != WorkerPlaced || i.Worker != p.Worker || i.Generation != p.Generation {
			return ErrConflict
		}
		if ref != nil {
			saved, err := readNativeCapture(ctx, tx, i.Run)
			if err != nil {
				return err
			}
			w.Prior = saved.latestNative()
			if err = checkNativeRun(ctx, tx, i, *ref); err != nil {
				return err
			}
		} else if prev.Native != nil {
			return ErrConflict
		}
		if err := w.verify(); err != nil {
			return fmt.Errorf("store: stage worker capture: %w", err)
		}
		// A later state save can require a fresh capture of this same
		// wake. Once release begins the guest may already be gone.
		if prev.supersededBy(i) || (prev.Intent == i && prev.Digest == (artifact.Digest{}) && c.At.After(prev.Capture.At)) {
			return w.write(ctx, tx)
		}
		if prev.Intent != i || (prev.Native == nil) != (ref == nil) || ref != nil && *prev.Native != *ref ||
			!slices.EqualFunc(prev.Candidates, candidates, sameWorkerReceipt) {
			return ErrConflict
		}
		return nil
	})
}

// DecideWorkerCapture records the stopped state and the exact frozen work
// checked by the caller in the same commit as the operation digest.
func (d *DB) DecideWorkerCapture(ctx context.Context, i WorkerCaptureIntent, state artifact.Receipt, candidates []artifact.Receipt, digest artifact.Digest) error {
	return d.DecideWorkerProfile(ctx, i, state, candidates, digest, nil)
}

func (d *DB) DecideWorkerProfile(ctx context.Context, i WorkerCaptureIntent, state artifact.Receipt, candidates []artifact.Receipt, digest artifact.Digest, ref *binding.Ref) error {
	if digest == (artifact.Digest{}) {
		return ErrConflict
	}
	return d.inTx(ctx, func(tx *sql.Tx) error {
		if err := requireDurableWriter(ctx, tx); err != nil {
			return err
		}
		w, p, err := loadWorkerCapture(ctx, tx, i.Run)
		if err != nil {
			return err
		}
		if p.State != WorkerReleasing || w.Intent != i || !slices.EqualFunc(w.Candidates, candidates, sameWorkerReceipt) {
			return ErrConflict
		}
		if ref != nil {
			if w.Native == nil || w.Native.Scope != ref.Scope || w.Native.Previous != ref.Previous || w.Native.Pin != (artifact.Digest{}) && w.Native.Pin != ref.Pin {
				return ErrConflict
			}
			if err = checkNativeRun(ctx, tx, i, *ref); err != nil {
				return err
			}
			w.Native = ref
		} else if w.Native != nil {
			return ErrConflict
		}
		if w.Digest != (artifact.Digest{}) {
			if w.Digest != digest || !sameWorkerReceipt(w.State, state) {
				return ErrConflict
			}
			return nil
		}
		w.State, w.Digest = state, digest
		if err := w.verify(); err != nil {
			return fmt.Errorf("store: decide worker capture: %w", err)
		}
		if err := matchStatePoint(ctx, tx, state, true); err != nil {
			return err
		}
		if err := replaceCapturedWork(ctx, tx, i.Run, append(w.Candidates, state)); err != nil {
			return err
		}
		return w.write(ctx, tx)
	})
}

// WorkerCapture returns the frozen candidates and the operation digest,
// zero until the stopped state and those candidates were committed.
func (d *DB) WorkerCapture(ctx context.Context, i WorkerCaptureIntent) (artifact.Capture, []artifact.Receipt, artifact.Digest, error) {
	var w workerCapture
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		prev, p, err := loadWorkerCapture(ctx, tx, i.Run)
		if err != nil {
			return err
		}
		if i.Generation != p.Generation || (p.State != WorkerUnplaced && i.Worker != p.Worker) {
			return ErrConflict
		}
		if prev.supersededBy(i) {
			return ErrNotFound
		}
		if prev.Intent != i {
			return ErrConflict
		}
		w = prev
		return nil
	})
	return w.Capture, w.Candidates, w.Digest, err
}

// FrozenWorker selects staged recovery material. It never authorizes removal.
type FrozenWorker struct {
	Intent      WorkerCaptureIntent
	Point       artifact.Point
	Tree, Carry artifact.Receipt
	Native      binding.Ref
	PauseID     string
}

// FrozenWorker reads one completed pause and its staged work together.
// An unchanged state disk can reuse a point older than the Git capture.
func (d *DB) FrozenWorker(ctx context.Context, i WorkerCaptureIntent, at time.Time, state artifact.Digest) (FrozenWorker, error) {
	var result FrozenWorker
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		w, p, err := loadWorkerCapture(ctx, tx, i.Run)
		if err != nil {
			return err
		}
		if p.State != WorkerPlaced || w.Intent != i || w.Digest != (artifact.Digest{}) || !w.Capture.At.Equal(at) ||
			w.Native == nil || w.Native.Pin == (artifact.Digest{}) {
			return ErrConflict
		}
		n := w.Native.Scope
		mode := domain.LaunchMode(n.Mode)
		if !mode.Interactive() || mode == domain.LaunchACP && n.ACPHistory == (artifact.Digest{}) {
			return ErrConflict
		}
		if err = checkNativeRun(ctx, tx, i, *w.Native); err != nil {
			return err
		}
		parks, err := shownParks(ctx, tx, i.Run)
		if err != nil {
			return err
		}
		for _, park := range parks {
			if park.Generation >= i.Generation {
				return ErrConflict
			}
		}
		var raw []byte
		err = tx.QueryRowContext(ctx, `SELECT c.id, p.point FROM worker_calls c
			JOIN state_points p ON p.run_id = c.run_id AND p.generation = c.generation
			WHERE c.run_id = ? AND c.generation = ? AND c.seq = ? AND p.manifest = ?`,
			i.Run, i.Generation, n.Attempt, state[:]).Scan(&result.PauseID, &raw)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		if err = json.Unmarshal(raw, &result.Point); err != nil {
			return err
		}
		point := &result.Point
		if result.PauseID == "" || point.Manifest != state || (n.CodexVM || n.Adapter == "codex") && !point.Clean {
			return ErrConflict
		}
		point.At = point.At.UTC()
		receipt := artifact.Receipt{Run: point.Run, Generation: point.Generation, Wake: point.Wake, At: point.At,
			Kind: "state", Manifest: point.Manifest, Size: point.Size, Disk: point.Disk, Clean: point.Clean}
		if err = matchStatePoint(ctx, tx, receipt, true); err != nil {
			return err
		}
		result.Intent, result.Native = i, *w.Native
		for _, r := range w.Candidates {
			r.At = r.At.UTC()
			switch r.Kind {
			case "tree":
				result.Tree = r
			case "carry":
				result.Carry = r
			}
		}
		return artifact.VerifyDelete(i.Run, i.Generation, i.Wake, point.Disk, []domain.RunID{i.Run}, []artifact.Receipt{result.Tree, result.Carry, receipt})
	})
	if err != nil {
		return FrozenWorker{}, err
	}
	return result, nil
}

func loadWorkerCapture(ctx context.Context, tx *sql.Tx, run domain.RunID) (workerCapture, WorkerPlacement, error) {
	var w workerCapture
	var p WorkerPlacement
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT p.state, r.machine, r.vm_generation, c.capture
		FROM visible_runs r JOIN worker_placements p ON p.run_id = r.id
		LEFT JOIN worker_captures c ON c.run_id = r.id AND c.generation = r.vm_generation
		WHERE r.id = ? AND p.made = r.vm_generation AND p.state IN (?, ?, ?)
		AND NOT EXISTS (SELECT 1 FROM run_repos WHERE run_id = r.id)`,
		run, WorkerPlaced, WorkerReleasing, WorkerUnplaced).Scan(&p.State, &p.Worker, &p.Generation, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return w, p, ErrConflict
	}
	if err != nil || raw == nil {
		return w, p, err
	}
	if err = json.Unmarshal(raw, &w); err != nil {
		return w, p, fmt.Errorf("store: decode worker capture: %w", err)
	}
	if err = w.verify(); err != nil {
		return w, p, err
	}
	i := w.Intent
	if i.Run != run || i.Generation != p.Generation || (p.State != WorkerUnplaced && i.Worker != p.Worker) {
		return w, p, ErrConflict
	}
	if w.Digest == (artifact.Digest{}) {
		if p.State == WorkerUnplaced {
			return w, p, ErrConflict
		}
		return w, p, nil
	}
	which := "released = 0"
	if p.State == WorkerUnplaced && p.Worker == WorkersNone {
		var confirmed bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM worker_returns WHERE run_id = ?
			AND worker = ? AND generation = ? AND wake = ? AND operation_id = ? AND operation_digest = ?)`,
			run, i.Worker, i.Generation, i.Wake, i.ID, w.Digest[:]).Scan(&confirmed)
		if err != nil {
			return w, p, err
		}
		if !confirmed {
			return w, p, ErrConflict
		}
		which = "1"
	} else if p.State != WorkerReleasing {
		return w, p, ErrConflict
	}
	if err = matchStatePoint(ctx, tx, w.State, true); err != nil {
		return w, p, err
	}
	kept, err := capturedWork(ctx, tx, run, which)
	if err != nil {
		return w, p, err
	}
	if len(kept) != 3 {
		return w, p, ErrConflict
	}
	for _, want := range append(w.Candidates, w.State) {
		if !slices.ContainsFunc(kept, func(got artifact.Receipt) bool { return sameWorkerReceipt(got, want) }) {
			return w, p, ErrConflict
		}
	}
	return w, p, nil
}
