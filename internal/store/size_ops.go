package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// SizeOpState tracks a single resize of a session's sandbox.
type SizeOpState string

const (
	// SizeOpPending waits for consent and a clean end of the asking turn.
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

// Ended reports whether the operation has reached its final state.
func (s SizeOpState) Ended() bool {
	return s == SizeOpDone || s == SizeOpUndone || s == SizeOpDropped
}

// SizeOp records one restart, including both sizes and the VM generation
// to which the card applies. AskedBy is empty for an agent request.
// AskRev identifies the current card. A deferral lasts until DeferredUntil,
// and ToldAt records when the agent learned of the deferral.
// ReleasedAt ends the size a completed operation gave the sandbox.
// ReturnMemory is the launch limit. ReturnOwed and LineOwed track whether
// the stopped sandbox still needs that limit and the agent a notice.
type SizeOp struct {
	ID            string
	RunID         domain.RunID
	WorkspaceID   domain.WorkspaceID
	VMGeneration  int64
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
	// CreateSizeOp records op as pending against the current VM generation.
	// A session with an open operation returns ErrConflict.
	CreateSizeOp(ctx context.Context, op *SizeOp) error
	// OpenSizeOp returns the session's open operation or ErrNotFound.
	OpenSizeOp(ctx context.Context, run domain.RunID) (*SizeOp, error)
	// OpenSizeOps lists every operation that has not ended, oldest first.
	OpenSizeOps(ctx context.Context) ([]*SizeOp, error)
	// AdvanceSizeOp takes one step from the expected state. Stopping
	// requires consent from the current owner for this VM generation,
	// and fails with ErrSharedVM if a helper took a slot. Only
	// CompleteSizeOp can mark the operation done.
	AdvanceSizeOp(ctx context.Context, id string, from, to SizeOpState, detail string, at time.Time) (*SizeOp, error)
	// CompleteSizeOp marks a starting operation done and, when enabled,
	// records the size change in the same transaction.
	CompleteSizeOp(ctx context.Context, id string, usage bool, at time.Time) (*SizeOp, error)
	// SizeOpsSince lists open operations and those finished at or after
	// since, in the order the requests were recorded.
	SizeOpsSince(ctx context.Context, run domain.RunID, since time.Time) ([]*SizeOp, error)
	// HeldSizeOp returns the operation that set the current size, or
	// ErrNotFound if the sandbox has no outstanding size change.
	HeldSizeOp(ctx context.Context, run domain.RunID) (*SizeOp, error)
	// HeldSizeOps lists the latest unreleased size change of each session.
	HeldSizeOps(ctx context.Context) ([]*SizeOp, error)
	// ReturnRunSize ends an agent's size on stop, or anyone's on removal.
	// Removal also ends unfinished changes and clears returns owed to that
	// sandbox. Pass an empty expect when removing one that holds no size.
	// Returns nil when the size stays or was already changed back to the
	// launch size. A newer change than expect returns ErrConflict. Usage
	// is recorded in the same transaction when enabled.
	ReturnRunSize(ctx context.Context, run domain.RunID, expect string, removed, usage bool, at time.Time) (*SizeOp, error)
	// RecordSizeHeld and RecoverSizeUsage keep the usage ledger's clock of
	// the size each session VM holds.
	RecordSizeHeld(ctx context.Context, run domain.RunID, size string, at time.Time) error
	RecoverSizeUsage(ctx context.Context, held map[domain.RunID]string, at time.Time) error
	// OwedSizeReturn finds a stopped sandbox awaiting its launch limit.
	OwedSizeReturn(ctx context.Context, run domain.RunID) (*SizeOp, error)
	// SettleSizeReturn records that operation id's sandbox has its launch
	// memory.
	SettleSizeReturn(ctx context.Context, id string) error
	// OwedSizeLines lists the operations whose agent has yet to be told
	// its size went back to the launch size, oldest first.
	OwedSizeLines(ctx context.Context) ([]*SizeOp, error)
	// MarkSizeLineTold records that operation id's agent was told so.
	MarkSizeLineTold(ctx context.Context, id string) error
	// AskSizeOp replaces a pending card and clears previous approvals.
	// A refusal ends the request even if the card changes at the same time.
	AskSizeOp(ctx context.Context, id, card string, at time.Time) (rev int, err error)
	// SetSizeConsent accepts one answer per member to the current card.
	// An earlier revision or a second answer returns ErrConflict.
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
	// SizeConsents is each member's answer to operation op's ask.
	SizeConsents(ctx context.Context, op string) (map[domain.MemberID]SizeConsent, error)
}

// SizeConsent is one person's answer to a restart request.
type SizeConsent struct {
	Allow bool
	At    time.Time
}

const sizeOpCols = `id, run_id, workspace_id, vm_generation, from_size, from_memory, to_size, to_memory, by_agent, asked_by, reason,
	state, detail, card, asked_at, ask_rev, deferred_until, told_at, created_at, updated_at, ended_at, released_at,
	return_memory, return_owed, line_owed`

func scanSizeOp(row interface{ Scan(...any) error }) (*SizeOp, error) {
	var (
		op                    SizeOp
		created, updated      int64
		asked, deferred, told *int64
		ended, released       *int64
	)
	if err := row.Scan(&op.ID, &op.RunID, &op.WorkspaceID, &op.VMGeneration, &op.FromSize, &op.FromMemory, &op.ToSize, &op.ToMemory, &op.ByAgent,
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
	stored, err := scanSizeOp(d.db.QueryRowContext(ctx, `INSERT INTO run_size_ops (id, run_id, workspace_id, vm_generation,
		from_size, from_memory, to_size, to_memory, by_agent, asked_by, reason, state, created_at, updated_at)
		SELECT ?, id, workspace_id, vm_generation, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
		FROM visible_runs WHERE id = ? AND workspace_id = ? RETURNING `+sizeOpCols,
		id, op.FromSize, op.FromMemory, op.ToSize, op.ToMemory, op.ByAgent, op.AskedBy, op.Reason, SizeOpPending, at, at,
		op.RunID, op.WorkspaceID))
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("store: record size operation of %s: %w", op.RunID, mapConstraint(err, ErrNotFound))
	}
	*op = *stored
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
	rows, err := d.db.QueryContext(ctx, `SELECT `+sizeOpCols+` FROM run_size_ops WHERE ended_at IS NULL ORDER BY created_at, rowid`)
	if err != nil {
		return nil, fmt.Errorf("store: open size operations: %w", err)
	}
	return collect(rows, scanSizeOp)
}

const currentSizeVM = `EXISTS (SELECT 1 FROM visible_runs r WHERE r.id = run_size_ops.run_id
	AND r.workspace_id = run_size_ops.workspace_id AND r.vm_generation = run_size_ops.vm_generation)`

const noSizeRefusal = `NOT EXISTS (SELECT 1 FROM run_size_consents c
	WHERE c.op_id = run_size_ops.id AND c.allow = 0)`

func (d *DB) AdvanceSizeOp(ctx context.Context, id string, from, to SizeOpState, detail string, at time.Time) (*SizeOp, error) {
	switch {
	case from == SizeOpPending && (to == SizeOpStopping || to == SizeOpDropped),
		from == SizeOpStopping && (to == SizeOpStarting || to == SizeOpDropped || to == SizeOpUndone),
		from == SizeOpStarting && (to == SizeOpReverting || to == SizeOpUndone),
		from == SizeOpReverting && to == SizeOpUndone:
	default:
		return nil, fmt.Errorf("store: advance size operation %s: no step from %s to %s: %w", id, from, to, ErrConflict)
	}
	stamp, err := encodeTime(at)
	if err != nil {
		return nil, fmt.Errorf("store: advance size operation %s: %w", id, err)
	}
	var ended *int64
	guard := " AND " + currentSizeVM
	if to.Ended() {
		// A stale request can still be dropped when its VM has gone.
		ended, guard = &stamp, ""
	} else if to == SizeOpStopping {
		guard += " AND " + noSizeRefusal + ` AND EXISTS (SELECT 1 FROM run_size_consents c JOIN visible_runs r ON r.member_id = c.member_id
			WHERE c.op_id = run_size_ops.id AND r.id = run_size_ops.run_id AND c.allow = 1 AND c.at >= run_size_ops.asked_at)`
	}
	var op *SizeOp
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		var scanErr error
		op, scanErr = scanSizeOp(tx.QueryRowContext(ctx, `UPDATE run_size_ops SET state = ?, detail = ?, updated_at = ?, ended_at = ?
			WHERE id = ? AND state = ?`+guard+` RETURNING `+sizeOpCols, to, detail, stamp, ended, id, from))
		if errors.Is(scanErr, sql.ErrNoRows) {
			return ErrConflict
		}
		if scanErr != nil || to != SizeOpStopping {
			return scanErr
		}
		return refuseSharedVM(ctx, tx, op.RunID)
	})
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
		op, scanErr = scanSizeOp(tx.QueryRowContext(ctx, `UPDATE run_size_ops SET state = ?, detail = '', updated_at = ?, ended_at = ?,
			return_memory = COALESCE((SELECT first.from_memory FROM run_size_ops AS first
				WHERE first.run_id = run_size_ops.run_id AND first.vm_generation = run_size_ops.vm_generation
				AND `+heldSizeOp+` ORDER BY first.rowid LIMIT 1), from_memory)
			WHERE id = ? AND state = ? AND `+currentSizeVM+` RETURNING `+sizeOpCols, SizeOpDone, stamp, stamp, id, SizeOpStarting))
		if errors.Is(scanErr, sql.ErrNoRows) {
			return ErrConflict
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
	rows, err := d.db.QueryContext(ctx, `SELECT `+sizeOpCols+` FROM run_size_ops
		WHERE run_id = ? AND (ended_at IS NULL OR ended_at >= ?) ORDER BY rowid`, run, at)
	if err != nil {
		return nil, fmt.Errorf("store: size operations of %s: %w", run, err)
	}
	return collect(rows, scanSizeOp)
}

