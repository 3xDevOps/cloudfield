package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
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

// ErrCarryChanged is a lift or its undo by a caller who saw a version of
// the tree's mark that is no longer its own.
var ErrCarryChanged = errors.New("store: carried tree mark changed")

// CarryAdoptError names the first session AdoptCarriedTrees cannot carry.
type CarryAdoptError struct{ Run domain.RunID }

func (e *CarryAdoptError) Error() string {
	return fmt.Sprintf("session %s is not a live session of yours that nobody carries", e.Run)
}

// CarryContinuesError names a session AdoptCarriedTrees does not carry
// because it continues an existing branch or pull request, which a carried
// session cannot push.
type CarryContinuesError struct {
	Run    domain.RunID
	Branch string
}

func (e *CarryContinuesError) Error() string {
	return fmt.Sprintf("a carried session can push only its own new branch; this session continues %s: finish it here, or start a new session on a new branch to carry", e.Branch)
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
// CarriedAtLaunch also asks it, before r is inserted and while r has no
// ID, in a transaction it rolls back after writing the level's grant.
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

// StartCarrying sets f as the launch rule and records each carried tree's
// owner as the carried writer of every attached session of it that is
// Marked by its root's row and has none, such as a subsession started
// while no launch rule was set.
func (d *DB) StartCarrying(ctx context.Context, f CarryLaunch) error {
	d.SetCarryLaunch(f)
	rows, err := d.db.QueryContext(ctx, `SELECT DISTINCT root_run_id FROM carried_trees WHERE state IN ('carried', 'ask_first')`)
	if err != nil {
		return fmt.Errorf("store: read the carried trees: %w", err)
	}
	var roots []domain.RunID
	for rows.Next() {
		var root domain.RunID
		if err = rows.Scan(&root); err != nil {
			_ = rows.Close()
			return fmt.Errorf("store: read the carried trees: %w", err)
		}
		roots = append(roots, root)
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return fmt.Errorf("store: read the carried trees: %w", err)
	}
	return d.carryTx(ctx, func(tx *sql.Tx, adds *scopeAdds) error {
		for _, root := range roots {
			if err := stampTree(ctx, tx, adds, root); err != nil {
				return err
			}
		}
		return nil
	})
}

// launchFor returns the launch rule for r, nil when there is none or r is
// not a session its own member launched for themselves in person.
func (d *DB) launchFor(r *domain.Run) *CarryLaunch {
	if !r.InPerson || r.Spare || r.AdoptionNeeded || cmp.Or(r.HomeMemberID, r.MemberID) != r.MemberID {
		return nil
	}
	return d.launch.f.Load()
}

// CarriedAtLaunch reports whether the launch rule marks root run r carried
// when it is inserted now. r is not inserted yet and has no ID. What the
// insert would write first, the level's grant, is written and rolled back.
func (d *DB) CarriedAtLaunch(ctx context.Context, r *domain.Run) (bool, error) {
	f := d.launchFor(r)
	if f == nil {
		return false, nil
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("store: decide whether a launch is carried: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	_, _, ok, err := d.carriedNow(ctx, tx, f, r)
	if err != nil {
		return false, fmt.Errorf("store: decide whether a launch is carried: %w", err)
	}
	return ok, nil
}

// CarryRuleHolds reports whether the launch rule carries a launch member
// makes for themselves in ws now, as it stands: it writes no grant.
func (d *DB) CarryRuleHolds(ctx context.Context, member domain.MemberID, ws domain.WorkspaceID) (bool, error) {
	f := d.launch.f.Load()
	if f == nil {
		return false, nil
	}
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return false, fmt.Errorf("store: read the launch rule of %s: begin: %w", member, err)
	}
	defer func() { _ = tx.Rollback() }()
	_, _, ok, err := (*f)(ctx, tx, &domain.Run{MemberID: member, WorkspaceID: ws})
	if err != nil {
		return false, fmt.Errorf("store: read the launch rule of %s: %w", member, err)
	}
	return ok, nil
}

// carriedNow writes the level's grant in r's workspace where the member
// reaches it with none, then applies launch rule f to r.
func (d *DB) carriedNow(ctx context.Context, tx *sql.Tx, f *CarryLaunch, r *domain.Run) (grantID string, grantVersion int, ok bool, err error) {
	if _, err = d.ensureLevelGrant(ctx, tx, r.MemberID, r.WorkspaceID); err != nil {
		return "", 0, false, fmt.Errorf("write the level's grant of %s: %w", r.MemberID, err)
	}
	return (*f)(ctx, tx, r)
}

// markCarriedAtLaunch marks r's tree carried when r is a root its own
// member launched for themselves and the launch rule says so, and records
// the root as its carried writer. A subsession records its tree's owner as
// its carried writer as stampChild says.
func (d *DB) markCarriedAtLaunch(ctx context.Context, tx *sql.Tx, adds *scopeAdds, r *domain.Run) error {
	if link, ok := d.scope.link(r.ID); ok {
		return d.stampChild(ctx, tx, adds, r.ID, link)
	}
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
	grant, version, ok, err := d.carriedNow(ctx, tx, f, r)
	if err != nil || !ok {
		return err
	}
	adds.run(r.ID)
	t := CarriedTree{MemberID: r.MemberID, RootRunID: r.ID, WorkspaceID: r.WorkspaceID, State: CarriedCarried,
		Source: CarrySourceLaunch, SetBy: CarrySourceLaunch, SetAt: time.Now(), GrantID: grant, GrantVersion: version, Version: 1}
	if err = insertCarriedTree(ctx, tx, &t); err != nil {
		return err
	}
	if err = stampTree(ctx, tx, adds, r.ID); err != nil {
		return err
	}
	return addAudit(ctx, tx, carryAudit(&t, ""))
}

// markedIn is whether the run bound as ?1, read from table, is of a tree
// carried for its own member (Marked).
func markedIn(table string) string {
	return `EXISTS (
		SELECT 1 FROM carried_trees ct JOIN ` + table + ` r ON r.id = ?1
		WHERE ct.root_run_id = COALESCE((SELECT root_run_id FROM run_children WHERE run_id = ?1 AND detached = 0), ?1)
		AND ct.member_id = r.member_id AND COALESCE(NULLIF(r.home_member_id, ''), r.member_id) = r.member_id
		AND r.adoption_needed = 0 AND ct.state IN ('carried', 'ask_first'))`
}

// Marked reports whether run's tree is carried for run's own member:
// its root's row is carried or asks first, whether lifted or not, run is
// that member's own and was not handed to them. A run outside DB.scope
// is not, and costs no statement.
func (d *DB) Marked(ctx context.Context, run domain.RunID) (bool, error) {
	if !d.scope.holds(run) {
		return false, nil
	}
	var marked bool
	if err := d.db.QueryRowContext(ctx, `SELECT `+markedIn("visible_runs"), run).Scan(&marked); err != nil {
		return false, fmt.Errorf("store: read the carried mark of %s: %w", run, err)
	}
	return marked, nil
}

// InCarryScope reports whether run, or the root of its tree, is carried or
// started a sandbox confined on this database. It runs no statement.
func (d *DB) InCarryScope(run domain.RunID) bool { return d.scope.holds(run) }

// CarriesNothing reports whether no session on this database is carried,
// started a sandbox confined or writes as a carried session. It runs no
// statement.
func (d *DB) CarriesNothing() bool { return d.scope.empty() }

// WroteCarried returns the member whose agents, with the sessions of its
// tree, read what run writes: the tree owner recorded as its carried
// writer when its tree was carried, its subsession was started in a
// carried tree or under a confined parent, or a sandbox of it started
// confined. That record stays whatever its tree's mark or owner becomes,
// and once run is deleted, the task and purpose it gave a subsession keep
// it (run_children.parent_writer).
// It is "" when what run writes is not a carried session's; a run with no
// record costs no statement.
func (d *DB) WroteCarried(ctx context.Context, run domain.RunID) (domain.MemberID, error) {
	return d.wroteCarried(ctx, d.db, run)
}

func (d *DB) wroteCarried(ctx context.Context, q queryRower, run domain.RunID) (domain.MemberID, error) {
	if !d.scope.wrote(run) {
		return "", nil
	}
	var owner domain.MemberID
	if err := q.QueryRowContext(ctx, `SELECT COALESCE((SELECT carried_writer FROM visible_runs WHERE id = ?1),
		(SELECT parent_writer FROM run_children WHERE parent_run_id = ?1 AND parent_writer IS NOT NULL LIMIT 1), '')`, run).Scan(&owner); err != nil {
		return "", fmt.Errorf("store: read whether %s writes as a carried session: %w", run, err)
	}
	return owner, nil
}

// treeOwner is the owner of the tree of the run bound as ?1, as
// CarryTreeOwner reads it.
const treeOwner = `SELECT COALESCE(NULLIF(o.home_member_id, ''), o.member_id) FROM visible_runs o
		WHERE o.id = COALESCE((SELECT root_run_id FROM run_children WHERE run_id = ?1 AND detached = 0), ?1)`

// writerOwner is the carried writer recorded for the runs row updated with
// ?1 bound as for treeOwner: its tree's owner or, once its root reads as no
// session, its parent's carried writer, else the one its link kept of its
// deleted parent, else its own member where its root's carried_trees row
// marks it.
const writerOwner = `COALESCE((` + treeOwner + `),
		(SELECT COALESCE(p.carried_writer, c.parent_writer) FROM run_children c LEFT JOIN visible_runs p ON p.id = c.parent_run_id
		WHERE c.run_id = runs.id AND c.detached = 0),
		(SELECT ct.member_id FROM carried_trees ct
		WHERE ct.root_run_id = COALESCE((SELECT root_run_id FROM run_children WHERE run_id = ?1 AND detached = 0), ?1)
		AND ct.member_id = runs.member_id AND COALESCE(NULLIF(runs.home_member_id, ''), runs.member_id) = runs.member_id
		AND runs.adoption_needed = 0 AND ct.state IN ('carried', 'ask_first')))`

// stampTree records writerOwner as the carried writer of root and of
// every attached session of its tree, ended ones included, that has none
// and is Marked by root's row; a run it names no writer for keeps none.
func stampTree(ctx context.Context, tx *sql.Tx, adds *scopeAdds, root domain.RunID) error {
	return stamp(ctx, tx, adds, `UPDATE runs SET carried_writer = `+writerOwner+` WHERE carried_writer IS NULL
		AND (id = ?1 OR id IN (SELECT run_id FROM run_children WHERE root_run_id = ?1 AND detached = 0))
		AND COALESCE(NULLIF(home_member_id, ''), member_id) = member_id AND adoption_needed = 0
		AND member_id IN (SELECT member_id FROM carried_trees WHERE root_run_id = ?1 AND state IN ('carried', 'ask_first'))
		RETURNING id, carried_writer`, root)
}

// stampChild records writerOwner as the carried writer of subsession
// run, whose row may not exist yet, when its root's tree is carried for
// its member while a launch rule is set, or its parent's newest sandbox
// started confined. It runs no statement when neither its root nor its
// parent is in DB.scope.
func (d *DB) stampChild(ctx context.Context, tx *sql.Tx, adds *scopeAdds, run domain.RunID, link treeLink) error {
	if !d.scope.holds(link.root) && !d.scope.holds(link.parent) {
		return nil
	}
	return stamp(ctx, tx, adds, `UPDATE runs SET carried_writer = `+writerOwner+` WHERE id = ?1 AND carried_writer IS NULL AND ((?3 AND `+markedIn("runs")+`)
		OR COALESCE((SELECT confined FROM carry_sandboxes WHERE run_id = ?2 ORDER BY started_at DESC, rowid DESC LIMIT 1), 0) = 1)
		RETURNING id, carried_writer`, run, link.parent, d.launch.f.Load() != nil)
}

// stamp runs query, an UPDATE of runs.carried_writer returning the id and
// writer of each run it updated, and adds to adds' writers each it
// recorded a writer for.
func stamp(ctx context.Context, tx *sql.Tx, adds *scopeAdds, query string, args ...any) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("store: record the carried writer: %w", err)
	}
	var ids []domain.RunID
	for rows.Next() {
		var (
			id     domain.RunID
			writer sql.NullString
		)
		if err = rows.Scan(&id, &writer); err != nil {
			_ = rows.Close()
			return fmt.Errorf("store: record the carried writer: %w", err)
		}
		if writer.Valid {
			ids = append(ids, id)
		}
	}
	if err = rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("store: record the carried writer: %w", err)
	}
	if err = rows.Close(); err != nil {
		return fmt.Errorf("store: record the carried writer: %w", err)
	}
	for _, id := range ids {
		adds.writer(id)
	}
	return nil
}

