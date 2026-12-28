package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// CarryStore holds the facts of carried sessions: each sandbox's
// confinement, the lifts of a tree's merge floor, forwarded branches,
// refusals and the requests a carried session raises to its person.
type CarryStore interface {
	GetWorkspace(ctx context.Context, id domain.WorkspaceID) (*domain.Workspace, error)
	// CarryTreeOwner returns the root of run's session tree and the member
	// whose home the root uses: whose GitHub login forwards and merges.
	CarryTreeOwner(ctx context.Context, run domain.RunID) (root domain.RunID, owner domain.MemberID, err error)
	// Marked reports whether run's tree is carried for run's own member.
	Marked(ctx context.Context, run domain.RunID) (bool, error)
	// CarriedSince is when this database first ran under a server that
	// carries sessions.
	CarriedSince() time.Time
	// WroteCarried returns the tree owner what run writes is carried for:
	// the one recorded when its tree was carried, when it started in a
	// carried tree or under a confined parent, or when a sandbox of it
	// started confined; "" when it is not a carried session's.
	WroteCarried(ctx context.Context, run domain.RunID) (domain.MemberID, error)
	// PersonTitle reports whether title is one a member's message gave run.
	PersonTitle(ctx context.Context, run domain.RunID, title string) (bool, error)
	// BranchOf returns run's branch and how it was named, both "" for a
	// run that is gone.
	BranchOf(ctx context.Context, run domain.RunID) (string, domain.BranchSource, error)
	// CarryTree returns root and the attached runs of its tree.
	CarryTree(ctx context.Context, root domain.RunID) ([]domain.RunID, error)
	// GetPause returns member's Pause, nil when not paused.
	GetPause(ctx context.Context, member domain.MemberID) (*Pause, error)
	// InCarryScope reports whether run, or its tree's root, is carried or
	// started a sandbox confined; no statement.
	InCarryScope(run domain.RunID) bool
	// CarriesNothing reports whether nothing on the store is carried,
	// started confined or writes as carried; no statement.
	CarriesNothing() bool
	// GetScopePause returns the Pause of scope, nil when none holds.
	GetScopePause(ctx context.Context, scope string) (*ScopedPause, error)
	// SetUpAt returns when member set up their Assistant; ok is false
	// before they have.
	SetUpAt(ctx context.Context, member domain.MemberID) (at time.Time, ok bool, err error)
	// CarryRuleHolds reports whether the launch rule carries a launch
	// member makes for themselves in ws now; it writes nothing.
	CarryRuleHolds(ctx context.Context, member domain.MemberID, ws domain.WorkspaceID) (bool, error)

	RecordCarrySandbox(ctx context.Context, s CarrySandbox) error
	// NewestCarrySandbox returns run's newest sandbox, or ErrNotFound.
	NewestCarrySandbox(ctx context.Context, run domain.RunID) (CarrySandbox, error)
	MarkedCarryRuns(ctx context.Context) (map[domain.RunID]bool, error)
	// CarriedTreeOf returns member's row of run's tree, or ErrNotFound.
	CarriedTreeOf(ctx context.Context, member domain.MemberID, run domain.RunID) (*CarriedTree, error)

	LiftCarry(ctx context.Context, l CarryLift) error
	UndoCarryLift(ctx context.Context, member domain.MemberID, root domain.RunID, by domain.MemberID, device string, at time.Time, seen *int) error
	CarryLifted(ctx context.Context, member domain.MemberID, root domain.RunID) (CarryLift, bool, error)

	PutCarryForward(ctx context.Context, f CarryForward) error
	// GetCarryForward returns the forward of run's branch, or ErrNotFound.
	GetCarryForward(ctx context.Context, run domain.RunID, ws domain.WorkspaceID, branch string) (CarryForward, error)

	InsertCarryRefusal(ctx context.Context, r *CarryRefusal) error

	CreateCarryRequest(ctx context.Context, r *CarryRequest) error
	GetCarryRequest(ctx context.Context, id string) (*CarryRequest, error)
	// WaitingCarryRequest returns the waiting request with r's run,
	// workspace, kind, ref, repository and pull request number, or
	// ErrNotFound.
	WaitingCarryRequest(ctx context.Context, r CarryRequest) (*CarryRequest, error)
	// ReplaceCarryRequest withdraws waiting request old as replaced and
	// creates r in its place in one transaction.
	ReplaceCarryRequest(ctx context.Context, old string, r *CarryRequest, at time.Time) error
	// ReplaceCarryMerges withdraws, as result, the waiting merge requests
	// of r's run for r's pull request and creates r, in one transaction;
	// it returns the withdrawn requests.
	ReplaceCarryMerges(ctx context.Context, r *CarryRequest, result string, at time.Time) ([]CarryRequest, error)
	DecideCarryRequest(ctx context.Context, id, state string, by domain.MemberID, device string, at time.Time) error
	FinishCarryRequest(ctx context.Context, id, from, to, result string) error
	AllowedCarryRewrite(ctx context.Context, run domain.RunID, ws domain.WorkspaceID, repository, ref, old, new string, notBefore time.Time) (string, error)
	ConsumeCarryRewrite(ctx context.Context, run domain.RunID, ws domain.WorkspaceID, repository, ref, old, new string, notBefore time.Time) (string, error)
	// RaiseCarryStart stores start request r unless run's newest start
	// request waits for the same reason or was allowed at or after
	// notBefore and not taken: then r becomes that one. One that waits for
	// another reason is withdrawn as replaced and r, waiting since it, is
	// stored. It reports whether r was stored and the id it replaced.
	RaiseCarryStart(ctx context.Context, r *CarryRequest, notBefore time.Time) (bool, string, error)
	// ConsumeCarryStart marks done run's newest start request when it was
	// allowed at or after notBefore and returns its id, or "" when it was
	// not: an allowance a newer start request followed is never taken.
	ConsumeCarryStart(ctx context.Context, run domain.RunID, notBefore time.Time) (string, error)
	// FailCarryStart marks failed, with failed, the start request of run
	// its newest start took.
	FailCarryStart(ctx context.Context, run domain.RunID, failed string) error
	// NewestCarryStart returns run's newest start request raised at or
	// after since, in any state, or ErrNotFound.
	NewestCarryStart(ctx context.Context, run domain.RunID, since time.Time) (*CarryRequest, error)
	// WithdrawCarryStarts withdraws run's waiting and allowed start
	// requests and returns them.
	WithdrawCarryStarts(ctx context.Context, run domain.RunID, at time.Time) ([]CarryRequest, error)
	StaleCarryForcePushes(ctx context.Context, run domain.RunID, ws domain.WorkspaceID, ref string, at time.Time) ([]CarryRequest, error)
	WithdrawCarryRequests(ctx context.Context, run domain.RunID, at time.Time) ([]CarryRequest, error)
	// WithdrawCarryMerges withdraws run's waiting merge requests for pull
	// request number in repository, all but keep, and returns them.
	WithdrawCarryMerges(ctx context.Context, run domain.RunID, repository string, number int, keep, result string, at time.Time) ([]CarryRequest, error)
	CloseCarryLoginRequests(ctx context.Context, member domain.MemberID, at time.Time) ([]CarryRequest, error)
	// WaitingCarryRequestsOf returns the waiting requests of run, oldest
	// first; every run's when run is empty.
	WaitingCarryRequestsOf(ctx context.Context, run domain.RunID) ([]CarryRequest, error)
}

