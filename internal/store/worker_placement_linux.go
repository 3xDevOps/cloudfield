package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// The states of a session on workers.
const (
	// WorkerUnplaced is a session no machine holds.
	WorkerUnplaced = "unplaced"
	// WorkerPlacing is a session whose next generation is reserved and
	// not known to be made.
	WorkerPlacing = "placing"
	// WorkerPlaced is a session whose worker answered that it made the VM.
	WorkerPlaced = "placed"
	// WorkerReleasing is a placed session whose release was begun.
	WorkerReleasing = "releasing"
)

// WorkerPlacement is where the VM of a session on workers is.
type WorkerPlacement struct {
	State string
	// Worker is set while placed and releasing.
	Worker string
	// Generation is the newest generation reserved for the session, 0
	// before the first.
	Generation int64
}

// WorkerCall is one call the server makes on a session's VM on a worker
// after its first boot.
type WorkerCall struct {
	ID  string
	Seq int64
	Op  string
}

// AssignRunToWorkers makes run, which never had a VM, a session on
// workers, unplaced. From then on its machine is never this server.
// ErrConflict is a session that had a VM, is a spare, is on a machine or
// is on workers already.
func (d *DB) AssignRunToWorkers(ctx context.Context, run domain.RunID, now time.Time) error {
	return d.workerWrite(ctx, run, now, func(tx *sql.Tx, at int64) (bool, error) {
		moved, err := changed(tx.ExecContext(ctx,
			`UPDATE runs SET machine = ? WHERE id = ? AND machine = '' AND vm_generation = 0 AND spare = 0`, WorkersNone, run))
		if err != nil || !moved {
			return false, err
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO worker_placements (run_id, state, changed_at) VALUES (?, ?, ?)`, run, WorkerUnplaced, at)
		return true, err
	})
}

// WorkerPlacement is run's placement on workers, and ErrNotFound for a
// session that is not on workers.
func (d *DB) WorkerPlacement(ctx context.Context, run domain.RunID) (WorkerPlacement, error) {
	p, err := scanWorkerPlacement(d.db.QueryRowContext(ctx,
		`SELECT p.state, r.machine, r.vm_generation FROM worker_placements p JOIN `+d.runTable()+` r ON r.id = p.run_id
		 WHERE p.run_id = ?`, run))
	if err != nil && !errors.Is(err, ErrNotFound) {
		return WorkerPlacement{}, fmt.Errorf("store: read the worker placement of %s: %w", run, err)
	}
	return p, err
}

func scanWorkerPlacement(row interface{ Scan(...any) error }) (WorkerPlacement, error) {
	var p WorkerPlacement
	err := row.Scan(&p.State, &p.Worker, &p.Generation)
	if errors.Is(err, sql.ErrNoRows) {
		return WorkerPlacement{}, ErrNotFound
	}
	if err != nil {
		return WorkerPlacement{}, err
	}
	if p.Worker == WorkersNone {
		p.Worker = ""
	}
	return p, nil
}

// WorkerPlacements is every session a worker may hold a VM of: those
// placing, placed and releasing.
func (d *DB) WorkerPlacements(ctx context.Context) (map[domain.RunID]WorkerPlacement, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT p.run_id, p.state, r.machine, r.vm_generation FROM worker_placements p JOIN `+d.runTable()+` r ON r.id = p.run_id
		 WHERE p.state != ?`, WorkerUnplaced)
	if err != nil {
		return nil, fmt.Errorf("store: list worker placements: %w", err)
	}
	defer func() { _ = rows.Close() }()
	placements := map[domain.RunID]WorkerPlacement{}
	for rows.Next() {
		var (
			run domain.RunID
			p   WorkerPlacement
		)
		if err = rows.Scan(&run, &p.State, &p.Worker, &p.Generation); err != nil {
			return nil, fmt.Errorf("store: list worker placements: %w", err)
		}
		if p.Worker == WorkersNone {
			p.Worker = ""
		}
		placements[run] = p
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list worker placements: %w", err)
	}
	return placements, nil
}

// ReserveWorkerGeneration moves an unplaced session from generation
// expect to the next, placing, and returns that generation. ErrConflict
// is a session that is not unplaced at expect or whose machine is gone.
func (d *DB) ReserveWorkerGeneration(ctx context.Context, run domain.RunID, expect int64, now time.Time) (int64, error) {
	err := d.workerWrite(ctx, run, now, func(tx *sql.Tx, at int64) (bool, error) {
		moved, err := changed(tx.ExecContext(ctx,
			`UPDATE runs SET vm_generation = vm_generation + 1 WHERE id = ? AND vm_generation = ? AND machine = ?
			 AND EXISTS (SELECT 1 FROM worker_placements p WHERE p.run_id = runs.id AND p.state = ?)
			 AND NOT EXISTS (SELECT 1 FROM run_machines m JOIN hosts h ON h.id = m.machine
				WHERE m.run_id = runs.id AND (h.removed_at IS NOT NULL OR h.lost_at IS NOT NULL))`,
			run, expect, WorkersNone, WorkerUnplaced))
		if err != nil || !moved {
			return false, err
		}
		_, err = tx.ExecContext(ctx,
			`UPDATE worker_placements SET state = ?, cause = '', changed_at = ? WHERE run_id = ?`, WorkerPlacing, at, run)
		return true, err
	})
	if err != nil {
		return 0, err
	}
	return expect + 1, nil
}

// PlaceRunOnWorker moves a session that is placing at generation to
// placed on worker. A session already placed there at that generation is
// left as it is. ErrConflict is any other session. One given to a joined
// machine is placed only there, while it is neither removed nor lost, and
// any other never on a joined machine.
func (d *DB) PlaceRunOnWorker(ctx context.Context, run domain.RunID, generation int64, worker string, now time.Time) error {
	if worker == "" || worker == WorkersNone {
		return errors.New("store: place a session on a worker: no worker is named")
	}
	return d.workerWrite(ctx, run, now, func(tx *sql.Tx, at int64) (bool, error) {
		moved, err := changed(tx.ExecContext(ctx,
			`UPDATE runs SET machine = ? WHERE id = ? AND vm_generation = ? AND machine = ?
			 AND EXISTS (SELECT 1 FROM worker_placements p WHERE p.run_id = runs.id AND p.state = ?)
			 AND CASE WHEN EXISTS (SELECT 1 FROM run_machines m WHERE m.run_id = runs.id)
				THEN EXISTS (SELECT 1 FROM run_machines m JOIN hosts h ON h.id = m.machine
					WHERE m.run_id = runs.id AND m.machine = ? AND h.removed_at IS NULL AND h.lost_at IS NULL)
				ELSE NOT EXISTS (SELECT 1 FROM hosts h WHERE h.id = ?) END`,
			worker, run, generation, WorkersNone, WorkerPlacing, worker, worker))
		if err != nil {
			return false, err
		}
		if !moved {
			p, readErr := scanWorkerPlacement(tx.QueryRowContext(ctx,
				`SELECT p.state, r.machine, r.vm_generation FROM worker_placements p JOIN `+d.runTable()+` r ON r.id = p.run_id
				 WHERE p.run_id = ?`, run))
			return readErr == nil && p == (WorkerPlacement{State: WorkerPlaced, Worker: worker, Generation: generation}), nil
		}
		_, err = tx.ExecContext(ctx,
			`UPDATE worker_placements SET state = ?, made = ?, changed_at = ? WHERE run_id = ?`, WorkerPlaced, generation, at, run)
		return true, err
	})
}

// BeginWorkerRelease moves a session placed at generation to releasing.
// One already releasing at that generation is left as it is.
func (d *DB) BeginWorkerRelease(ctx context.Context, run domain.RunID, generation int64, now time.Time) error {
	return d.workerWrite(ctx, run, now, func(tx *sql.Tx, at int64) (bool, error) {
		return changed(tx.ExecContext(ctx,
			`UPDATE worker_placements SET state = ?, changed_at = CASE WHEN state = ? THEN changed_at ELSE ? END
			 WHERE run_id = ? AND state IN (?, ?)
			 AND EXISTS (SELECT 1 FROM `+d.runTable()+` r WHERE r.id = worker_placements.run_id AND r.vm_generation = ?)`,
			WorkerReleasing, WorkerReleasing, at, run, WorkerPlaced, WorkerReleasing, generation))
	})
}

// UnplaceRun moves a session that is placing, placed or releasing at
// generation to unplaced, for cause. The generation stays used: the next
// reserve takes the one after it.
func (d *DB) UnplaceRun(ctx context.Context, run domain.RunID, generation int64, cause string, now time.Time) error {
	return d.workerWrite(ctx, run, now, func(tx *sql.Tx, at int64) (bool, error) {
		moved, err := changed(tx.ExecContext(ctx,
			`UPDATE runs SET machine = ? WHERE id = ? AND vm_generation = ?
			 AND EXISTS (SELECT 1 FROM worker_placements p WHERE p.run_id = runs.id AND p.state != ?)`,
			WorkersNone, run, generation, WorkerUnplaced))
		if err != nil || !moved {
			return false, err
		}
		_, err = tx.ExecContext(ctx,
			`UPDATE worker_placements SET state = ?, cause = ?, changed_at = ? WHERE run_id = ?`, WorkerUnplaced, cause, at, run)
		return true, err
	})
}

// UnplaceUnstartedRun unplaces a session placed at generation whose VM its
// worker removed before it ever started. The session is as it was before
// that VM's create: its next VM is made anew, or from the last confirmed
// release where there is one.
func (d *DB) UnplaceUnstartedRun(ctx context.Context, run domain.RunID, generation int64, cause string, now time.Time) error {
	return d.workerWrite(ctx, run, now, func(tx *sql.Tx, at int64) (bool, error) {
		moved, err := changed(tx.ExecContext(ctx,
			`UPDATE runs SET machine = ? WHERE id = ? AND vm_generation = ?
			 AND EXISTS (SELECT 1 FROM worker_placements p WHERE p.run_id = runs.id AND p.state = ? AND p.made = ?)`,
			WorkersNone, run, generation, WorkerPlaced, generation))
		if err != nil || !moved {
			return false, err
		}
		_, err = tx.ExecContext(ctx,
			`UPDATE worker_placements SET state = ?, cause = ?, changed_at = ?,
				made = COALESCE((SELECT generation FROM worker_returns r WHERE r.run_id = worker_placements.run_id), 0)
			 WHERE run_id = ?`, WorkerUnplaced, cause, at, run)
		return true, err
	})
}

// ReturnRunToServer makes a session that no worker ever made a VM of this
// server's own, for ever: it keeps no placement and no machine. ErrConflict
// is a session that is not unplaced, or one that had a VM.
func (d *DB) ReturnRunToServer(ctx context.Context, run domain.RunID, now time.Time) error {
	return d.workerWrite(ctx, run, now, func(tx *sql.Tx, _ int64) (bool, error) {
		gone, err := changed(tx.ExecContext(ctx,
			`DELETE FROM worker_placements WHERE run_id = ? AND state = ? AND made = 0
			 AND NOT EXISTS (SELECT 1 FROM worker_returns r WHERE r.run_id = worker_placements.run_id)`, run, WorkerUnplaced))
		if err != nil || !gone {
			return false, err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM run_machines WHERE run_id = ?`, run); err != nil {
			return false, err
		}
		return changed(tx.ExecContext(ctx, `UPDATE runs SET machine = '', vm_generation = 0 WHERE id = ? AND machine = ?`, run, WorkersNone))
	})
}

// WorkerReturn is the confirmed release a session's next VM is made from.
type WorkerReturn struct {
	// Generation and Worker are the placement the release ended.
	Generation int64
	Worker     string
	// Operation and Digest are the ID of the release operation the worker
	// confirmed and the digest of every field of it, its receipts among
	// them. Wake is the wake of the VM it stored.
	Operation string
	Digest    [32]byte
	Wake      uint64
}

// UnplaceReleasedRun moves a session releasing at src.Generation on
// src.Worker to unplaced and keeps src as what its next VM is made from,
// in one transaction. ErrConflict is a session that is not releasing
// there.
func (d *DB) UnplaceReleasedRun(ctx context.Context, run domain.RunID, src WorkerReturn, now time.Time) error {
	if src.Generation < 1 || src.Worker == "" || src.Worker == WorkersNone || src.Operation == "" || src.Digest == ([32]byte{}) || src.Wake == 0 {
		return errors.New("store: unplace a released session: the release is incomplete")
	}
	return d.workerWrite(ctx, run, now, func(tx *sql.Tx, at int64) (bool, error) {
		moved, err := changed(tx.ExecContext(ctx,
			`UPDATE runs SET machine = ? WHERE id = ? AND vm_generation = ? AND machine = ?
			 AND EXISTS (SELECT 1 FROM worker_placements p WHERE p.run_id = runs.id AND p.state = ?)`,
			WorkersNone, run, src.Generation, src.Worker, WorkerReleasing))
		if err != nil || !moved {
			return false, err
		}
		if _, err = tx.ExecContext(ctx,
			`UPDATE worker_placements SET state = ?, cause = 'released', changed_at = ? WHERE run_id = ?`, WorkerUnplaced, at, run); err != nil {
			return false, err
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO worker_returns (run_id, generation, worker, operation_id, operation_digest, wake, released_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT (run_id) DO UPDATE SET generation = excluded.generation, worker = excluded.worker,
				operation_id = excluded.operation_id, operation_digest = excluded.operation_digest,
				wake = excluded.wake, released_at = excluded.released_at`,
			run, src.Generation, src.Worker, src.Operation, src.Digest[:], int64(src.Wake), at)
		return true, err
	})
}

// WorkerReturnOf is the confirmed release run's next VM is made from, and
// ErrNotFound for a session no release of which was confirmed.
func (d *DB) WorkerReturnOf(ctx context.Context, run domain.RunID) (WorkerReturn, error) {
	var (
		src    WorkerReturn
		digest []byte
		wake   int64
	)
	err := d.db.QueryRowContext(ctx,
		`SELECT generation, worker, operation_id, operation_digest, wake FROM worker_returns WHERE run_id = ?`, run).
		Scan(&src.Generation, &src.Worker, &src.Operation, &digest, &wake)
	if errors.Is(err, sql.ErrNoRows) {
		return WorkerReturn{}, ErrNotFound
	}
	if err == nil && len(digest) != len(src.Digest) {
		err = errors.New("its operation's digest is not a digest")
	}
	if err != nil {
		return WorkerReturn{}, fmt.Errorf("store: read the release session %s returns from: %w", run, err)
	}
	copy(src.Digest[:], digest)
	src.Wake = uint64(wake)
	return src, nil
}

// NextWorkerCall records op as about to leave for generation of run, a
// session placed at that generation, and returns it: numbered one after
// the generation's last call and after after, the number of its first
// boot, from 4. While a call of the generation has no answer recorded, the
// same op is given that call again and another op is ErrConflict. A last
// call answered as interrupted may have run: the same op is given a new
// call and another op is ErrConflict, until one is answered otherwise.
func (d *DB) NextWorkerCall(ctx context.Context, run domain.RunID, generation, after int64, op string, now time.Time) (WorkerCall, error) {
	id, err := newID("call")
	if err != nil {
		return WorkerCall{}, err
	}
	call := WorkerCall{ID: id, Op: op}
	err = d.workerWrite(ctx, run, now, func(tx *sql.Tx, at int64) (bool, error) {
		var open, last WorkerCall
		scanErr := tx.QueryRowContext(ctx,
			`SELECT id, seq, op FROM worker_calls WHERE run_id = ? AND generation = ? AND state = ?`,
			run, generation, HostOpSent).Scan(&open.ID, &open.Seq, &open.Op)
		switch {
		case scanErr == nil:
			call = open
			return open.Op == op, nil
		case !errors.Is(scanErr, sql.ErrNoRows):
			return false, scanErr
		}
		var state string
		scanErr = tx.QueryRowContext(ctx,
			`SELECT seq, op, state FROM worker_calls WHERE run_id = ? AND generation = ? ORDER BY seq DESC LIMIT 1`,
			run, generation).Scan(&last.Seq, &last.Op, &state)
		switch {
		case errors.Is(scanErr, sql.ErrNoRows):
		case scanErr != nil:
			return false, scanErr
		case state == HostOpInterrupted && last.Op != op:
			return false, nil
		}
		call.Seq = max(last.Seq, after, 3) + 1
		return changed(tx.ExecContext(ctx,
			`INSERT INTO worker_calls (id, run_id, generation, seq, op, state, sent_at)
			 SELECT ?, p.run_id, ?, ?, ?, ?, ? FROM worker_placements p JOIN `+d.runTable()+` r ON r.id = p.run_id
			 WHERE p.run_id = ? AND p.state = ? AND r.vm_generation = ?`,
			call.ID, generation, call.Seq, op, HostOpSent, at, run, WorkerPlaced, generation))
	})
	if err != nil {
		return WorkerCall{}, err
	}
	return call, nil
}

// AnswerWorkerCall records the answer to a call that has none. An
// answered call is ErrConflict: its answer does not change.
func (d *DB) AnswerWorkerCall(ctx context.Context, id, state, errText string, now time.Time) error {
	at, err := encodeTime(now)
	if err != nil {
		return fmt.Errorf("store: answer worker call: %w", err)
	}
	answered, err := changed(d.db.ExecContext(ctx,
		`UPDATE worker_calls SET state = ?, error = ?, answered_at = ? WHERE id = ? AND state = ?`,
		state, errText, at, id, HostOpSent))
	if err != nil {
		return fmt.Errorf("store: answer worker call %s: %w", id, err)
	}
	if !answered {
		return fmt.Errorf("store: answer worker call %s: it is answered or unknown: %w", id, ErrConflict)
	}
	return nil
}

// CancelWorkerRelease moves a session releasing at generation back to
// placed. ErrConflict is a session that is not releasing at it.
func (d *DB) CancelWorkerRelease(ctx context.Context, run domain.RunID, generation int64, now time.Time) error {
	return d.workerWrite(ctx, run, now, func(tx *sql.Tx, at int64) (bool, error) {
		return changed(tx.ExecContext(ctx,
			`UPDATE worker_placements SET state = ?, changed_at = ? WHERE run_id = ? AND state = ?
			 AND EXISTS (SELECT 1 FROM `+d.runTable()+` r WHERE r.id = worker_placements.run_id AND r.vm_generation = ?)`,
			WorkerPlaced, at, run, WorkerReleasing, generation))
	})
}

// WorkerCallOpen reports whether a call of generation of run has no
// answer recorded, or its last call was answered as interrupted: the
// worker may have carried it out.
func (d *DB) WorkerCallOpen(ctx context.Context, run domain.RunID, generation int64) (bool, error) {
	var open bool
	if err := d.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM worker_calls WHERE run_id = ? AND generation = ? AND state = ?)
		 OR COALESCE((SELECT state = ? FROM worker_calls WHERE run_id = ? AND generation = ? ORDER BY seq DESC LIMIT 1), 0)`,
		run, generation, HostOpSent, HostOpInterrupted, run, generation).Scan(&open); err != nil {
		return false, fmt.Errorf("store: read the open worker call of %s: %w", run, err)
	}
	return open, nil
}

// WorkerGenerationMade is the newest generation of run a worker answered
// that it made, and 0 for a session on workers that never had a VM: only
// that session's checkout may be made anew.
func (d *DB) WorkerGenerationMade(ctx context.Context, run domain.RunID) (int64, error) {
	var made int64
	err := d.db.QueryRowContext(ctx, `SELECT made FROM worker_placements WHERE run_id = ?`, run).Scan(&made)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("store: read the made generation of %s: %w", run, err)
	}
	return made, nil
}

// LastWorkerCall is the number of the last call recorded for generation
// of run, and 0 where none is.
func (d *DB) LastWorkerCall(ctx context.Context, run domain.RunID, generation int64) (int64, error) {
	last, _, err := d.WorkerCallStatus(ctx, run, generation)
	return last.Seq, err
}

// WorkerCallStatus returns the generation's latest numbered operation
// and its recorded answer, or zero values before the first operation.
func (d *DB) WorkerCallStatus(ctx context.Context, run domain.RunID, generation int64) (WorkerCall, string, error) {
	var last WorkerCall
	var state string
	err := d.db.QueryRowContext(ctx,
		`SELECT id, seq, op, state FROM worker_calls WHERE run_id = ? AND generation = ? ORDER BY seq DESC LIMIT 1`,
		run, generation).Scan(&last.ID, &last.Seq, &last.Op, &state)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return WorkerCall{}, "", fmt.Errorf("store: read the last worker call of %s: %w", run, err)
	}
	return last, state, nil
}

// WorkerCallCount is how many calls are recorded for generation of run.
func (d *DB) WorkerCallCount(ctx context.Context, run domain.RunID, generation int64) (int, error) {
	var n int
	if err := d.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM worker_calls WHERE run_id = ? AND generation = ?`, run, generation).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count the worker calls of %s: %w", run, err)
	}
	return n, nil
}

