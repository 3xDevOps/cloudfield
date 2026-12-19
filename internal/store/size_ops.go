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
// at AskedAt; empty while nobody was asked. AskRev counts the asks: an
// answer is to one of them. DeferredUntil is set on an operation a person
// did not allow: its session is asked about again only after it. ToldAt is
// when the agent was told so. ReturnMemory is the launch memory the
// sandbox went back to at ReleasedAt, on the operation whose size it had;
// ReturnOwed while its stopped sandbox has yet to be given that limit, and
// LineOwed while the agent has yet to be told.
type SizeOp struct {
	ID            string
	RunID         domain.RunID
	WorkspaceID   domain.WorkspaceID
	FromSize      string
	FromMemory    int64
	ToSize        string
	ToMemory      int64
	ByAgent       bool
	AskedBy       domain.MemberID
	Reason        string
	State         SizeOpState
	Detail        string
	Card          string
	AskedAt       *time.Time
	AskRev        int
	DeferredUntil *time.Time
	ToldAt        *time.Time
	CreatedAt     time.Time
	UpdatedAt     time.Time
	EndedAt       *time.Time
	ReleasedAt    *time.Time
	ReturnMemory  int64
	ReturnOwed    bool
	LineOwed      bool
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
	// callers that take the same step one does. It does not end an
	// operation as done: CompleteSizeOp does.
	AdvanceSizeOp(ctx context.Context, id string, from, to SizeOpState, detail string, at time.Time) (*SizeOp, error)
	// CompleteSizeOp ends starting operation id as done: its session's
	// sandbox runs at the new size. With usage it writes the size change to
	// the usage ledger in the same step. ErrConflict when the operation is
	// not starting.
	CompleteSizeOp(ctx context.Context, id string, usage bool, at time.Time) (*SizeOp, error)
	// SizeOpsSince lists run's operations created at or after since,
	// oldest first.
	SizeOpsSince(ctx context.Context, run domain.RunID, since time.Time) ([]*SizeOp, error)
	// HeldSizeOp is the done operation whose size run's sandbox has;
	// ErrNotFound when the sandbox has the launch size.
	HeldSizeOp(ctx context.Context, run domain.RunID) (*SizeOp, error)
	// HeldSizeOps lists, for every session, the done operation whose size
	// its sandbox has.
	HeldSizeOps(ctx context.Context) ([]*SizeOp, error)
	// ReturnRunSize ends the size run's sandbox has, which operation expect
	// gave, at a stop that keeps its disks or, with removed, at the removal
	// of the sandbox: the next start is at the launch size. It returns the
	// operation with the launch memory, or nil when the size stays, as one a
	// person took outlasts a stop, or when the sandbox was already changed
	// back to the launch size. ErrNotFound when run has the launch
	// size already, so a second call ends nothing; ErrConflict when a newer
	// operation than expect gave the size. With usage it writes the change
	// back to the launch size to the usage ledger in the same step.
	ReturnRunSize(ctx context.Context, run domain.RunID, expect string, removed, usage bool, at time.Time) (*SizeOp, error)
	// RecordSizeHeld and RecoverSizeUsage keep the usage ledger's clock of
	// the size each session VM holds.
	RecordSizeHeld(ctx context.Context, run domain.RunID, size string, at time.Time) error
	RecoverSizeUsage(ctx context.Context, held map[domain.RunID]string, at time.Time) error
	// OwedSizeReturn is run's operation whose stopped sandbox has yet to be
	// given its launch memory; ErrNotFound when none is owed.
	OwedSizeReturn(ctx context.Context, run domain.RunID) (*SizeOp, error)
	// SettleSizeReturn records that operation id's sandbox has its launch
	// memory.
	SettleSizeReturn(ctx context.Context, id string) error
	// OwedSizeLines lists the operations whose agent has yet to be told
	// its size went back to the launch size, oldest first.
	OwedSizeLines(ctx context.Context) ([]*SizeOp, error)
	// MarkSizeLineTold records that operation id's agent was told so.
	MarkSizeLineTold(ctx context.Context, id string) error
	// AskSizeOp records card as what people are asked to allow for pending
	// operation id from at, drops every answer to an earlier card, and
	// returns the new ask's revision. ErrConflict when the operation is
	// not pending.
	AskSizeOp(ctx context.Context, id, card string, at time.Time) (rev int, err error)
	// SetSizeConsent records member's answer at at to ask rev of
	// operation op, in place of an earlier one. ErrConflict when the
	// operation is not pending or has asked again since rev: an answer to
	// an earlier card allows nothing.
	SetSizeConsent(ctx context.Context, op string, rev int, member domain.MemberID, allow bool, at time.Time) error
	// DeferSizeOp ends pending operation id as dropped with detail, not to
	// be asked about again for its session before until. ErrConflict when
	// it is not pending.
	DeferSizeOp(ctx context.Context, id, detail string, until, at time.Time) (*SizeOp, error)
	// UntoldDeferredSizeOps lists the deferred operations an agent asked
	// for and was not yet told about, oldest first.
	UntoldDeferredSizeOps(ctx context.Context) ([]*SizeOp, error)
	// MarkSizeOpTold records that operation id's agent was told at at.
	MarkSizeOpTold(ctx context.Context, id string, at time.Time) error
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
	state, detail, card, asked_at, ask_rev, deferred_until, told_at, created_at, updated_at, ended_at, released_at,
	return_memory, return_owed, line_owed`

func scanSizeOp(row interface{ Scan(...any) error }) (*SizeOp, error) {
	var (
		op                    SizeOp
		created, updated      int64
		asked, deferred, told *int64
		ended, released       *int64
	)
	if err := row.Scan(&op.ID, &op.RunID, &op.WorkspaceID, &op.FromSize, &op.FromMemory, &op.ToSize, &op.ToMemory, &op.ByAgent,
		&op.AskedBy, &op.Reason, &op.State, &op.Detail, &op.Card, &asked, &op.AskRev, &deferred, &told, &created, &updated, &ended, &released,
		&op.ReturnMemory, &op.ReturnOwed, &op.LineOwed); err != nil {
		return nil, err
	}
	op.CreatedAt, op.UpdatedAt = decodeTime(created), decodeTime(updated)
	op.AskedAt, op.DeferredUntil, op.ToldAt = decodeTimePtr(asked), decodeTimePtr(deferred), decodeTimePtr(told)
	op.EndedAt, op.ReleasedAt = decodeTimePtr(ended), decodeTimePtr(released)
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
	if from.Ended() || to == SizeOpDone {
		return nil, fmt.Errorf("store: advance size operation %s: no step from %s to %s", id, from, to)
	}
	stamp, err := encodeTime(at)
	if err != nil {
		return nil, fmt.Errorf("store: advance size operation %s: %w", id, err)
	}
	var ended *int64
	if to.Ended() {
		ended = &stamp
	}
	var op *SizeOp
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		if to == SizeOpStopping {
			// PlaceHelper refuses a VM whose operation is past pending, so
			// a VM is never stopped under a helper.
			var run domain.RunID
			txErr := tx.QueryRowContext(ctx, `SELECT run_id FROM run_size_ops WHERE id = ?`, id).Scan(&run)
			if txErr == nil {
				txErr = refuseSharedVM(ctx, tx, run)
			}
			if txErr != nil && !errors.Is(txErr, sql.ErrNoRows) {
				return txErr
			}
		}
		var scanErr error
		op, scanErr = scanSizeOp(tx.QueryRowContext(ctx, `UPDATE run_size_ops SET state = ?, detail = ?, updated_at = ?, ended_at = ?
			WHERE id = ? AND state = ? RETURNING `+sizeOpCols, to, detail, stamp, ended, id, from))
		return scanErr
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("store: size operation %s is not %s: %w", id, from, ErrConflict)
	}
	if err != nil {
		return nil, fmt.Errorf("store: advance size operation %s: %w", id, err)
	}
	return op, nil
}

func (d *DB) CompleteSizeOp(ctx context.Context, id string, usage bool, at time.Time) (*SizeOp, error) {
	stamp, err := encodeTime(at)
	if err != nil {
		return nil, fmt.Errorf("store: complete size operation %s: %w", id, err)
	}
	var op *SizeOp
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		var scanErr error
		op, scanErr = scanSizeOp(tx.QueryRowContext(ctx, `UPDATE run_size_ops SET state = ?, detail = '', updated_at = ?, ended_at = ?
			WHERE id = ? AND state = ? RETURNING `+sizeOpCols, SizeOpDone, stamp, stamp, id, SizeOpStarting))
		if errors.Is(scanErr, sql.ErrNoRows) {
			return fmt.Errorf("it is not %s: %w", SizeOpStarting, ErrConflict)
		}
		if scanErr != nil || !usage {
			return scanErr
		}
		return recordSizeChange(ctx, tx, op.RunID, op.FromSize, op.ToSize, true, at)
	})
	if err != nil {
		return nil, fmt.Errorf("store: complete size operation %s: %w", id, err)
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
		WHERE run_id = ? AND `+heldSizeOp+` ORDER BY ended_at DESC, id DESC LIMIT 1`, run))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("store: size of %s: %w", run, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("store: size of %s: %w", run, err)
	}
	return op, nil
}

