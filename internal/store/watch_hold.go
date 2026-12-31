package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// ErrNotOwned refuses to hold a watch, or record a member's event, on a
// session the member does not own now, adopted.
var ErrNotOwned = errors.New("store: the member does not own the session")

// runOwnedNow is whether session ?1 belongs to member ?2, adopted.
const runOwnedNow = `EXISTS (SELECT 1 FROM visible_runs r WHERE r.id = ? AND r.member_id = ? AND NOT r.adoption_needed)`

// watchRunOwned is whether the watch's session belongs to its member,
// adopted.
const watchRunOwned = `EXISTS (SELECT 1 FROM visible_runs r WHERE r.id = watches.run_id AND r.member_id = watches.member_id AND NOT r.adoption_needed)`

// HoldWatch marks watch id as kept by a grant until ReleaseWatch:
// ErrNotOwned when its member does not own its session now, adopted.
func (d *DB) HoldWatch(ctx context.Context, id string) error {
	res, err := d.db.ExecContext(ctx, `UPDATE watches SET held = 1, version = version + 1 WHERE id = ? AND held = 0 AND state NOT IN ('done', 'expired') AND `+watchRunOwned, id)
	if err != nil {
		return fmt.Errorf("store: hold watch %s: %w", id, err)
	}
	if n, rerr := res.RowsAffected(); rerr != nil || n == 1 {
		return rerr
	}
	// A follow can finish after the evaluation that released the watch.
	var heldOrEnded bool
	err = d.db.QueryRowContext(ctx, `SELECT held OR (state IN ('done', 'expired') AND `+watchRunOwned+`) FROM watches WHERE id = ?`, id).Scan(&heldOrEnded)
	switch {
	case err != nil:
		return fmt.Errorf("store: hold watch %s: %w", id, mapNoRows(err))
	case !heldOrEnded:
		return fmt.Errorf("store: hold watch %s: %w", id, ErrNotOwned)
	}
	return nil
}

// ReleaseWatch ends watch id's hold and has it expire at expires, and
// reports whether it was held.
func (d *DB) ReleaseWatch(ctx context.Context, id string, expires time.Time) (bool, error) {
	at, err := encodeTime(expires)
	if err != nil {
		return false, fmt.Errorf("store: release watch %s: %w", id, err)
	}
	res, err := d.db.ExecContext(ctx, `UPDATE watches SET held = 0, expires_at = ?, version = version + 1 WHERE id = ? AND held = 1`, at, id)
	if err != nil {
		return false, fmt.Errorf("store: release watch %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: release watch %s: %w", id, err)
	}
	return n == 1, nil
}

// ExtendHeldWatch has held watch id expire at expires.
func (d *DB) ExtendHeldWatch(ctx context.Context, id string, expires time.Time) error {
	at, err := encodeTime(expires)
	if err != nil {
		return fmt.Errorf("store: extend watch %s: %w", id, err)
	}
	if _, err = d.db.ExecContext(ctx, `UPDATE watches SET expires_at = ?, version = version + 1 WHERE id = ? AND held = 1`, at, id); err != nil {
		return fmt.Errorf("store: extend watch %s: %w", id, err)
	}
	return nil
}

// endTransferredHolds ends the watches the server made for other members
// on run, which now belongs to to, held or released: a follow is for the
// member's own sessions only.
func endTransferredHolds(ctx context.Context, tx *sql.Tx, run domain.RunID, to domain.MemberID, at time.Time) error {
	when, err := encodeTime(at)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE watches SET state = 'expired', ended_at = ?1, updated_at = ?1, next_check_at = NULL, held = 0, version = version + 1
		WHERE run_id = ?2 AND member_id <> ?3 AND state IN ('active', 'paused', 'error')
			AND (held = 1 OR source = 'assistant' AND substr(idempotency_key, 1, 10) = 'assistant:')`, when, run, to)
	return err
}

// HeldWatches lists the held watches that have not ended.
func (d *DB) HeldWatches(ctx context.Context) ([]*Watch, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT `+watchColumns+` FROM watches
		WHERE held = 1 AND state IN ('active', 'paused', 'error') ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("store: held watches: %w", err)
	}
	out, err := collect(rows, scanWatch)
	if err != nil {
		return nil, fmt.Errorf("store: held watches: %w", err)
	}
	return out, nil
}