var _ CarryStore = (*DB)(nil)

// CarrySandbox is whether one sandbox of a run started confined; Reason is
// why a carried run's sandbox was not.
type CarrySandbox struct {
	RunID     domain.RunID
	Sandbox   string
	Confined  bool
	Reason    string
	StartedAt time.Time
}

// CarryLift is one lift of a tree's merge floor by the tree's owner.
// UndoneAt is zero while it holds. Seen, when set, is the version of the
// tree's mark the owner saw; LiftCarry writes nothing when it is no longer
// the tree's.
type CarryLift struct {
	MemberID     domain.MemberID
	RootRunID    domain.RunID
	LiftedAt     time.Time
	LiftedBy     domain.MemberID
	LiftedDevice string
	UndoneAt     time.Time
	UndoneBy     domain.MemberID
	UndoneDevice string
	Seen         *int
}

// checkSeen returns ErrCarryChanged when seen is set and is not the
// version of the mark member keeps for root, 0 for none.
func checkSeen(ctx context.Context, tx *sql.Tx, member domain.MemberID, root domain.RunID, seen *int) error {
	if seen == nil {
		return nil
	}
	var version int
	err := tx.QueryRowContext(ctx, `SELECT version FROM carried_trees WHERE member_id = ? AND root_run_id = ?`, member, root).Scan(&version)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("store: read the carried mark of %s: %w", root, err)
	}
	if version != *seen {
		return fmt.Errorf("store: carried mark of %s is at version %d, not %d: %w", root, version, *seen, ErrCarryChanged)
	}
	return nil
}

// advanceMark advances the version of the mark member keeps for root, the
// one revision a lift, its undo and a mark change each advance; a tree
// with no mark has none to advance.
func advanceMark(ctx context.Context, tx *sql.Tx, member domain.MemberID, root domain.RunID) error {
	if _, err := tx.ExecContext(ctx, `UPDATE carried_trees SET version = version + 1 WHERE member_id = ? AND root_run_id = ?`, member, root); err != nil {
		return fmt.Errorf("store: advance the carried mark of %s: %w", root, err)
	}
	return nil
}

