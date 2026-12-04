package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// SetPublishRefusal records r, replacing the row of its run and repository.
func (d *DB) SetPublishRefusal(ctx context.Context, r domain.PublishRefusal) error {
	at, err := encodeTime(r.UpdatedAt)
	if err != nil {
		return fmt.Errorf("store: set publish refusal: %w", err)
	}
	whole := 0
	if r.Whole {
		whole = 1
	}
	if _, err = d.db.ExecContext(ctx,
		`INSERT INTO run_publish_refusals (run_id, repo_key, workspace_id, branch, refused_tip, head, size, whole, bound, outcome, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (run_id, repo_key) DO UPDATE SET
		   workspace_id = excluded.workspace_id, branch = excluded.branch, refused_tip = excluded.refused_tip,
		   head = excluded.head, size = excluded.size, whole = excluded.whole, bound = excluded.bound,
		   outcome = excluded.outcome, updated_at = excluded.updated_at`,
		r.Run, r.Key, r.Workspace, r.Branch, r.Tip, r.Head, r.Size, whole, r.Bound, r.Outcome, at,
	); err != nil {
		return fmt.Errorf("store: set publish refusal: %w", mapConstraint(err, ErrNotFound))
	}
	return nil
}

// DeletePublishRefusal removes the row of run's repository key, if any.
func (d *DB) DeletePublishRefusal(ctx context.Context, run, key domain.RunID) error {
	if _, err := d.db.ExecContext(ctx, `DELETE FROM run_publish_refusals WHERE run_id = ? AND repo_key = ?`, run, key); err != nil {
		return fmt.Errorf("store: delete publish refusal: %w", err)
	}
	return nil
}

// DeletePublishRefusals removes every row of run, reporting how many there were.
func (d *DB) DeletePublishRefusals(ctx context.Context, run domain.RunID) (int64, error) {
	res, err := d.db.ExecContext(ctx, `DELETE FROM run_publish_refusals WHERE run_id = ?`, run)
	if err != nil {
		return 0, fmt.Errorf("store: delete publish refusals: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("store: delete publish refusals: %w", err)
	}
	return n, nil
}

// ListPublishRefusals lists run's rows, or every run's when run is "", in
// run and repository order.
func (d *DB) ListPublishRefusals(ctx context.Context, run domain.RunID) ([]domain.PublishRefusal, error) {
	const cols = `SELECT run_id, repo_key, workspace_id, branch, refused_tip, head, size, whole, bound, outcome, updated_at FROM run_publish_refusals`
	var (
		rows *sql.Rows
		err  error
	)
	if run == "" {
		rows, err = d.db.QueryContext(ctx, cols+` ORDER BY run_id, repo_key`)
	} else {
		rows, err = d.db.QueryContext(ctx, cols+` WHERE run_id = ? ORDER BY repo_key`, run)
	}
	if err != nil {
		return nil, fmt.Errorf("store: list publish refusals: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var out []domain.PublishRefusal
	for rows.Next() {
		var (
			r     domain.PublishRefusal
			whole int
			at    int64
		)
		if err := rows.Scan(&r.Run, &r.Key, &r.Workspace, &r.Branch, &r.Tip, &r.Head, &r.Size, &whole, &r.Bound, &r.Outcome, &at); err != nil {
			return nil, fmt.Errorf("store: scan publish refusal: %w", err)
		}
		r.Whole, r.UpdatedAt = whole == 1, decodeTime(at)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list publish refusals: %w", err)
	}
	return out, nil
}
