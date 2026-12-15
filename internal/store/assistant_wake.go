package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// Why a member's wakes are held.
const (
	WakeHoldSignedOut   = "signed_out"
	WakeHoldUnsupported = "unsupported"
	WakeHoldUsageLimit  = "usage_limit"
)

// WakeHold is why no wake starts for Member: Error is the real error, as
// is, and Until is set for a usage limit only; the others end on a sign-in
// or an agent change.
type WakeHold struct {
	Member domain.MemberID
	Reason string
	Agent  string
	Error  string
	Since  time.Time
	Until  *time.Time
}

// HoldWakes records h, replacing the member's hold.
func (d *DB) HoldWakes(ctx context.Context, h WakeHold) error {
	since, err := encodeTime(h.Since)
	if err != nil {
		return fmt.Errorf("store: hold wakes of %s: %w", h.Member, err)
	}
	until, err := encodeTimePtr(h.Until)
	if err != nil {
		return fmt.Errorf("store: hold wakes of %s: %w", h.Member, err)
	}
	_, err = d.db.ExecContext(ctx, `INSERT INTO assistant_wake_holds (member_id, reason, agent, error, since, until) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (member_id) DO UPDATE SET reason = excluded.reason, agent = excluded.agent, error = excluded.error,
			since = excluded.since, until = excluded.until`,
		h.Member, h.Reason, h.Agent, h.Error, since, until)
	if err != nil {
		return fmt.Errorf("store: hold wakes of %s: %w", h.Member, mapConstraint(err, ErrNotFound))
	}
	return nil
}

// WakeHold returns member's hold, nil for none.
func (d *DB) WakeHold(ctx context.Context, member domain.MemberID) (*WakeHold, error) {
	h := WakeHold{Member: member}
	var since int64
	var until *int64
	err := d.db.QueryRowContext(ctx, `SELECT reason, agent, error, since, until FROM assistant_wake_holds WHERE member_id = ?`, member).
		Scan(&h.Reason, &h.Agent, &h.Error, &since, &until)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: wake hold of %s: %w", member, err)
	}
	h.Since, h.Until = decodeTime(since), decodeTimePtr(until)
	return &h, nil
}

// ReleaseWakeHold removes member's hold.
func (d *DB) ReleaseWakeHold(ctx context.Context, member domain.MemberID) error {
	if _, err := d.db.ExecContext(ctx, `DELETE FROM assistant_wake_holds WHERE member_id = ?`, member); err != nil {
		return fmt.Errorf("store: release wake hold of %s: %w", member, err)
	}
	return nil
}