// CarryForward is the last head the server forwarded for a run's branch.
type CarryForward struct {
	RunID       domain.RunID
	WorkspaceID domain.WorkspaceID
	Branch      string
	Repository  string
	Head        string
	ForwardedAt time.Time
}

// CarryRefusal is one refused action of a carried session. Kind is one of
// the carry_refusals CHECK values.
type CarryRefusal struct {
	ID          string
	RunID       domain.RunID
	TreeRoot    domain.RunID
	WorkspaceID domain.WorkspaceID
	Kind        string
	Ref         string
	Old         string
	New         string
	Message     string
	At          time.Time
}

// CarryRequest is one request a carried session raised to its person.
// Kind and State are carry_requests CHECK values.
type CarryRequest struct {
	ID            string
	RunID         domain.RunID
	WorkspaceID   domain.WorkspaceID
	Kind          string
	Ref           string
	Old           string
	New           string
	PRNumber      int
	Repository    string
	Head          string
	Base          string
	Login         string
	MergeMethod   string
	State         string
	CreatedAt     time.Time
	DecidedAt     time.Time
	DecidedBy     domain.MemberID
	DecidedDevice string
	Result        string
	// Pushes is how often a request to start a session was pushed to the
	// member it waits on, and FirstPushedAt when a device first took one;
	// zero before, and again once a member merge moves it to another.
	Pushes        int
	FirstPushedAt time.Time
	// Failed is, on a start request, the error of the start its owner
	// allowed that failed before it was raised; on a request taken by a
	// start that failed, that error.
	Failed string
}

func (d *DB) CarryTreeOwner(ctx context.Context, run domain.RunID) (domain.RunID, domain.MemberID, error) {
	var root domain.RunID
	var owner domain.MemberID
	err := d.db.QueryRowContext(ctx,
		`SELECT id, COALESCE(NULLIF(home_member_id, ''), member_id) FROM visible_runs
		WHERE id = COALESCE((SELECT root_run_id FROM run_children WHERE run_id = ?1 AND detached = 0), ?1)`,
		run).Scan(&root, &owner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrNotFound
	}
	if err != nil {
		return "", "", fmt.Errorf("store: read carry tree owner: %w", err)
	}
	return root, owner, nil
}

