package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// The states of a carried tree, where its mark came from, and the audit
// method of each change.
const (
	CarriedCarried   = "carried"
	CarriedAskFirst  = "ask_first"
	CarriedTakenOver = "taken_over"

	CarrySourceLaunch   = "launch"
	CarrySourceAdopt    = "adopt"
	CarrySourcePerson   = "person"
	CarrySourceProposal = "proposal"

	AuditCarrySet = "assistant.carry.set"
)

// ErrCarryTransition is a change of a carried tree's state that is not
// allowed from its current state.
var ErrCarryTransition = errors.New("store: carried tree state change not allowed")

// ErrCarryNotOwn is a change of a carried tree by a member whose own
// session, of their own home and not waiting to be adopted, its root or
// the named session is not.
var ErrCarryNotOwn = errors.New("store: not the member's own session tree")

// CarryAdoptError names the first session AdoptCarriedTrees cannot carry.
type CarryAdoptError struct{ Run domain.RunID }

func (e *CarryAdoptError) Error() string {
	return fmt.Sprintf("session %s is not a live session of yours that nobody carries", e.Run)
}

// CarriedTree is a member's mark on a session tree, by its root. Version
// counts its changes; GrantID and GrantVersion are the member's grant in
// the workspace when the mark was set at launch.
type CarriedTree struct {
	MemberID     domain.MemberID
	RootRunID    domain.RunID
	WorkspaceID  domain.WorkspaceID
	State        string
	Source       string
	SetBy        string
	SetDevice    string
	SetAt        time.Time
	GrantID      string
	GrantVersion int
	Version      int
}

// CarryLaunch decides, in the transaction that inserts root run r, whether
// r is carried from its launch, and with which of the member's grants.
// CarriedAtLaunch also asks it, in a read-only transaction, before r is
// inserted and while r has no ID.
type CarryLaunch func(ctx context.Context, tx *sql.Tx, r *domain.Run) (grantID string, grantVersion int, ok bool, err error)

type launchMark struct{ f atomic.Pointer[CarryLaunch] }

// SetCarryLaunch sets what marks a root run carried as it is inserted; nil
// marks none.
func (d *DB) SetCarryLaunch(f CarryLaunch) {
	if f == nil {
		d.launch.f.Store(nil)
		return
	}
	d.launch.f.Store(&f)
}

// launchFor returns the launch rule for r, nil when there is none or r is
// not a session its own member launched for themselves.
func (d *DB) launchFor(r *domain.Run) *CarryLaunch {
	if r.Spare || r.AdoptionNeeded || cmp.Or(r.HomeMemberID, r.MemberID) != r.MemberID {
		return nil
	}
	return d.launch.f.Load()
}

