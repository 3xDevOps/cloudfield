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

// SizeOpState is where one restart of a session's sandbox at another size
// stands.
type SizeOpState string

const (
	// SizeOpPending is accepted and waits for a clean end of the asking
	// turn: nothing has stopped.
	SizeOpPending SizeOpState = "pending"
	// SizeOpStopping is recorded before the sandbox stops.
	SizeOpStopping SizeOpState = "stopping"
	// SizeOpStarting has the sandbox stopped and starts it at the new size.
	SizeOpStarting SizeOpState = "starting"
	// SizeOpReverting starts the sandbox at the old size after the start at
	// the new one failed.
	SizeOpReverting SizeOpState = "reverting"
	// SizeOpDone ended at the new size.
	SizeOpDone SizeOpState = "done"
	// SizeOpUndone ended at the old size after the sandbox stopped.
	SizeOpUndone SizeOpState = "undone"
	// SizeOpDropped ended before anything stopped.
	SizeOpDropped SizeOpState = "dropped"
)

// Ended reports whether s is a state an operation rests in.
func (s SizeOpState) Ended() bool {
	return s == SizeOpDone || s == SizeOpUndone || s == SizeOpDropped
}

// SizeOp is one restart of a session's sandbox at another size, recorded
// with both sizes before the sandbox stops. AskedBy is the member who asked,
// empty when the session's agent did. Detail says, in the server's words,
// why it ended as it did. ReleasedAt is when the size a done operation gave
// ended with the sandbox. Card is the text people were last asked to allow,
// at AskedAt; empty while nobody was asked.
type SizeOp struct {
	ID          string
	RunID       domain.RunID
	WorkspaceID domain.WorkspaceID
	FromSize    string
	FromMemory  int64
	ToSize      string
	ToMemory    int64
	ByAgent     bool
	AskedBy     domain.MemberID
	Reason      string
	State       SizeOpState
	Detail      string
	Card        string
	AskedAt     *time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
	EndedAt     *time.Time
	ReleasedAt  *time.Time
}

// SizeOpStore records size operations.
type SizeOpStore interface {
	// CreateSizeOp records op as pending. ErrConflict when its session has
	// an operation that has not ended.
	CreateSizeOp(ctx context.Context, op *SizeOp) error
	// OpenSizeOp is run's operation that has not ended; ErrNotFound when
	// it has none.
	OpenSizeOp(ctx context.Context, run domain.RunID) (*SizeOp, error)
	// OpenSizeOps lists every operation that has not ended, oldest first.
	OpenSizeOps(ctx context.Context) ([]*SizeOp, error)
	// AdvanceSizeOp moves operation id from state from to state to with
	// detail, and returns it. ErrConflict when it is not in from, so of two
	// callers that take the same step one does.
	AdvanceSizeOp(ctx context.Context, id string, from, to SizeOpState, detail string, at time.Time) (*SizeOp, error)
	// SizeOpsSince lists run's operations created at or after since,
	// oldest first.
	SizeOpsSince(ctx context.Context, run domain.RunID, since time.Time) ([]*SizeOp, error)
	// HeldSizeOp is the done operation whose size run's sandbox has;
	// ErrNotFound when the sandbox has the launch size.
	HeldSizeOp(ctx context.Context, run domain.RunID) (*SizeOp, error)
	// ReleaseRunSize ends the size run's done operations gave: its next
	// sandbox has the launch size.
	ReleaseRunSize(ctx context.Context, run domain.RunID, at time.Time) error
	// SetSizeConsent records member's answer to operation op's ask at at,
	// in place of an earlier one.
	SetSizeConsent(ctx context.Context, op string, member domain.MemberID, allow bool, at time.Time) error
	// AskSizeOp records card as what people are asked to allow for pending
	// operation id from at, and drops every answer to an earlier card.
	// ErrConflict when the operation is not pending.
	AskSizeOp(ctx context.Context, id, card string, at time.Time) error
	// SizeConsents is each member's latest answer to operation op's ask.
	SizeConsents(ctx context.Context, op string) (map[domain.MemberID]SizeConsent, error)
}