func (d *DB) CarryTree(ctx context.Context, root domain.RunID) ([]domain.RunID, error) {
	rows, err := d.db.QueryContext(ctx,
		`SELECT ?1 UNION ALL SELECT run_id FROM run_children WHERE root_run_id = ?1 AND run_id <> ?1 AND detached = 0`, root)
	if err != nil {
		return nil, fmt.Errorf("store: read carry tree: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var out []domain.RunID
	for rows.Next() {
		var id domain.RunID
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: read carry tree: %w", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read carry tree: %w", err)
	}
	return out, nil
}

// RecordCarrySandbox records s; a sandbox that started confined records,
// with it, its run's tree owner as the run's carried writer.
func (d *DB) RecordCarrySandbox(ctx context.Context, s CarrySandbox) error {
	err := d.carryTx(ctx, func(tx *sql.Tx, adds *scopeAdds) error {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO carry_sandboxes (run_id, sandbox, confined, reason, started_at) VALUES (?, ?, ?, ?, ?)`,
			s.RunID, s.Sandbox, s.Confined, s.Reason, s.StartedAt.UnixNano()); err != nil {
			return mapConstraint(err, ErrNotFound)
		}
		if !s.Confined {
			return nil
		}
		adds.run(s.RunID)
		return stamp(ctx, tx, adds, `UPDATE runs SET carried_writer = `+writerOwner+` WHERE id = ?1 AND carried_writer IS NULL RETURNING id, carried_writer`, s.RunID)
	})
	if err != nil {
		return fmt.Errorf("store: record carry sandbox: %w", err)
	}
	return nil
}

// MarkedCarryRuns returns every run with a sandbox row that is confined or
// names a reason, and whether one of its rows is confined.
func (d *DB) MarkedCarryRuns(ctx context.Context) (map[domain.RunID]bool, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT run_id, MAX(confined) FROM carry_sandboxes WHERE confined = 1 OR reason != '' GROUP BY run_id`)
	if err != nil {
		return nil, fmt.Errorf("store: read marked carry runs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	runs := map[domain.RunID]bool{}
	for rows.Next() {
		var (
			run      domain.RunID
			confined bool
		)
		if err = rows.Scan(&run, &confined); err != nil {
			return nil, fmt.Errorf("store: read marked carry runs: %w", err)
		}
		runs[run] = confined
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read marked carry runs: %w", err)
	}
	return runs, nil
}

func (d *DB) NewestCarrySandbox(ctx context.Context, run domain.RunID) (CarrySandbox, error) {
	s := CarrySandbox{RunID: run}
	var started int64
	err := d.db.QueryRowContext(ctx,
		`SELECT sandbox, confined, reason, started_at FROM carry_sandboxes
		WHERE run_id = ? ORDER BY started_at DESC, rowid DESC LIMIT 1`, run).
		Scan(&s.Sandbox, &s.Confined, &s.Reason, &started)
	if errors.Is(err, sql.ErrNoRows) {
		return CarrySandbox{}, ErrNotFound
	}
	if err != nil {
		return CarrySandbox{}, fmt.Errorf("store: read carry sandbox: %w", err)
	}
	s.StartedAt = time.Unix(0, started)
	return s, nil
}

const newestLiftQuery = `SELECT lifted_at, lifted_by, lifted_device, undone_at, undone_by, undone_device
	FROM carry_lifts WHERE member_id = ? AND root_run_id = ? ORDER BY lifted_at DESC LIMIT 1`

func scanLift(row interface{ Scan(...any) error }, l *CarryLift) error {
	var lifted int64
	var undone sql.NullInt64
	var undoneBy, undoneDevice sql.NullString
	if err := row.Scan(&lifted, &l.LiftedBy, &l.LiftedDevice, &undone, &undoneBy, &undoneDevice); err != nil {
		return err
	}
	l.LiftedAt = time.Unix(0, lifted)
	if undone.Valid {
		l.UndoneAt = time.Unix(0, undone.Int64)
	}
	l.UndoneBy, l.UndoneDevice = domain.MemberID(undoneBy.String), undoneDevice.String
	return nil
}

// LiftCarry writes a lift of root's merge floor. It returns ErrConflict
// when the tree is already lifted, and ErrCarryChanged as checkSeen does.
func (d *DB) LiftCarry(ctx context.Context, l CarryLift) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin carry lift: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err = checkSeen(ctx, tx, l.MemberID, l.RootRunID, l.Seen); err != nil {
		return err
	}
	var newest CarryLift
	err = scanLift(tx.QueryRowContext(ctx, newestLiftQuery, l.MemberID, l.RootRunID), &newest)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return fmt.Errorf("store: read carry lift: %w", err)
	case newest.UndoneAt.IsZero():
		return fmt.Errorf("store: carry lift: %w: already lifted", ErrConflict)
	case !l.LiftedAt.After(newest.LiftedAt):
		l.LiftedAt = newest.LiftedAt.Add(time.Nanosecond)
	}
	if _, err = tx.ExecContext(ctx,
		`INSERT INTO carry_lifts (member_id, root_run_id, lifted_at, lifted_by, lifted_device) VALUES (?, ?, ?, ?, ?)`,
		l.MemberID, l.RootRunID, l.LiftedAt.UnixNano(), l.LiftedBy, l.LiftedDevice); err != nil {
		return fmt.Errorf("store: carry lift: %w", mapConstraint(err, ErrNotFound))
	}
	if err = advanceMark(ctx, tx, l.MemberID, l.RootRunID); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: commit carry lift: %w", err)
	}
	return nil
}

// UndoCarryLift ends root's lift. It returns ErrNotFound when the tree is
// not lifted, and ErrCarryChanged as checkSeen does for seen.
func (d *DB) UndoCarryLift(ctx context.Context, member domain.MemberID, root domain.RunID, by domain.MemberID, device string, at time.Time, seen *int) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin undo carry lift: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err = checkSeen(ctx, tx, member, root, seen); err != nil {
		return err
	}
	err = notFoundOnZeroRows(tx.ExecContext(ctx,
		`UPDATE carry_lifts SET undone_at = ?, undone_by = ?, undone_device = ?
		WHERE member_id = ? AND root_run_id = ? AND undone_at IS NULL
			AND lifted_at = (SELECT MAX(lifted_at) FROM carry_lifts WHERE member_id = ? AND root_run_id = ?)`,
		at.UnixNano(), by, device, member, root, member, root))
	if errors.Is(err, ErrNotFound) {
		return err
	}
	if err != nil {
		return fmt.Errorf("store: undo carry lift: %w", err)
	}
	if err = advanceMark(ctx, tx, member, root); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: commit undo carry lift: %w", err)
	}
	return nil
}

// CarryLifted returns root's newest lift and whether it holds.
func (d *DB) CarryLifted(ctx context.Context, member domain.MemberID, root domain.RunID) (CarryLift, bool, error) {
	l := CarryLift{MemberID: member, RootRunID: root}
	err := scanLift(d.db.QueryRowContext(ctx, newestLiftQuery, member, root), &l)
	if errors.Is(err, sql.ErrNoRows) {
		return CarryLift{}, false, nil
	}
	if err != nil {
		return CarryLift{}, false, fmt.Errorf("store: read carry lift: %w", err)
	}
	return l, l.UndoneAt.IsZero(), nil
}

