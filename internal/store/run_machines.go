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

// WorkersNone is runs.machine of a session on workers while no worker
// holds its VM. It is no worker's name and no joined machine's ID: neither
// holds a colon.
const WorkersNone = "workers:none"

// RunMachineStore is the joined machine each session was given to at its
// launch. CreateRun stores it, from domain.Run.ChosenMachine, in the
// transaction that makes the row.
type RunMachineStore interface {
	// MachineTakes reports whether neither workspace nor any of members,
	// whose home or login a session would use, is kept off the machine.
	MachineTakes(ctx context.Context, machine domain.HostID, workspace domain.WorkspaceID, members ...domain.MemberID) (bool, error)
	// PlacedMachine is the machine run was given to, and "" for a session
	// of this server.
	PlacedMachine(ctx context.Context, run domain.RunID) (string, error)
	// MoveRunMachine gives run, whose machine from was removed or declared
	// lost, to the machine to. ErrConflict is a session given to another
	// machine, or one whose machine is neither: a machine that does not
	// answer is not lost.
	MoveRunMachine(ctx context.Context, run domain.RunID, from, to domain.HostID, now time.Time) error
	// SavedEnvironments is every member's saved environment and whose it
	// is, that of the member who launched a session last first.
	SavedEnvironments(ctx context.Context) ([]*SavedEnvironment, error)
	// MembersOnMachine lists whose homes the sessions on machine use,
	// including sessions whose VMs may be made there again.
	MembersOnMachine(ctx context.Context, machine domain.HostID) ([]domain.MemberID, error)
	// MachineReleased reports whether a session on workers is unplaced.
	MachineReleased(ctx context.Context, run domain.RunID) (bool, error)
	// HostSessions counts the sessions each joined machine has, or may
	// have, a VM of: one released from it is not counted.
	HostSessions(ctx context.Context) (map[domain.HostID]int, error)
}

// SavedEnvironment is the image a member's sessions start from.
type SavedEnvironment struct {
	Member domain.MemberID
	Image  string
}

var _ RunMachineStore = (*DB)(nil)

// ErrCarriedOnMachine refuses a new session given to a joined machine that
// is marked carried as its row is stored: no machine confines one yet.
var ErrCarriedOnMachine = errors.New("a carried session does not run on a joined machine")

// giveRunMachine stores the machine a session was launched on, once the
// transaction that makes its row has marked it carried or not.
func giveRunMachine(ctx context.Context, tx *sql.Tx, run domain.RunID, machine domain.HostID, at int64) error {
	err := notFoundOnZeroRows(tx.ExecContext(ctx,
		`INSERT INTO run_machines (run_id, machine, chosen_at) SELECT id, ?, ? FROM visible_runs WHERE id = ? AND carried_writer IS NULL`, machine, at, run))
	if errors.Is(err, ErrNotFound) {
		return ErrCarriedOnMachine
	}
	if err != nil {
		return fmt.Errorf("keep its machine: %w", mapConstraint(err, ErrNotFound))
	}
	return nil
}

func (d *DB) MachineTakes(ctx context.Context, machine domain.HostID, workspace domain.WorkspaceID, members ...domain.MemberID) (bool, error) {
	args := []any{machine, workspace}
	for _, m := range members {
		args = append(args, m)
	}
	var refused bool
	if err := d.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM host_workspaces WHERE host_id = ?1 AND refused = 1 AND workspace_id = ?2)
		 OR EXISTS (SELECT 1 FROM host_members WHERE host_id = ?1 AND refused = 1 AND member_id IN (NULL`+strings.Repeat(", ?", len(members))+`))`,
		args...).Scan(&refused); err != nil {
		return false, fmt.Errorf("store: read whose sessions machine %s takes: %w", machine, err)
	}
	return !refused, nil
}

func (d *DB) SavedEnvironments(ctx context.Context) ([]*SavedEnvironment, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT id, image FROM members WHERE image <> '' AND merged_into = ''
		 ORDER BY (SELECT MAX(created_at) FROM visible_runs WHERE member_id = members.id) DESC, id`)
	if err != nil {
		return nil, fmt.Errorf("store: list saved environments: %w", err)
	}
	return collect(rows, func(row interface{ Scan(...any) error }) (*SavedEnvironment, error) {
		e := &SavedEnvironment{}
		return e, row.Scan(&e.Member, &e.Image)
	})
}

