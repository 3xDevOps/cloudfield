package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// The states of a call to a host. A call is HostOpSent from before it
// leaves until its answer, and HostOpUnknown when the link ended first:
// the caller sends the same id to the same host again, never elsewhere.
const (
	HostOpSent        = "sent"
	HostOpDone        = "done"
	HostOpFailed      = "failed"
	HostOpRefused     = "refused"
	HostOpInterrupted = "interrupted"
	HostOpUnknown     = "unknown"
)

// HostOp is one call this server made to a host. RunID is empty and Seq 0
// for a call about the host.
type HostOp struct {
	ID         string
	HostID     domain.HostID
	RunID      domain.RunID
	Generation int64
	Seq        int64
	Op         string
	State      string
	Error      string
	SentAt     time.Time
	AnsweredAt *time.Time
}

// HostOpStore is this server's record of its calls to hosts, and the two
// writes a call to a host depends on.
type HostOpStore interface {
	// RecordHostOp writes op as sent at op.SentAt before the call leaves,
	// and sets its ID, State and, for a call on a run, its Seq: one after
	// the last call recorded for that run and generation. The host refuses
	// a call not after the last it saw, so whatever removes old rows keeps
	// the newest of each run and generation.
	RecordHostOp(ctx context.Context, op *HostOp) error
	// AnswerHostOp records the answer to a call that is sent or unknown.
	// An answered call is ErrConflict: its answer does not change.
	AnswerHostOp(ctx context.Context, id, state, errText string, at time.Time) error
	// PruneHostOps deletes the calls answered before before, except the
	// newest of each run and generation, whose seq the next call follows,
	// and returns how many it deleted. Open calls are kept.
	PruneHostOps(ctx context.Context, before time.Time) (int64, error)
	// OpenHostOps returns the host's calls that are sent or unknown, oldest
	// first.
	OpenHostOps(ctx context.Context, host domain.HostID) ([]*HostOp, error)
	// BumpVMGeneration moves a session on another machine from generation
	// expect to the next and returns it. ErrConflict when its generation is
	// not expect or it is on this server.
	BumpVMGeneration(ctx context.Context, run domain.RunID, expect int64) (int64, error)
	// DeclareHostLost records that the host is lost, on behalf of by, whose
	// authority is decided as for UpdateHost. Declaring it again keeps the
	// first time. Refusing a host that is connected is the caller's.
	DeclareHostLost(ctx context.Context, id domain.HostID, by domain.MemberID, now time.Time) error
}

var _ HostOpStore = (*DB)(nil)

func (d *DB) RecordHostOp(ctx context.Context, op *HostOp) error {
	sent, err := encodeTime(op.SentAt)
	if err != nil {
		return fmt.Errorf("store: record host call: %w", err)
	}
	id, err := newID("op")
	if err != nil {
		return err
	}
	var seq int64
	err = d.db.QueryRowContext(ctx,
		`INSERT INTO host_ops (id, host_id, run_id, generation, seq, op, state, sent_at)
		 SELECT ?1, ?2, ?3, ?4, CASE WHEN ?3 = '' THEN 0 ELSE COALESCE(MAX(seq), 0) + 1 END, ?5, ?6, ?7
		 FROM host_ops WHERE ?3 != '' AND run_id = ?3 AND generation = ?4
		 RETURNING seq`,
		id, op.HostID, op.RunID, op.Generation, op.Op, HostOpSent, sent).Scan(&seq)
	if err != nil {
		return fmt.Errorf("store: record host call %s: %w", op.Op, mapConstraint(err, ErrNotFound))
	}
	op.ID, op.Seq, op.State, op.Error, op.AnsweredAt = id, seq, HostOpSent, "", nil
	return nil
}