// CarriedAtLaunch reports whether the launch rule marks root run r carried
// when it is inserted now. r is not inserted yet and has no ID.
func (d *DB) CarriedAtLaunch(ctx context.Context, r *domain.Run) (bool, error) {
	f := d.launchFor(r)
	if f == nil {
		return false, nil
	}
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return false, fmt.Errorf("store: decide whether a launch is carried: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	_, _, ok, err := (*f)(ctx, tx, r)
	if err != nil {
		return false, fmt.Errorf("store: decide whether a launch is carried: %w", err)
	}
	return ok, nil
}

// markCarriedAtLaunch marks r's tree carried when r is a root its own
// member launched for themselves and the launch rule says so.
func (d *DB) markCarriedAtLaunch(ctx context.Context, tx *sql.Tx, r *domain.Run) error {
	f := d.launchFor(r)
	if f == nil {
		return nil
	}
	var child bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM run_children WHERE run_id = ?)`, r.ID).Scan(&child); err != nil {
		return fmt.Errorf("store: read whether %s is a subsession: %w", r.ID, err)
	}
	if child {
		return nil
	}
	grant, version, ok, err := (*f)(ctx, tx, r)
	if err != nil || !ok {
		return err
	}
	d.scope.add(r.ID)
	t := CarriedTree{MemberID: r.MemberID, RootRunID: r.ID, WorkspaceID: r.WorkspaceID, State: CarriedCarried,
		Source: CarrySourceLaunch, SetBy: CarrySourceLaunch, SetAt: time.Now(), GrantID: grant, GrantVersion: version, Version: 1}
	if err = insertCarriedTree(ctx, tx, &t); err != nil {
		return err
	}
	return addAudit(ctx, tx, carryAudit(&t, ""))
}

// markedRun is whether the run bound as ?1 is of a tree carried for its own
// member (Marked).
const markedRun = `EXISTS (
		SELECT 1 FROM carried_trees ct JOIN visible_runs r ON r.id = ?1
		WHERE ct.root_run_id = COALESCE((SELECT root_run_id FROM run_children WHERE run_id = ?1 AND detached = 0), ?1)
		AND ct.member_id = r.member_id AND COALESCE(NULLIF(r.home_member_id, ''), r.member_id) = r.member_id
		AND r.adoption_needed = 0 AND ct.state IN ('carried', 'ask_first'))`

// Marked reports whether run's tree is carried for run's own member:
// its root's row is carried or asks first, whether lifted or not, run is
// that member's own and was not handed to them.
func (d *DB) Marked(ctx context.Context, run domain.RunID) (bool, error) {
	var marked bool
	if err := d.db.QueryRowContext(ctx, `SELECT `+markedRun, run).Scan(&marked); err != nil {
		return false, fmt.Errorf("store: read the carried mark of %s: %w", run, err)
	}
	return marked, nil
}

// WroteCarried returns the member whose agents, with the sessions of its
// tree, read what run writes: the tree owner it first wrote for while
// carried, which stays whatever its tree's mark or owner becomes, else its
// tree's owner while its tree is carried (Marked); "" when what run
// writes is not a carried session's.
func (d *DB) WroteCarried(ctx context.Context, run domain.RunID) (domain.MemberID, error) {
	var owner domain.MemberID
	if err := d.db.QueryRowContext(ctx, `SELECT COALESCE((SELECT carried_writer FROM visible_runs WHERE id = ?1),
		CASE WHEN `+markedRun+` THEN (`+treeOwner+`) END, '')`, run).Scan(&owner); err != nil {
		return "", fmt.Errorf("store: read whether %s writes as a carried session: %w", run, err)
	}
	return owner, nil
}

// treeOwner is the owner of the tree of the run bound as ?1, as
// CarryTreeOwner reads it.
const treeOwner = `SELECT COALESCE(NULLIF(o.home_member_id, ''), o.member_id) FROM visible_runs o
		WHERE o.id = COALESCE((SELECT root_run_id FROM run_children WHERE run_id = ?1 AND detached = 0), ?1)`

// noteCarriedWrite records, as run writes, the owner of its tree when it
// first writes as a carried session: its tree is carried (Marked) or its
// newest sandbox started confined. Every write of text a reader reads
// calls it in the write's own transaction; it runs no statement for a run
// outside DB.scope.
func (d *DB) noteCarriedWrite(ctx context.Context, q execer, run domain.RunID) error {
	if run == "" || !d.scope.holds(run) {
		return nil
	}
	if _, err := q.ExecContext(ctx, `UPDATE runs SET carried_writer = (`+treeOwner+`) WHERE id = ?1 AND carried_writer IS NULL AND (`+markedRun+`
		OR COALESCE((SELECT confined FROM carry_sandboxes WHERE run_id = ?1 ORDER BY started_at DESC, rowid DESC LIMIT 1), 0) = 1)`,
		run); err != nil {
		return fmt.Errorf("store: record that %s writes as a carried session: %w", run, err)
	}
	return nil
}

// carryScope is the sessions whose writes can be a carried session's: the
// roots of trees carried on this database, with the runs a sandbox started
// confined, and the root of each subsession. A run outside it runs no
// carry statement as it writes (noteCarriedWrite). Entries are only added:
// a run in it whose tree stopped being carried runs the statement, which
// then records nothing.
type carryScope struct {
	mu    sync.RWMutex
	runs  map[domain.RunID]bool
	roots map[domain.RunID]domain.RunID
}

func (c *carryScope) add(run domain.RunID) {
	c.mu.Lock()
	c.runs[run] = true
	c.mu.Unlock()
}

func (c *carryScope) child(run, root domain.RunID) {
	c.mu.Lock()
	c.roots[run] = root
	c.mu.Unlock()
}

func (c *carryScope) holds(run domain.RunID) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.runs[run] {
		return true
	}
	root, ok := c.roots[run]
	return ok && c.runs[root]
}

func newCarryScope() *carryScope {
	return &carryScope{runs: map[domain.RunID]bool{}, roots: map[domain.RunID]domain.RunID{}}
}

// readCarryScope reads the carryScope of db.
func readCarryScope(db *sql.DB) (*carryScope, error) {
	c := newCarryScope()
	rows, err := db.Query(`SELECT root_run_id, '' FROM carried_trees WHERE state IN ('carried', 'ask_first')
		UNION SELECT run_id, '' FROM carry_sandboxes WHERE confined = 1
		UNION ALL SELECT run_id, root_run_id FROM run_children WHERE detached = 0`)
	if err != nil {
		return nil, fmt.Errorf("read the sessions that can write as carried: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	for rows.Next() {
		var run, root domain.RunID
		if err = rows.Scan(&run, &root); err != nil {
			return nil, fmt.Errorf("read the sessions that can write as carried: %w", err)
		}
		if root == "" {
			c.runs[run] = true
		} else {
			c.roots[run] = root
		}
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("read the sessions that can write as carried: %w", err)
	}
	return c, nil
}

// carriedWriter reports whether run writes as a carried session: its tree
// is carried (Marked), or its newest sandbox started confined.
func (d *DB) carriedWriter(ctx context.Context, run domain.RunID) (bool, error) {
	marked, err := d.Marked(ctx, run)
	if err != nil || marked {
		return marked, err
	}
	sb, err := d.NewestCarrySandbox(ctx, run)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return sb.Confined, err
}

// PersonTitle reports whether title is the title a member's message gives
// run, a session launched without a task: the first line that is not
// blank of a message a member sent it, whole or cut short and ended with
// "…".
func (d *DB) PersonTitle(ctx context.Context, run domain.RunID, title string) (bool, error) {
	cut := strings.TrimSuffix(title, "…")
	if strings.TrimSpace(cut) == "" {
		return false, nil
	}
	rows, err := d.db.QueryContext(ctx, `SELECT m.body FROM room_messages m JOIN visible_runs r ON r.id = m.run_id
		WHERE m.run_id = ? AND r.task = '' AND m.via <> ? AND m.kind IN ('comment', 'steer_request', 'reply')
		AND instr(m.body, ?) > 0`, run, domain.ViaAgentMail, cut)
	if err != nil {
		return false, fmt.Errorf("store: read the messages that title %s: %w", run, err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	for rows.Next() {
		var body string
		if err = rows.Scan(&body); err != nil {
			return false, fmt.Errorf("store: read the messages that title %s: %w", run, err)
		}
		var line string
		for l := range strings.Lines(body) {
			if line = strings.TrimSpace(l); line != "" {
				break
			}
		}
		if line == title || (cut != title && strings.HasPrefix(line, cut)) {
			return true, nil
		}
	}
	if err = rows.Err(); err != nil {
		return false, fmt.Errorf("store: read the messages that title %s: %w", run, err)
	}
	return false, nil
}

// CarriedTreeOf returns the row of run's tree for member, or ErrNotFound.
func (d *DB) CarriedTreeOf(ctx context.Context, member domain.MemberID, run domain.RunID) (*CarriedTree, error) {
	return getCarriedTree(ctx, d.db, member, run)
}

// CarryWrite is a person's change of a carried tree: To is the new state,
// Version the version they saw (0 for no row).
type CarryWrite struct {
	Member  domain.MemberID
	Run     domain.RunID
	To      string
	Source  string
	Device  string
	Version int
	At      time.Time
}

// SetCarriedTree applies w to the tree of w.Run and returns the row. It
// returns the current row with ErrConflict when w.Version is not its
// version, ErrCarryTransition when the state cannot change to w.To, and
// ErrCarryNotOwn when w.Run or its tree's root is not w.Member's own.
func (d *DB) SetCarriedTree(ctx context.Context, w CarryWrite) (*CarriedTree, error) {
	var out *CarriedTree
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		var own bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM visible_runs WHERE id = ?1) AND NOT EXISTS (
			SELECT 1 FROM visible_runs o WHERE o.id IN (?1, COALESCE((SELECT root_run_id FROM run_children WHERE run_id = ?1 AND detached = 0), ?1))
			AND (o.member_id <> ?2 OR COALESCE(NULLIF(o.home_member_id, ''), o.member_id) <> ?2 OR o.adoption_needed <> 0))`,
			w.Run, w.Member).Scan(&own); err != nil {
			return fmt.Errorf("store: read whose session %s is: %w", w.Run, err)
		}
		if !own {
			return ErrCarryNotOwn
		}
		cur, err := getCarriedTree(ctx, tx, w.Member, w.Run)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		from, version := "", 0
		if cur != nil {
			from, version = cur.State, cur.Version
		}
		if version != w.Version {
			out = cur
			return ErrConflict
		}
		if !carryTransition(from, w.To) {
			out = cur
			return fmt.Errorf("%w: %s cannot change to %s", ErrCarryTransition, CarryStateWords(from), CarryStateWords(w.To))
		}
		root, ws, err := carryRoot(ctx, tx, w.Run)
		if err != nil {
			return err
		}
		if w.To != CarriedTakenOver {
			d.scope.add(root)
		}
		t := CarriedTree{MemberID: w.Member, RootRunID: root, WorkspaceID: ws, State: w.To, Source: w.Source,
			SetBy: string(w.Member), SetDevice: w.Device, SetAt: w.At, Version: version + 1}
		if cur == nil {
			err = insertCarriedTree(ctx, tx, &t)
		} else {
			t.GrantID, t.GrantVersion = cur.GrantID, cur.GrantVersion
			_, err = tx.ExecContext(ctx, `UPDATE carried_trees SET state = ?, source = ?, set_by = ?, set_device = ?, set_at = ?, version = ?
				WHERE member_id = ? AND root_run_id = ? AND version = ?`,
				t.State, t.Source, t.SetBy, t.SetDevice, t.SetAt.UnixNano(), t.Version, t.MemberID, t.RootRunID, version)
		}
		if err != nil {
			return fmt.Errorf("store: set carried tree: %w", err)
		}
		out = &t
		return addAudit(ctx, tx, carryAudit(&t, from))
	})
	return out, err
}