const heldSizeOp = `state = 'done' AND released_at IS NULL`

func (d *DB) HeldSizeOps(ctx context.Context) ([]*SizeOp, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT `+sizeOpCols+` FROM run_size_ops o WHERE `+heldSizeOp+`
		AND NOT EXISTS (SELECT 1 FROM run_size_ops n WHERE n.run_id = o.run_id AND n.state = 'done' AND n.released_at IS NULL
			AND (n.ended_at > o.ended_at OR n.ended_at = o.ended_at AND n.id > o.id))
		ORDER BY ended_at, id`)
	if err != nil {
		return nil, fmt.Errorf("store: held sizes: %w", err)
	}
	return collect(rows, scanSizeOp)
}

func (d *DB) ReturnRunSize(ctx context.Context, run domain.RunID, expect string, removed, usage bool, at time.Time) (*SizeOp, error) {
	stamp, err := encodeTime(at)
	if err != nil {
		return nil, fmt.Errorf("store: return the size of %s: %w", run, err)
	}
	var returned *SizeOp
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		held, txErr := scanSizeOp(tx.QueryRowContext(ctx, `SELECT `+sizeOpCols+` FROM run_size_ops
			WHERE run_id = ? AND `+heldSizeOp+` ORDER BY ended_at DESC, id DESC LIMIT 1`, run))
		if errors.Is(txErr, sql.ErrNoRows) {
			return ErrNotFound
		}
		if txErr != nil {
			return txErr
		}
		if held.ID != expect {
			return fmt.Errorf("its size is from operation %s, not %s: %w", held.ID, expect, ErrConflict)
		}
		if !removed && !held.ByAgent {
			return nil
		}
		var launch string
		var launchMemory int64
		if txErr = tx.QueryRowContext(ctx, `SELECT from_size, from_memory FROM run_size_ops
			WHERE run_id = ? AND `+heldSizeOp+` ORDER BY ended_at, id LIMIT 1`, run).Scan(&launch, &launchMemory); txErr != nil {
			return txErr
		}
		if _, txErr = tx.ExecContext(ctx, `UPDATE run_size_ops SET released_at = ? WHERE run_id = ? AND `+heldSizeOp, stamp, run); txErr != nil {
			return txErr
		}
		if held.ToSize == launch {
			// A change back to the launch size left nothing to return.
			if !usage {
				return nil
			}
			return recordSizeHeld(ctx, tx, run, "", at)
		}
		returned, txErr = scanSizeOp(tx.QueryRowContext(ctx, `UPDATE run_size_ops SET return_memory = ?, return_owed = ?, line_owed = by_agent
			WHERE id = ? RETURNING `+sizeOpCols, launchMemory, !removed, held.ID))
		if txErr != nil || !usage {
			return txErr
		}
		return recordSizeChange(ctx, tx, run, held.ToSize, launch, false, at)
	})
	if err != nil {
		return nil, fmt.Errorf("store: return the size of %s: %w", run, err)
	}
	return returned, nil
}

func (d *DB) OwedSizeReturn(ctx context.Context, run domain.RunID) (*SizeOp, error) {
	op, err := scanSizeOp(d.db.QueryRowContext(ctx, `SELECT `+sizeOpCols+` FROM run_size_ops
		WHERE run_id = ? AND return_owed = 1 ORDER BY released_at DESC, id DESC LIMIT 1`, run))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("store: owed size return of %s: %w", run, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("store: owed size return of %s: %w", run, err)
	}
	return op, nil
}

func (d *DB) SettleSizeReturn(ctx context.Context, id string) error {
	if _, err := d.db.ExecContext(ctx, `UPDATE run_size_ops SET return_owed = 0 WHERE id = ?`, id); err != nil {
		return fmt.Errorf("store: settle the size return of operation %s: %w", id, err)
	}
	return nil
}

func (d *DB) OwedSizeLines(ctx context.Context) ([]*SizeOp, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT `+sizeOpCols+` FROM run_size_ops WHERE line_owed = 1 ORDER BY released_at, id`)
	if err != nil {
		return nil, fmt.Errorf("store: owed size lines: %w", err)
	}
	return collect(rows, scanSizeOp)
}

