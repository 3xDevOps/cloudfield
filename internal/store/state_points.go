package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

func (d *DB) SupportsStatePoints(ctx context.Context) (bool, error) {
	var mode int
	if err := d.db.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&mode); err != nil {
		return false, fmt.Errorf("store: check state recovery durability: %w", err)
	}
	return mode >= 2, nil
}

// CaptureState commits a verified point before its receipt can be used.
// This is the local durability boundary. A controller with replication
// must also wait for the remote copy before issuing the receipt.
func (d *DB) CaptureState(ctx context.Context, objects *artifact.Folder, c artifact.Capture, dirs []string, disk io.Reader) (artifact.Point, error) {
	point, err := objects.SaveState(ctx, c, dirs, disk)
	if err != nil {
		return artifact.Point{}, err
	}
	data, err := json.Marshal(point)
	if err != nil {
		return artifact.Point{}, err
	}
	commitErr := d.inTx(ctx, func(tx *sql.Tx) error {
		if syncErr := requireDurableWriter(ctx, tx); syncErr != nil {
			return syncErr
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO state_points (run_id, generation, captured_at, manifest, point)
			SELECT id, vm_generation, ?, ?, ? FROM runs WHERE id = ? AND vm_generation = ?
			AND NOT EXISTS (SELECT 1 FROM state_points WHERE run_id = runs.id AND generation = runs.vm_generation AND captured_at > ?)
			ON CONFLICT(run_id, generation, captured_at) DO UPDATE SET point = excluded.point
			WHERE state_points.manifest = excluded.manifest AND state_points.point = excluded.point`,
			point.At.UnixNano(), point.Manifest[:], data, point.Run, point.Generation, point.At.UnixNano())
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrConflict
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM state_points WHERE run_id = ? AND rowid NOT IN (
			SELECT rowid FROM state_points WHERE run_id = ? ORDER BY generation DESC, captured_at DESC LIMIT 2
		)`, point.Run, point.Run)
		return err
	})
	if commitErr != nil {
		return artifact.Point{}, fmt.Errorf("store: record state point: %w", commitErr)
	}
	return point, nil
}

func (d *DB) StatePoints(ctx context.Context, run domain.RunID) ([]artifact.Point, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT point FROM state_points WHERE run_id = ?
		ORDER BY generation DESC, captured_at DESC`, run)
	if err != nil {
		return nil, fmt.Errorf("store: read state points: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var points []artifact.Point
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var p artifact.Point
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("store: decode state point: %w", err)
		}
		if p.Run != run {
			return nil, errors.New("store: state point belongs to a different session")
		}
		points = append(points, p)
	}
	return points, rows.Err()
}

// Check the actual writer, since synchronous is connection-local.
func requireDurableWriter(ctx context.Context, tx *sql.Tx) error {
	var synchronous int
	if err := tx.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&synchronous); err != nil {
		return err
	}
	if synchronous < 2 {
		return errors.New("recovery records require synchronous commits")
	}
	return nil
}
