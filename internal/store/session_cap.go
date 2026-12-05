package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// SessionCapStore persists max_live_sessions_per_member, the most live
// sessions and subsessions one member may own.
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
}

// LiveSessionLimitError refuses a session that would take its member past
// max_live_sessions_per_member.
type LiveSessionLimitError struct {
	Member      string
	Live, Limit int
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
		(SELECT COUNT(*) AS n FROM visible_runs WHERE status NOT IN (`+terminalStatuses+`) GROUP BY member_id)`).Scan(&most); err != nil {
		return 0, fmt.Errorf("store: count live sessions per member: %w", err)
	}
	return most, nil
}

func (d *DB) CheckLiveSessionLimit(ctx context.Context, member domain.MemberID) error {
	return liveSessionLimit(ctx, d.db, member)
}

// liveSessionLimit is CheckLiveSessionLimit on q. Under the write lock
// every transaction takes (_txlock=immediate), the count cannot change
// before the caller's insert commits.
func liveSessionLimit(ctx context.Context, q queryRower, member domain.MemberID) error {
	limit, err := maxLiveSessions(ctx, q)
	if err != nil || limit == 0 {
		return err
	}
	var live int
	var name string
	if err := q.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM visible_runs WHERE member_id = ?1 AND status NOT IN (`+terminalStatuses+`)),
		COALESCE((SELECT display_name FROM members WHERE id = ?1), '')`, member).Scan(&live, &name); err != nil {
		return fmt.Errorf("count the live sessions of %s: %w", member, err)
	}
	if live < limit {
		return nil
	}
	return &LiveSessionLimitError{Member: cmp.Or(name, string(member)), Live: live, Limit: limit}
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
