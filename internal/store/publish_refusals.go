package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// SetPublishRefusal records r, replacing the row of its run and repository.
// A row whose outcome stays the same keeps whether its owner and its parent
// session were told.
func (d *DB) SetPublishRefusal(ctx context.Context, r domain.PublishRefusal) error {
	return d.SetPublishRefusals(ctx, []domain.PublishRefusal{r})
}

// SetPublishRefusals is SetPublishRefusal for each of rows, all of them or
// none: no reader finds some without the others.
func (d *DB) SetPublishRefusals(ctx context.Context, rows []domain.PublishRefusal) error {
	return d.inTx(ctx, func(tx *sql.Tx) error {
		for _, r := range rows {
			at, err := encodeTime(r.UpdatedAt)
			if err != nil {
				return fmt.Errorf("store: set publish refusal: %w", err)
			}
			whole := 0
			if r.Whole {
				whole = 1
			}
			if _, err = tx.ExecContext(ctx,
				`INSERT INTO run_publish_refusals (run_id, repo_key, workspace_id, branch, refused_tip, head, size, whole, bound, outcome, error, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (run_id, repo_key) DO UPDATE SET
		   workspace_id = excluded.workspace_id, branch = excluded.branch, refused_tip = excluded.refused_tip,
		   head = excluded.head, size = excluded.size, whole = excluded.whole, bound = excluded.bound,
		   told_at = CASE WHEN outcome = excluded.outcome THEN told_at END,
		   parent_told_at = CASE WHEN outcome = excluded.outcome THEN parent_told_at END,
		   outcome = excluded.outcome, error = excluded.error, updated_at = excluded.updated_at`,
				r.Run, r.Key, r.Workspace, r.Branch, r.Tip, r.Head, r.Size, whole, r.Bound, r.Outcome, r.Failure, at,
			); err != nil {
				return fmt.Errorf("store: set publish refusal: %w", mapConstraint(err, ErrNotFound))
			}
		}
		return nil
	})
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
// is neither deleted nor ended and archived, else run. While that session is open its agent settles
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
	if parent.Status.Terminal() && parent.ArchivedAt != nil {
		return run, nil
	}
	return parent, nil
}

// ListPublishRefusals lists run's rows, or every run's when run is "", in
// run and repository order.
func (d *DB) ListPublishRefusals(ctx context.Context, run domain.RunID) ([]domain.PublishRefusal, error) {
	if run == "" {
		return d.publishRefusals(ctx, ` ORDER BY p.run_id, p.repo_key`)
	}
	return d.publishRefusals(ctx, ` WHERE p.run_id = ? ORDER BY p.repo_key`, run)
}

// KeptSubsessions lists the checkout-kept rows of the attached, ended and
// unarchived subsessions of parent, which may be deleted, the oldest
// subsession first.
func (d *DB) KeptSubsessions(ctx context.Context, parent domain.RunID) ([]domain.PublishRefusal, error) {
	return d.publishRefusals(ctx, ` JOIN run_children rc ON rc.run_id = p.run_id JOIN visible_runs r ON r.id = p.run_id
		WHERE rc.parent_run_id = ? AND rc.detached = 0 AND p.outcome = ? AND r.status IN (`+terminalStatuses+`)
			AND r.archived_at IS NULL AND r.worktree <> ''
		ORDER BY rc.created_at, rc.run_id, p.repo_key`, parent, domain.PublishCheckoutKept)
}

// KeptUntoldParents lists the checkout-kept rows of attached, ended
// subsessions whose parent is open and was not told of them, the oldest
// subsession first.
func (d *DB) KeptUntoldParents(ctx context.Context) ([]domain.PublishRefusal, error) {
	return d.publishRefusals(ctx, ` JOIN run_children rc ON rc.run_id = p.run_id JOIN visible_runs r ON r.id = p.run_id
		JOIN visible_runs parent ON parent.id = rc.parent_run_id
		WHERE rc.detached = 0 AND p.outcome = ? AND p.parent_told_at IS NULL AND r.status IN (`+terminalStatuses+`)
			AND r.worktree <> '' AND parent.status NOT IN (`+terminalStatuses+`)
		ORDER BY rc.created_at, rc.run_id, p.repo_key`, domain.PublishCheckoutKept)
}

func (d *DB) publishRefusals(ctx context.Context, from string, args ...any) ([]domain.PublishRefusal, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT p.run_id, p.repo_key, p.workspace_id, p.branch, p.refused_tip, p.head, p.size, p.whole, p.bound,
		p.outcome, p.error, p.updated_at, p.told_at IS NOT NULL FROM run_publish_refusals p`+from, args...)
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
