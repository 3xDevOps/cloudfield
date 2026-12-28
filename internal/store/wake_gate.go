package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// The breaker of a wake: it stops at MaxWakeInRow parked or refused calls
// in a row, or MaxWakeStopped in all.
const (
	MaxWakeInRow   = 3
	MaxWakeStopped = 10
)

// The topics of the pushes a wake's transition calls for.
const (
	WakeNoticeBudgetWarn  = "budget:wake:warn"
	WakeNoticeBudgetOver  = "budget:wake:over"
	WakeNoticeSignedOut   = "fault:signed_out"
	WakeNoticeUsageLimit  = "fault:usage_limit"
	WakeNoticeStartFailed = "fault:start"
)

// Why a wake may not start or send now, in WakeHeldError.Cause.
const (
	WakeHeldPaused  = "paused"
	WakeHeldOff     = "off"
	WakeHeldHold    = "hold"
	WakeHeldRevoked = "revoked"
)

// WakeHeldError is a start or send refused because the member paused,
// turned the Assistant off, has a wake hold (Hold), or revoked a grant
// since the wake was claimed (Workspace, by name).
type WakeHeldError struct {
	Cause     string
	Workspace string
	Hold      *WakeHold
}

func (e *WakeHeldError) Error() string { return "store: the member's wakes are held: " + e.Cause }

// wakeHeld is why batch's wake may not start or send at at, nil when it
// may. Read in the transaction that starts or sends it, so a Pause, Off,
// hold or revoke committed first is always seen.
func wakeHeld(ctx context.Context, tx *sql.Tx, batch string, at time.Time) (*WakeHeldError, error) {
	var member domain.MemberID
	var seq int64
	if err := tx.QueryRowContext(ctx, `SELECT member_id, claim_seq FROM assistant_wakes WHERE batch_id = ?`, batch).Scan(&member, &seq); err != nil {
		return nil, mapNoRows(err)
	}
	var paused, off bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM delegate_pauses WHERE member_id = ?1),
			EXISTS (SELECT 1 FROM assistant_settings WHERE member_id = ?1 AND assistant_off)`, member).Scan(&paused, &off); err != nil {
		return nil, err
	}
	switch {
	case paused:
		return &WakeHeldError{Cause: WakeHeldPaused}, nil
	case off:
		return &WakeHeldError{Cause: WakeHeldOff}, nil
	}
	h := WakeHold{Member: member}
	var since int64
	var until *int64
	err := tx.QueryRowContext(ctx, `SELECT reason, agent, error, since, until FROM assistant_wake_holds WHERE member_id = ?`, member).
		Scan(&h.Reason, &h.Agent, &h.Error, &since, &until)
	switch {
	case err == nil:
		h.Since, h.Until = decodeTime(since), decodeTimePtr(until)
		if h.Reason != WakeHoldUsageLimit || h.Until == nil || h.Until.After(at) {
			return &WakeHeldError{Cause: WakeHeldHold, Hold: &h}, nil
		}
	case !errors.Is(err, sql.ErrNoRows):
		return nil, err
	}
	var ws string
	err = tx.QueryRowContext(ctx, `SELECT workspace FROM assistant_wake_revokes WHERE member_id = ? AND seq > ?`, member, seq).Scan(&ws)
	switch {
	case err == nil:
		return &WakeHeldError{Cause: WakeHeldRevoked, Workspace: ws}, nil
	case !errors.Is(err, sql.ErrNoRows):
		return nil, err
	}
	return nil, nil
}

// CancelMemberWakes cancels member's wakes for reason in one transaction:
// a claimed one ends cancelled, its events to the inbox; a starting or
// running one keeps running until its one-off stops, with the cancel
// recorded as its stop, so it never sends after this and a restart ends it
// the same way. It returns the batches of the live wakes it stopped.
func (d *DB) CancelMemberWakes(ctx context.Context, member domain.MemberID, reason string, at time.Time) ([]string, error) {
	var live []string
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT batch_id FROM assistant_wakes WHERE member_id = ? AND state = ?`, member, WakeClaimed)
		if err != nil {
			return err
		}
		var claimed []string
		for rows.Next() {
			var b string
			if err = rows.Scan(&b); err != nil {
				_ = rows.Close()
				return err
			}
			claimed = append(claimed, b)
		}
		if err = rows.Close(); err != nil {
			return err
		}
		for _, b := range claimed {
			if _, err = endWake(ctx, tx, b, at, WakeEnd{State: WakeCancelled, Ended: "cancelled", Reason: reason, Unhandled: MemberEventInbox,
				Refund: true}); err != nil {
				return err
			}
		}
		rows, err = tx.QueryContext(ctx, `UPDATE assistant_wakes SET stop_state = ?, stop_reason = ?
			WHERE member_id = ? AND state IN (?, ?) AND stop_state = '' RETURNING batch_id`, WakeCancelled, reason, member, WakeStarting, WakeRunning)
		if err != nil {
			return err
		}
		for rows.Next() {
			var b string
			if err = rows.Scan(&b); err != nil {
				_ = rows.Close()
				return err
			}
			live = append(live, b)
		}
		return rows.Close()
	})
	if err != nil {
		return nil, fmt.Errorf("store: cancel the wakes of %s: %w", member, err)
	}
	return live, nil
}

// WakePush is a push a wake's send or end calls for, to go once the wake
// has ended: its Topic and, for a budget warning, the Used wakes counted
// at the send.
type WakePush struct {
	BatchID string
	Member  domain.MemberID
	Topic   string
	Used    int
	EndedAt *time.Time
}

func addWakePush(ctx context.Context, tx *sql.Tx, batch string, p WakePush) error {
	if p.Topic == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO assistant_wake_pushes (batch_id, topic, used) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`,
		batch, p.Topic, p.Used)
	return err
}

// PendingWakePushes lists the pushes of ended wakes not dealt with yet,
// oldest end first.
func (d *DB) PendingWakePushes(ctx context.Context) ([]*WakePush, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT p.batch_id, w.member_id, p.topic, p.used, w.ended_at FROM assistant_wake_pushes p
		JOIN assistant_wakes w ON w.batch_id = p.batch_id WHERE p.noticed_at IS NULL AND w.ended_at IS NOT NULL
		ORDER BY w.ended_at, p.batch_id, p.topic`)
	if err != nil {
		return nil, fmt.Errorf("store: pending wake pushes: %w", err)
	}
	out, err := collect(rows, func(r interface{ Scan(...any) error }) (*WakePush, error) {
		var p WakePush
		var ended int64
		if serr := r.Scan(&p.BatchID, &p.Member, &p.Topic, &p.Used, &ended); serr != nil {
			return nil, serr
		}
		at := decodeTime(ended)
		p.EndedAt = &at
		return &p, nil
	})
	if err != nil {
		return nil, fmt.Errorf("store: pending wake pushes: %w", err)
	}
	return out, nil
}

// MarkWakePushed records that batch's push of topic was dealt with at at.
func (d *DB) MarkWakePushed(ctx context.Context, batch, topic string, at time.Time) error {
	when, err := encodeTime(at)
	if err != nil {
		return fmt.Errorf("store: mark push %s of %s: %w", topic, batch, err)
	}
	if _, err = d.db.ExecContext(ctx, `UPDATE assistant_wake_pushes SET noticed_at = ? WHERE batch_id = ? AND topic = ? AND noticed_at IS NULL`,
		when, batch, topic); err != nil {
		return fmt.Errorf("store: mark push %s of %s: %w", topic, batch, err)
	}
	return nil
}
