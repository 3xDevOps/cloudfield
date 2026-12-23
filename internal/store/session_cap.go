package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// SessionCapStore persists max_live_sessions_per_member, the most live
// sessions and subsessions one member may own. A live session is one that is
// open and holds a sandbox or is starting one.
type SessionCapStore interface {
	// MaxLiveSessionsPerMember returns the limit, 0 when there is none.
	MaxLiveSessionsPerMember(ctx context.Context) (int, error)
	// SetMaxLiveSessionsPerMember sets the limit. by, unless empty, must
	// still be an approved super admin (ErrConflict).
	SetMaxLiveSessionsPerMember(ctx context.Context, by domain.MemberID, limit int) error
	// MostLiveSessionsOfAMember returns how many live sessions the member
	// with the most owns now.
	MostLiveSessionsOfAMember(ctx context.Context) (int, error)
	// CheckLiveSessionLimit returns a *LiveSessionLimitError when member
	// owns as many live sessions as the limit, or more. Creating a run
	// checks again in the transaction that inserts it.
	CheckLiveSessionLimit(ctx context.Context, member domain.MemberID) error
	// SetRunSandboxReleased records that run's sandbox was found gone at
	// at; an open run then stops counting toward the limit.
	SetRunSandboxReleased(ctx context.Context, id domain.RunID, at time.Time) error
	// ClaimRunSandbox lets run.ID count toward the limit again before a
	// sandbox is started for it, in one transaction: when the stored row
	// is ended or its sandbox released, it applies the limit
	// (*LiveSessionLimitError) and clears the released time and, when
	// run.HomeMemberID is set, writes it. A stored row that is ended is
	// also written from run as UpdateRun does, with its mode and whether it
	// runs over ACP, and unarchived. A row that already counts is left
	// alone. Reopening a subsession writes its tie to its parent in the same
	// transaction: the parent is told of its next end, and run.Detached
	// detaches it from a parent that has ended.
	ClaimRunSandbox(ctx context.Context, run *domain.Run) error
	// ClaimReturnedSandbox is ClaimRunSandbox for a returned subsession its
	// parent's message opens again: ErrConflict once that was given up.
	ClaimReturnedSandbox(ctx context.Context, run *domain.Run) error
}

// LiveSessionLimitError refuses a session that would take its member past
// max_live_sessions_per_member. Holding is the member's live sessions,
// least recently used first; freeing the sandbox of one makes room.
type LiveSessionLimitError struct {
	Member      string
	Live, Limit int
	Holding     []LiveSession
}

// LiveSession is a session that counts toward the live session limit.
// Title is the agent's title, or the task while it has none.
type LiveSession struct {
	ID    domain.RunID
	Title string
}

func (e *LiveSessionLimitError) Error() string {
	sessions := "sessions"
	if e.Live == 1 {
		sessions = "session"
	}
	if e.Live > e.Limit {
		return fmt.Sprintf("%s has %d live %s, more than the limit of %d; close %d or ask a super admin", e.Member, e.Live, sessions, e.Limit, e.Live-e.Limit+1)
	}
	return fmt.Sprintf("%s has %d live %s, the limit; close one or ask a super admin", e.Member, e.Live, sessions)
}

func (d *DB) MaxLiveSessionsPerMember(ctx context.Context) (int, error) {
	limit, err := maxLiveSessions(ctx, d.db)
	if err != nil {
		return 0, fmt.Errorf("store: %w", err)
	}
	return limit, nil
}

func maxLiveSessions(ctx context.Context, q queryRower) (int, error) {
	var limit int
	err := q.QueryRowContext(ctx, `SELECT max_live_sessions_per_member FROM server_run_limits WHERE id = 1`).Scan(&limit)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("read the live session limit: %w", err)
	}
	return limit, nil
}

func (d *DB) SetMaxLiveSessionsPerMember(ctx context.Context, by domain.MemberID, limit int) error {
	if limit < 0 {
		return fmt.Errorf("store: the live session limit must be 0 or more, not %d", limit)
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin set the live session limit: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err = requireSuperAdmin(ctx, tx, by); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO server_run_limits (id, max_live_sessions_per_member) VALUES (1, ?)
		ON CONFLICT(id) DO UPDATE SET max_live_sessions_per_member = excluded.max_live_sessions_per_member`, limit); err != nil {
		return fmt.Errorf("store: set the live session limit: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: commit the live session limit: %w", err)
	}
	return nil
}

func (d *DB) MostLiveSessionsOfAMember(ctx context.Context) (int, error) {
	var most int
	if err := d.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(n), 0) FROM
		(SELECT COUNT(*) AS n FROM visible_runs WHERE `+holdsSandbox+` GROUP BY member_id)`).Scan(&most); err != nil {
		return 0, fmt.Errorf("store: count live sessions per member: %w", err)
	}
	return most, nil
}

func (d *DB) CheckLiveSessionLimit(ctx context.Context, member domain.MemberID) error {
	return liveSessionLimit(ctx, d.db, member)
}

// holdsSandbox selects the runs rows the limit counts.
const holdsSandbox = `status NOT IN (` + terminalStatuses + `) AND sandbox_released_at IS NULL`

