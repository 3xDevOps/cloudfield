package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// SetPublishRefusal records r, replacing the row of its run and repository.
// A row whose outcome stays the same keeps whether its owner was told.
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
		`INSERT INTO run_publish_refusals (run_id, repo_key, workspace_id, branch, refused_tip, head, size, whole, bound, outcome, error, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (run_id, repo_key) DO UPDATE SET
		   workspace_id = excluded.workspace_id, branch = excluded.branch, refused_tip = excluded.refused_tip,
		   head = excluded.head, size = excluded.size, whole = excluded.whole, bound = excluded.bound,
		   told_at = CASE WHEN outcome = excluded.outcome THEN told_at END,
		   outcome = excluded.outcome, error = excluded.error, updated_at = excluded.updated_at`,
		r.Run, r.Key, r.Workspace, r.Branch, r.Tip, r.Head, r.Size, whole, r.Bound, r.Outcome, r.Failure, at,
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

// KeptUnder is the session a person settles the kept checkout of run, an
// ended session, under: its parent, for an attached subsession whose parent
// is not deleted, else run. While that session is open its agent settles
// it, and the person is not asked.
func KeptUnder(ctx context.Context, st interface {
	GetRun(ctx context.Context, id domain.RunID) (*domain.Run, error)
}, run *domain.Run) (*domain.Run, error) {
	if !run.OutcomeHeld() {
		return run, nil
	}
	parent, err := st.GetRun(ctx, run.ParentRunID)
	if errors.Is(err, ErrNotFound) {
		return run, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: read the parent of session %s: %w", run.ID, err)
	}
	return parent, nil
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