func (d *DB) MarkSizeLineTold(ctx context.Context, id string) error {
	if _, err := d.db.ExecContext(ctx, `UPDATE run_size_ops SET line_owed = 0 WHERE id = ?`, id); err != nil {
		return fmt.Errorf("store: mark the size line of operation %s told: %w", id, err)
	}
	return nil
}

func (d *DB) SetSizeConsent(ctx context.Context, op string, rev int, member domain.MemberID, allow bool, at time.Time) error {
	stamp, err := encodeTime(at)
	if err != nil {
		return fmt.Errorf("store: record an answer to size operation %s: %w", op, err)
	}
	res, err := d.db.ExecContext(ctx, `INSERT INTO run_size_consents (op_id, member_id, allow, at)
		SELECT id, ?, ?, ? FROM run_size_ops WHERE id = ? AND state = ? AND ask_rev = ?
		ON CONFLICT (op_id, member_id) DO UPDATE SET allow = excluded.allow, at = excluded.at`, member, allow, stamp, op, SizeOpPending, rev)
	if err != nil {
		return fmt.Errorf("store: record an answer to size operation %s: %w", op, mapConstraint(err, ErrNotFound))
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return fmt.Errorf("store: record an answer to size operation %s: ask %d no longer waits: %w", op, rev, cmp.Or(err, ErrConflict))
	}
	return nil
}