func (d *DB) PutCarryForward(ctx context.Context, f CarryForward) error {
	_, err := d.db.ExecContext(ctx,
		`INSERT INTO carry_forwards (run_id, workspace_id, branch, repository, head, forwarded_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (run_id, workspace_id, branch) DO UPDATE SET
			repository = excluded.repository, head = excluded.head, forwarded_at = excluded.forwarded_at`,
		f.RunID, f.WorkspaceID, f.Branch, f.Repository, f.Head, f.ForwardedAt.UnixNano())
	if err != nil {
		return fmt.Errorf("store: record carry forward: %w", err)
	}
	return nil
}

func (d *DB) GetCarryForward(ctx context.Context, run domain.RunID, ws domain.WorkspaceID, branch string) (CarryForward, error) {
	f := CarryForward{RunID: run, WorkspaceID: ws, Branch: branch}
	var at int64
	err := d.db.QueryRowContext(ctx,
		`SELECT repository, head, forwarded_at FROM carry_forwards WHERE run_id = ? AND workspace_id = ? AND branch = ?`,
		run, ws, branch).Scan(&f.Repository, &f.Head, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return CarryForward{}, ErrNotFound
	}
	if err != nil {
		return CarryForward{}, fmt.Errorf("store: read carry forward: %w", err)
	}
	f.ForwardedAt = time.Unix(0, at)
	return f, nil
}

// InsertCarryRefusal writes r and sets its ID.
func (d *DB) InsertCarryRefusal(ctx context.Context, r *CarryRefusal) error {
	id, err := newID("crf")
	if err != nil {
		return err
	}
	if _, err = d.db.ExecContext(ctx,
		`INSERT INTO carry_refusals (id, run_id, tree_root, workspace_id, kind, ref, old, new, message, at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, r.RunID, r.TreeRoot, r.WorkspaceID, r.Kind, r.Ref, r.Old, r.New, r.Message, r.At.UnixNano()); err != nil {
		return fmt.Errorf("store: record carry refusal: %w", err)
	}
	r.ID = id
	return nil
}

const carryRequestColumns = `id, run_id, workspace_id, kind, ref, old, new, pr_number,
	repository, head, base, login, merge_method, state,
	created_at, decided_at, decided_by, decided_device, result, pushes, first_pushed_at, failed`

func scanCarryRequest(row interface{ Scan(...any) error }) (*CarryRequest, error) {
	var r CarryRequest
	var created int64
	var decided, first sql.NullInt64
	var by, device sql.NullString
	if err := row.Scan(&r.ID, &r.RunID, &r.WorkspaceID, &r.Kind, &r.Ref, &r.Old, &r.New, &r.PRNumber,
		&r.Repository, &r.Head, &r.Base, &r.Login, &r.MergeMethod, &r.State,
		&created, &decided, &by, &device, &r.Result, &r.Pushes, &first, &r.Failed); err != nil {
		return nil, err
	}
	r.CreatedAt = time.Unix(0, created)
	if decided.Valid {
		r.DecidedAt = time.Unix(0, decided.Int64)
	}
	if first.Valid {
		r.FirstPushedAt = time.Unix(0, first.Int64)
	}
	r.DecidedBy, r.DecidedDevice = domain.MemberID(by.String), device.String
	return &r, nil
}

func (d *DB) queryCarryRequests(ctx context.Context, op, query string, args ...any) ([]CarryRequest, error) {
	rows, err := d.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: %s: %w", op, err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var out []CarryRequest
	for rows.Next() {
		r, err := scanCarryRequest(rows)
		if err != nil {
			return nil, fmt.Errorf("store: %s: %w", op, err)
		}
		out = append(out, *r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: %s: %w", op, err)
	}
	return out, nil
}

// CreateCarryRequest writes r as waiting and sets its ID, which starts
// with "carry-".
func (d *DB) CreateCarryRequest(ctx context.Context, r *CarryRequest) error {
	return insertCarryRequest(ctx, d.db, r)
}

// ReplaceCarryRequest withdraws waiting request old as replaced and creates
// r in its place, together. A request decided meanwhile stays as decided.
func (d *DB) ReplaceCarryRequest(ctx context.Context, old string, r *CarryRequest, at time.Time) error {
	return d.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`UPDATE carry_requests SET state = 'withdrawn', result = 'replaced', decided_at = ? WHERE id = ? AND state = 'waiting'`,
			at.UnixNano(), old); err != nil {
			return fmt.Errorf("store: withdraw carry request: %w", err)
		}
		return insertCarryRequest(ctx, tx, r)
	})
}

func (d *DB) ReplaceCarryMerges(ctx context.Context, r *CarryRequest, result string, at time.Time) ([]CarryRequest, error) {
	var gone []CarryRequest
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `UPDATE carry_requests SET state = 'withdrawn', result = ?, decided_at = ?
			WHERE run_id = ? AND kind = 'merge' AND state = 'waiting' AND repository = ? AND pr_number = ?
			RETURNING `+carryRequestColumns, result, at.UnixNano(), r.RunID, r.Repository, r.PRNumber)
		if err != nil {
			return fmt.Errorf("store: withdraw carry merge requests: %w", err)
		}
		defer rows.Close() //nolint:errcheck // closed again after the scan
		for rows.Next() {
			w, serr := scanCarryRequest(rows)
			if serr != nil {
				return fmt.Errorf("store: withdraw carry merge requests: %w", serr)
			}
			gone = append(gone, *w)
		}
		if err = rows.Err(); err != nil {
			return fmt.Errorf("store: withdraw carry merge requests: %w", err)
		}
		if err = rows.Close(); err != nil {
			return fmt.Errorf("store: withdraw carry merge requests: %w", err)
		}
		return insertCarryRequest(ctx, tx, r)
	})
	if err != nil {
		return nil, err
	}
	return gone, nil
}

func insertCarryRequest(ctx context.Context, db interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}, r *CarryRequest) error {
	id, err := newID("carry")
	if err != nil {
		return err
	}
	if _, err = db.ExecContext(ctx,
		`INSERT INTO carry_requests (id, run_id, workspace_id, kind, ref, old, new, pr_number,
			repository, head, base, login, merge_method, state, created_at, result, failed)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'waiting', ?, ?, ?)`,
		id, r.RunID, r.WorkspaceID, r.Kind, r.Ref, r.Old, r.New, r.PRNumber,
		r.Repository, r.Head, r.Base, r.Login, r.MergeMethod, r.CreatedAt.UnixNano(), r.Result, r.Failed); err != nil {
		return fmt.Errorf("store: create carry request: %w", err)
	}
	r.ID, r.State = id, "waiting"
	return nil
}

func (d *DB) GetCarryRequest(ctx context.Context, id string) (*CarryRequest, error) {
	r, err := scanCarryRequest(d.db.QueryRowContext(ctx,
		`SELECT `+carryRequestColumns+` FROM carry_requests WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: read carry request: %w", err)
	}
	return r, nil
}

