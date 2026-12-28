package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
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
	// OnlyTimers is set by the caller on a waiting report that names no
	// condition but times, or none, from a session with no live subsession.
	// Any other report starts the session's timer count over.
	OnlyTimers bool
	// Stopped is the receipt's own decision, set on a new or loaded one: it
	// is the MaxTimerResets'th report in a row that answers a timer that
	// fired by only setting another, so its timer is not set.
	Stopped bool
	// DropWaits ends the conditions the session registered before this
	// report once it is applied.
	DropWaits bool
	// CheckBack is set by the caller on a waiting report that names no
	// condition and gets the server's own check-back.
	CheckBack bool
	// Member is set by the caller on a waiting report to the session's
	// owner as it read them: a new receipt fails ErrNotOwned once the
	// session is another's. With NeedsHeld it fails ErrNothingHeld unless
	// the session still has a pending condition.
	Member    domain.MemberID
	NeedsHeld bool
	// Applied is set on a loaded receipt whose report took effect.
	Applied bool
}

// MaxTimerResets is how many reports in a row may answer a timer by only
// setting another before the last one is CoordStateReport.Stopped.
const MaxTimerResets = 3

// ErrNothingHeld refuses a waiting report that rests on the conditions its
// session holds once it holds none.
var ErrNothingHeld = errors.New("store: the session holds no pending condition")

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
	timer, err := timerDecision(ctx, db, report)
	if err != nil {
		return false, err
	}
	res, err := db.ExecContext(ctx,
		`INSERT INTO coord_state_reports (run_id, idempotency_key, outcome, waiting_for, summary, until_conditions, created_at, timer, drop_waits)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (run_id, idempotency_key) DO NOTHING`,
		report.RunID, report.IdempotencyKey, report.Outcome, report.WaitingFor, report.Summary, strings.Join(report.Until, "\n"), createdAt, timer, report.DropWaits)
	if err != nil {
		return false, fmt.Errorf("store: record coord state report: %w", mapConstraint(err, ErrNotFound))
	}
	inserted, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: record coord state report: %w", err)
	}
	if inserted == 1 {
		if err = checkWaiting(ctx, db, report); err != nil {
			return false, err
		}
		report.CreatedAt, report.Stopped = ts, timer == timerStopped
		return true, nil
	}
	prior, err := getCoordStateReport(ctx, db, report.RunID, report.IdempotencyKey)
	if err != nil {
		return false, err
	}
	if prior.Outcome != report.Outcome || prior.WaitingFor != report.WaitingFor || prior.Summary != report.Summary ||
		prior.DropWaits != report.DropWaits || !slices.Equal(prior.Until, report.Until) {
		return false, fmt.Errorf("%w: session %s", ErrCoordReportIdempotencyConflict, report.RunID)
	}
	*report = *prior
	return false, nil
}

// checkWaiting refuses a new receipt whose session was handed over, or lost
// the conditions it rests on, since its caller read it.
func checkWaiting(ctx context.Context, db queryExecer, report *CoordStateReport) error {
	if report.Member == "" {
		return nil
	}
	var (
		owner domain.MemberID
		held  bool
	)
	if err := db.QueryRowContext(ctx, `SELECT member_id, EXISTS (SELECT 1 FROM watches WHERE owner_run_id = r.id AND wait_state = 'pending')
		FROM visible_runs r WHERE id = ?`, report.RunID).Scan(&owner, &held); err != nil {
		return fmt.Errorf("store: record coord state report: %w", mapNoRows(err))
	}
	switch {
	case owner != report.Member:
		return fmt.Errorf("store: record coord state report: %w", ErrNotOwned)
	case report.NeedsHeld && !held:
		return ErrNothingHeld
	}
	return nil
}

// What a state report's receipt says of its timer.
const (
	timerOnly      = "only"
	timerEarly     = "early"
	timerStopped   = "stopped"
	timerCheckBack = "check-back"
)

// timerDecision is the timer column of a new receipt.
func timerDecision(ctx context.Context, db queryExecer, report *CoordStateReport) (string, error) {
	switch {
	case report.CheckBack:
		return timerCheckBack, nil
	case !report.OnlyTimers:
		return "", nil
	}
	if len(report.Until) == 0 {
		return timerOnly, nil
	}
	var resets, fired int
	if err := db.QueryRowContext(ctx, `SELECT timer_resets, timer_fired FROM visible_runs WHERE id = ?`, report.RunID).Scan(&resets, &fired); err != nil {
		return "", fmt.Errorf("store: count the session's timers: %w", mapNoRows(err))
	}
	switch {
	case resets+fired >= MaxTimerResets:
		return timerStopped, nil
	case fired == 0:
		return timerEarly, nil
	}
	return timerOnly, nil
}

