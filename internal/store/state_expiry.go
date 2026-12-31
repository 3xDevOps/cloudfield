package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// cleanupEligible selects from visible_runs r the finished sessions that
// nothing protects, holds or still needs.
const cleanupEligible = `status IN (` + terminalStatuses + `)
 AND protected=0 AND held_for_owner_at IS NULL AND adoption_needed=0
 AND NOT EXISTS (SELECT 1 FROM run_children rc LEFT JOIN visible_runs child ON child.id=rc.run_id
     WHERE rc.parent_run_id=r.id AND rc.detached=0 AND (rc.state IN ('queued','launching')
       OR (rc.state='started' AND child.status NOT IN (` + terminalStatuses + `))))
 AND NOT EXISTS (SELECT 1 FROM run_holds WHERE run_id=r.id)
 AND NOT EXISTS (SELECT 1 FROM run_publish_refusals WHERE run_id=r.id)
 AND NOT EXISTS (SELECT 1 FROM state_points WHERE run_id=r.id AND kept=1)
 AND NOT EXISTS (SELECT 1 FROM parked_checkouts WHERE run_id=r.id)`

// UnusedRun is a finished session whose stored agent state may expire.
type UnusedRun struct {
	ID          domain.RunID
	WorkspaceID domain.WorkspaceID
	Harness     string
	// Points says the session has recovery points.
	Points bool
}

// expirable selects a finished session on this server that nothing holds,
// last used and ended before its one argument. A session still moving here
// from another machine goes on from its points.
const expirable = cleanupEligible + ` AND machine=''
 AND NOT EXISTS (SELECT 1 FROM run_transfers WHERE run_id=r.id AND stage<>'done')
 AND MAX(COALESCE(last_used_at,created_at), COALESCE(finished_at,status_changed_at,0)) < ?`

// UnusedRuns lists the sessions whose agent state may expire, whether or
// not any is left. ExpireRunState checks each again.
func (d *DB) UnusedRuns(ctx context.Context, before time.Time) ([]UnusedRun, error) {
	at, err := encodeTime(before)
	if err != nil {
		return nil, fmt.Errorf("store: list unused sessions: %w", err)
	}
	rows, err := d.db.QueryContext(ctx, `SELECT id, workspace_id, harness, EXISTS (SELECT 1 FROM state_points WHERE run_id=r.id)
 FROM visible_runs r WHERE `+expirable+` ORDER BY COALESCE(last_used_at,created_at), id`, at)
	if err != nil {
		return nil, fmt.Errorf("store: list unused sessions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var runs []UnusedRun
	for rows.Next() {
		var r UnusedRun
		if err = rows.Scan(&r.ID, &r.WorkspaceID, &r.Harness, &r.Points); err != nil {
			return nil, fmt.Errorf("store: list unused sessions: %w", err)
		}
		runs = append(runs, r)
	}
	return runs, rows.Err()
}

// ExpireRunState drops run's recovery points, and with forget the
// conversation it records, which it returns. expired is false, and nothing
// changes, for a session that may not expire any more.
func (d *DB) ExpireRunState(ctx context.Context, run domain.RunID, before time.Time, forget bool) (conversation string, expired bool, err error) {
	at, err := encodeTime(before)
	if err == nil {
		err = d.inTx(ctx, func(tx *sql.Tx) error {
			if scanErr := tx.QueryRowContext(ctx, `SELECT harness_session_id FROM visible_runs r WHERE id=? AND `+expirable, run, at).Scan(&conversation); scanErr != nil {
				return scanErr
			}
			if _, delErr := tx.ExecContext(ctx, `DELETE FROM state_points WHERE run_id=?`, run); delErr != nil || !forget {
				return delErr
			}
			_, clearErr := tx.ExecContext(ctx, `UPDATE runs SET harness_session_id='' WHERE id=?`, run)
			return clearErr
		})
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("store: expire the agent state of session %s: %w", run, err)
	}
	return conversation, true, nil
}
