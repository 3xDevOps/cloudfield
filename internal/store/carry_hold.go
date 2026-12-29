package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// The states of a held push.
const (
	CarryHolding      = "holding"
	CarryHoldReleased = "released"
)

// CarryHold is a need of a member whose push waits while their Assistant
// may answer it. UntilAt is the latest the push waits now: ClaimBy, then
// CapAt once a wake holding it was sent its prompt. PushedAt is when the
// push path announced it after the release.
type CarryHold struct {
	MemberID      domain.MemberID
	NeedKey       string
	RunID         domain.RunID
	TreeRoot      domain.RunID
	ItemVersion   int
	AroseAt       time.Time
	ClaimBy       time.Time
	CapAt         time.Time
	UntilAt       time.Time
	State         string
	ReleasedAt    *time.Time
	ReleasedWhy   string
	ReleasedError string
	PushedAt      *time.Time
}

const carryHoldColumns = `member_id, need_key, run_id, tree_root, item_version, arose_at, claim_by, cap_at, until_at,
	state, released_at, released_why, released_error, pushed_at`

// InsertCarryHold records h as holding, in the session tree of h.RunID. It
// returns ErrConflict when the need has a row already.
func (d *DB) InsertCarryHold(ctx context.Context, h *CarryHold) error {
	_, err := d.db.ExecContext(ctx, `INSERT INTO carry_holds (member_id, need_key, run_id, tree_root, item_version,
		arose_at, claim_by, cap_at, until_at, state)
		VALUES (?1, ?2, ?3, COALESCE((SELECT root_run_id FROM run_children WHERE run_id = ?3 AND detached = 0), ?3), ?4, ?5, ?6, ?7, ?8, 'holding')`,
		h.MemberID, h.NeedKey, h.RunID, h.ItemVersion, h.AroseAt.UnixNano(), h.ClaimBy.UnixNano(), h.CapAt.UnixNano(), h.UntilAt.UnixNano())
	if err != nil {
		return fmt.Errorf("store: hold the push of %s: %w", h.NeedKey, mapConstraint(err, ErrNotFound))
	}
	return nil
}

// GetCarryHold returns member's row for needKey, or ErrNotFound.
func (d *DB) GetCarryHold(ctx context.Context, member domain.MemberID, needKey string) (*CarryHold, error) {
	h, err := scanCarryHold(d.db.QueryRowContext(ctx, `SELECT `+carryHoldColumns+` FROM carry_holds
		WHERE member_id = ? AND need_key = ?`, member, needKey))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: read the held push of %s: %w", needKey, err)
	}
	return h, nil
}