// liveSessionLimit is CheckLiveSessionLimit on q. Under the write lock
// every transaction takes (_txlock=immediate), the count cannot change
// before the caller's insert commits.
func liveSessionLimit(ctx context.Context, q querier, member domain.MemberID) error {
	limit, err := maxLiveSessions(ctx, q)
	if err != nil || limit == 0 {
		return err
	}
	rows, err := q.QueryContext(ctx, `SELECT id, COALESCE(NULLIF(title, ''), task) FROM visible_runs
		WHERE member_id = ? AND `+holdsSandbox+` ORDER BY COALESCE(last_used_at, created_at), id`, member)
	if err != nil {
		return fmt.Errorf("list the live sessions of %s: %w", member, err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var holding []LiveSession
	for rows.Next() {
		var s LiveSession
		if err = rows.Scan(&s.ID, &s.Title); err != nil {
			return fmt.Errorf("list the live sessions of %s: %w", member, err)
		}
		holding = append(holding, s)
	}
	if err = rows.Err(); err != nil {
		return fmt.Errorf("list the live sessions of %s: %w", member, err)
	}
	if len(holding) < limit {
		return nil
	}
	var name string
	if err = q.QueryRowContext(ctx, `SELECT COALESCE((SELECT display_name FROM members WHERE id = ?), '')`, member).Scan(&name); err != nil {
		return fmt.Errorf("read the name of %s: %w", member, err)
	}
	return &LiveSessionLimitError{Member: cmp.Or(name, string(member)), Live: len(holding), Limit: limit, Holding: holding}
}

// reopenWithinLimit applies the limit to an update that makes run, now
// ended, live again: the relaunch of a session that kept its sandbox.
func reopenWithinLimit(ctx context.Context, tx *sql.Tx, run domain.RunID) error {
	var status domain.RunStatus
	var member domain.MemberID
	err := tx.QueryRowContext(ctx, `SELECT status, member_id FROM visible_runs WHERE id = ?`, run).Scan(&status, &member)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !status.Terminal() {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the status of %s: %w", run, err)
	}
	return liveSessionLimit(ctx, tx, member)
}

func (d *DB) SetRunSandboxReleased(ctx context.Context, id domain.RunID, at time.Time) error {
	released, err := encodeTime(at)
	if err != nil {
		return fmt.Errorf("store: set session sandbox released: %w", err)
	}
	err = notFoundOnZeroRows(d.db.ExecContext(ctx, `UPDATE runs SET sandbox_released_at = ? WHERE id = ?`, released, id))
	if err != nil && !errors.Is(err, ErrNotFound) {
		err = fmt.Errorf("store: set session sandbox released: %w", err)
	}
	return err
}

func (d *DB) ClaimRunSandbox(ctx context.Context, r *domain.Run) error {
	return d.claimRunSandbox(ctx, r, false)
}

func (d *DB) ClaimReturnedSandbox(ctx context.Context, r *domain.Run) error {
	return d.claimRunSandbox(ctx, r, true)
}

// openReturned moves the return of run, whose sandbox is claimed, on to
// opening. With forParent it is ErrConflict unless the parent's message
// still asks for it.
func openReturned(ctx context.Context, tx *sql.Tx, run domain.RunID, forParent bool) error {
	at, err := encodeTime(time.Now().UTC())
	if err != nil {
		return err
	}
	from := `'returned', 'resuming', 'unopened', 'opening'`
	if forParent {
		from = `'resuming'`
	}
	res, err := tx.ExecContext(ctx, `UPDATE child_returns SET state = 'opening', reason = '', updated_at = ? WHERE run_id = ? AND state IN (`+from+`)`, at, run)
	if err != nil || !forParent {
		return err
	}
	if n, countErr := res.RowsAffected(); countErr != nil || n != 1 {
		return errors.Join(countErr, ErrConflict)
	}
	return nil
}

func (d *DB) claimRunSandbox(ctx context.Context, r *domain.Run, forParent bool) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: claim a sandbox for %s: begin: %w", r.ID, err)
	}
	defer func() { _ = tx.Rollback() }()
	var (
		status   domain.RunStatus
		member   domain.MemberID
		released *int64
	)
	err = tx.QueryRowContext(ctx, `SELECT status, member_id, sandbox_released_at FROM visible_runs WHERE id = ?`, r.ID).Scan(&status, &member, &released)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("store: claim a sandbox for %s: %w", r.ID, err)
	}
	if !status.Terminal() && released == nil {
		return nil
	}
	if err = liveSessionLimit(ctx, tx, member); err != nil {
		return fmt.Errorf("store: claim a sandbox for %s: %w", r.ID, err)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE runs SET sandbox_released_at = NULL,
		home_member_id = COALESCE(NULLIF(?, ''), home_member_id),
		acp = CASE WHEN ? THEN ? ELSE acp END,
		archived_at = CASE WHEN ? THEN NULL ELSE archived_at END WHERE id = ?`,
		r.HomeMemberID, status.Terminal(), r.ACP, status.Terminal(), r.ID); err != nil {
		return fmt.Errorf("store: claim a sandbox for %s: %w", r.ID, err)
	}
	if status.Terminal() {
		if err = updateRun(ctx, tx, r); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE run_children SET end_notified = 0,
			detached = CASE WHEN ? AND NOT EXISTS (SELECT 1 FROM visible_runs parent
				WHERE parent.id = run_children.parent_run_id AND parent.status NOT IN (`+terminalStatuses+`)) THEN 1 ELSE detached END
			WHERE run_id = ?`, r.Detached, r.ID); err != nil {
			return fmt.Errorf("store: claim a sandbox for %s: tie to the parent: %w", r.ID, err)
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM child_returns WHERE run_id = ? AND state IN ('pending', 'kept')`, r.ID); err != nil {
			return fmt.Errorf("store: claim a sandbox for %s: %w", r.ID, err)
		}
	}
	if err = openReturned(ctx, tx, r.ID, forParent); err != nil {
		return fmt.Errorf("store: claim a sandbox for %s: %w", r.ID, err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: claim a sandbox for %s: commit: %w", r.ID, err)
	}
	r.SandboxReleasedAt = nil
	if status.Terminal() {
		r.ArchivedAt = nil
	}
	return nil
}