// SizeConsent is one person's answer to a size operation's ask: Allow, or
// not now.
type SizeConsent struct {
	Allow bool
	At    time.Time
}

const sizeOpCols = `id, run_id, workspace_id, from_size, from_memory, to_size, to_memory, by_agent, asked_by, reason,
	state, detail, card, asked_at, created_at, updated_at, ended_at, released_at`

func scanSizeOp(row interface{ Scan(...any) error }) (*SizeOp, error) {
	var (
		op                     SizeOp
		created, updated       int64
		asked, ended, released *int64
	)
	if err := row.Scan(&op.ID, &op.RunID, &op.WorkspaceID, &op.FromSize, &op.FromMemory, &op.ToSize, &op.ToMemory, &op.ByAgent,
		&op.AskedBy, &op.Reason, &op.State, &op.Detail, &op.Card, &asked, &created, &updated, &ended, &released); err != nil {
		return nil, err
	}
	op.CreatedAt, op.UpdatedAt = decodeTime(created), decodeTime(updated)
	op.AskedAt, op.EndedAt, op.ReleasedAt = decodeTimePtr(asked), decodeTimePtr(ended), decodeTimePtr(released)
	return &op, nil
}

func (d *DB) CreateSizeOp(ctx context.Context, op *SizeOp) error {
	if op.RunID == "" || op.WorkspaceID == "" || op.FromSize == "" || op.ToSize == "" || op.FromSize == op.ToSize ||
		op.FromMemory <= 0 || op.ToMemory <= 0 || op.ByAgent == (op.AskedBy != "") {
		return errors.New("store: record size operation: a session, a workspace, two different sizes with their memory and one asker are required")
	}
	id, err := newID("szo")
	if err != nil {
		return err
	}
	at, err := encodeTime(op.CreatedAt)
	if err != nil {
		return fmt.Errorf("store: record size operation: %w", err)
	}
	if _, err = d.db.ExecContext(ctx, `INSERT INTO run_size_ops (id, run_id, workspace_id, from_size, from_memory, to_size, to_memory,
		by_agent, asked_by, reason, state, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, op.RunID, op.WorkspaceID, op.FromSize, op.FromMemory, op.ToSize, op.ToMemory, op.ByAgent, op.AskedBy, op.Reason,
		SizeOpPending, at, at); err != nil {
		return fmt.Errorf("store: record size operation of %s: %w", op.RunID, mapConstraint(err, ErrNotFound))
	}
	op.ID, op.State, op.UpdatedAt = id, SizeOpPending, op.CreatedAt
	return nil
}

func (d *DB) OpenSizeOp(ctx context.Context, run domain.RunID) (*SizeOp, error) {
	op, err := scanSizeOp(d.db.QueryRowContext(ctx, `SELECT `+sizeOpCols+` FROM run_size_ops WHERE run_id = ? AND ended_at IS NULL`, run))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("store: open size operation of %s: %w", run, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("store: open size operation of %s: %w", run, err)
	}
	return op, nil
}

func (d *DB) OpenSizeOps(ctx context.Context) ([]*SizeOp, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT `+sizeOpCols+` FROM run_size_ops WHERE ended_at IS NULL ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("store: open size operations: %w", err)
	}
	return collect(rows, scanSizeOp)
}

func (d *DB) AdvanceSizeOp(ctx context.Context, id string, from, to SizeOpState, detail string, at time.Time) (*SizeOp, error) {
	if from.Ended() {
		return nil, fmt.Errorf("store: advance size operation %s: it ended %s", id, from)
	}
	stamp, err := encodeTime(at)
	if err != nil {
		return nil, fmt.Errorf("store: advance size operation %s: %w", id, err)
	}
	var ended *int64
	if to.Ended() {
		ended = &stamp
	}
	op, err := scanSizeOp(d.db.QueryRowContext(ctx, `UPDATE run_size_ops SET state = ?, detail = ?, updated_at = ?, ended_at = ?
		WHERE id = ? AND state = ? RETURNING `+sizeOpCols, to, detail, stamp, ended, id, from))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("store: size operation %s is not %s: %w", id, from, ErrConflict)
	}
	if err != nil {
		return nil, fmt.Errorf("store: advance size operation %s: %w", id, err)
	}
	return op, nil
}

func (d *DB) SizeOpsSince(ctx context.Context, run domain.RunID, since time.Time) ([]*SizeOp, error) {
	at, err := encodeTime(since)
	if err != nil {
		return nil, fmt.Errorf("store: size operations of %s: %w", run, err)
	}
	rows, err := d.db.QueryContext(ctx, `SELECT `+sizeOpCols+` FROM run_size_ops WHERE run_id = ? AND created_at >= ? ORDER BY created_at, id`, run, at)
	if err != nil {
		return nil, fmt.Errorf("store: size operations of %s: %w", run, err)
	}
	return collect(rows, scanSizeOp)
}

func (d *DB) HeldSizeOp(ctx context.Context, run domain.RunID) (*SizeOp, error) {
	op, err := scanSizeOp(d.db.QueryRowContext(ctx, `SELECT `+sizeOpCols+` FROM run_size_ops
		WHERE run_id = ? AND state = 'done' AND released_at IS NULL ORDER BY ended_at DESC, id DESC LIMIT 1`, run))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("store: size of %s: %w", run, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("store: size of %s: %w", run, err)
	}
	return op, nil
}

func (d *DB) ReleaseRunSize(ctx context.Context, run domain.RunID, at time.Time) error {
	stamp, err := encodeTime(at)
	if err != nil {
		return fmt.Errorf("store: release the size of %s: %w", run, err)
	}
	if _, err = d.db.ExecContext(ctx, `UPDATE run_size_ops SET released_at = ? WHERE run_id = ? AND state = 'done' AND released_at IS NULL`, stamp, run); err != nil {
		return fmt.Errorf("store: release the size of %s: %w", run, err)
	}
	return nil
}

func (d *DB) SetSizeConsent(ctx context.Context, op string, member domain.MemberID, allow bool, at time.Time) error {
	stamp, err := encodeTime(at)
	if err != nil {
		return fmt.Errorf("store: record an answer to size operation %s: %w", op, err)
	}
	if _, err = d.db.ExecContext(ctx, `INSERT INTO run_size_consents (op_id, member_id, allow, at) VALUES (?, ?, ?, ?)
		ON CONFLICT (op_id, member_id) DO UPDATE SET allow = excluded.allow, at = excluded.at`, op, member, allow, stamp); err != nil {
		return fmt.Errorf("store: record an answer to size operation %s: %w", op, mapConstraint(err, ErrNotFound))
	}
	return nil
}

func (d *DB) AskSizeOp(ctx context.Context, id, card string, at time.Time) error {
	stamp, err := encodeTime(at)
	if err != nil {
		return fmt.Errorf("store: ask about size operation %s: %w", id, err)
	}
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE run_size_ops SET card = ?, asked_at = ?, updated_at = ? WHERE id = ? AND state = ?`,
			card, stamp, stamp, id, SizeOpPending)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return cmp.Or(err, ErrConflict)
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM run_size_consents WHERE op_id = ?`, id)
		return err
	})
	if err != nil {
		return fmt.Errorf("store: ask about size operation %s: %w", id, err)
	}
	return nil
}

func (d *DB) SizeConsents(ctx context.Context, op string) (map[domain.MemberID]SizeConsent, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT member_id, allow, at FROM run_size_consents WHERE op_id = ?`, op)
	if err != nil {
		return nil, fmt.Errorf("store: answers to size operation %s: %w", op, err)
	}
	defer rows.Close() //nolint:errcheck // read-only rows
	out := map[domain.MemberID]SizeConsent{}
	for rows.Next() {
		var (
			member domain.MemberID
			c      SizeConsent
			at     int64
		)
		if err := rows.Scan(&member, &c.Allow, &at); err != nil {
			return nil, fmt.Errorf("store: answers to size operation %s: %w", op, err)
		}
		c.At = decodeTime(at)
		out[member] = c
	}
	return out, rows.Err()
}
