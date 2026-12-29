package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

type sizeChange struct {
	Run  domain.RunID `json:"session"`
	From string       `json:"from"`
	To   string       `json:"to"`
	At   time.Time    `json:"at"`
}

type sizePeriod struct {
	Run   domain.RunID `json:"session"`
	Size  string       `json:"size"`
	Start time.Time    `json:"start"`
	End   time.Time    `json:"end"`
}

// since is the first instant not yet recorded. If the VM disappears
// across a restart, observed is the last instant we can account for.
type sizeClock struct {
	run             domain.RunID
	size            string
	since, observed int64
}

// RecordSizeHeld starts a VM's clock at launch or wake. An empty size ends
// it when the VM gives up its memory. A pause in RAM leaves it running.
func (d *DB) RecordSizeHeld(ctx context.Context, run domain.RunID, size string, at time.Time) error {
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		return recordSizeHeld(ctx, tx, run, size, at)
	})
	if err != nil {
		return fmt.Errorf("store: record size held by %s: %w", run, err)
	}
	return nil
}

func recordSizeHeld(ctx context.Context, tx *sql.Tx, run domain.RunID, size string, at time.Time) error {
	return setSizeClock(ctx, tx, run, size, at, nil)
}

// The caller guards this transaction with the size operation's transition.
// Returning to the launch size on release records a change but starts no clock.
func recordSizeChange(ctx context.Context, tx *sql.Tx, run domain.RunID, from, to string, held bool, at time.Time) error {
	if from == "" || to == "" || from == to {
		return errors.New("store: invalid size change")
	}
	change := sizeChange{Run: run, From: from, To: to}
	if !held {
		to = ""
	}
	return setSizeClock(ctx, tx, run, to, at, &change)
}

func setSizeClock(ctx context.Context, tx *sql.Tx, run domain.RunID, size string, at time.Time, change *sizeChange) error {
	if run == "" {
		return errors.New("store: missing session for size usage")
	}
	stamp, err := encodeTime(at)
	if err != nil {
		return err
	}
	var c sizeClock
	err = tx.QueryRowContext(ctx, "SELECT run, size, since, observed FROM usage_size WHERE run=?", run).
		Scan(&c.run, &c.size, &c.since, &c.observed)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil {
		if change == nil && size == c.size {
			return nil
		}
		if change == nil && size != "" || change != nil && c.size != change.From {
			return fmt.Errorf("store: session %s still holds size %s: %w", run, c.size, ErrConflict)
		}
		// A clock correction must not put two sizes in the same interval.
		stamp = max(stamp, c.observed)
		if err = c.advance(ctx, tx, stamp, true); err != nil {
			return err
		}
	}
	if change != nil {
		change.At = decodeTime(stamp)
		if err = appendUsage(ctx, tx, usageRecord{Version: 1, Change: change}); err != nil {
			return err
		}
	}
	if size != "" {
		_, err = tx.ExecContext(ctx, "INSERT INTO usage_size(run,size,since,observed) VALUES(?,?,?,?)", run, size, stamp, stamp)
		return err
	}
	return nil
}

func (c sizeClock) advance(ctx context.Context, tx *sql.Tx, at int64, end bool) error {
	until := decodeTime(max(c.observed, at))
	start := decodeTime(c.since)
	for until.Sub(start) >= time.Hour || end && start.Before(until) {
		next := start.Add(time.Hour)
		if next.After(until) {
			next = until
		}
		period := sizePeriod{c.run, c.size, start, next}
		if err := appendUsage(ctx, tx, usageRecord{Version: 1, Held: &period}); err != nil {
			return err
		}
		start = next
	}
	if end {
		_, err := tx.ExecContext(ctx, "DELETE FROM usage_size WHERE run=?", c.run)
		return err
	}
	_, err := tx.ExecContext(ctx, "UPDATE usage_size SET since=?, observed=? WHERE run=?", start.UnixNano(), until.UnixNano(), c.run)
	return err
}

// RecoverSizeUsage reconciles the complete inventory after recovery. Pass
// nil to stop recording at the last observation when recording is disabled.
func (d *DB) RecoverSizeUsage(ctx context.Context, held map[domain.RunID]string, at time.Time) error {
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		inventory := make(map[domain.RunID]string, len(held))
		maps.Copy(inventory, held)
		return checkpointSizes(ctx, tx, at, inventory)
	})
	if err != nil {
		return fmt.Errorf("store: recover session sizes: %w", err)
	}
	return nil
}

// Only recovery supplies an inventory. Ordinary checkpoints keep all clocks.
func checkpointSizes(ctx context.Context, tx *sql.Tx, at time.Time, inventory map[domain.RunID]string) error {
	stamp, err := encodeTime(at)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, "SELECT run, size, since, observed FROM usage_size ORDER BY run")
	if err != nil {
		return err
	}
	clocks, err := collect(rows, func(row interface{ Scan(...any) error }) (*sizeClock, error) {
		var c sizeClock
		return &c, row.Scan(&c.run, &c.size, &c.since, &c.observed)
	})
	if err != nil {
		return err
	}
	for _, c := range clocks {
		if inventory != nil && inventory[c.run] != c.size {
			err = c.advance(ctx, tx, c.observed, true)
		} else {
			delete(inventory, c.run)
			err = c.advance(ctx, tx, stamp, false)
		}
		if err != nil {
			return err
		}
	}
	for run, size := range inventory {
		if size == "" {
			return errors.New("store: missing size in VM inventory")
		}
		if err = recordSizeHeld(ctx, tx, run, size, at); err != nil {
			return err
		}
	}
	return nil
}
