package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// The sources of a hold. A team admin may end a detector's; only the
// operator ends a provider's.
const (
	HoldProvider = "provider"
	HoldDetector = "detector"
)

// RunHold is the operator's hold on one session.
type RunHold struct {
	Run    domain.RunID
	Source string
	Reason string
	At     time.Time
	// Froze says the session's pause is the hold's, so its release
	// resumes it. A session its member had paused stays paused.
	Froze bool
	// Rev tells a hold from every other, one set again with the same
	// source and reason too: HoldRun stores its audit entry's Seq as it.
	Rev int64
}

// HoldStore keeps the operator's holds. Each change commits with the audit
// entry that records it.
type HoldStore interface {
	// HoldRun records h, replacing the session's earlier hold, with
	// audit's Seq as its Rev. A session that does not exist is
	// ErrNotFound.
	HoldRun(ctx context.Context, h RunHold, audit *AuditEntry) error
	// ReleaseRunHold ends the hold on run; ErrNotFound when it has none.
	ReleaseRunHold(ctx context.Context, run domain.RunID, audit *AuditEntry) error
	RunHolds(ctx context.Context) ([]RunHold, error)
	AddAudit(ctx context.Context, e *AuditEntry) error
	FinishAudit(ctx context.Context, seq int64, e *AuditEntry) error
}

var _ HoldStore = (*DB)(nil)

func (d *DB) HoldRun(ctx context.Context, h RunHold, audit *AuditEntry) error {
	at, err := encodeTime(h.At)
	if err != nil {
		return fmt.Errorf("store: hold run %s: %w", h.Run, err)
	}
	return d.changeHold(ctx, h.Run, audit, func(tx *sql.Tx) error {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM visible_runs WHERE id = ?)`, h.Run).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO run_holds (run_id, source, reason, held_at, froze, revision) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (run_id) DO UPDATE SET source = excluded.source, reason = excluded.reason, held_at = excluded.held_at,
				froze = excluded.froze, revision = excluded.revision`,
			h.Run, h.Source, h.Reason, at, h.Froze, audit.Seq)
		return err
	})
}

func (d *DB) ReleaseRunHold(ctx context.Context, run domain.RunID, audit *AuditEntry) error {
	return d.changeHold(ctx, run, audit, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM run_holds WHERE run_id = ?`, run)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return errors.Join(err, ErrNotFound)
		}
		return nil
	})
}

func (d *DB) changeHold(ctx context.Context, run domain.RunID, audit *AuditEntry, change func(*sql.Tx) error) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin hold change for run %s: %w", run, err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	if err = addAudit(ctx, tx, audit); err != nil {
		return err
	}
	if err = change(tx); err != nil {
		return fmt.Errorf("store: change the hold on run %s: %w", run, err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: commit hold change for run %s: %w", run, err)
	}
	return nil
}

func (d *DB) RunHolds(ctx context.Context) ([]RunHold, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT run_id, source, reason, held_at, froze, revision FROM run_holds ORDER BY held_at, run_id`)
	if err != nil {
		return nil, fmt.Errorf("store: list run holds: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only
	var holds []RunHold
	for rows.Next() {
		var h RunHold
		var at int64
		if err = rows.Scan(&h.Run, &h.Source, &h.Reason, &at, &h.Froze, &h.Rev); err != nil {
			return nil, fmt.Errorf("store: list run holds: %w", err)
		}
		h.At = decodeTime(at)
		holds = append(holds, h)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list run holds: %w", err)
	}
	return holds, nil
}
