package store

import (
	"context"
	"database/sql"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// LeaveMachine makes run, given to the joined machine from, a session of
// this server, in one transaction. ErrConflict is a session given to
// another machine, and one whose machine was neither removed nor declared
// lost: a machine that does not answer may still run it. Its generation
// stays, so a VM the machine kept is never taken for a later one.
func (d *DB) LeaveMachine(ctx context.Context, run domain.RunID, from domain.HostID, now time.Time) error {
	return d.workerWrite(ctx, run, now, func(tx *sql.Tx, _ int64) (bool, error) {
		left, err := changed(tx.ExecContext(ctx,
			`DELETE FROM run_machines WHERE run_id = ?1 AND machine = ?2
			 AND EXISTS (SELECT 1 FROM hosts h WHERE h.id = ?2 AND (h.removed_at IS NOT NULL OR h.lost_at IS NOT NULL))`, run, from))
		if err != nil || !left {
			return false, err
		}
		for _, q := range []string{
			`UPDATE runs SET machine = '' WHERE id = ?`,
			`DELETE FROM worker_returns WHERE run_id = ?`,
			`DELETE FROM worker_placements WHERE run_id = ?`,
		} {
			if _, err = tx.ExecContext(ctx, q, run); err != nil {
				return false, err
			}
		}
		return true, nil
	})
}
