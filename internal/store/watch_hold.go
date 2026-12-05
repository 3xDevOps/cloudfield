package store

import (
	"context"
	"fmt"
	"time"
)

// HoldWatch keeps watch id from expiring until ReleaseWatch.
func (d *DB) HoldWatch(ctx context.Context, id string) error {
	if _, err := d.db.ExecContext(ctx, `UPDATE watches SET held = 1, version = version + 1 WHERE id = ? AND held = 0`, id); err != nil {
		return fmt.Errorf("store: hold watch %s: %w", id, err)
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