func (d *DB) HeldSizeOp(ctx context.Context, run domain.RunID) (*SizeOp, error) {
	op, err := scanSizeOp(d.db.QueryRowContext(ctx, `SELECT `+sizeOpCols+` FROM run_size_ops
		WHERE run_id = ? AND `+heldSizeOp+` ORDER BY rowid DESC LIMIT 1`, run))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("store: size of %s: %w", run, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("store: size of %s: %w", run, err)
	}
	return op, nil
}

// Only one operation can be open at a time. Insertion order therefore
// preserves the chain of sizes even when clocks move back or timestamps tie.
const heldSizeOp = `state = 'done' AND released_at IS NULL`

func (d *DB) HeldSizeOps(ctx context.Context) ([]*SizeOp, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT `+sizeOpCols+` FROM run_size_ops
		WHERE rowid IN (SELECT MAX(rowid) FROM run_size_ops WHERE `+heldSizeOp+` GROUP BY run_id)
		ORDER BY ended_at, rowid`)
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
		if removed {
			if _, execErr := tx.ExecContext(ctx, `UPDATE run_size_ops SET state = CASE WHEN state = ? THEN ? ELSE ? END,
				detail = ?, updated_at = ?, ended_at = ? WHERE run_id = ? AND ended_at IS NULL`,
				SizeOpPending, SizeOpDropped, SizeOpUndone, "the session's sandbox was removed during the size change", stamp, stamp, run); execErr != nil {
				return execErr
			}
			if _, execErr := tx.ExecContext(ctx, `UPDATE run_size_ops SET return_owed = 0 WHERE run_id = ? AND return_owed = 1`, run); execErr != nil {
				return execErr
			}
		}
		held, txErr := scanSizeOp(tx.QueryRowContext(ctx, `SELECT `+sizeOpCols+` FROM run_size_ops
			WHERE run_id = ? AND `+heldSizeOp+` ORDER BY rowid DESC LIMIT 1`, run))
		if errors.Is(txErr, sql.ErrNoRows) {
			if removed && expect == "" {
				return nil
			}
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
		if txErr = tx.QueryRowContext(ctx, `SELECT from_size FROM run_size_ops
			WHERE run_id = ? AND `+heldSizeOp+` ORDER BY rowid LIMIT 1`, run).Scan(&launch); txErr != nil {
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
		returned, txErr = scanSizeOp(tx.QueryRowContext(ctx, `UPDATE run_size_ops SET return_owed = ?, line_owed = by_agent
			WHERE id = ? RETURNING `+sizeOpCols, !removed, held.ID))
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
		WHERE run_id = ? AND return_owed = 1 AND `+currentSizeVM+` ORDER BY rowid DESC LIMIT 1`, run))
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
	err = notFoundOnZeroRows(d.db.ExecContext(ctx, `INSERT INTO run_size_consents (op_id, member_id, allow, at)
		SELECT id, ?1, ?2, ?3 FROM run_size_ops WHERE id = ?4 AND state = ?5 AND ask_rev = ?6
		AND asked_at <= ?3 AND `+currentSizeVM+` ON CONFLICT (op_id, member_id) DO NOTHING`,
		member, allow, stamp, op, SizeOpPending, rev))
	if errors.Is(err, ErrNotFound) {
		return fmt.Errorf("store: record an answer to size operation %s: ask %d no longer waits: %w", op, rev, ErrConflict)
	}
	if err != nil {
		return fmt.Errorf("store: record an answer to size operation %s: %w", op, mapConstraint(err, ErrNotFound))
	}
	return nil
}

func (d *DB) AskSizeOp(ctx context.Context, id, card string, at time.Time) (int, error) {
	if card == "" {
		return 0, errors.New("store: missing size request card")
	}
	stamp, err := encodeTime(at)
	if err != nil {
		return 0, fmt.Errorf("store: ask about size operation %s: %w", id, err)
	}
	var rev int
	err = d.inTx(ctx, func(tx *sql.Tx) error {
		txErr := tx.QueryRowContext(ctx, `UPDATE run_size_ops SET card = ?, asked_at = ?, updated_at = ?, ask_rev = ask_rev + 1
			WHERE id = ? AND state = ? AND `+currentSizeVM+` AND `+noSizeRefusal+` RETURNING ask_rev`, card, stamp, stamp, id, SizeOpPending).Scan(&rev)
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
