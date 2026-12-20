package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// BlockingPriority is the priority of an event that blocks a session.
const BlockingPriority = 2

// How long a wake batch stays open: BlockingBatchWindow once it holds a
// blocking event, BatchWindow otherwise, and never later than
// BatchDeadlineLead before the earliest deadline it holds
// (docs/plans/2026-12-04-assistant-liaison.md, Coalescing).
const (
	BlockingBatchWindow = 2 * time.Minute
	BatchWindow         = 10 * time.Minute
	BatchDeadlineLead   = 2 * time.Minute
)

// The states of a wake batch: open while events join it, closed once its
// close time passed.
const (
	WakeBatchOpen   = "open"
	WakeBatchClosed = "closed"
)

// WakeBatch is a member's open events of one session tree at one context
// level gathered for one wake, with the digest events that arrived while it
// was open.
type WakeBatch struct {
	ID       string
	MemberID domain.MemberID
	TreeRoot domain.RunID
	Level    string
	State    string
	Blocking bool
	// Deadline is the earliest deadline of an open event in it.
	Deadline *time.Time
	OpenedAt time.Time
	ClosesAt time.Time
	ClosedAt *time.Time
	// NotBefore is when a batch of events returned for a retry may be
	// woken, nil for at once.
	NotBefore *time.Time
	// NeedKeys are the needs of its events, oldest first.
	NeedKeys []string
}

func (b *WakeBatch) closes() time.Time {
	window := BatchWindow
	if b.Blocking {
		window = BlockingBatchWindow
	}
	at := b.OpenedAt.Add(window)
	if b.NotBefore != nil && b.NotBefore.Before(at) {
		at = *b.NotBefore
	}
	if b.Deadline != nil {
		if lead := b.Deadline.Add(-BatchDeadlineLead); lead.Before(at) {
			at = lead
		}
	}
	return at
}

const wakeBatchCols = `id, member_id, state, blocking, deadline, opened_at, closes_at, closed_at, tree_root, level, not_before`

// joinWakeBatch puts e, recorded or returned at at, in the open batch of
// its member, session tree and level: an open event opens one when there is
// none and may bring its close forward; a digest event only rides along. A
// batch whose close time passed is closed first, as closed at that time,
// so nothing joins it late.
// notBefore, for an event returned for a retry, holds the batch back until
// then.
func joinWakeBatch(ctx context.Context, tx *sql.Tx, e *MemberEvent, at time.Time, notBefore *time.Time) error {
	if e.State != MemberEventOpen && e.State != MemberEventDigest {
		return nil
	}
	now, err := encodeTime(at)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE wake_batches SET state = ?1, closed_at = closes_at WHERE member_id = ?3 AND state = ?4 AND closes_at <= ?2`,
		WakeBatchClosed, now, e.MemberID, WakeBatchOpen); err != nil {
		return fmt.Errorf("close a due wake batch: %w", err)
	}
	b, err := scanWakeBatch(tx.QueryRowContext(ctx, `SELECT `+wakeBatchCols+` FROM wake_batches WHERE member_id = ? AND tree_root = ? AND level = ? AND state = ?`,
		e.MemberID, e.TreeRoot, e.Level, WakeBatchOpen))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if e.State != MemberEventOpen {
			return nil
		}
		id, idErr := newID("wkb")
		if idErr != nil {
			return idErr
		}
		b = &WakeBatch{ID: id, MemberID: e.MemberID, TreeRoot: e.TreeRoot, Level: e.Level, State: WakeBatchOpen, OpenedAt: at}
	case err != nil:
		return fmt.Errorf("read the open wake batch: %w", err)
	}
	if e.State == MemberEventOpen {
		b.Blocking = b.Blocking || e.Priority >= BlockingPriority
		if d := e.Payload.Deadline; d != nil && (b.Deadline == nil || d.Before(*b.Deadline)) {
			b.Deadline = d
		}
		if notBefore != nil && (b.NotBefore == nil || notBefore.After(*b.NotBefore)) {
			b.NotBefore = notBefore
		}
	}
	opened, err := encodeTime(b.OpenedAt)
	if err != nil {
		return err
	}
	closes, err := encodeTime(b.closes())
	if err != nil {
		return err
	}
	deadline, err := encodeTimePtr(b.Deadline)
	if err != nil {
		return err
	}
	held, err := encodeTimePtr(b.NotBefore)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO wake_batches (`+wakeBatchCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET blocking = excluded.blocking, deadline = excluded.deadline, closes_at = excluded.closes_at,
			not_before = excluded.not_before`,
		b.ID, b.MemberID, b.State, boolToInt(b.Blocking), deadline, opened, closes, b.TreeRoot, b.Level, held); err != nil {
		return fmt.Errorf("write wake batch %s: %w", b.ID, err)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE member_events SET batch_id = ? WHERE id = ?`, b.ID, e.ID); err != nil {
		return fmt.Errorf("join wake batch %s: %w", b.ID, err)
	}
	e.BatchID = b.ID
	return nil
}

