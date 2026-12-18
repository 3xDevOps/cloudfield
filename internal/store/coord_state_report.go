package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// CoordStateReport is the receipt of a needs-input, waiting or answered
// report. It holds no evidence and no terminal slot; it only binds the run's
// idempotency key to the report's inputs.
type CoordStateReport struct {
	RunID          domain.RunID
	IdempotencyKey string
	Outcome        string
	WaitingFor     string
	Summary        string
	// Until is a waiting report's conditions, canonical.
	Until     []string
	CreatedAt time.Time
	// Applied is set on a loaded receipt whose report took effect.
	Applied bool
}

// queryExecer is a *sql.DB or a *sql.Tx.
type queryExecer interface {
	execer
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// RecordCoordStateReport stores report's receipt and reports whether it is
// new. A retry with the same inputs loads the original receipt into report;
// the same key with other inputs fails ErrCoordReportIdempotencyConflict.
func (d *DB) RecordCoordStateReport(ctx context.Context, report *CoordStateReport) (bool, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("store: record coord state report: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	inserted, err := recordCoordStateReport(ctx, tx, report)
	if err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, fmt.Errorf("store: record coord state report: %w", err)
	}
	return inserted, nil
}

func recordCoordStateReport(ctx context.Context, db queryExecer, report *CoordStateReport) (bool, error) {
	ts := report.CreatedAt
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	createdAt, err := encodeTime(ts)
	if err != nil {
		return false, fmt.Errorf("store: record coord state report: %w", err)
	}
	res, err := db.ExecContext(ctx,
		`INSERT INTO coord_state_reports (run_id, idempotency_key, outcome, waiting_for, summary, until_conditions, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (run_id, idempotency_key) DO NOTHING`,
		report.RunID, report.IdempotencyKey, report.Outcome, report.WaitingFor, report.Summary, strings.Join(report.Until, "\n"), createdAt)
	if err != nil {
		return false, fmt.Errorf("store: record coord state report: %w", mapConstraint(err, ErrNotFound))
	}
	inserted, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: record coord state report: %w", err)
	}
	if inserted == 1 {
		report.CreatedAt = ts
		return true, nil
	}
	prior, err := getCoordStateReport(ctx, db, report.RunID, report.IdempotencyKey)
	if err != nil {
		return false, err
	}
	if prior.Outcome != report.Outcome || prior.WaitingFor != report.WaitingFor || prior.Summary != report.Summary ||
		!slices.Equal(prior.Until, report.Until) {
		return false, fmt.Errorf("%w: session %s", ErrCoordReportIdempotencyConflict, report.RunID)
	}
	*report = *prior
	return false, nil
}

// GetCoordStateReport loads the receipt a run stored under key.
func (d *DB) GetCoordStateReport(ctx context.Context, run domain.RunID, key string) (*CoordStateReport, error) {
	return getCoordStateReport(ctx, d.db, run, key)
}

func getCoordStateReport(ctx context.Context, db queryExecer, run domain.RunID, key string) (*CoordStateReport, error) {
	report := CoordStateReport{RunID: run, IdempotencyKey: key}
	var (
		createdAt int64
		until     string
	)
	err := db.QueryRowContext(ctx,
		`SELECT outcome, waiting_for, summary, until_conditions, created_at, applied_at IS NOT NULL FROM coord_state_reports
		 WHERE run_id = ? AND idempotency_key = ?`, run, key,
	).Scan(&report.Outcome, &report.WaitingFor, &report.Summary, &until, &createdAt, &report.Applied)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: get coord state report %s: %w", key, err)
	}
	report.CreatedAt = decodeTime(createdAt)
	if until != "" {
		report.Until = strings.Split(until, "\n")
	}
	return &report, nil
}