// WaitingCarryRequest returns run's waiting request of kind for ref, or
// ErrNotFound.
func (d *DB) WaitingCarryRequest(ctx context.Context, key CarryRequest) (*CarryRequest, error) {
	r, err := scanCarryRequest(d.db.QueryRowContext(ctx,
		`SELECT `+carryRequestColumns+` FROM carry_requests
		WHERE run_id = ? AND workspace_id = ? AND state = 'waiting' AND kind = ? AND ref = ? AND repository = ? AND pr_number = ?
		ORDER BY created_at DESC LIMIT 1`,
		key.RunID, key.WorkspaceID, key.Kind, key.Ref, key.Repository, key.PRNumber))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: read carry request: %w", err)
	}
	return r, nil
}

// DecideCarryRequest moves a waiting request to state. It returns
// ErrNotFound for an unknown id and ErrConflict when the request no longer
// waits.
func (d *DB) DecideCarryRequest(ctx context.Context, id, state string, by domain.MemberID, device string, at time.Time) error {
	err := notFoundOnZeroRows(d.db.ExecContext(ctx,
		`UPDATE carry_requests SET state = ?, decided_at = ?, decided_by = ?, decided_device = ?
		WHERE id = ? AND state = 'waiting'`, state, at.UnixNano(), by, device, id))
	if errors.Is(err, ErrNotFound) {
		return d.carryRequestMissed(ctx, id)
	}
	if err != nil {
		return fmt.Errorf("store: decide carry request: %w", err)
	}
	return nil
}

// FinishCarryRequest moves a request in state from to state to with its
// result, with the same errors as DecideCarryRequest.
func (d *DB) FinishCarryRequest(ctx context.Context, id, from, to, result string) error {
	err := notFoundOnZeroRows(d.db.ExecContext(ctx,
		`UPDATE carry_requests SET state = ?, result = ? WHERE id = ? AND state = ?`, to, result, id, from))
	if errors.Is(err, ErrNotFound) {
		return d.carryRequestMissed(ctx, id)
	}
	if err != nil {
		return fmt.Errorf("store: finish carry request: %w", err)
	}
	return nil
}

