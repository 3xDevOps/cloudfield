package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// ClaimSpareRun turns spare run r.ID into the queued run a launch with r's
// fields would have created now, and unhides it. What the spare already
// made stays: its owner, account, home, agent, mode, permission, limits,
// base branch, worktree, profile snapshot and title. Its base commit
// becomes r.BaseCommit, the one the claim brought its checkout to, and its
// branch r.Branch, the one the claim made for the launch, named by
// r.BranchSource. Its state history starts at the claim, and its agent
// session is forgotten until the launch's task has reached it, so a restart
// in between still owes the session its first prompt. A spare that has
// ended is not found.
func (d *DB) ClaimSpareRun(ctx context.Context, r *domain.Run) error {
	if err := validateRun(r, "claim spare"); err != nil {
		return err
	}
	ts := time.Now().UTC()
	now, err := encodeTime(ts)
	if err != nil {
		return fmt.Errorf("store: claim spare session: %w", err)
	}
	baseCheckedAt, err := encodeOptionalTime(r.BaseCheckedAt)
	if err != nil {
		return fmt.Errorf("store: claim spare session: %w", err)
	}
	fallbackOrder, err := jsonText(r.Fallback.Order, "[]")
	if err != nil {
		return fmt.Errorf("store: claim spare session: fallback order: %w", err)
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: claim spare session: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err = liveSessionLimit(ctx, tx, r.MemberID); err != nil {
		return fmt.Errorf("store: claim spare session: %w", err)
	}
	live, liveArgs := liveStatusArgs()
	err = notFoundOnZeroRows(tx.ExecContext(ctx,
		`UPDATE runs SET task = ?, model = ?, refused_model = '', model_error = '', effort = ?,
		     fallback_disabled = ?, fallback_order = ?, harness_session_id = '',
		     base_commit = ?, base_branch = ?, base_source = ?, base_checked_at = ?, via = ?, status = ?, reason = '', activity = '', status_seq = 1, status_changed_seq = 0,
		     created_at = ?, status_changed_at = ?, started_at = NULL, finished_at = NULL,
		     outcome_unseen = 0, finish_unopened = 0, review = '', review_changed_at = NULL, branch = ?, branch_source = ?, spare = 0
		 WHERE id = ? AND spare = 1 AND status IN (`+live+`)`,
		append([]any{r.Task, r.Model, r.Effort, r.Fallback.Disabled, fallbackOrder, r.BaseCommit, r.BaseBranch, r.BaseSource, baseCheckedAt, r.Via,
			domain.RunQueued, now, now, r.Branch, r.BranchSource, r.ID}, liveArgs...)...))
	if err != nil {
		if !errors.Is(err, ErrNotFound) {
			err = fmt.Errorf("store: claim spare session: %w", mapConstraint(err, ErrNotFound))
		}
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM run_state_transitions WHERE run_id = ?`, r.ID); err != nil {
		return fmt.Errorf("store: claim spare session: %w", err)
	}
	if err = carryParentAdoption(ctx, tx, r.ID); err != nil {
		return fmt.Errorf("store: claim spare session: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: claim spare session: commit: %w", err)
	}
	r.Status, r.CreatedAt, r.StatusChangedAt, r.HarnessSessionID, r.Spare = domain.RunQueued, ts, &ts, "", false
	return nil
}

// ListSpareRuns returns every spare run, whatever its status.
func (d *DB) ListSpareRuns(ctx context.Context) ([]*domain.Run, error) {
	return d.listRuns(ctx, "list spare sessions",
		runSnapshotQuery("runs", `runs.spare = 1`)+` ORDER BY runs.created_at, runs.rowid`)
}
