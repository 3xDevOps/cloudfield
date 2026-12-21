package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// CheckoutRefusal is the refusal of a checkout's objects that stops the
// diff of one of a session's repositories: Key is the repository's checkout
// key, Since when the refusal began, Error the server's error and Reported
// what a session VM reported. Told is whether its owner was told of it, and
// LastPushed when a push last told of any of the session's refusals, zero
// when none did.
type CheckoutRefusal struct {
	Run, Key        domain.RunID
	Since           time.Time
	Error, Reported string
	Told            bool
	LastPushed      time.Time
}

// SetCheckoutRefused records that a refusal stops the diff of run's
// checkout key. One already standing keeps its since and whether its owner
// was told; one that begins now begins at since, untold.
func (d *DB) SetCheckoutRefused(ctx context.Context, run, key domain.RunID, since time.Time, reason, reported string) error {
	at, err := encodeTime(since)
	if err != nil {
		return fmt.Errorf("store: set checkout refusal: %w", err)
	}
	if _, err = d.db.ExecContext(ctx,
		`INSERT INTO run_checkout_refusals (run_id, repo_key, since, error, reported) VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT (run_id, repo_key) DO UPDATE SET
		   told_at = CASE WHEN since IS NULL THEN NULL ELSE told_at END,
		   since = COALESCE(since, excluded.since), error = excluded.error, reported = excluded.reported`,
		run, key, at, reason, reported,
	); err != nil {
		return fmt.Errorf("store: set checkout refusal: %w", mapConstraint(err, ErrNotFound))
	}
	return nil
}

// EndCheckoutRefusal records that no refusal stops the diff of checkout key
// any longer. Its row stays, with when it was last pushed.
func (d *DB) EndCheckoutRefusal(ctx context.Context, key domain.RunID) error {
	if _, err := d.db.ExecContext(ctx,
		`UPDATE run_checkout_refusals SET since = NULL, told_at = NULL, error = '', reported = '' WHERE repo_key = ? AND since IS NOT NULL`, key,
	); err != nil {
		return fmt.Errorf("store: end checkout refusal: %w", err)
	}
	return nil
}

// DeleteCheckoutRefusal removes the row of checkout key, if any.
func (d *DB) DeleteCheckoutRefusal(ctx context.Context, key domain.RunID) error {
	if _, err := d.db.ExecContext(ctx, `DELETE FROM run_checkout_refusals WHERE repo_key = ?`, key); err != nil {
		return fmt.Errorf("store: delete checkout refusal: %w", err)
	}
	return nil
}

// CheckoutRefusal is the refusal that stops a diff of run, the one that
// began last of several; ok is false while none does.
func (d *DB) CheckoutRefusal(ctx context.Context, run domain.RunID) (r CheckoutRefusal, ok bool, err error) {
	var (
		since  int64
		pushed sql.NullInt64
	)
	err = d.db.QueryRowContext(ctx,
		`SELECT repo_key, since, error, reported, told_at IS NOT NULL,
		   (SELECT MAX(pushed_at) FROM run_checkout_refusals WHERE run_id = ?1)
		 FROM run_checkout_refusals WHERE run_id = ?1 AND since IS NOT NULL ORDER BY since DESC, repo_key LIMIT 1`, run,
	).Scan(&r.Key, &since, &r.Error, &r.Reported, &r.Told, &pushed)
	if errors.Is(err, sql.ErrNoRows) {
		return CheckoutRefusal{}, false, nil
	}
	if err != nil {
		return CheckoutRefusal{}, false, fmt.Errorf("store: read session %s's checkout refusal: %w", run, err)
	}
	r.Run, r.Since = run, decodeTime(since)
	if pushed.Valid {
		r.LastPushed = decodeTime(pushed.Int64)
	}
	return r, true, nil
}

// TellCheckoutRefusal records that run's owner is told, and pushed, at at
// of every refusal of run standing untold, while the refusal of checkout
// key that began at since, the one the push shows, stands.
func (d *DB) TellCheckoutRefusal(ctx context.Context, run, key domain.RunID, since, at time.Time) error {
	from, err := encodeTime(since)
	if err != nil {
		return fmt.Errorf("store: tell checkout refusal: %w", err)
	}
	now, err := encodeTime(at)
	if err != nil {
		return fmt.Errorf("store: tell checkout refusal: %w", err)
	}
	if _, err = d.db.ExecContext(ctx,
		`UPDATE run_checkout_refusals SET told_at = ?1, pushed_at = ?1 WHERE run_id = ?2 AND since IS NOT NULL AND told_at IS NULL
		   AND EXISTS (SELECT 1 FROM run_checkout_refusals WHERE run_id = ?2 AND repo_key = ?3 AND since = ?4)`,
		now, run, key, from,
	); err != nil {
		return fmt.Errorf("store: tell checkout refusal: %w", err)
	}
	return nil
}

// TellKeptCheckouts records that the owner is told, at at, of the kept
// checkouts of the rows kept.
func (d *DB) TellKeptCheckouts(ctx context.Context, kept []domain.PublishRefusal, at time.Time) error {
	return d.tellKept(ctx, "told_at", kept, at)
}

// TellKeptParent records that the parent session is told, at at, of the
// kept checkouts of the rows kept.
func (d *DB) TellKeptParent(ctx context.Context, kept []domain.PublishRefusal, at time.Time) error {
	return d.tellKept(ctx, "parent_told_at", kept, at)
}

func (d *DB) tellKept(ctx context.Context, column string, kept []domain.PublishRefusal, at time.Time) error {
	now, err := encodeTime(at)
	if err != nil {
		return fmt.Errorf("store: tell kept checkouts: %w", err)
	}
	args := []any{now, domain.PublishCheckoutKept}
	for _, k := range kept {
		args = append(args, k.Run, k.Key)
	}
	if _, err = d.db.ExecContext(ctx,
		`UPDATE run_publish_refusals SET `+column+` = ? WHERE outcome = ? AND `+column+` IS NULL AND (run_id, repo_key) IN (VALUES `+
			strings.TrimSuffix(strings.Repeat("(?, ?), ", len(kept)), ", ")+`)`,
		args...,
	); err != nil {
		return fmt.Errorf("store: tell kept checkouts: %w", err)
	}
	return nil
}

// UntoldCheckouts lists the sessions with a refusal standing, or a checkout
// kept, that their owner was not told of.
func (d *DB) UntoldCheckouts(ctx context.Context) ([]domain.RunID, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT run_id FROM run_checkout_refusals WHERE since IS NOT NULL AND told_at IS NULL
		 UNION SELECT run_id FROM run_publish_refusals WHERE outcome = ? AND told_at IS NULL ORDER BY run_id`, domain.PublishCheckoutKept)
	if err != nil {
		return nil, fmt.Errorf("store: list untold checkouts: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var out []domain.RunID
	for rows.Next() {
		var run domain.RunID
		if err := rows.Scan(&run); err != nil {
			return nil, fmt.Errorf("store: list untold checkouts: %w", err)
		}
		out = append(out, run)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list untold checkouts: %w", err)
	}
	return out, nil
}