// workerWrite runs write, one write of a session on workers, in a
// transaction a power cut keeps or leaves out whole. write answers false
// for a session that is not as the write expects, which is ErrNotFound
// where there is no such session and ErrConflict otherwise.
func (d *DB) workerWrite(ctx context.Context, run domain.RunID, now time.Time, write func(tx *sql.Tx, at int64) (bool, error)) error {
	at, err := encodeTime(now)
	if err != nil {
		return fmt.Errorf("store: worker placement of %s: %w", run, err)
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: worker placement of %s: %w", run, err)
	}
	defer func() { _ = tx.Rollback() }()
	if err = requireDurableWriter(ctx, tx); err != nil {
		return fmt.Errorf("store: worker placement of %s: %w", run, err)
	}
	done, err := write(tx, at)
	if err != nil {
		return fmt.Errorf("store: worker placement of %s: %w", run, err)
	}
	if !done {
		var machine string
		err = tx.QueryRowContext(ctx, `SELECT machine FROM `+d.runTable()+` WHERE id = ?`, run).Scan(&machine)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("store: worker placement of %s: %w", run, err)
		}
		return fmt.Errorf("store: worker placement of %s: the session is not as the write expects: %w", run, ErrConflict)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: worker placement of %s: %w", run, err)
	}
	return nil
}

// changed reports whether a write changed a row.
func changed(result sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}
