package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// CloseDependents is what closing one run would affect beyond the run
// itself.
type CloseDependents struct {
	// Messages counts the mail from other runs that asks it something and
	// it has not acknowledged, and any mail since the recent cutoff from
	// runs other than its parent and subsessions. Mail an inbox read
	// returned before the success now awaiting review is not counted, but
	// for a question it never answered: only a further read acknowledges
	// it, and the agent makes none once it is done.
	// While its success stands,
	// it leaves out the quiet mail of attached subsessions that ended: that
	// mail is held from waking it (RunMessage.Quiet).
	Messages int
	// Senders lists the runs that sent that mail.
	Senders []domain.RunID
	// Awaiting lists the live runs with a pending wait on it finishing.
	Awaiting []domain.RunID
	// Children lists the attached subsessions that close with it, theirs
	// included: those not final and not already accepted.
	Children []domain.RunID
	// Live lists those of Children still queued, starting or running.
	Live []domain.RunID
	// Kept lists the attached subsessions that stay open when it closes:
	// they reported success and their work is not proven saved.
	Kept []domain.RunID
	// Beside lists such ones that end with it all the same: they run in its
	// VM.
	Beside []domain.RunID
}

// CloseCheckStore reads what a close would affect.
type CloseCheckStore interface {
	CloseDependents(ctx context.Context, run domain.RunID, recent time.Time, successStands bool) (CloseDependents, error)
	// RunWaiters lists the live runs with a pending wait on run finishing.
	RunWaiters(ctx context.Context, run domain.RunID) ([]domain.RunID, error)
	// RunLastChange is when run's status, reason or activity last changed,
	// or when it was created if they never did.
	RunLastChange(ctx context.Context, run domain.RunID) (time.Time, error)
}