// carryScope is what this database carries, kept in memory so an
// ordinary session costs no carry statement: runs holds the roots of trees
// with a row in carried_trees and the runs a sandbox started confined;
// writers holds the runs with a carried writer; links holds each attached
// subsession's root and parent. A transaction adds to runs and writers pending (scopeAdds),
// and they count from then on; its commit keeps them and its rollback
// drops them. Nothing else leaves: a run in it whose tree stopped being
// carried costs a statement that then finds nothing. A nil carryScope
// holds every run.
type carryScope struct {
	mu      sync.RWMutex
	runs    scopeSet
	writers scopeSet
	links   map[domain.RunID]treeLink
}

type treeLink struct{ root, parent domain.RunID }

type scopeSet struct {
	in      map[domain.RunID]bool
	pending map[domain.RunID]int
}

func newScopeSet() scopeSet {
	return scopeSet{in: map[domain.RunID]bool{}, pending: map[domain.RunID]int{}}
}

func (s scopeSet) has(run domain.RunID) bool { return s.in[run] || s.pending[run] > 0 }

func (s scopeSet) settle(run domain.RunID, committed bool) {
	if committed {
		s.in[run] = true
	}
	if s.pending[run]--; s.pending[run] <= 0 {
		delete(s.pending, run)
	}
}