// AdoptCarriedTrees carries each of roots for member, from device: each
// must be a live root of member's own with no row. The first that is not
// is named in the error and nothing is written.
func (d *DB) AdoptCarriedTrees(ctx context.Context, member domain.MemberID, roots []domain.RunID, device string, at time.Time) ([]CarriedTree, error) {
	var out []CarriedTree
	err := d.inTx(ctx, func(tx *sql.Tx) error {
		out = out[:0]
		for _, root := range roots {
			var ws domain.WorkspaceID
			err := tx.QueryRowContext(ctx, `SELECT r.workspace_id FROM visible_runs r
				WHERE r.id = ?1 AND r.member_id = ?2 AND COALESCE(NULLIF(r.home_member_id, ''), r.member_id) = ?2
				AND r.adoption_needed = 0 AND r.status IN ('queued', 'provisioning', 'running', 'needs-attention')
				AND NOT EXISTS (SELECT 1 FROM run_children WHERE run_id = ?1)
				AND NOT EXISTS (SELECT 1 FROM carried_trees WHERE member_id = ?2 AND root_run_id = ?1)`,
				root, member).Scan(&ws)
			if errors.Is(err, sql.ErrNoRows) {
				return &CarryAdoptError{Run: root}
			}
			if err != nil {
				return fmt.Errorf("store: read session %s: %w", root, err)
			}
			d.scope.add(root)
			t := CarriedTree{MemberID: member, RootRunID: root, WorkspaceID: ws, State: CarriedCarried, Source: CarrySourceAdopt,
				SetBy: string(member), SetDevice: device, SetAt: at, Version: 1}
			if err = insertCarriedTree(ctx, tx, &t); err != nil {
				return err
			}
			if err = addAudit(ctx, tx, carryAudit(&t, "")); err != nil {
				return err
			}
			out = append(out, t)
		}
		return nil
	})
	return out, err
}

