package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// SetPublishRefusal records r, replacing the row of its run and repository.
// A row whose outcome stays the same keeps whether its owner was told;
// otherwise r.Told says whether it is told already.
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
		`INSERT INTO run_publish_refusals (run_id, repo_key, workspace_id, branch, refused_tip, head, size, whole, bound, outcome, error, updated_at, told_at)
		 VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, CASE WHEN ?13 THEN ?12 END)
		 ON CONFLICT (run_id, repo_key) DO UPDATE SET
		   workspace_id = excluded.workspace_id, branch = excluded.branch, refused_tip = excluded.refused_tip,
		   head = excluded.head, size = excluded.size, whole = excluded.whole, bound = excluded.bound,
		   told_at = CASE WHEN outcome = excluded.outcome THEN told_at ELSE excluded.told_at END,
		   outcome = excluded.outcome, error = excluded.error, updated_at = excluded.updated_at`,
		r.Run, r.Key, r.Workspace, r.Branch, r.Tip, r.Head, r.Size, whole, r.Bound, r.Outcome, r.Failure, at, r.Told,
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

// ListPublishRefusals lists run's rows, or every run's when run is "", in
// run and repository order.
func (d *DB) ListPublishRefusals(ctx context.Context, run domain.RunID) ([]domain.PublishRefusal, error) {
	const cols = `SELECT run_id, repo_key, workspace_id, branch, refused_tip, head, size, whole, bound, outcome, error, updated_at, told_at IS NOT NULL FROM run_publish_refusals`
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
		if err := rows.Scan(&r.Run, &r.Key, &r.Workspace, &r.Branch, &r.Tip, &r.Head, &r.Size, &whole, &r.Bound, &r.Outcome, &r.Failure, &at, &r.Told); err != nil {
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
