package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// BeginRunTransfer makes t's session, given to the joined machine t names, a
// session of this server and records the move, in one transaction.
// ErrConflict is a session given to another machine, one at another
// generation, and one whose machine was neither removed nor declared lost: a
// machine that does not answer may still run it. Its generation stays, so a
// VM the machine kept is never taken for a later one. keepPark leaves the
// selected parked checkouts to be restored; else none is.
func (d *DB) BeginRunTransfer(ctx context.Context, t RunTransfer, keepPark bool, now time.Time) error {
	return d.workerWrite(ctx, t.Run, now, func(tx *sql.Tx, at int64) (bool, error) {
		left, err := changed(tx.ExecContext(ctx,
			`DELETE FROM run_machines WHERE run_id = ?1 AND machine = ?2
			 AND EXISTS (SELECT 1 FROM hosts h WHERE h.id = ?2 AND (h.removed_at IS NOT NULL OR h.lost_at IS NOT NULL))
			 AND EXISTS (SELECT 1 FROM `+d.runTable()+` r WHERE r.id = ?1 AND r.vm_generation = ?3)`, t.Run, t.Machine, t.Generation))
		if err != nil || !left {
			return false, err
		}
		for _, q := range []string{
			`UPDATE runs SET machine = '' WHERE id = ?`,
			`DELETE FROM worker_returns WHERE run_id = ?`,
			`DELETE FROM worker_placements WHERE run_id = ?`,
		} {
			if _, err = tx.ExecContext(ctx, q, t.Run); err != nil {
				return false, err
			}
		}
		if !keepPark {
			if _, err = tx.ExecContext(ctx, `UPDATE parked_checkouts SET selected = 0 WHERE run_id = ?`, t.Run); err != nil {
				return false, err
			}
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO run_transfers (run_id, machine, generation, work, actor, stage, changed_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			t.Run, t.Machine, t.Generation, string(t.Work), t.Actor, TransferLeaving, at)
		return true, err
	})
}

// RunTransfer is the move of run to this server, and ErrNotFound for a
// session that made none.
func (d *DB) RunTransfer(ctx context.Context, run domain.RunID) (RunTransfer, error) {
	t := RunTransfer{Run: run}
	var work string
	err := d.db.QueryRowContext(ctx, `SELECT machine, generation, work, actor, stage FROM run_transfers WHERE run_id = ?`, run).
		Scan(&t.Machine, &t.Generation, &work, &t.Actor, &t.Stage)
	if errors.Is(err, sql.ErrNoRows) {
		return RunTransfer{}, ErrNotFound
	}
	if err != nil {
		return RunTransfer{}, fmt.Errorf("store: read the transfer of session %s: %w", run, err)
	}
	t.Work = json.RawMessage(work)
	return t, nil
}

// UnpublishedRunTransfers is the stage of each transfer whose saved files are
// not on their branch yet.
func (d *DB) UnpublishedRunTransfers(ctx context.Context) (map[domain.RunID]string, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT run_id, stage FROM run_transfers WHERE stage IN (?, ?)`, TransferLeaving, TransferPublishing)
	if err != nil {
		return nil, fmt.Errorf("store: list the sessions leaving a machine: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	stages := map[domain.RunID]string{}
	for rows.Next() {
		var (
			run   domain.RunID
			stage string
		)
		if err = rows.Scan(&run, &stage); err != nil {
			return nil, fmt.Errorf("store: list the sessions leaving a machine: %w", err)
		}
		stages[run] = stage
	}
	return stages, rows.Err()
}

// SetRunTransferStage records the saved work and the next stage together.
func (d *DB) SetRunTransferStage(ctx context.Context, run domain.RunID, from, to string, work json.RawMessage, now time.Time) error {
	return d.workerWrite(ctx, run, now, func(tx *sql.Tx, at int64) (bool, error) {
		return changed(tx.ExecContext(ctx, `UPDATE run_transfers SET stage = ?, work = ?, changed_at = ? WHERE run_id = ? AND stage = ?`, to, string(work), at, run, from))
	})
}

// ParkConversation is the agent's conversation run had when the image of
// manifest was parked, and false where that is not known.
func (d *DB) ParkConversation(ctx context.Context, run domain.RunID, manifest artifact.Digest) (string, bool, error) {
	var conversation sql.NullString
	err := d.db.QueryRowContext(ctx, `SELECT conversation FROM parked_checkouts WHERE run_id = ? AND checkout = ? AND manifest = ?`, run, run, manifest[:]).Scan(&conversation)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", false, fmt.Errorf("store: read the conversation of a parked checkout of session %s: %w", run, err)
	}
	return conversation.String, conversation.Valid, nil
}

// KeepOnlyStatePoint drops run's recovery points but for the one of
// manifest, and all of them for the zero digest: the others are of a state
// the session does not go on from.
func (d *DB) KeepOnlyStatePoint(ctx context.Context, run domain.RunID, manifest artifact.Digest) error {
	return d.inTx(ctx, func(tx *sql.Tx) error {
		if err := requireDurableWriter(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM state_points WHERE run_id = ? AND manifest != ?`, run, manifest[:]); err != nil {
			return fmt.Errorf("store: drop the other state points of session %s: %w", run, err)
		}
		return nil
	})
}