// HoldCarryToCap moves a holding row's until to its cap, and reports
// whether it was holding.
func (d *DB) HoldCarryToCap(ctx context.Context, member domain.MemberID, needKey string) (bool, error) {
	res, err := d.db.ExecContext(ctx, `UPDATE carry_holds SET until_at = cap_at
		WHERE member_id = ? AND need_key = ? AND state = 'holding'`, member, needKey)
	if err != nil {
		return false, fmt.Errorf("store: hold the push of %s to its cap: %w", needKey, err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// CarryHoldRelease selects the holding rows a release moves: Member's,
// limited to NeedKey or to the session tree rooted at Tree when set; with
// no Member, every holding row. Error is kept as given.
type CarryHoldRelease struct {
	Member  domain.MemberID
	NeedKey string
	Tree    domain.RunID
	Why     string
	Error   string
	At      time.Time
}

// ReleaseCarryHolds moves the rows r selects from holding to released and
// returns them.
func (d *DB) ReleaseCarryHolds(ctx context.Context, r CarryHoldRelease) ([]*CarryHold, error) {
	if r.Member == "" && (r.NeedKey != "" || r.Tree != "") {
		return nil, errors.New("store: a release of one need or tree names its member")
	}
	where := []string{"state = 'holding'"}
	args := []any{r.At.UnixNano(), r.Why, r.Error}
	if r.Member != "" {
		where, args = append(where, "member_id = ?"), append(args, r.Member)
	}
	if r.NeedKey != "" {
		where, args = append(where, "need_key = ?"), append(args, r.NeedKey)
	}
	if r.Tree != "" {
		where, args = append(where, "tree_root = ?"), append(args, r.Tree)
	}
	rows, err := d.db.QueryContext(ctx, `UPDATE carry_holds SET state = 'released', released_at = ?, released_why = ?,
		released_error = ? WHERE `+strings.Join(where, " AND ")+` RETURNING `+carryHoldColumns, args...)
	if err != nil {
		return nil, fmt.Errorf("store: release held pushes: %w", err)
	}
	return collectCarryHolds(rows)
}

// MarkCarryHoldPushed records that the push path announced member's need.
func (d *DB) MarkCarryHoldPushed(ctx context.Context, member domain.MemberID, needKey string, at time.Time) error {
	if _, err := d.db.ExecContext(ctx, `UPDATE carry_holds SET pushed_at = ? WHERE member_id = ? AND need_key = ? AND pushed_at IS NULL`,
		at.UnixNano(), member, needKey); err != nil {
		return fmt.Errorf("store: record the push of %s: %w", needKey, err)
	}
	return nil
}

// CarryHoldOwed reports whether member's need was released and not yet
// pushed.
func (d *DB) CarryHoldOwed(ctx context.Context, member domain.MemberID, needKey string) (bool, error) {
	var owed bool
	err := d.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM carry_holds WHERE member_id = ? AND need_key = ?
		AND state = 'released' AND pushed_at IS NULL)`, member, needKey).Scan(&owed)
	if err != nil {
		return false, fmt.Errorf("store: read whether the push of %s is owed: %w", needKey, err)
	}
	return owed, nil
}

// OwedCarryHoldRuns lists the sessions of the needs released since since
// whose push is not yet recorded.
func (d *DB) OwedCarryHoldRuns(ctx context.Context, since time.Time) ([]domain.RunID, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT DISTINCT run_id FROM carry_holds
		WHERE state = 'released' AND pushed_at IS NULL AND released_at >= ?`, since.UnixNano())
	if err != nil {
		return nil, fmt.Errorf("store: list sessions owed a held push: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []domain.RunID
	for rows.Next() {
		var run domain.RunID
		if err = rows.Scan(&run); err != nil {
			return nil, fmt.Errorf("store: read a session owed a held push: %w", err)
		}
		out = append(out, run)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read the sessions owed a held push: %w", err)
	}
	return out, nil
}

// DueCarryHolds returns up to limit holding rows whose until is not after
// now, the earliest first.
func (d *DB) DueCarryHolds(ctx context.Context, now time.Time, limit int) ([]*CarryHold, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT `+carryHoldColumns+` FROM carry_holds
		WHERE state = 'holding' AND until_at <= ? ORDER BY until_at LIMIT ?`, now.UnixNano(), limit)
	if err != nil {
		return nil, fmt.Errorf("store: list due held pushes: %w", err)
	}
	return collectCarryHolds(rows)
}

func collectCarryHolds(rows *sql.Rows) ([]*CarryHold, error) {
	defer func() { _ = rows.Close() }()
	var out []*CarryHold
	for rows.Next() {
		h, err := scanCarryHold(rows)
		if err != nil {
			return nil, fmt.Errorf("store: read a held push: %w", err)
		}
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read held pushes: %w", err)
	}
	return out, nil
}

func scanCarryHold(row interface{ Scan(...any) error }) (*CarryHold, error) {
	var h CarryHold
	var arose, claim, capAt, until int64
	var released, pushed sql.NullInt64
	if err := row.Scan(&h.MemberID, &h.NeedKey, &h.RunID, &h.TreeRoot, &h.ItemVersion, &arose, &claim, &capAt, &until,
		&h.State, &released, &h.ReleasedWhy, &h.ReleasedError, &pushed); err != nil {
		return nil, err
	}
	h.AroseAt, h.ClaimBy, h.CapAt, h.UntilAt = time.Unix(0, arose), time.Unix(0, claim), time.Unix(0, capAt), time.Unix(0, until)
	if released.Valid {
		at := time.Unix(0, released.Int64)
		h.ReleasedAt = &at
	}
	if pushed.Valid {
		at := time.Unix(0, pushed.Int64)
		h.PushedAt = &at
	}
	return &h, nil
}