// joinClosedBatch puts open event e in closed batch b, writing b as it
// stands with e in it.
func joinClosedBatch(ctx context.Context, tx *sql.Tx, e *MemberEvent, b *WakeBatch) error {
	b.Blocking = b.Blocking || e.Priority >= BlockingPriority
	if d := e.Payload.Deadline; d != nil && (b.Deadline == nil || d.Before(*b.Deadline)) {
		b.Deadline = d
	}
	opened, err := encodeTime(b.OpenedAt)
	if err != nil {
		return err
	}
	closes, err := encodeTime(b.ClosesAt)
	if err != nil {
		return err
	}
	closed, err := encodeTimePtr(b.ClosedAt)
	if err != nil {
		return err
	}
	deadline, err := encodeTimePtr(b.Deadline)
	if err != nil {
		return err
	}
	held, err := encodeTimePtr(b.NotBefore)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO wake_batches (`+wakeBatchCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET blocking = excluded.blocking, deadline = excluded.deadline`,
		b.ID, b.MemberID, WakeBatchClosed, boolToInt(b.Blocking), deadline, opened, closes, closed, b.TreeRoot, b.Level, held); err != nil {
		return fmt.Errorf("write wake batch %s: %w", b.ID, err)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE member_events SET batch_id = ? WHERE id = ?`, b.ID, e.ID); err != nil {
		return fmt.Errorf("join wake batch %s: %w", b.ID, err)
	}
	e.BatchID = b.ID
	return nil
}

// CloseWakeBatches closes every open wake batch whose close time is not
// after now, as closed at that close time.
func (d *DB) CloseWakeBatches(ctx context.Context, now time.Time) (int64, error) {
	at, err := encodeTime(now)
	if err != nil {
		return 0, fmt.Errorf("store: close wake batches: %w", err)
	}
	res, err := d.db.ExecContext(ctx, `UPDATE wake_batches SET state = ?1, closed_at = closes_at WHERE state = ?3 AND closes_at <= ?2`,
		WakeBatchClosed, at, WakeBatchOpen)
	if err != nil {
		return 0, fmt.Errorf("store: close wake batches: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("store: close wake batches: %w", err)
	}
	return n, nil
}

func (d *DB) WakeBatches(ctx context.Context, member domain.MemberID) ([]*WakeBatch, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT `+wakeBatchCols+` FROM wake_batches WHERE member_id = ? ORDER BY opened_at, id`, member)
	if err != nil {
		return nil, fmt.Errorf("store: wake batches of %s: %w", member, err)
	}
	out, err := collect(rows, scanWakeBatch)
	if err != nil {
		return nil, fmt.Errorf("store: wake batches of %s: %w", member, err)
	}
	byID := map[string]*WakeBatch{}
	for _, b := range out {
		byID[b.ID] = b
	}
	keys, err := d.db.QueryContext(ctx, `SELECT batch_id, need_key FROM member_events WHERE member_id = ? AND batch_id IS NOT NULL ORDER BY created_at, id`, member)
	if err != nil {
		return nil, fmt.Errorf("store: events of %s's wake batches: %w", member, err)
	}
	defer keys.Close() //nolint:errcheck // read-only iteration
	for keys.Next() {
		var batch, key string
		if err = keys.Scan(&batch, &key); err != nil {
			return nil, fmt.Errorf("store: events of %s's wake batches: %w", member, err)
		}
		if b := byID[batch]; b != nil {
			b.NeedKeys = append(b.NeedKeys, key)
		}
	}
	if err = keys.Err(); err != nil {
		return nil, fmt.Errorf("store: events of %s's wake batches: %w", member, err)
	}
	return out, nil
}

func scanWakeBatch(row interface{ Scan(...any) error }) (*WakeBatch, error) {
	var b WakeBatch
	var blocking int
	var deadline, closed, notBefore *int64
	var opened, closes int64
	if err := row.Scan(&b.ID, &b.MemberID, &b.State, &blocking, &deadline, &opened, &closes, &closed, &b.TreeRoot, &b.Level, &notBefore); err != nil {
		return nil, err
	}
	b.Blocking = blocking == 1
	b.Deadline, b.OpenedAt, b.ClosesAt, b.ClosedAt = decodeTimePtr(deadline), decodeTime(opened), decodeTime(closes), decodeTimePtr(closed)
	b.NotBefore = decodeTimePtr(notBefore)
	return &b, nil
}

// WakeBatchWorkspaces lists the workspaces of the sessions batch's open or
// woken events name.
func (d *DB) WakeBatchWorkspaces(ctx context.Context, batch string) ([]domain.WorkspaceID, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT DISTINCT r.workspace_id FROM member_events e JOIN visible_runs r ON r.id = e.run_id
		WHERE e.batch_id = ? AND e.state IN (?, ?) ORDER BY r.workspace_id`, batch, MemberEventOpen, MemberEventWoken)
	if err != nil {
		return nil, fmt.Errorf("store: workspaces of wake batch %s: %w", batch, err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var out []domain.WorkspaceID
	for rows.Next() {
		var ws domain.WorkspaceID
		if err = rows.Scan(&ws); err != nil {
			return nil, fmt.Errorf("store: workspaces of wake batch %s: %w", batch, err)
		}
		out = append(out, ws)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("store: workspaces of wake batch %s: %w", batch, err)
	}
	return out, nil
}
