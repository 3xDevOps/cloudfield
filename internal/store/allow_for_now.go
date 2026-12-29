package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

type AllowForNow struct {
	Denied                bool
	Revision              string
	Now, SetAt, ExpiresAt time.Time
	Client                string
}

func (a AllowForNow) Active() bool {
	return !a.Denied && !a.Now.Before(a.SetAt) && a.Now.Before(a.ExpiresAt)
}

type AllowForNowChange struct {
	Was, Client string
	Hours       int
	Denied      *bool
}

type AllowForNowStore interface {
	MemberAllowForNow(ctx context.Context, member domain.MemberID) (AllowForNow, error)
	// SetAllowForNow returns session and workspace IDs for the timeline
	// notes owed by a server-wide denial, captured before the timers end.
	SetAllowForNow(ctx context.Context, member domain.MemberID, change AllowForNowChange) ([]*domain.Run, error)
	AllowForNowCandidates(ctx context.Context, member domain.MemberID) ([]domain.RunID, error)
	// AllowForNowReviewCandidates also includes sessions that can reopen or switch modes.
	AllowForNowReviewCandidates(ctx context.Context, member domain.MemberID) ([]domain.RunID, error)
	// AutoAllowForReview reads the choice to judge and the choice that can
	// answer now in one snapshot. Only an inactive adapter can separate them.
	AutoAllowForReview(ctx context.Context, run domain.RunID) (choice, effective AutoAllow, err error)
	// EffectiveAutoAllow includes a temporary choice for an open or starting session.
	// RunAutoAllow reads only saved choices, including for child launches.
	EffectiveAutoAllow(ctx context.Context, run domain.RunID) (AutoAllow, error)
	// AdmitAutoAnswer holds off a timer change until the decision is recorded.
	AdmitAutoAnswer(decide func() error) error
}

func (d *DB) AdmitAutoAnswer(decide func() error) error {
	d.allowMu.RLock()
	defer d.allowMu.RUnlock()
	return decide()
}

func (d *DB) MemberAllowForNow(ctx context.Context, member domain.MemberID) (AllowForNow, error) {
	return memberAllowForNow(ctx, d.db, member)
}

func memberAllowForNow(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, member domain.MemberID) (AllowForNow, error) {
	var a AllowForNow
	var start, end int64
	err := q.QueryRowContext(ctx, `SELECT p.denied, p.revision || '.' || COALESCE(t.revision, ''),
		COALESCE(t.set_at,0), COALESCE(t.expires_at,0), COALESCE(t.client,'')
		FROM allow_for_now_policy p LEFT JOIN member_allow_for_now t ON t.member_id = ? WHERE p.id = 1`, member).
		Scan(&a.Denied, &a.Revision, &start, &end, &a.Client)
	if err != nil {
		return a, fmt.Errorf("store: read Allow for now: %w", err)
	}
	a.Now, a.SetAt, a.ExpiresAt = time.Now().UTC(), decodeTime(start), decodeTime(end)
	a.Revision += "." + string(member)
	if a.Active() {
		a.Revision += ".on"
	}
	return a, nil
}