func (d *DB) carryRequestMissed(ctx context.Context, id string) error {
	r, err := d.GetCarryRequest(ctx, id)
	if err != nil {
		return err
	}
	return fmt.Errorf("store: carry request %s is %s: %w", id, r.State, ErrConflict)
}

const allowedCarryRewrite = `SELECT id FROM carry_requests
	WHERE run_id = ? AND workspace_id = ? AND kind = 'force_push' AND state = 'allowed'
		AND repository = ? AND ref = ? AND old = ? AND new = ? AND decided_at >= ?
	ORDER BY decided_at DESC LIMIT 1`

// AllowedCarryRewrite returns the id of an allowed force-push request of
// run that names exactly repository, ref, old and new and was allowed at or after
// notBefore; "" when there is none.
func (d *DB) AllowedCarryRewrite(ctx context.Context, run domain.RunID, ws domain.WorkspaceID, repository, ref, old, new string, notBefore time.Time) (string, error) {
	return d.carryRewrite(ctx, "read allowed carry rewrite", allowedCarryRewrite, run, ws, repository, ref, old, new, notBefore)
}

// ConsumeCarryRewrite marks done the request AllowedCarryRewrite returns
// and returns its id; "" when there is none.
func (d *DB) ConsumeCarryRewrite(ctx context.Context, run domain.RunID, ws domain.WorkspaceID, repository, ref, old, new string, notBefore time.Time) (string, error) {
	return d.carryRewrite(ctx, "consume carry rewrite",
		`UPDATE carry_requests SET state = 'done', result = 'pushed' WHERE id = (`+allowedCarryRewrite+`) RETURNING id`,
		run, ws, repository, ref, old, new, notBefore)
}

func (d *DB) carryRewrite(ctx context.Context, what, query string, run domain.RunID, ws domain.WorkspaceID, repository, ref, old, new string, notBefore time.Time) (string, error) {
	var id string
	err := d.db.QueryRowContext(ctx, query, run, ws, repository, ref, old, new, notBefore.UnixNano()).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("store: %s: %w", what, err)
	}
	return id, nil
}

func (d *DB) ConsumeCarryStart(ctx context.Context, run domain.RunID, notBefore time.Time) (string, error) {
	var id string
	err := d.db.QueryRowContext(ctx,
		`UPDATE carry_requests SET state = 'done', result = 'started' WHERE id = (`+newestStart+`)
			AND state = 'allowed' AND decided_at >= ?2 RETURNING id`, run, notBefore.UnixNano()).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("store: consume carry start: %w", err)
	}
	return id, nil
}

// newestStart selects the id of run ?1's newest start request, the one a
// start takes and a new start request reuses.
const newestStart = `SELECT id FROM carry_requests WHERE run_id = ?1 AND kind = 'unconfined_start'
	ORDER BY created_at DESC, rowid DESC LIMIT 1`

// RaiseCarryStart is CarryStore.RaiseCarryStart, in one transaction.
func (d *DB) RaiseCarryStart(ctx context.Context, r *CarryRequest, notBefore time.Time) (bool, string, error) {
	stored, replaced := false, ""
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		current, err := scanCarryRequest(tx.QueryRowContext(ctx,
			`SELECT `+carryRequestColumns+` FROM carry_requests WHERE id = (`+newestStart+`)
			AND (state = 'waiting' OR state = 'allowed' AND decided_at >= ?2)`, r.RunID, notBefore.UnixNano()))
		switch {
		case err == nil && current.State == "waiting" && current.Result != r.Result:
			if _, err = tx.ExecContext(ctx, `UPDATE carry_requests SET state = 'withdrawn', result = 'replaced', decided_at = ? WHERE id = ?`,
				r.CreatedAt.UnixNano(), current.ID); err != nil {
				return err
			}
			replaced, r.CreatedAt = current.ID, current.CreatedAt
		case err == nil:
			*r = *current
			return nil
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		stored = true
		return insertCarryRequest(ctx, tx, r)
	})
	if err != nil {
		return false, "", fmt.Errorf("store: raise carry start request: %w", err)
	}
	return stored, replaced, nil
}

func (d *DB) FailCarryStart(ctx context.Context, run domain.RunID, failed string) error {
	if _, err := d.db.ExecContext(ctx,
		`UPDATE carry_requests SET state = 'failed', failed = ? WHERE id = (
			SELECT id FROM carry_requests WHERE run_id = ? AND kind = 'unconfined_start' AND state = 'done'
			ORDER BY decided_at DESC, rowid DESC LIMIT 1)`, failed, run); err != nil {
		return fmt.Errorf("store: mark the taken carry start failed: %w", err)
	}
	return nil
}

