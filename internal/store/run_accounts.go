package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// RunAccountSegment is the stretch of a run spent on one account. Segment 0
// is the account the run launched on; each later one is a move to another.
type RunAccountSegment struct {
	Seq             int
	AccountMemberID domain.MemberID
	AccountLogin    domain.LoginID
	Reason          string
	StartedAt       time.Time
}

// Account is the login the segment spent.
func (s *RunAccountSegment) Account() domain.Account {
	return domain.Account{Member: s.AccountMemberID, Login: s.AccountLogin}
}

// RunAccountLaunchReason is segment 0's reason.
const RunAccountLaunchReason = "launch"

// RunAccountManualReason is the reason of a segment the session owner
// switched to.
const RunAccountManualReason = "subscription switched"

// SetRunAccount switches to one of the owner's logins and returns the
// current segment. On the first switch it also records the launch login.
// Earlier segments, including ones with historical owners, never change.
func (d *DB) SetRunAccount(ctx context.Context, id domain.RunID, account domain.Account, perUse bool, reason string, at time.Time) (int, error) {
	startedAt, err := encodeTime(at)
	if err != nil {
		return 0, fmt.Errorf("store: set session account: %w", err)
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("store: set session account: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var (
		current, owner domain.MemberID
		currentLogin   domain.LoginID
		launched       int64
		last           int
	)
	err = tx.QueryRowContext(ctx,
		`SELECT account_member_id, account_login, member_id, COALESCE(started_at, created_at)
		 FROM visible_runs WHERE id = ?`, id).Scan(&current, &currentLogin, &owner, &launched)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("store: set session account: %w", err)
	}
	if account.Member != owner {
		return 0, ErrNotFound
	}
	if current == "" {
		current = owner
	}
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(seq), -1) FROM run_account_segments WHERE run_id = ?`, id).Scan(&last); err != nil {
		return 0, fmt.Errorf("store: set session account: %w", err)
	}
	if (domain.Account{Member: current, Login: currentLogin}) == account {
		return max(last, 0), nil
	}
	insert := `INSERT INTO run_account_segments (run_id, seq, account_member_id, account_login, reason, started_at) VALUES (?, ?, ?, ?, ?, ?)`
	if last < 0 {
		if _, err := tx.ExecContext(ctx, insert, id, 0, current, currentLogin, RunAccountLaunchReason, launched); err != nil {
			return 0, fmt.Errorf("store: set session account: %w", err)
		}
		last = 0
	}
	if _, err := tx.ExecContext(ctx, insert, id, last+1, account.Member, account.Login, reason, startedAt); err != nil {
		return 0, fmt.Errorf("store: set session account: %w", mapConstraint(err, ErrNotFound))
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE runs SET account_member_id = ?, account_login = ?, account_login_per_use = ?, requested_account_member_id = NULL WHERE id = ?`,
		account.Member, account.Login, perUse, id); err != nil {
		return 0, fmt.Errorf("store: set session account: %w", mapConstraint(err, ErrNotFound))
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("store: set session account: commit: %w", err)
	}
	return last + 1, nil
}

// ListRunAccountSegments returns a run's account history in order; none for
// a run that never moved.
func (d *DB) ListRunAccountSegments(ctx context.Context, id domain.RunID) ([]*RunAccountSegment, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT seq, account_member_id, account_login, reason, started_at FROM run_account_segments WHERE run_id = ? ORDER BY seq`, id)
	if err != nil {
		return nil, fmt.Errorf("store: list session account segments: %w", err)
	}
	return collect(rows, func(row interface{ Scan(...any) error }) (*RunAccountSegment, error) {
		var (
			s         RunAccountSegment
			startedAt int64
		)
		if err := row.Scan(&s.Seq, &s.AccountMemberID, &s.AccountLogin, &s.Reason, &startedAt); err != nil {
			return nil, err
		}
		s.StartedAt = decodeTime(startedAt)
		return &s, nil
	})
}