func (d *DB) SetAllowForNow(ctx context.Context, member domain.MemberID, change AllowForNowChange) ([]*domain.Run, error) {
	d.allowMu.Lock()
	defer d.allowMu.Unlock()
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("store: begin Allow for now: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // committed below
	a, err := memberAllowForNow(ctx, tx, member)
	if err != nil {
		return nil, err
	}
	if a.Revision != change.Was {
		return nil, fmt.Errorf("%w: Allow for now changed, read it again", ErrConflict)
	}
	var ended []*domain.Run
	switch {
	case change.Denied != nil:
		if *change.Denied {
			rows, readErr := tx.QueryContext(ctx, `SELECT r.id, r.workspace_id
				FROM visible_runs r JOIN member_allow_for_now t ON t.member_id = r.member_id
				WHERE t.set_at <= ?1 AND ?1 < t.expires_at AND `+eligibleForNow, a.Now.UnixNano())
			if readErr != nil {
				return nil, fmt.Errorf("store: list sessions losing Allow for now: %w", readErr)
			}
			ended, err = collect(rows, func(row interface{ Scan(...any) error }) (*domain.Run, error) {
				var r domain.Run
				return &r, row.Scan(&r.ID, &r.WorkspaceID)
			})
			if err != nil {
				return nil, fmt.Errorf("store: read sessions losing Allow for now: %w", err)
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE allow_for_now_policy SET denied = ?, revision = lower(hex(randomblob(16))) WHERE id = 1`, *change.Denied)
		if err == nil && *change.Denied {
			_, err = tx.ExecContext(ctx, `DELETE FROM member_allow_for_now`)
		}
	case change.Hours == 0:
		_, err = tx.ExecContext(ctx, `UPDATE member_allow_for_now SET expires_at = 0, revision = lower(hex(randomblob(16))) WHERE member_id = ?`, member)
	case a.Denied:
		return nil, fmt.Errorf("%w: the server has disabled Allow for now", ErrConflict)
	case a.Active():
		return nil, fmt.Errorf("%w: Allow for now is already on until %s", ErrConflict, a.ExpiresAt.Format(time.RFC3339))
	case change.Hours != 1 && change.Hours != 8 && (change.Hours != 24 || change.Client == domain.AutoAllowClientConnector):
		return nil, fmt.Errorf("%w: invalid Allow for now duration", ErrConflict)
	default:
		end := a.Now.Add(time.Duration(change.Hours) * time.Hour)
		_, err = tx.ExecContext(ctx, `INSERT INTO member_allow_for_now (member_id, set_at, expires_at, client, revision)
			VALUES (?, ?, ?, ?, lower(hex(randomblob(16)))) ON CONFLICT (member_id) DO UPDATE SET
			set_at = excluded.set_at, expires_at = excluded.expires_at, client = excluded.client, revision = excluded.revision`,
			member, a.Now.UnixNano(), end.UnixNano(), change.Client)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		return nil, fmt.Errorf("store: set Allow for now: %w", err)
	}
	return ended, nil
}

// The adapter can send its first request before launch marks the run running.
// Background sessions reach the callback only when launched with Ask.
const openAdapter = `r.acp = 1 AND (r.mode = 'acp' OR (r.mode = 'headless' AND r.prompt_policy = 'ask'))
	AND r.status IN ('provisioning','running','needs-attention')`

// A local Ask can hide a protected off higher up. Check every attached
// ancestor, including the one above any local choice. A missing ancestor,
// a handoff or another chooser's setting excludes the whole branch.
const allowForNowTree = `r.home_member_id = r.member_id AND NOT EXISTS (
		WITH RECURSIVE chain(id,depth) AS (
			SELECT r.id,0
			UNION ALL
			SELECT c.parent_run_id, chain.depth+1 FROM chain JOIN run_children c ON c.run_id = chain.id
			WHERE c.detached=0 AND c.parent_run_id <> '' AND chain.depth < 64)
		SELECT 1 FROM chain LEFT JOIN visible_runs p ON p.id=chain.id LEFT JOIN run_auto_allow a ON a.run_id=p.id
		WHERE chain.depth=64 OR p.member_id IS NOT r.member_id OR p.home_member_id IS NOT r.member_id
			OR p.adoption_needed=1 OR a.source IN ('steer-lost','handoff') OR a.set_by <> r.member_id)`

const eligibleForNow = openAdapter + " AND " + allowForNowTree

func (d *DB) AllowForNowReviewCandidates(ctx context.Context, member domain.MemberID) ([]domain.RunID, error) {
	return d.allowForNowCandidates(ctx, member, allowForNowTree)
}

func (d *DB) AllowForNowCandidates(ctx context.Context, member domain.MemberID) ([]domain.RunID, error) {
	return d.allowForNowCandidates(ctx, member, eligibleForNow)
}

func (d *DB) allowForNowCandidates(ctx context.Context, member domain.MemberID, eligibility string) ([]domain.RunID, error) {
	ids, err := d.runIDs(ctx, `SELECT r.id FROM visible_runs r WHERE r.member_id = ? AND `+eligibility, member)
	if err != nil {
		return nil, fmt.Errorf("store: Allow for now sessions: %w", err)
	}
	return ids, nil
}

func (d *DB) EffectiveAutoAllow(ctx context.Context, run domain.RunID) (AutoAllow, error) {
	_, effective, err := d.AutoAllowForReview(ctx, run)
	return effective, err
}

func (d *DB) AutoAllowForReview(ctx context.Context, run domain.RunID) (AutoAllow, AutoAllow, error) {
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return AutoAllow{}, AutoAllow{}, fmt.Errorf("store: read session approvals: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // read only
	return effectiveAutoAllow(ctx, tx, run, time.Now())
}

func effectiveAutoAllow(ctx context.Context, tx *sql.Tx, run domain.RunID, at time.Time) (AutoAllow, AutoAllow, error) {
	var row AutoAllowRow
	var start, end int64
	var open bool
	err := tx.QueryRowContext(ctx, `SELECT t.member_id, t.set_at, t.expires_at, t.client, `+openAdapter+`
		FROM visible_runs r JOIN member_allow_for_now t ON t.member_id=r.member_id
		JOIN allow_for_now_policy p ON p.id=1 AND p.denied=0
		WHERE r.id=?1 AND t.set_at <= ?2 AND ?2 < t.expires_at AND `+allowForNowTree, run, at.UnixNano()).
		Scan(&row.SetBy, &start, &end, &row.Client, &open)
	if errors.Is(err, sql.ErrNoRows) {
		saved, readErr := runAutoAllow(ctx, tx, run)
		return saved, saved, readErr
	}
	if err != nil {
		return AutoAllow{}, AutoAllow{}, fmt.Errorf("store: session Allow for now: %w", err)
	}
	row.On, row.Source, row.SetAt = true, domain.AutoAllowSourceForNow, decodeTime(start)
	timer := AutoAllow{AutoAllowRow: row, From: domain.AutoAllowMember, ExpiresAt: decodeTime(end)}
	if open {
		return timer, timer, nil
	}
	saved, readErr := runAutoAllow(ctx, tx, run)
	return timer, saved, readErr
}