// MarkCoordStateReportApplied records that the scheduler accepted the report
// stored under key, so its key is never released, and arms the conditions
// it registered in the same transaction.
func (d *DB) MarkCoordStateReportApplied(ctx context.Context, run domain.RunID, key string) error {
	now := time.Now().UTC()
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: mark coord state report %s applied: %w", key, err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	if _, err := tx.ExecContext(ctx,
		`UPDATE coord_state_reports SET applied_at = ? WHERE run_id = ? AND idempotency_key = ? AND applied_at IS NULL`,
		now.UnixNano(), run, key); err != nil {
		return fmt.Errorf("store: mark coord state report %s applied: %w", key, err)
	}
	if err := armRunWaits(ctx, tx, run, key, now); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: mark coord state report %s applied: %w", key, err)
	}
	return nil
}

// ReleaseCoordStateReport frees the key of a refused report that never took
// effect, with the conditions it registered.
func (d *DB) ReleaseCoordStateReport(ctx context.Context, run domain.RunID, key string) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: release coord state report %s: %w", key, err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	res, err := tx.ExecContext(ctx,
		`DELETE FROM coord_state_reports WHERE run_id = ? AND idempotency_key = ? AND applied_at IS NULL`, run, key)
	if err != nil {
		return fmt.Errorf("store: release coord state report %s: %w", key, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("store: release coord state report %s: %w", key, err)
	} else if n > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM watches WHERE owner_run_id = ? AND wait_report_key = ? AND wait_state = 'registered'`, run, key); err != nil {
			return fmt.Errorf("store: release coord state report %s: %w", key, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: release coord state report %s: %w", key, err)
	}
	return nil
}

// ReportHandedAt is when the inbox of parent handed its agent run's latest
// outcome report, zero when it has not.
func (d *DB) ReportHandedAt(ctx context.Context, run, parent domain.RunID) (time.Time, error) {
	var handed sql.NullInt64
	err := d.db.QueryRowContext(ctx,
		`SELECT MAX(m.delivered_at) FROM run_messages m
		 WHERE m.from_run = ?1 AND m.to_run = ?2 AND m.correlation_id = (
		   SELECT id FROM coord_reports WHERE run_id = ?1 AND state = ?3 AND superseded_at IS NULL
		   ORDER BY created_at DESC, rowid DESC LIMIT 1)`, run, parent, CoordReportFinalized).Scan(&handed)
	if err != nil {
		return time.Time{}, fmt.Errorf("store: when the report of %s was handed on: %w", run, err)
	}
	if !handed.Valid {
		return time.Time{}, nil
	}
	return decodeTime(handed.Int64), nil
}

// ReportFollowUp is when run made its latest outcome report, zero when it
// made none, and whether a message for run was sent since.
func (d *DB) ReportFollowUp(ctx context.Context, run domain.RunID) (reported time.Time, mail bool, err error) {
	var at int64
	err = d.db.QueryRowContext(ctx,
		`SELECT r.created_at, EXISTS (SELECT 1 FROM run_messages m WHERE m.to_run = r.run_id AND m.created_at >= r.created_at)
		 FROM coord_reports r WHERE r.run_id = ?1 AND r.state = ?2 AND r.superseded_at IS NULL
		 ORDER BY r.created_at DESC, r.rowid DESC LIMIT 1`, run, CoordReportFinalized).Scan(&at, &mail)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return time.Time{}, false, nil
	case err != nil:
		return time.Time{}, false, fmt.Errorf("store: the latest report of %s: %w", run, err)
	}
	return decodeTime(at), mail, nil
}

// LastCoordReportAt is when run last reported an outcome of any kind, zero
// when it never did. A refused state report released its receipt and does
// not count.
func (d *DB) LastCoordReportAt(ctx context.Context, run domain.RunID) (time.Time, error) {
	var last sql.NullInt64
	err := d.db.QueryRowContext(ctx,
		`SELECT MAX(at) FROM (
		   SELECT MAX(created_at) AS at FROM coord_reports WHERE run_id = ?
		   UNION ALL
		   SELECT MAX(created_at) FROM coord_state_reports WHERE run_id = ?)`, run, run).Scan(&last)
	if err != nil {
		return time.Time{}, fmt.Errorf("store: last coord report of %s: %w", run, err)
	}
	if !last.Valid {
		return time.Time{}, nil
	}
	return decodeTime(last.Int64), nil
}
