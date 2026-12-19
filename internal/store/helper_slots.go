package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// The states of a helper's slot. A slot starts as HelperStarting, is
// HelperPlaced once its agent runs, HelperEnding from the first call that
// ends it and HelperRemoved once the guest removed the helper. An ending
// slot is placed again only when its helper was thawed.
const (
	HelperStarting = "starting"
	HelperPlaced   = "placed"
	HelperEnding   = "ending"
	HelperRemoved  = "removed"
)

// ErrSharedVM is a change refused because the session's VM holds a helper,
// or the session is a helper in another session's VM.
var ErrSharedVM = errors.New("store: the session shares its VM with a helper")

// HelperSlot is one life of a helper that runs beside its session, in that
// session's VM (engineering/vm-guest.md#helpers).
type HelperSlot struct {
	Run domain.RunID
	// Host is the session whose VM the helper runs in.
	Host        domain.RunID
	Generation  uint64
	Incarnation string
	State       string
	// Place numbers the slot among the live ones of its VM; the helper's
	// vsock ports follow from it, so no two helpers of a VM share one. A
	// removed slot has none.
	Place int
	// Head is the commit the last park left the helper's branch at, and
	// KeptRef the ref that holds it where the branch could not be moved.
	Head    string
	KeptRef string
	// LeftBehind is a park that left behind what the helper's tree held
	// beyond its branch.
	LeftBehind bool
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// HelperSlotStore keeps the helpers placed in session VMs.
type HelperSlotStore interface {
	// PlaceHelper records a starting slot for run in host's VM, at the
	// lowest place no live slot of that VM holds. It is ErrLimit when the
	// VM already holds room live slots, and ErrConflict when run has a
	// slot that is not removed, when either session is on the other side
	// of a live slot (a helper hosts none and a host is none), or when the
	// two sessions have different owners.
	PlaceHelper(ctx context.Context, run, host domain.RunID, generation uint64, incarnation string, room int, now time.Time) (*HelperSlot, error)
	GetHelperSlot(ctx context.Context, run domain.RunID) (*HelperSlot, error)
	// MoveHelperSlot sets the state of the slot of run's life incarnation,
	// and is ErrConflict unless the slot is in one of from. A removed slot
	// gives up its place.
	MoveHelperSlot(ctx context.Context, run domain.RunID, incarnation, to string, now time.Time, from ...string) error
	// SetHelperSlotParked records where a park left the helper's work,
	// and whether it left behind what the tree held beyond its branch.
	SetHelperSlotParked(ctx context.Context, run domain.RunID, incarnation, head, keptRef string, leftBehind bool, now time.Time) error
	// LiveHelperSlots lists every slot that is not removed, by VM and place.
	LiveHelperSlots(ctx context.Context) ([]*HelperSlot, error)
	// SharesVM reports whether run's VM holds a live slot or run has one.
	SharesVM(ctx context.Context, run domain.RunID) (bool, error)
}

var _ HelperSlotStore = (*DB)(nil)

const helperSlotColumns = `run_id, host_run_id, generation, incarnation, state, place, head, kept_ref, left_behind, created_at, updated_at`

func scanHelperSlot(row interface{ Scan(...any) error }) (*HelperSlot, error) {
	var s HelperSlot
	var place sql.NullInt64
	var created, updated int64
	if err := row.Scan(&s.Run, &s.Host, &s.Generation, &s.Incarnation, &s.State, &place, &s.Head, &s.KeptRef, &s.LeftBehind, &created, &updated); err != nil {
		return nil, err
	}
	s.Place = int(place.Int64)
	s.CreatedAt, s.UpdatedAt = decodeTime(created), decodeTime(updated)
	return &s, nil
}

const sharesVM = `SELECT EXISTS (SELECT 1 FROM helper_slots WHERE state <> 'removed' AND (run_id = ?1 OR host_run_id = ?1))`

func (d *DB) PlaceHelper(ctx context.Context, run, host domain.RunID, generation uint64, incarnation string, room int, now time.Time) (*HelperSlot, error) {
	at, err := encodeTime(now)
	if err != nil {
		return nil, fmt.Errorf("store: place helper %s: %w", run, err)
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("store: place helper %s: %w", run, err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	var crossed bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM helper_slots WHERE state <> 'removed' AND (run_id IN (?1, ?2) OR host_run_id = ?1))`, run, host).Scan(&crossed); err != nil {
		return nil, fmt.Errorf("store: place helper %s: %w", run, err)
	}
	if crossed {
		return nil, fmt.Errorf("store: place helper %s in the VM of %s: %w", run, host, ErrConflict)
	}
	// A restart of the host's VM at another size is refused once a helper
	// has a place (AdvanceSizeOp); one under way refuses the place.
	var resizing bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM run_size_ops WHERE run_id = ? AND state IN (?, ?, ?))`,
		host, SizeOpStopping, SizeOpStarting, SizeOpReverting).Scan(&resizing); err != nil {
		return nil, fmt.Errorf("store: place helper %s: %w", run, err)
	}
	if resizing {
		return nil, fmt.Errorf("store: place helper %s in the VM of %s, which restarts at another size: %w", run, host, ErrConflict)
	}
	// A transfer of the host commits before this or is refused after it.
	var owned bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM visible_runs r JOIN visible_runs h ON h.member_id = r.member_id WHERE r.id = ? AND h.id = ?)`, run, host).Scan(&owned); err != nil {
		return nil, fmt.Errorf("store: place helper %s: %w", run, err)
	}
	if !owned {
		return nil, fmt.Errorf("store: place helper %s in the VM of %s, a session of another owner: %w", run, host, ErrConflict)
	}
	rows, err := tx.QueryContext(ctx, `SELECT place FROM helper_slots WHERE host_run_id = ? AND place IS NOT NULL ORDER BY place`, host)
	if err != nil {
		return nil, fmt.Errorf("store: place helper %s: %w", run, err)
	}
	place, held := 0, 0
	for rows.Next() {
		var taken int
		if err = rows.Scan(&taken); err != nil {
			break
		}
		if taken == place {
			place++
		}
		held++
	}
	if err = errors.Join(err, rows.Err(), rows.Close()); err != nil {
		return nil, fmt.Errorf("store: place helper %s: %w", run, err)
	}
	if held >= room {
		return nil, fmt.Errorf("store: the VM of %s holds %d helpers: %w", host, held, ErrLimit)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO helper_slots (run_id, host_run_id, generation, incarnation, state, place, created_at, updated_at)
		VALUES (?1, ?2, ?3, ?4, 'starting', ?5, ?6, ?6)
		ON CONFLICT (run_id) DO UPDATE SET host_run_id = excluded.host_run_id, generation = excluded.generation, incarnation = excluded.incarnation,
			state = 'starting', place = excluded.place, head = '', kept_ref = '', left_behind = 0,
			created_at = excluded.created_at, updated_at = excluded.updated_at`,
		run, host, generation, incarnation, place, at)
	if err != nil {
		return nil, fmt.Errorf("store: place helper %s: %w", run, mapConstraint(err, ErrNotFound))
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("store: place helper %s: %w", run, err)
	}
	return &HelperSlot{Run: run, Host: host, Generation: generation, Incarnation: incarnation, State: HelperStarting, Place: place, CreatedAt: decodeTime(at), UpdatedAt: decodeTime(at)}, nil
}