func (d *DB) MembersOnMachine(ctx context.Context, machine domain.HostID) ([]domain.MemberID, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT DISTINCT COALESCE(NULLIF(r.home_member_id, ''), NULLIF(r.account_member_id, ''), r.member_id)
		 FROM run_machines m JOIN visible_runs r ON r.id = m.run_id WHERE m.machine = ? ORDER BY 1`, machine)
	if err != nil {
		return nil, fmt.Errorf("store: list the members with a session on machine %s: %w", machine, err)
	}
	ids, err := collect(rows, func(row interface{ Scan(...any) error }) (*domain.MemberID, error) {
		id := new(domain.MemberID)
		return id, row.Scan(id)
	})
	if err != nil {
		return nil, err
	}
	members := make([]domain.MemberID, len(ids))
	for i, id := range ids {
		members[i] = *id
	}
	return members, nil
}

func (d *DB) PlacedMachine(ctx context.Context, run domain.RunID) (string, error) {
	var machine string
	err := d.db.QueryRowContext(ctx, `SELECT machine FROM run_machines WHERE run_id = ?`, run).Scan(&machine)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("store: read the machine of session %s: %w", run, err)
	}
	return machine, nil
}

func (d *DB) MoveRunMachine(ctx context.Context, run domain.RunID, from, to domain.HostID, now time.Time) error {
	at, err := encodeTime(now)
	if err != nil {
		return fmt.Errorf("store: move session %s to another machine: %w", run, err)
	}
	err = notFoundOnZeroRows(d.db.ExecContext(ctx,
		`UPDATE run_machines SET machine = ?1, chosen_at = ?2 WHERE run_id = ?3 AND machine = ?4 AND machine != ?1
		 AND EXISTS (SELECT 1 FROM hosts h WHERE h.id = ?4 AND (h.removed_at IS NOT NULL OR h.lost_at IS NOT NULL))`,
		to, at, run, from))
	switch {
	case errors.Is(err, ErrNotFound):
		return fmt.Errorf("store: move session %s from machine %s: it is not there, or that machine is not gone: %w", run, from, ErrConflict)
	case err != nil:
		return fmt.Errorf("store: move session %s to machine %s: %w", run, to, mapConstraint(err, ErrNotFound))
	}
	return nil
}

func (d *DB) MachineReleased(ctx context.Context, run domain.RunID) (bool, error) {
	var released bool
	if err := d.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM worker_placements WHERE run_id = ? AND state = 'unplaced')`, run).Scan(&released); err != nil {
		return false, fmt.Errorf("store: check the release of session %s: %w", run, err)
	}
	return released, nil
}

func (d *DB) HostSessions(ctx context.Context) (map[domain.HostID]int, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT m.machine, COUNT(*) FROM run_machines m JOIN worker_placements p ON p.run_id = m.run_id
		 WHERE p.state != 'unplaced' GROUP BY m.machine`)
	if err != nil {
		return nil, fmt.Errorf("store: count the sessions of each machine: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	held := map[domain.HostID]int{}
	for rows.Next() {
		var (
			machine domain.HostID
			n       int
		)
		if err = rows.Scan(&machine, &n); err != nil {
			return nil, fmt.Errorf("store: count the sessions of each machine: %w", err)
		}
		held[machine] = n
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("store: count the sessions of each machine: %w", err)
	}
	return held, nil
}

// WorkerCaptureIntent identifies the release on the authenticated link.
// Epoch is the link's epoch, which can differ from the create's.
type WorkerCaptureIntent struct {
	ID, Team, Controller, Worker, CreateID string
	Run                                    domain.RunID
	Generation, Epoch                      int64
	Wake                                   uint64
}
