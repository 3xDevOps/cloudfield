package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Handover is one session's VM made again on another machine because the
// machine it was on was lost.
type Handover struct {
	Run domain.RunID
	// FromMachine and FromGeneration are the placement the session left.
	FromMachine    string
	FromGeneration int64
	// ToMachine and ToGeneration are the placement it took: another
	// machine, at a later generation.
	ToMachine    string
	ToGeneration int64
	// Point is the state point the new VM was restored from.
	Point artifact.Point
	// LostAt is when the first machine was found lost.
	LostAt time.Time
	At     time.Time
}

func (h Handover) valid() bool {
	return h.Run != "" && h.FromMachine != "" && h.FromGeneration > 0 && h.ToMachine != "" && h.ToMachine != h.FromMachine &&
		h.ToGeneration > h.FromGeneration && h.Point.Run == h.Run && h.Point.Generation > 0 && h.Point.Generation <= h.FromGeneration &&
		h.Point.Wake > 0 && !h.Point.At.IsZero() && h.Point.Manifest != (artifact.Digest{}) && !h.LostAt.IsZero() && !h.At.IsZero()
}

// HandOverRun moves a session from the placement h says it left to the one
// it took, and records h, in one transaction. It moves the session only
// while it is still at the placement it left. ErrNotFound is no such
// session, and ErrConflict a session that is at another placement: one
// another handover moved, or one on this server.
//
// A handover that is already recorded, the same in every field but At, is
// answered nil and changes nothing. An error says nothing of whether the
// transaction was kept: RunHandover does. A writer that does not sync each
// commit is refused, and moves nothing.
func (d *DB) HandOverRun(ctx context.Context, h Handover) error {
	if !h.valid() {
		return errors.New("store: hand over a session: the handover is incomplete")
	}
	pointAt, err := encodeTime(h.Point.At)
	if err != nil {
		return fmt.Errorf("store: hand over %s: %w", h.Run, err)
	}
	lostAt, err := encodeTime(h.LostAt)
	if err != nil {
		return fmt.Errorf("store: hand over %s: %w", h.Run, err)
	}
	at, err := encodeTime(h.At)
	if err != nil {
		return fmt.Errorf("store: hand over %s: %w", h.Run, err)
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin hand over %s: %w", h.Run, err)
	}
	defer func() { _ = tx.Rollback() }()
	if err = requireDurableWriter(ctx, tx); err != nil {
		return fmt.Errorf("store: hand over %s: %w", h.Run, err)
	}
	moved, err := tx.ExecContext(ctx,
		`UPDATE runs SET machine = ?, vm_generation = ? WHERE id = ? AND machine = ? AND vm_generation = ?`,
		h.ToMachine, h.ToGeneration, h.Run, h.FromMachine, h.FromGeneration)
	if err != nil {
		return fmt.Errorf("store: hand over %s: %w", h.Run, err)
	}
	rows, err := moved.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: hand over %s: %w", h.Run, err)
	}
	if rows == 0 {
		return d.notHandedOver(ctx, tx, h)
	}
	// A session on workers keeps the newest generation a worker made:
	// the handover's is one.
	if _, err = tx.ExecContext(ctx, `UPDATE worker_placements SET made = ? WHERE run_id = ?`, h.ToGeneration, h.Run); err != nil {
		return fmt.Errorf("store: hand over %s: %w", h.Run, err)
	}
	if _, err = tx.ExecContext(ctx,
		`INSERT INTO run_handovers (run_id, from_machine, from_generation, to_machine, to_generation,
			point_generation, point_wake, point_at, point_manifest, lost_at, handed_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		h.Run, h.FromMachine, h.FromGeneration, h.ToMachine, h.ToGeneration,
		h.Point.Generation, int64(h.Point.Wake), pointAt, h.Point.Manifest[:], lostAt, at); err != nil {
		return fmt.Errorf("store: record the handover of %s: %w", h.Run, err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: commit the handover of %s: %w", h.Run, err)
	}
	return nil
}

// notHandedOver is why h moved no session: nil where h itself is already
// recorded.
func (d *DB) notHandedOver(ctx context.Context, tx *sql.Tx, h Handover) error {
	recorded, err := scanHandover(tx.QueryRowContext(ctx, handoverQuery, h.Run, h.FromGeneration))
	switch {
	case err == nil && recorded.same(h):
		return nil
	case err == nil:
		return fmt.Errorf("store: hand over %s: generation %d was handed over to %s generation %d: %w",
			h.Run, h.FromGeneration, recorded.ToMachine, recorded.ToGeneration, ErrConflict)
	case !errors.Is(err, ErrNotFound):
		return err
	}
	var machine string
	var generation int64
	err = tx.QueryRowContext(ctx, `SELECT machine, vm_generation FROM `+d.runTable()+` WHERE id = ?`, h.Run).Scan(&machine, &generation)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("store: hand over %s: %w", h.Run, err)
	}
	return fmt.Errorf("store: hand over %s: it is on %q at generation %d, not on %q at %d: %w",
		h.Run, machine, generation, h.FromMachine, h.FromGeneration, ErrConflict)
}

// same reports whether h and o are one handover, whenever each was made.
func (h Handover) same(o Handover) bool {
	return h.Run == o.Run && h.FromMachine == o.FromMachine && h.FromGeneration == o.FromGeneration &&
		h.ToMachine == o.ToMachine && h.ToGeneration == o.ToGeneration &&
		h.Point.Generation == o.Point.Generation && h.Point.Wake == o.Point.Wake && h.Point.At.Equal(o.Point.At) &&
		h.Point.Manifest == o.Point.Manifest && h.LostAt.Equal(o.LostAt)
}

const handoverQuery = `SELECT run_id, from_machine, from_generation, to_machine, to_generation,
	point_generation, point_wake, point_at, point_manifest, lost_at, handed_at
	FROM run_handovers WHERE run_id = ? AND from_generation = ?`

// RunHandover is the recorded handover of run from generation, and
// ErrNotFound where none is recorded: the session was not moved from it.
// Its Point has the run, generation, wake, time and manifest alone.
func (d *DB) RunHandover(ctx context.Context, run domain.RunID, generation int64) (Handover, error) {
	return scanHandover(d.db.QueryRowContext(ctx, handoverQuery, run, generation))
}

// LastRunHandover is the newest handover recorded of run, and ErrNotFound
// for a session that was never handed over.
func (d *DB) LastRunHandover(ctx context.Context, run domain.RunID) (Handover, error) {
	return scanHandover(d.db.QueryRowContext(ctx,
		`SELECT run_id, from_machine, from_generation, to_machine, to_generation,
			point_generation, point_wake, point_at, point_manifest, lost_at, handed_at
		 FROM run_handovers WHERE run_id = ? ORDER BY from_generation DESC LIMIT 1`, run))
}

func scanHandover(row *sql.Row) (Handover, error) {
	var (
		h                       Handover
		wake                    int64
		pointAt, lostAt, handed int64
		manifest                []byte
	)
	err := row.Scan(&h.Run, &h.FromMachine, &h.FromGeneration, &h.ToMachine, &h.ToGeneration,
		&h.Point.Generation, &wake, &pointAt, &manifest, &lostAt, &handed)
	if errors.Is(err, sql.ErrNoRows) {
		return Handover{}, ErrNotFound
	}
	if err != nil {
		return Handover{}, fmt.Errorf("store: read a handover: %w", err)
	}
	if len(manifest) != len(h.Point.Manifest) {
		return Handover{}, errors.New("store: read a handover: its point's manifest is not a digest")
	}
	copy(h.Point.Manifest[:], manifest)
	h.Point.Run, h.Point.Wake, h.Point.At = h.Run, uint64(wake), decodeTime(pointAt)
	h.LostAt, h.At = decodeTime(lostAt), decodeTime(handed)
	return h, nil
}