func newCarryScope() *carryScope {
	return &carryScope{runs: newScopeSet(), writers: newScopeSet(), links: map[domain.RunID]treeLink{}}
}

// linkChild records that run is an attached subsession of root, started by
// parent, before the transaction that reserves it commits.
func (c *carryScope) linkChild(run, root, parent domain.RunID) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.links[run] = treeLink{root: root, parent: parent}
	c.mu.Unlock()
}

func (c *carryScope) link(run domain.RunID) (treeLink, bool) {
	if c == nil {
		return treeLink{}, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	l, ok := c.links[run]
	return l, ok
}

// holds is whether run, or the root of its tree, is in runs.
func (c *carryScope) holds(run domain.RunID) bool {
	if c == nil {
		return true
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.runs.has(run) {
		return true
	}
	l, ok := c.links[run]
	return ok && c.runs.has(l.root)
}

// empty is whether c holds no run and no writer, pending ones included. A
// nil carryScope holds every run.
func (c *carryScope) empty() bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.runs.in)+len(c.runs.pending)+len(c.writers.in)+len(c.writers.pending) == 0
}

func (c *carryScope) wrote(run domain.RunID) bool {
	if c == nil {
		return true
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.writers.has(run)
}

// scopeAdds is what one transaction adds to a carryScope; end settles it
// once the transaction commits or rolls back.
type scopeAdds struct {
	c             *carryScope
	runs, writers []domain.RunID
}

func (c *carryScope) begin() *scopeAdds { return &scopeAdds{c: c} }

func (a *scopeAdds) run(id domain.RunID) {
	if a.c == nil {
		return
	}
	a.c.mu.Lock()
	a.c.runs.pending[id]++
	a.c.mu.Unlock()
	a.runs = append(a.runs, id)
}

func (a *scopeAdds) writer(id domain.RunID) {
	if a.c == nil {
		return
	}
	a.c.mu.Lock()
	a.c.writers.pending[id]++
	a.c.mu.Unlock()
	a.writers = append(a.writers, id)
}

func (a *scopeAdds) end(committed bool) {
	if a.c == nil {
		return
	}
	a.c.mu.Lock()
	defer a.c.mu.Unlock()
	for _, id := range a.runs {
		a.c.runs.settle(id, committed)
	}
	for _, id := range a.writers {
		a.c.writers.settle(id, committed)
	}
	a.runs, a.writers = nil, nil
}

// carryTx runs fn in a transaction, with what fn adds to DB.scope settled
// by its outcome.
func (d *DB) carryTx(ctx context.Context, fn func(tx *sql.Tx, adds *scopeAdds) error) error {
	adds := d.scope.begin()
	err := d.inTx(ctx, func(tx *sql.Tx) error { return fn(tx, adds) })
	adds.end(err == nil)
	return err
}

// carriedTreesVersion is the version of the migration that creates
// carried_trees.
var carriedTreesVersion = 1 + slices.IndexFunc(migrations, func(m string) bool { return strings.Contains(m, "CREATE TABLE carried_trees (") })

// readCarriedSince reads when db ran the migration that creates
// carried_trees.
func readCarriedSince(db *sql.DB) (time.Time, error) {
	var at int64
	if err := db.QueryRow(`SELECT applied_at FROM schema_migrations WHERE version = ?`, carriedTreesVersion).Scan(&at); err != nil {
		return time.Time{}, fmt.Errorf("read when carried sessions began: %w", err)
	}
	return time.Unix(at, 0), nil
}

// CarriedSince is when this database first ran under a server that
// carries sessions. A note naming what a session's agent chose is tagged
// AgentNamed by every writer since; one written before it was not.
func (d *DB) CarriedSince() time.Time { return d.carriedSince }

// readCarryScope reads the carryScope of db.
func readCarryScope(db *sql.DB) (*carryScope, error) {
	c := newCarryScope()
	rows, err := db.Query(`SELECT 'run', root_run_id, '', '' FROM carried_trees
		UNION SELECT 'run', run_id, '', '' FROM carry_sandboxes WHERE confined = 1
		UNION ALL SELECT 'writer', id, '', '' FROM runs WHERE carried_writer IS NOT NULL
		UNION ALL SELECT 'writer', parent_run_id, '', '' FROM run_children WHERE parent_writer IS NOT NULL
		UNION ALL SELECT 'link', run_id, root_run_id, parent_run_id FROM run_children WHERE detached = 0`)
	if err != nil {
		return nil, fmt.Errorf("read the sessions that can write as carried: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	for rows.Next() {
		var kind string
		var run, root, parent domain.RunID
		if err = rows.Scan(&kind, &run, &root, &parent); err != nil {
			return nil, fmt.Errorf("read the sessions that can write as carried: %w", err)
		}
		switch kind {
		case "run":
			c.runs.in[run] = true
		case "writer":
			c.writers.in[run] = true
		default:
			c.links[run] = treeLink{root: root, parent: parent}
		}
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("read the sessions that can write as carried: %w", err)
	}
	return c, nil
}

// BranchOf returns run's branch and how it was named, both "" for a run
// that is gone.
func (d *DB) BranchOf(ctx context.Context, run domain.RunID) (string, domain.BranchSource, error) {
	var branch, source string
	err := d.db.QueryRowContext(ctx, `SELECT branch, branch_source FROM visible_runs WHERE id = ?`, run).Scan(&branch, &source)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	if err != nil {
		return "", "", fmt.Errorf("store: read the branch of %s: %w", run, err)
	}
	return branch, domain.BranchSource(source), nil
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
	err := d.carryTx(ctx, func(tx *sql.Tx, adds *scopeAdds) error {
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
			adds.run(root)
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
		if w.To != CarriedTakenOver {
			if err = stampTree(ctx, tx, adds, root); err != nil {
				return err
			}
		}
		out = &t
		return addAudit(ctx, tx, carryAudit(&t, from))
	})
	return out, err
}

// AdoptCarriedTrees carries each of roots for member, from device: each
// must be a live root of member's own with no row that continues no
// existing branch (CarryContinuesError). The first that is not is named in
// the error and nothing is written.
func (d *DB) AdoptCarriedTrees(ctx context.Context, member domain.MemberID, roots []domain.RunID, device string, at time.Time) ([]CarriedTree, error) {
	var out []CarriedTree
	err := d.carryTx(ctx, func(tx *sql.Tx, adds *scopeAdds) error {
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
			var continued string
			err = tx.QueryRowContext(ctx, `SELECT working_branch FROM runs WHERE id = ?1 AND working_branch <> ''
				UNION ALL SELECT working_branch FROM run_repos WHERE run_id = ?1 AND working_branch <> '' LIMIT 1`, root).Scan(&continued)
			switch {
			case err == nil:
				return &CarryContinuesError{Run: root, Branch: continued}
			case !errors.Is(err, sql.ErrNoRows):
				return fmt.Errorf("store: read the branch of session %s: %w", root, err)
			}
			adds.run(root)
			t := CarriedTree{MemberID: member, RootRunID: root, WorkspaceID: ws, State: CarriedCarried, Source: CarrySourceAdopt,
				SetBy: string(member), SetDevice: device, SetAt: at, Version: 1}
			if err = insertCarriedTree(ctx, tx, &t); err != nil {
				return err
			}
			if err = stampTree(ctx, tx, adds, root); err != nil {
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
// no row carries and AdoptCarriedTrees would carry.
func (d *DB) UncarriedLiveRoots(ctx context.Context, member domain.MemberID) (int, error) {
	var n int
	err := d.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM visible_runs r
		WHERE r.member_id = ?1 AND COALESCE(NULLIF(r.home_member_id, ''), r.member_id) = ?1 AND r.adoption_needed = 0
		AND r.status IN ('queued', 'provisioning', 'running', 'needs-attention')
		AND NOT EXISTS (SELECT 1 FROM run_children WHERE run_id = r.id)
		AND NOT EXISTS (SELECT 1 FROM carried_trees WHERE member_id = ?1 AND root_run_id = r.id)
		AND NOT EXISTS (SELECT 1 FROM runs w WHERE w.id = r.id AND w.working_branch <> '')
		AND NOT EXISTS (SELECT 1 FROM run_repos rr WHERE rr.run_id = r.id AND rr.working_branch <> '')`, member).Scan(&n)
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

// LaunchRule carries a launch of a member who saved a level, has the
// Assistant on, and holds an Assistant grant in the run's workspace that
// answers questions at now: not revoked, not expired, and where a level
// wrote it, the level that holds under the workspace's cap answers, with
// d's steps on; a grant set by capabilities answers where the cap allows
// it, as grant.Holds reads. A Pause stops the Assistant acting, not
// marking. A setup shown, its card shown or kept saves no level and
// carries nothing.
func (d *DB) LaunchRule(now func() time.Time) CarryLaunch {
	return func(ctx context.Context, tx *sql.Tx, r *domain.Run) (string, int, bool, error) {
		at, err := encodeTime(now())
		if err != nil {
			return "", 0, false, err
		}
		var grant string
		var version int
		err = tx.QueryRowContext(ctx, `SELECT g.id, g.version FROM delegate_grants g
			JOIN delegate_grant_versions v ON v.grant_id = g.id AND v.version = g.version
			JOIN delegate_grant_capabilities c ON c.grant_id = g.id AND c.version = g.version
			WHERE g.member_id = ?1 AND g.workspace_id = ?2 AND g.delegate_kind = ?3 AND c.capability = ?4
			AND NOT v.revoked AND (v.expires_at IS NULL OR v.expires_at > ?5)
			AND EXISTS (SELECT 1 FROM assistant_levels WHERE member_id = ?1)
			AND NOT EXISTS (SELECT 1 FROM assistant_settings WHERE member_id = ?1 AND assistant_off)`,
			r.MemberID, r.WorkspaceID, DelegateAssistant, CapAnswerQuestions, at).Scan(&grant, &version)
		if errors.Is(err, sql.ErrNoRows) {
			return "", 0, false, nil
		}
		if err != nil {
			return "", 0, false, fmt.Errorf("read the launch grant of %s: %w", r.MemberID, err)
		}
		answers, err := d.answersUnderCap(ctx, tx, r)
		if err != nil || !answers {
			return "", 0, false, err
		}
		return grant, version, true, nil
	}
}

func (d *DB) answersUnderCap(ctx context.Context, tx *sql.Tx, r *domain.Run) (bool, error) {
	g, err := getGrant(ctx, tx, r.MemberID, r.WorkspaceID)
	if err != nil {
		return false, fmt.Errorf("read the launch grant of %s: %w", r.MemberID, err)
	}
	c, err := getCeiling(ctx, tx, r.WorkspaceID)
	if err != nil {
		return false, fmt.Errorf("read the cap of %s: %w", r.WorkspaceID, err)
	}
	held := c.Capabilities
	if g.Level != "" {
		steps := d.StepsOn()
		capsOf := func(l Level) []GrantCapability { return GrantHolds(g, l, steps) }
		held = capsOf(UnderCeiling(g.Level, c, capsOf))
	}
	return slices.Contains(held, CapAnswerQuestions), nil
}