// UncarriedLiveRoots counts member's live root sessions of their own that
// no row carries.
func (d *DB) UncarriedLiveRoots(ctx context.Context, member domain.MemberID) (int, error) {
	var n int
	err := d.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM visible_runs r
		WHERE r.member_id = ?1 AND COALESCE(NULLIF(r.home_member_id, ''), r.member_id) = ?1 AND r.adoption_needed = 0
		AND r.status IN ('queued', 'provisioning', 'running', 'needs-attention')
		AND NOT EXISTS (SELECT 1 FROM run_children WHERE run_id = r.id)
		AND NOT EXISTS (SELECT 1 FROM carried_trees WHERE member_id = ?1 AND root_run_id = r.id)`, member).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("store: count uncarried sessions: %w", err)
	}
	return n, nil
}

// carryTransition reports whether a tree in state from (empty for no row)
// may change to to.
func carryTransition(from, to string) bool {
	switch from {
	case "":
		return to == CarriedCarried
	case CarriedCarried:
		return to == CarriedAskFirst || to == CarriedTakenOver
	case CarriedAskFirst:
		return to == CarriedCarried || to == CarriedTakenOver
	case CarriedTakenOver:
		return to == CarriedCarried
	}
	return false
}

// CarryStateWords says carried tree state s for a person; "" is no row.
func CarryStateWords(s string) string {
	switch s {
	case "":
		return "not carried"
	case CarriedAskFirst:
		return "ask me first on this one"
	case CarriedTakenOver:
		return "taken over"
	}
	return s
}

// carryRoot is the root of run's tree and its workspace.
func carryRoot(ctx context.Context, q queryRower, run domain.RunID) (domain.RunID, domain.WorkspaceID, error) {
	var root domain.RunID
	var ws domain.WorkspaceID
	err := q.QueryRowContext(ctx, `SELECT id, workspace_id FROM visible_runs
		WHERE id = COALESCE((SELECT root_run_id FROM run_children WHERE run_id = ?1 AND detached = 0), ?1)`, run).Scan(&root, &ws)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrNotFound
	}
	if err != nil {
		return "", "", fmt.Errorf("store: read the session tree of %s: %w", run, err)
	}
	return root, ws, nil
}

func getCarriedTree(ctx context.Context, q queryRower, member domain.MemberID, run domain.RunID) (*CarriedTree, error) {
	var t CarriedTree
	var setAt int64
	var grant sql.NullString
	var grantVersion sql.NullInt64
	err := q.QueryRowContext(ctx, `SELECT member_id, root_run_id, workspace_id, state, source, set_by, set_device, set_at,
		grant_id, grant_version, version FROM carried_trees
		WHERE member_id = ?1 AND root_run_id = COALESCE((SELECT root_run_id FROM run_children WHERE run_id = ?2 AND detached = 0), ?2)`,
		member, run).Scan(&t.MemberID, &t.RootRunID, &t.WorkspaceID, &t.State, &t.Source, &t.SetBy, &t.SetDevice, &setAt,
		&grant, &grantVersion, &t.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: read carried tree: %w", err)
	}
	t.SetAt, t.GrantID, t.GrantVersion = time.Unix(0, setAt), grant.String, int(grantVersion.Int64)
	return &t, nil
}

func insertCarriedTree(ctx context.Context, tx *sql.Tx, t *CarriedTree) error {
	var grant, grantVersion any
	if t.GrantID != "" {
		grant, grantVersion = t.GrantID, t.GrantVersion
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO carried_trees (member_id, root_run_id, workspace_id, state, source, set_by,
		set_device, set_at, grant_id, grant_version, version) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.MemberID, t.RootRunID, t.WorkspaceID, t.State, t.Source, t.SetBy, t.SetDevice, t.SetAt.UnixNano(),
		grant, grantVersion, t.Version); err != nil {
		return fmt.Errorf("store: mark carried tree: %w", mapConstraint(err, ErrConflict))
	}
	return nil
}

// carryAudit is the audit entry of t's change from state from: the device
// in Client and the change in Origin.
func carryAudit(t *CarriedTree, from string) *AuditEntry {
	return &AuditEntry{At: t.SetAt, Member: t.MemberID, Client: t.SetDevice, Method: AuditCarrySet,
		WorkspaceID: string(t.WorkspaceID), Target: string(t.RootRunID), Origin: CarryStateWords(from) + "->" + CarryStateWords(t.State),
		Security: true, GrantID: t.GrantID, GrantVersion: t.GrantVersion}
}