func (d *DB) GetHelperSlot(ctx context.Context, run domain.RunID) (*HelperSlot, error) {
	slot, err := scanHelperSlot(d.db.QueryRowContext(ctx, `SELECT `+helperSlotColumns+` FROM helper_slots WHERE run_id = ?`, run))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: helper slot of %s: %w", run, err)
	}
	return slot, nil
}

func (d *DB) MoveHelperSlot(ctx context.Context, run domain.RunID, incarnation, to string, now time.Time, from ...string) error {
	at, err := encodeTime(now)
	if err != nil {
		return fmt.Errorf("store: move helper slot of %s: %w", run, err)
	}
	args := []any{to, at, run, incarnation}
	in := ""
	for i, state := range from {
		if i > 0 {
			in += ", "
		}
		in += "?"
		args = append(args, state)
	}
	res, err := d.db.ExecContext(ctx, `UPDATE helper_slots SET state = ?1, place = CASE WHEN ?1 = 'removed' THEN NULL ELSE place END, updated_at = ?2
		WHERE run_id = ?3 AND incarnation = ?4 AND state IN (`+in+`)`, args...)
	if err != nil {
		return fmt.Errorf("store: move helper slot of %s to %s: %w", run, to, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return fmt.Errorf("store: move helper slot of %s to %s: %w", run, to, errors.Join(err, ErrConflict))
	}
	return nil
}

func (d *DB) SetHelperSlotParked(ctx context.Context, run domain.RunID, incarnation, head, keptRef string, leftBehind bool, now time.Time) error {
	at, err := encodeTime(now)
	if err != nil {
		return fmt.Errorf("store: record the park of helper %s: %w", run, err)
	}
	err = notFoundOnZeroRows(d.db.ExecContext(ctx, `UPDATE helper_slots SET head = ?, kept_ref = ?, left_behind = ?, updated_at = ? WHERE run_id = ? AND incarnation = ? AND state <> 'removed'`,
		head, keptRef, leftBehind, at, run, incarnation))
	if err != nil {
		return fmt.Errorf("store: record the park of helper %s: %w", run, err)
	}
	return nil
}

func (d *DB) LiveHelperSlots(ctx context.Context) ([]*HelperSlot, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT `+helperSlotColumns+` FROM helper_slots WHERE state <> 'removed' ORDER BY host_run_id, place`)
	if err != nil {
		return nil, fmt.Errorf("store: list helper slots: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only
	var slots []*HelperSlot
	for rows.Next() {
		slot, scanErr := scanHelperSlot(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("store: list helper slots: %w", scanErr)
		}
		slots = append(slots, slot)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list helper slots: %w", err)
	}
	return slots, nil
}

func (d *DB) SharesVM(ctx context.Context, run domain.RunID) (bool, error) {
	var shares bool
	if err := d.db.QueryRowContext(ctx, sharesVM, run).Scan(&shares); err != nil {
		return false, fmt.Errorf("store: helper slots of %s: %w", run, err)
	}
	return shares, nil
}

// refuseSharedVM fails with ErrSharedVM while run's VM is shared.
func refuseSharedVM(ctx context.Context, tx *sql.Tx, run domain.RunID) error {
	var shares bool
	if err := tx.QueryRowContext(ctx, sharesVM, run).Scan(&shares); err != nil {
		return err
	}
	if shares {
		return ErrSharedVM
	}
	return nil
}