func (d *DB) AnswerHostOp(ctx context.Context, id, state, errText string, at time.Time) error {
	answered, err := encodeTime(at)
	if err != nil {
		return fmt.Errorf("store: answer host call: %w", err)
	}
	err = notFoundOnZeroRows(d.db.ExecContext(ctx,
		`UPDATE host_ops SET state = ?, error = ?, answered_at = ? WHERE id = ? AND state IN (?, ?)`,
		state, errText, answered, id, HostOpSent, HostOpUnknown))
	if !errors.Is(err, ErrNotFound) {
		if err != nil {
			err = fmt.Errorf("store: answer host call %s: %w", id, err)
		}
		return err
	}
	var exists bool
	if qerr := d.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM host_ops WHERE id = ?)`, id).Scan(&exists); qerr != nil {
		return fmt.Errorf("store: answer host call %s: %w", id, qerr)
	}
	if exists {
		return fmt.Errorf("store: answer host call %s: it is answered: %w", id, ErrConflict)
	}
	return err
}

func (d *DB) OpenHostOps(ctx context.Context, host domain.HostID) ([]*HostOp, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT id, host_id, run_id, generation, seq, op, state, error, sent_at, answered_at
		 FROM host_ops WHERE host_id = ? AND state IN (?, ?) ORDER BY sent_at, rowid`,
		host, HostOpSent, HostOpUnknown)
	if err != nil {
		return nil, fmt.Errorf("store: open host calls: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ops []*HostOp
	for rows.Next() {
		op := &HostOp{}
		var sent int64
		var answered *int64
		if err = rows.Scan(&op.ID, &op.HostID, &op.RunID, &op.Generation, &op.Seq, &op.Op, &op.State, &op.Error, &sent, &answered); err != nil {
			return nil, fmt.Errorf("store: scan host call: %w", err)
		}
		op.SentAt, op.AnsweredAt = decodeTime(sent), decodeTimePtr(answered)
		ops = append(ops, op)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("store: open host calls: %w", err)
	}
	return ops, nil
}

func (d *DB) BumpVMGeneration(ctx context.Context, run domain.RunID, expect int64) (int64, error) {
	var next int64
	err := d.db.QueryRowContext(ctx,
		`UPDATE runs SET vm_generation = vm_generation + 1
		 WHERE id = ? AND vm_generation = ? AND machine != ''
		 RETURNING vm_generation`, run, expect).Scan(&next)
	if !errors.Is(err, sql.ErrNoRows) {
		if err != nil {
			return 0, fmt.Errorf("store: bump VM generation of %s: %w", run, err)
		}
		return next, nil
	}
	var machine string
	var generation int64
	err = d.db.QueryRowContext(ctx, `SELECT machine, vm_generation FROM `+d.runTable()+` WHERE id = ?`, run).Scan(&machine, &generation)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("store: bump VM generation of %s: %w", run, err)
	}
	if machine == "" {
		return 0, fmt.Errorf("store: bump VM generation of %s: it is on this server: %w", run, ErrConflict)
	}
	return 0, fmt.Errorf("store: bump VM generation of %s: it is at %d, not %d: %w", run, generation, expect, ErrConflict)
}

func (d *DB) DeclareHostLost(ctx context.Context, id domain.HostID, by domain.MemberID, now time.Time) error {
	nowNS, err := encodeTime(now)
	if err != nil {
		return fmt.Errorf("store: declare host lost: %w", err)
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin declare host lost: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err = requireSuperAdmin(ctx, tx, by); err != nil {
		return err
	}
	err = notFoundOnZeroRows(tx.ExecContext(ctx,
		`UPDATE hosts SET lost_at = COALESCE(lost_at, ?) WHERE id = ? AND removed_at IS NULL`, nowNS, id))
	if errors.Is(err, ErrNotFound) {
		return err
	}
	if err != nil {
		return fmt.Errorf("store: declare host lost: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: commit declare host lost: %w", err)
	}
	return nil
}

func (d *DB) PruneHostOps(ctx context.Context, before time.Time) (int64, error) {
	cut, err := encodeTime(before)
	if err != nil {
		return 0, fmt.Errorf("store: prune host calls: %w", err)
	}
	res, err := d.db.ExecContext(ctx,
		`DELETE FROM host_ops WHERE state NOT IN (?1, ?2) AND answered_at < ?3
		 AND (run_id = '' OR EXISTS (SELECT 1 FROM host_ops AS later
		     WHERE later.run_id = host_ops.run_id AND later.generation = host_ops.generation AND later.seq > host_ops.seq))`,
		HostOpSent, HostOpUnknown, cut)
	if err != nil {
		return 0, fmt.Errorf("store: prune host calls: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("store: prune host calls: %w", err)
	}
	return n, nil
}