// countTimer counts an accepted report of run by its timer column: one that
// sets a timer answers the one that had fired when it was recorded, an early
// one replaces a timer and answers none, whatever fired since, one that
// names no condition changes nothing, and any other starts the count over.
func countTimer(ctx context.Context, tx *sql.Tx, run domain.RunID, timer string, sets bool) error {
	set := `timer_resets = 0, timer_fired = 0`
	switch {
	case timer == "" || timer == timerCheckBack:
	case !sets:
		return nil
	case timer == timerEarly:
		set = `timer_fired = 0`
	default:
		set = `timer_resets = timer_resets + timer_fired, timer_fired = 0`
	}
	if _, err := tx.ExecContext(ctx, `UPDATE runs SET `+set+` WHERE id = ?`, run); err != nil {
		return fmt.Errorf("store: count the session's timers: %w", err)
	}
	return nil
}

// ClearTimers starts run's count of re-set timers over, as after a person's
// prompt.
func (d *DB) ClearTimers(ctx context.Context, run domain.RunID) error {
	if _, err := d.db.ExecContext(ctx, `UPDATE runs SET timer_resets = 0, timer_fired = 0 WHERE id = ? AND timer_resets + timer_fired > 0`, run); err != nil {
		return fmt.Errorf("store: start the session's timer count over: %w", err)
	}
	return nil
}

// dropRunWaits ends the conditions run registered before its report of
// outcome, created at created.
func dropRunWaits(ctx context.Context, tx *sql.Tx, run domain.RunID, outcome string, created int64, now time.Time) error {
	_, err := endRunWaitsWhere(ctx, tx, `owner_run_id = ? AND created_at < ?`, []any{run, created}, waitCancelled,
		"the session dropped it with its "+outcome+" report", "", now)
	return err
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
		`SELECT outcome, waiting_for, summary, until_conditions, created_at, applied_at IS NOT NULL, timer = 'stopped', drop_waits FROM coord_state_reports
		 WHERE run_id = ? AND idempotency_key = ?`, run, key,
	).Scan(&report.Outcome, &report.WaitingFor, &report.Summary, &until, &createdAt, &report.Applied, &report.Stopped, &report.DropWaits)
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
// stored under key, so its key is never released. In the same transaction it
// drops the conditions the report ends, arms those it registered and counts
// its timer.
func (d *DB) MarkCoordStateReportApplied(ctx context.Context, run domain.RunID, key string) error {
	now := time.Now().UTC()
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: mark coord state report %s applied: %w", key, err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	var (
		outcome, until, timer string
		created               int64
		drop                  bool
	)
	switch err := tx.QueryRowContext(ctx,
		`UPDATE coord_state_reports SET applied_at = ? WHERE run_id = ? AND idempotency_key = ? AND applied_at IS NULL
		 RETURNING outcome, until_conditions, timer, created_at, drop_waits`,
		now.UnixNano(), run, key).Scan(&outcome, &until, &timer, &created, &drop); {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return fmt.Errorf("store: mark coord state report %s applied: %w", key, err)
	default:
		if timer == timerStopped {
			// A timer still held would only wake it into the next one.
			_, err = endRunWaitsWhere(ctx, tx, `owner_run_id = ? AND created_at < ?`, []any{run, created}, waitCancelled, domain.TimerLoopReason, "", now)
		} else if drop {
			err = dropRunWaits(ctx, tx, run, outcome, created, now)
		}
		if err != nil {
			return err
		}
		if err = countTimer(ctx, tx, run, timer, until != ""); err != nil {
			return err
		}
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

// ReportDelivery describes the latest finalized report of an attached
// subsession. The delivery and following mail must refer to the same report.
type ReportDelivery struct {
	ReportedAt time.Time
	HandedAt   time.Time
	FollowUp   bool
}

func (d *DB) ReportDelivery(ctx context.Context, run, parent domain.RunID) (ReportDelivery, error) {
	var delivery ReportDelivery
	var reported int64
	var handed sql.NullInt64
	err := d.db.QueryRowContext(ctx,
		`SELECT r.created_at,
      (SELECT MAX(m.delivered_at) FROM run_messages m
       WHERE m.from_run = r.run_id AND m.to_run = ?2 AND m.correlation_id = r.id),
      EXISTS (SELECT 1 FROM run_messages m
              WHERE m.to_run = r.run_id AND m.created_at >= r.created_at)
   FROM coord_reports r WHERE r.run_id = ?1 AND r.state = ?3 AND r.superseded_at IS NULL
   ORDER BY r.created_at DESC, r.rowid DESC LIMIT 1`, run, parent, CoordReportFinalized).Scan(&reported, &handed, &delivery.FollowUp)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ReportDelivery{}, nil
	case err != nil:
		return ReportDelivery{}, fmt.Errorf("store: delivery of the latest report of %s: %w", run, err)
	}
	delivery.ReportedAt = decodeTime(reported)
	if handed.Valid {
		delivery.HandedAt = decodeTime(handed.Int64)
	}
	return delivery, nil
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