func (d *DB) CloseDependents(ctx context.Context, run domain.RunID, recent time.Time, successStands bool) (CloseDependents, error) {
	var out CloseDependents
	since, err := encodeTime(recent)
	if err != nil {
		return out, fmt.Errorf("store: close dependents: %w", err)
	}
	// The success is as old as the agent's report of it. The run's own times
	// are later: its status changes when the turn ends, in which the agent
	// can read more mail, and its review when the owner puts it off.
	rows, err := d.db.QueryContext(ctx, `SELECT from_run, COUNT(*) FROM run_messages m
		WHERE to_run = ?1 AND from_run <> ?1 AND ((acked_at IS NULL AND retired_at IS NULL AND kind <> 'reply'
				AND NOT (?3 AND quiet = 1 AND from_run IN (SELECT rc.run_id FROM run_children rc
					WHERE rc.parent_run_id = ?1 AND rc.detached = 0 AND NOT (`+openChild+`)))
				AND NOT (COALESCE(delivered_at < (SELECT cr.created_at FROM coord_reports cr JOIN visible_runs r ON r.id = cr.run_id
						WHERE cr.run_id = ?1 AND cr.outcome = 'success' AND cr.state = 'finalized' AND cr.superseded_at IS NULL
							AND r.review IN ('ready', 'later')), 0)
					AND (kind <> 'question' OR EXISTS (SELECT 1 FROM run_messages a
						WHERE a.correlation_id = m.id AND a.correlation_id <> '' AND a.from_run = ?1 AND a.kind = 'reply'))))
			OR (created_at > ?2 AND from_run NOT IN (SELECT parent_run_id FROM run_children WHERE run_id = ?1
				UNION SELECT run_id FROM run_children WHERE parent_run_id = ?1)))
		GROUP BY from_run ORDER BY MIN(created_at), from_run`, run, since, successStands)
	if err != nil {
		return out, fmt.Errorf("store: close dependents: messages: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	for rows.Next() {
		var (
			from domain.RunID
			n    int
		)
		if err = rows.Scan(&from, &n); err != nil {
			return out, fmt.Errorf("store: close dependents: messages: %w", err)
		}
		out.Senders, out.Messages = append(out.Senders, from), out.Messages+n
	}
	if err = rows.Err(); err != nil {
		return out, fmt.Errorf("store: close dependents: messages: %w", err)
	}
	if out.Awaiting, err = d.RunWaiters(ctx, run); err != nil {
		return out, err
	}
	if out.Children, err = d.runIDs(ctx, closingChildren+`SELECT run_id FROM tree WHERE run_id <> ?1 ORDER BY created_at, run_id`, run); err != nil {
		return out, fmt.Errorf("store: close dependents: subsessions: %w", err)
	}
	if out.Live, err = d.runIDs(ctx, closingChildren+`SELECT t.run_id FROM tree t JOIN run_children rc ON rc.run_id = t.run_id
		LEFT JOIN visible_runs r ON r.id = t.run_id
		WHERE t.run_id <> ?1 AND (rc.state IN ('queued', 'launching') OR r.status NOT IN (`+terminalStatuses+`))
		ORDER BY t.created_at, t.run_id`, run); err != nil {
		return out, fmt.Errorf("store: close dependents: live subsessions: %w", err)
	}
	if out.Kept, err = d.runIDs(ctx, `SELECT cr_ret.run_id FROM child_returns cr_ret JOIN run_children p ON p.run_id = cr_ret.run_id
		WHERE p.parent_run_id = ?1 AND `+outlivesParent+` ORDER BY p.created_at, p.run_id`, run); err != nil {
		return out, fmt.Errorf("store: close dependents: kept subsessions: %w", err)
	}
	if out.Beside, err = d.runIDs(ctx, `SELECT cr_ret.run_id FROM child_returns cr_ret JOIN run_children p ON p.run_id = cr_ret.run_id
		WHERE p.parent_run_id = ?1 AND `+openReturn+` AND `+besideHost+` ORDER BY p.created_at, p.run_id`, run); err != nil {
		return out, fmt.Errorf("store: close dependents: subsessions in its VM: %w", err)
	}
	return out, nil
}

// closingChildren is the tree of attached subsessions under run ?1 that
// close with it, and ?1 itself.
const closingChildren = `WITH RECURSIVE tree(run_id, created_at) AS (
		SELECT ?1, 0
		UNION
		SELECT rc.run_id, rc.created_at FROM run_children rc JOIN tree t ON rc.parent_run_id = t.run_id LEFT JOIN visible_runs r ON r.id = rc.run_id
		WHERE rc.detached = 0 AND NOT EXISTS (SELECT 1 FROM child_returns cr_ret WHERE cr_ret.run_id = rc.run_id AND ` + outlivesParent + `)
			AND (rc.state IN ('queued', 'launching')
			OR (rc.state = 'started' AND r.status NOT IN ('merged', 'abandoned', 'failed', 'interrupted') AND NOT (r.status = 'completed' AND r.review = 'accepted'))))
	`

func (d *DB) RunWaiters(ctx context.Context, run domain.RunID) ([]domain.RunID, error) {
	// wait_target_run <> '' lets SQLite use the partial index on it.
	ids, err := d.runIDs(ctx, `SELECT DISTINCT w.owner_run_id FROM watches w JOIN visible_runs r ON r.id = w.owner_run_id
		WHERE w.wait_target_run = ?1 AND w.wait_target_run <> '' AND w.wait_state = 'pending' AND w.owner_run_id <> ?1 AND r.status NOT IN (`+terminalStatuses+`)
		ORDER BY w.owner_run_id`, run)
	if err != nil {
		return nil, fmt.Errorf("store: session waiters: %w", err)
	}
	return ids, nil
}

func (d *DB) RunLastChange(ctx context.Context, run domain.RunID) (time.Time, error) {
	var at int64
	err := d.db.QueryRowContext(ctx, `SELECT COALESCE((SELECT MAX(at) FROM run_state_transitions WHERE run_id = ?1), created_at)
		FROM visible_runs WHERE id = ?1`, run).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, ErrNotFound
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("store: session last change: %w", err)
	}
	return decodeTime(at), nil
}

func (d *DB) runIDs(ctx context.Context, query string, args ...any) ([]domain.RunID, error) {
	rows, err := d.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var out []domain.RunID
	for rows.Next() {
		var id domain.RunID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
