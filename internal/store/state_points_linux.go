package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// CaptureState commits a verified point before its receipt can be used.
// This is the local durability boundary. A controller with replication
// must also wait for the remote copy before issuing the receipt.
func (d *DB) CaptureState(ctx context.Context, objects *artifact.Folder, c artifact.Capture, dirs []string, disk io.Reader) (artifact.Point, error) {
	defer objects.Hold()()
	point, err := objects.SaveState(ctx, c, dirs, disk)
	if err != nil {
		return artifact.Point{}, err
	}
	previous, err := d.StatePoints(ctx, c.Run)
	if err != nil {
		return artifact.Point{}, err
	}
	if err = d.retainStatePoint(ctx, objects, point, previous); err != nil {
		return artifact.Point{}, fmt.Errorf("store: record state point: %w", err)
	}
	return point, nil
}

func (d *DB) retainStatePoint(ctx context.Context, objects *artifact.Folder, point artifact.Point, previous []artifact.Point) error {
	for {
		// Read the disk outside the write transaction. A transient I/O error
		// must not retire a good point.
		var invalid []byte
		if len(previous) >= 2 && previous[0].Manifest != point.Manifest {
			check := objects.CheckState(ctx, previous[0])
			switch {
			case errors.Is(check, fs.ErrNotExist), errors.Is(check, artifact.ErrCorrupt):
				invalid = previous[0].Manifest[:]
			case check != nil:
				return check
			}
		}

		err := d.commitStatePoint(ctx, point, previous, invalid)
		if !errors.Is(err, errStateHeadChanged) {
			return err
		}
		// A live save finished while we checked the fallback. Check the
		// new head without reading the incoming disk again.
		previous, err = d.StatePoints(ctx, point.Run)
		if err != nil {
			return err
		}
	}
}

var errStateHeadChanged = errors.New("store: latest state point changed")

func (d *DB) commitStatePoint(ctx context.Context, point artifact.Point, previous []artifact.Point, invalid []byte) error {
	data, err := json.Marshal(point)
	if err != nil {
		return err
	}
	return d.inTx(ctx, func(tx *sql.Tx) error {
		if syncErr := requireDurableWriter(ctx, tx); syncErr != nil {
			return syncErr
		}
		var current []byte
		if readErr := tx.QueryRowContext(ctx, `SELECT (SELECT manifest FROM state_points WHERE run_id = ?
			ORDER BY generation DESC, captured_at DESC LIMIT 1)`, point.Run).Scan(&current); readErr != nil {
			return readErr
		}
		if len(previous) == 0 && current != nil || len(previous) > 0 && !bytes.Equal(current, previous[0].Manifest[:]) {
			return errStateHeadChanged
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO state_points (run_id, generation, captured_at, manifest, point)
			SELECT id, vm_generation, ?, ?, ? FROM visible_runs r WHERE r.id = ? AND r.vm_generation = ?
			AND NOT EXISTS (SELECT 1 FROM state_points WHERE run_id = r.id AND generation = r.vm_generation AND captured_at > ?)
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
		// The state that goes with the parked checkout a restore takes stays.
		_, err = tx.ExecContext(ctx, `DELETE FROM state_points WHERE run_id = ? AND kept = 0 AND rowid NOT IN (
			SELECT rowid FROM state_points WHERE run_id = ? AND manifest IS NOT ? ORDER BY generation DESC, captured_at DESC LIMIT 2
		) AND NOT EXISTS (SELECT 1 FROM parked_checkouts p WHERE p.run_id = state_points.run_id AND p.selected = 1
			AND json_extract(CAST(p.park AS TEXT), '$.generation') = json_extract(CAST(state_points.point AS TEXT), '$.generation')
			AND json_extract(CAST(p.park AS TEXT), '$.wake') = json_extract(CAST(state_points.point AS TEXT), '$.wake')
			AND json_extract(CAST(p.park AS TEXT), '$.at') = json_extract(CAST(state_points.point AS TEXT), '$.at'))`, point.Run, point.Run, invalid)
		return err
	})
}

// KeepStatePoints keeps run's points of the manifests keep, however many are
// taken after them, and no longer any other it was told to keep.
func (d *DB) KeepStatePoints(ctx context.Context, run domain.RunID, keep ...artifact.Digest) error {
	return d.inTx(ctx, func(tx *sql.Tx) error {
		if err := requireDurableWriter(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE state_points SET kept = 0 WHERE run_id = ?`, run); err != nil {
			return fmt.Errorf("store: keep state points: %w", err)
		}
		for _, manifest := range keep {
			if _, err := tx.ExecContext(ctx, `UPDATE state_points SET kept = 1 WHERE run_id = ? AND manifest = ?`, run, manifest[:]); err != nil {
				return fmt.Errorf("store: keep state points: %w", err)
			}
		}
		return nil
	})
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

// A draft reference belongs to no session. It survives any selection
// of sessions in a preview and remains a root during collection.
func recoveryReferences(ctx context.Context, q querier) (*sql.Rows, error) {
	// The draft journal creates its tables on first use.
	var drafts bool
	if err := q.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='draft_points')").Scan(&drafts); err != nil {
		return nil, err
	}
	query := "SELECT run_id,manifest FROM state_points UNION ALL SELECT run_id,manifest FROM parked_checkouts"
	if drafts {
		query += ` UNION ALL SELECT '',unhex(json_extract(CAST(point AS TEXT), '$.Point.Manifest')) FROM draft_points`
	}
	return q.QueryContext(ctx, query+" ORDER BY run_id,manifest")
}

func (d *DB) RecoveryManifests(ctx context.Context) ([]artifact.Digest, error) {
	rows, err := recoveryReferences(ctx, d.db)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []artifact.Digest
	for rows.Next() {
		var run domain.RunID
		var raw []byte
		if err := rows.Scan(&run, &raw); err != nil {
			return nil, err
		}
		if len(raw) != len(artifact.Digest{}) {
			return nil, errors.New("store: invalid recovery manifest digest")
		}
		ids = append(ids, artifact.Digest(raw))
	}
	return ids, rows.Err()
}