func (d *DB) AskSizeOp(ctx context.Context, id, card string, at time.Time) (int, error) {
	stamp, err := encodeTime(at)
	if err != nil {
		return 0, fmt.Errorf("store: ask about size operation %s: %w", id, err)
	}
	var rev int
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		txErr := tx.QueryRowContext(ctx, `UPDATE run_size_ops SET card = ?, asked_at = ?, updated_at = ?, ask_rev = ask_rev + 1
			WHERE id = ? AND state = ? RETURNING ask_rev`, card, stamp, stamp, id, SizeOpPending).Scan(&rev)
		if errors.Is(txErr, sql.ErrNoRows) {
			return ErrConflict
		}
		if txErr != nil {
			return txErr
		}
		_, txErr = tx.ExecContext(ctx, `DELETE FROM run_size_consents WHERE op_id = ?`, id)
		return txErr
	})
	if err != nil {
		return 0, fmt.Errorf("store: ask about size operation %s: %w", id, err)
	}
	return rev, nil
}

func (d *DB) DeferSizeOp(ctx context.Context, id, detail string, until, at time.Time) (*SizeOp, error) {
	stamp, err := encodeTime(at)
	if err != nil {
		return nil, fmt.Errorf("store: defer size operation %s: %w", id, err)
	}
	rest, err := encodeTime(until)
	if err != nil {
		return nil, fmt.Errorf("store: defer size operation %s: %w", id, err)
	}
	op, err := scanSizeOp(d.db.QueryRowContext(ctx, `UPDATE run_size_ops SET state = ?, detail = ?, deferred_until = ?, updated_at = ?, ended_at = ?
		WHERE id = ? AND state = ? RETURNING `+sizeOpCols, SizeOpDropped, detail, rest, stamp, stamp, id, SizeOpPending))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("store: size operation %s is not %s: %w", id, SizeOpPending, ErrConflict)
	}
	if err != nil {
		return nil, fmt.Errorf("store: defer size operation %s: %w", id, err)
	}
	return op, nil
}

func (d *DB) UntoldDeferredSizeOps(ctx context.Context) ([]*SizeOp, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT `+sizeOpCols+` FROM run_size_ops
		WHERE deferred_until IS NOT NULL AND told_at IS NULL AND by_agent = 1 ORDER BY ended_at, id`)
	if err != nil {
		return nil, fmt.Errorf("store: untold deferred size operations: %w", err)
	}
	return collect(rows, scanSizeOp)
}

func (d *DB) MarkSizeOpTold(ctx context.Context, id string, at time.Time) error {
	stamp, err := encodeTime(at)
	if err != nil {
		return fmt.Errorf("store: mark size operation %s told: %w", id, err)
	}
	if _, err = d.db.ExecContext(ctx, `UPDATE run_size_ops SET told_at = ? WHERE id = ?`, stamp, id); err != nil {
		return fmt.Errorf("store: mark size operation %s told: %w", id, err)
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