func (d *DB) NewestCarryStart(ctx context.Context, run domain.RunID, since time.Time) (*CarryRequest, error) {
	r, err := scanCarryRequest(d.db.QueryRowContext(ctx,
		`SELECT `+carryRequestColumns+` FROM carry_requests
		WHERE run_id = ? AND kind = 'unconfined_start' AND created_at >= ?
		ORDER BY created_at DESC, rowid DESC LIMIT 1`, run, since.UnixNano()))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: read the newest carry start request: %w", err)
	}
	return r, nil
}

// SetCarryRequestPushes records that request id was pushed pushes times,
// the first at first; a count already that high stays, and so does a
// first time already kept.
func (d *DB) SetCarryRequestPushes(ctx context.Context, id string, pushes int, first time.Time) error {
	if _, err := d.db.ExecContext(ctx,
		`UPDATE carry_requests SET pushes = ?1, first_pushed_at = COALESCE(first_pushed_at, ?2) WHERE id = ?3 AND pushes < ?1`,
		pushes, first.UnixNano(), id); err != nil {
		return fmt.Errorf("store: record the pushes of carry request %s: %w", id, err)
	}
	return nil
}

// StaleCarryForcePushes withdraws run's waiting or allowed force-push
// requests for ref as stale and returns them.
func (d *DB) StaleCarryForcePushes(ctx context.Context, run domain.RunID, ws domain.WorkspaceID, ref string, at time.Time) ([]CarryRequest, error) {
	return d.queryCarryRequests(ctx, "stale carry force pushes",
		`UPDATE carry_requests SET state = 'withdrawn', result = 'stale', decided_at = COALESCE(decided_at, ?)
		WHERE run_id = ? AND workspace_id = ? AND kind = 'force_push' AND ref = ? AND state IN ('waiting', 'allowed')
		RETURNING `+carryRequestColumns, at.UnixNano(), run, ws, ref)
}

// WithdrawCarryRequests withdraws run's waiting and allowed requests as
// closed and returns them.
func (d *DB) WithdrawCarryRequests(ctx context.Context, run domain.RunID, at time.Time) ([]CarryRequest, error) {
	return d.queryCarryRequests(ctx, "withdraw carry requests",
		`UPDATE carry_requests SET state = 'withdrawn', result = 'closed', decided_at = COALESCE(decided_at, ?)
		WHERE run_id = ? AND state IN ('waiting', 'allowed')
		RETURNING `+carryRequestColumns, at.UnixNano(), run)
}

func (d *DB) WithdrawCarryStarts(ctx context.Context, run domain.RunID, at time.Time) ([]CarryRequest, error) {
	return d.queryCarryRequests(ctx, "withdraw carry start requests",
		`UPDATE carry_requests SET state = 'withdrawn', decided_at = COALESCE(decided_at, ?)
		WHERE run_id = ? AND kind = 'unconfined_start' AND state IN ('waiting', 'allowed')
		RETURNING `+carryRequestColumns, at.UnixNano(), run)
}

func (d *DB) WithdrawCarryMerges(ctx context.Context, run domain.RunID, repository string, number int, keep, result string, at time.Time) ([]CarryRequest, error) {
	return d.queryCarryRequests(ctx, "withdraw carry merge requests",
		`UPDATE carry_requests SET state = 'withdrawn', result = ?, decided_at = ?
		WHERE run_id = ? AND kind = 'merge' AND state = 'waiting' AND repository = ? AND pr_number = ? AND id != ?
		RETURNING `+carryRequestColumns, result, at.UnixNano(), run, repository, number, keep)
}

// CloseCarryLoginRequests marks done the waiting GitHub login requests of
// the runs whose tree's owner is member and returns them.
func (d *DB) CloseCarryLoginRequests(ctx context.Context, member domain.MemberID, at time.Time) ([]CarryRequest, error) {
	return d.queryCarryRequests(ctx, "close carry login requests",
		`UPDATE carry_requests SET state = 'done', result = 'connected', decided_at = ?
		WHERE kind = 'github_login' AND state = 'waiting' AND run_id IN (
			SELECT r.id FROM visible_runs r
			LEFT JOIN run_children c ON c.run_id = r.id AND c.detached = 0
			JOIN visible_runs root ON root.id = COALESCE(c.root_run_id, r.id)
			WHERE COALESCE(NULLIF(root.home_member_id, ''), root.member_id) = ?)
		RETURNING `+carryRequestColumns, at.UnixNano(), member)
}

func (d *DB) WaitingCarryRequestsOf(ctx context.Context, run domain.RunID) ([]CarryRequest, error) {
	return d.queryCarryRequests(ctx, "read waiting carry requests",
		`SELECT `+carryRequestColumns+` FROM carry_requests
		WHERE state = 'waiting' AND (?1 = '' OR run_id = ?1) ORDER BY created_at, id`, run)
}
