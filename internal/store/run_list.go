package store

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// RunFilter narrows the runs run.list reads. A nil Reach keeps every
// workspace; otherwise a run is kept when all its workspaces, those of its
// extra repositories included, are in it. Query keeps the runs that hold
// each of its words in their title, task, working or backup branch, starting
// PR, ID, agent or workspace name, ignoring ASCII case. TopLevel pages the
// rows of a list that draws subsessions under their parent, in the order
// it shows them: finished runs listed under another are left out, failed or
// interrupted runs come first, and archived ones the last archived first.
type RunFilter struct {
	Workspace domain.WorkspaceID
	Reach     []domain.WorkspaceID
	Member    domain.MemberID
	Query     string
	TopLevel  bool
	// Searcher, when set, is the member whose agent searches: what a
	// carried session wrote that it does not read holds no word for it
	// (hiddenFrom). A person searches with none.
	Searcher domain.MemberID
}

// SubsessionCounts counts the finished runs listed below a run: Failed are
// those of Finished that ended failed or interrupted.
type SubsessionCounts struct {
	Finished, Failed int
}

// RunCounts counts finished runs: the rows still listed and those archived,
// and among the finished runs of any depth that are not archived, and those
// that are, the ones that ended failed or interrupted.
type RunCounts struct {
	Finished, Archived, Failed, ArchivedFailed int
}

// FinishedRunCounts counts one workspace's finished runs a filter keeps,
// all of them and, in Owners, those of each member who owns any it counts.
// Older says the list a page was read from holds rows of the workspace
// past that page.
type FinishedRunCounts struct {
	RunCounts
	Owners map[domain.MemberID]RunCounts
	Older  bool
}

// FinishedRuns is one page of a list of finished runs and what the list
// holds in each workspace. Next continues the workspaces whose counts say
// Older; it is nil when the page ended the list.
type FinishedRuns struct {
	Page   []*domain.Run
	Next   *RunCursor
	Counts map[domain.WorkspaceID]FinishedRunCounts
}

// RunCursor is a position in a list of finished runs: the run a page ended
// on. The next page holds the runs after it. Failed is whether that run
// ended failed or interrupted, in a list that shows those first, and At the
// time the list orders by.
type RunCursor struct {
	Failed bool
	At     time.Time
	ID     domain.RunID
}

// endedAt orders finished runs the way lists show them: by the last status
// change, which a run closed long before it finished does not have.
const endedAt = `COALESCE(r.status_changed_at, r.finished_at, r.created_at)`

const endedBadly = `(r.status IN ('` + string(domain.RunFailed) + `', '` + string(domain.RunInterrupted) + `'))`

// runOrder is how a list of finished runs is paged, the newest first:
// failedFirst puts the runs that ended failed or interrupted ahead of the
// rest, and archived orders by when each was archived instead of when it
// ended.
type runOrder struct{ failedFirst, archived bool }

// columns are what the run under alias r sorts by, each descending.
func (o runOrder) columns() []string {
	columns := []string{endedAt, `r.id`}
	if o.archived {
		columns[0] = `r.archived_at`
	}
	if o.failedFirst {
		columns = append([]string{endedBadly}, columns...)
	}
	return columns
}

// after holds for the runs past cursor c, and binds it.
func (o runOrder) after(c *RunCursor) (string, []any, error) {
	at, err := encodeTime(c.At)
	if err != nil {
		return "", nil, err
	}
	args := []any{at, c.ID}
	if o.failedFirst {
		args = append([]any{c.Failed}, args...)
	}
	return `(` + strings.Join(o.columns(), `, `) + `) < (?` + strings.Repeat(`, ?`, len(args)-1) + `)`, args, nil
}

func (o runOrder) cursor(r *domain.Run) *RunCursor {
	c := &RunCursor{At: r.CreatedAt, ID: r.ID, Failed: o.failedFirst && (r.Status == domain.RunFailed || r.Status == domain.RunInterrupted)}
	switch {
	case o.archived && r.ArchivedAt != nil:
		c.At = *r.ArchivedAt
	case r.StatusChangedAt != nil:
		c.At = *r.StatusChangedAt
	case r.FinishedAt != nil:
		c.At = *r.FinishedAt
	}
	return c
}

// reach binds runReached and parentReached for the filter's reader, nil
// for one who reaches every workspace.
func (f RunFilter) reach() ([]any, error) {
	if f.Reach == nil {
		return nil, nil
	}
	return reachArgs(f.Reach)
}

func (f RunFilter) where() (string, []any, error) {
	clauses := []string{"1"}
	var args []any
	if f.Workspace != "" {
		clauses = append(clauses, "r.workspace_id = ?")
		args = append(args, f.Workspace)
	}
	reach, err := f.reach()
	if err != nil {
		return "", nil, err
	}
	if reach != nil {
		clauses = append(clauses, runReached)
		args = append(args, reach...)
	}
	if f.Member != "" {
		clauses = append(clauses, "r.member_id = ?")
		args = append(args, f.Member)
	}
	for _, word := range strings.Fields(f.Query) {
		clauses = append(clauses, f.holdsWord())
		args = append(args, f.wordArgs(word)...)
	}
	return strings.Join(clauses, " AND "), args, nil
}

const startingPRKey = `CASE WHEN r.start_pr = '' THEN '' ELSE
	lower(json_extract(r.start_pr, '$.repository')) || '#' || json_extract(r.start_pr, '$.number') END`

// holdsWord is whether the run under alias r holds a word in what a member
// searches it by, bound by wordArgs. A Searcher does not search by what a
// carried session wrote that they do not read: the title the run wrote,
// the task its parent session gave it, and the branches and pull request
// it started from or named from either.
func (f RunFilter) holdsWord() string {
	if f.Searcher == "" {
		return wordIn(`r.title`, `r.task`, `r.branch || char(10) || r.working_branch || char(10) || `+startingPRKey)
	}
	parent := `COALESCE(` + writerOf(`(SELECT parent_run_id FROM run_children WHERE run_id = r.id)`) +
		`, (SELECT parent_writer FROM run_children WHERE run_id = r.id)) <> ?`
	return wordIn(`CASE WHEN `+hiddenFrom(`r.id`)+` THEN '' ELSE r.title END`,
		`CASE WHEN `+parent+` THEN '' ELSE r.task END`,
		`CASE WHEN `+hiddenFrom(`r.id`)+` OR `+parent+` THEN '' ELSE r.branch || char(10) || r.working_branch || char(10) || `+startingPRKey+` END`)
}

// searchedBy is f with no Searcher while this database carries nothing,
// so a search hides nothing and costs no carry expression; read per call.
func (d *DB) searchedBy(f RunFilter) RunFilter {
	if d.scope.empty() {
		f.Searcher = ""
	}
	return f
}

// wordArgs binds holdsWord to word.
func (f RunFilter) wordArgs(word string) []any {
	if f.Searcher == "" {
		return []any{word}
	}
	return []any{f.Searcher, f.Searcher, f.Searcher, f.Searcher, word}
}

// hiddenFrom is whether what the run with id x wrote is hidden from the
// agent of the member bound, as carry.Service.Readable reads it: it wrote
// for another tree owner (DB.WroteCarried).
func hiddenFrom(x string) string { return writerOf(x) + ` <> ?` }

// writerOf is the tree owner the run with id x writes for, NULL for none
// or a run that is gone.
func writerOf(x string) string {
	root := `COALESCE((SELECT root_run_id FROM run_children WHERE run_id = ` + x + ` AND detached = 0), ` + x + `)`
	return `(SELECT COALESCE(w.carried_writer, CASE WHEN EXISTS (
		SELECT 1 FROM carried_trees ct WHERE ct.root_run_id = ` + root + ` AND ct.member_id = w.member_id
		AND COALESCE(NULLIF(w.home_member_id, ''), w.member_id) = w.member_id AND w.adoption_needed = 0
		AND ct.state IN ('carried', 'ask_first'))
		THEN (SELECT COALESCE(NULLIF(o.home_member_id, ''), o.member_id) FROM visible_runs o WHERE o.id = ` + root + `) END)
		FROM visible_runs w WHERE w.id = ` + x + `)`
}

// wordIn is whether a word is in title, task, branch and what else a
// member searches the run under alias r by.
func wordIn(title, task, branch string) string {
	return `(instr(lower(` + title + ` || char(10) || ` + task + ` || char(10) || ` + branch + ` || char(10) || r.id || char(10) || r.harness
		|| char(10) || (SELECT name FROM workspaces WHERE id = r.workspace_id)), lower(?)) > 0)`
}

// SearchRuns returns the limit runs f keeps that hold the most of words, at
// least one, the newest first among equals.
func (d *DB) SearchRuns(ctx context.Context, f RunFilter, words []string, limit int) ([]*domain.Run, error) {
	f = d.searchedBy(f)
	if len(words) == 0 {
		return nil, nil
	}
	where, args, err := f.where()
	if err != nil {
		return nil, fmt.Errorf("store: search sessions: %w", err)
	}
	hits := strings.TrimSuffix(strings.Repeat(f.holdsWord()+" + ", len(words)), " + ")
	query := make([]any, 0, 5*len(words)+len(args)+1)
	for _, word := range words {
		query = append(query, f.wordArgs(word)...)
	}
	rows, err := d.db.QueryContext(ctx,
		`SELECT id FROM (SELECT r.id AS id, r.created_at AS at, `+hits+` AS hits FROM visible_runs r WHERE `+where+`)
		 WHERE hits > 0 ORDER BY hits DESC, at DESC, id LIMIT ?`,
		append(append(query, args...), limit)...)
	if err != nil {
		return nil, fmt.Errorf("store: search sessions: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var ids []domain.RunID
	for rows.Next() {
		var id domain.RunID
		if err = rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: search sessions: %w", err)
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("store: search sessions: %w", err)
	}
	runs, err := d.ListRunsByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(runs, func(a, b *domain.Run) int { return slices.Index(ids, a.ID) - slices.Index(ids, b.ID) })
	return runs, nil
}

// finished is where narrowed to the terminal runs a list of finished ones
// shows as rows.
func (f RunFilter) finished() (string, []any, error) {
	where, args, err := f.where()
	if err != nil {
		return "", nil, err
	}
	where += ` AND r.status IN (` + terminalStatuses + `)`
	if !f.TopLevel {
		return where, args, nil
	}
	reach, err := f.reach()
	if err != nil {
		return "", nil, err
	}
	return where + ` AND NOT ` + listedUnder(reach), append(args, reach...), nil
}

// awaitsReview keeps the terminal runs whose owner has still to mark their
// success complete (domain.Run.AwaitsReview), with those that wait for an
// open subsession first (domain.Run.WaitsForSubsessions). Its first two terms are
// idx_runs_review's WHERE, word for word, so SQLite may read that index.
const awaitsReview = `r.status = 'completed' AND r.review IN ('ready', 'later') AND NOT EXISTS (
		SELECT 1 FROM run_children c WHERE c.run_id = r.id AND c.parent_run_id <> '' AND c.detached = 0)`

// liveRun is idx_runs_live's WHERE, word for word.
const liveRun = `r.status NOT IN (` + terminalStatuses + `)`

// endedUnopened keeps the runs that the server ended, failed with no report
// from their agent or interrupted, and that no member has opened since; its
// first three terms are idx_runs_ended_unopened's WHERE, word for word. A
// failure the agent reported is that report's to tell. A subsession
// attached to a parent still open is the parent's to deal with: the parent
// was told when it ended. One its carried parent kept from starting is the
// person's: only they can fix the cause.
const endedUnopened = `r.finish_unopened = 1 AND r.status IN ('failed', 'interrupted') AND (r.status = 'interrupted' OR r.outcome_unseen = 0)
		AND r.archived_at IS NULL AND (r.reason LIKE 'provisioning: ` + domain.CarriedParentReasonPrefix + `%' OR NOT EXISTS (
		SELECT 1 FROM run_children c JOIN visible_runs p ON p.id = c.parent_run_id
		WHERE c.run_id = r.id AND c.detached = 0 AND p.status NOT IN (` + terminalStatuses + `)))`

// Whether the run under alias r, and the one under p, sits in the Archived
// list: a finished run someone archived.
const (
	shelvedRun    = `(r.archived_at IS NOT NULL AND r.status IN (` + terminalStatuses + `))`
	shelvedParent = `(p.archived_at IS NOT NULL AND p.status IN (` + terminalStatuses + `))`
)

// parentReached is runReached for the run under alias p.
const parentReached = `EXISTS (SELECT 1 FROM visible_runs r WHERE r.id = p.id AND ` + runReached + `)`

// under holds when a list shows the run under alias r below its parent
// under p, joined by c: r is attached, the two sit in the same list,
// Archived or not, and the reader reaches p. A run whose parent is deleted,
// archived without it, or one the reader cannot reach is a row of its own.
// A non-nil reach is bound once per use.
func under(reach []any) string {
	link := `c.detached = 0 AND ` + shelvedParent + ` = ` + shelvedRun
	if reach != nil {
		link += ` AND ` + parentReached
	}
	return link
}

// listedUnder holds for the run under alias r that a list shows below
// another.
func listedUnder(reach []any) string {
	return `EXISTS (SELECT 1 FROM run_children c JOIN visible_runs p ON p.id = c.parent_run_id WHERE c.run_id = r.id AND ` + under(reach) + `)`
}

// below pairs each run of a JSON array of IDs, as root, with every run
// listed under it at any depth. Its args are the array, then reach twice.
func below(reach []any) string {
	return `WITH RECURSIVE below(root, id) AS (
		SELECT p.id, r.id FROM visible_runs p JOIN run_children c ON c.parent_run_id = p.id JOIN visible_runs r ON r.id = c.run_id
			WHERE p.id IN (SELECT value FROM json_each(?)) AND ` + under(reach) + `
		UNION
		SELECT b.root, r.id FROM below b JOIN visible_runs p ON p.id = b.id JOIN run_children c ON c.parent_run_id = p.id JOIN visible_runs r ON r.id = c.run_id
			WHERE ` + under(reach) + `)`
}

// treeArgs binds below, and the walk up that ListAncestors makes: the
// runs, then reach once for each of the two uses of under.
func treeArgs(runs []domain.RunID, reach []any) ([]any, error) {
	ids, err := json.Marshal(runs)
	if err != nil {
		return nil, err
	}
	return slices.Concat([]any{string(ids)}, reach, reach), nil
}

// ListAncestors returns the runs that any of runs is listed under for a
// reader of reach, at any depth, in no order.
func (d *DB) ListAncestors(ctx context.Context, runs []domain.RunID, reach []domain.WorkspaceID) ([]*domain.Run, error) {
	bound, err := RunFilter{Reach: reach}.reach()
	if err != nil {
		return nil, fmt.Errorf("store: list parent sessions: %w", err)
	}
	args, err := treeArgs(runs, bound)
	if err != nil {
		return nil, fmt.Errorf("store: list parent sessions: %w", err)
	}
	return d.listRuns(ctx, "list parent sessions", runSnapshotQuery("visible_runs", `runs.id IN (WITH RECURSIVE above(id) AS (
		SELECT p.id FROM visible_runs r JOIN run_children c ON c.run_id = r.id JOIN visible_runs p ON p.id = c.parent_run_id
			WHERE r.id IN (SELECT value FROM json_each(?)) AND `+under(bound)+`
		UNION
		SELECT p.id FROM above a JOIN visible_runs r ON r.id = a.id JOIN run_children c ON c.run_id = r.id JOIN visible_runs p ON p.id = c.parent_run_id
			WHERE `+under(bound)+`) SELECT id FROM above)`), args...)
}

// subsessions is the WITH clause that names, as below, the runs listed
// under any of runs for a reader of reach, the filter that keeps the
// finished ones the reader may read, and the args of both in that order.
func subsessions(runs []domain.RunID, reach []domain.WorkspaceID) (with, where string, args []any, err error) {
	f := RunFilter{Reach: reach}
	bound, err := f.reach()
	if err != nil {
		return "", "", nil, err
	}
	if args, err = treeArgs(runs, bound); err != nil {
		return "", "", nil, err
	}
	where, kept, err := f.finished()
	if err != nil {
		return "", "", nil, err
	}
	return below(bound), where, append(args, kept...), nil
}

// ListEndedUnopened returns the runs f keeps that ended failed or
// interrupted at or after since and that no member has opened since,
// oldest first, but for subsessions attached to a parent still open.
func (d *DB) ListEndedUnopened(ctx context.Context, f RunFilter, since time.Time) ([]*domain.Run, error) {
	f = d.searchedBy(f)
	query, args, err := endedUnopenedQuery(f, since)
	if err != nil {
		return nil, fmt.Errorf("store: list ended sessions: %w", err)
	}
	return d.listRuns(ctx, "list ended sessions", query, args...)
}

// endedUnopenedQuery names its index because, without ANALYZE statistics,
// SQLite reads a member's or workspace's every run off a wider one.
func endedUnopenedQuery(f RunFilter, since time.Time) (string, []any, error) {
	where, args, err := f.where()
	if err != nil {
		return "", nil, err
	}
	from, err := encodeTime(since)
	if err != nil {
		return "", nil, err
	}
	return runSnapshotQuery("visible_runs", `runs.id IN (SELECT r.id FROM runs r INDEXED BY idx_runs_ended_unopened
		WHERE r.spare = 0 AND `+endedUnopened+` AND r.finished_at >= ? AND `+where+`)`) +
		` ORDER BY runs.created_at, runs.rowid`, append([]any{from}, args...), nil
}

// ListCurrentRuns returns the runs f keeps that a list shows whatever their
// age, oldest first: the non-terminal ones and, unless liveOnly, the
// terminal ones that await their owner's review and those of kept, the
// runs whose container or cleanup the scheduler still owns. Open sessions,
// unanswered reviews and kept containers bound it, never the sessions a
// server has run.
func (d *DB) ListCurrentRuns(ctx context.Context, f RunFilter, liveOnly bool, kept []domain.RunID) ([]*domain.Run, error) {
	f = d.searchedBy(f)
	query, args, err := currentRunsQuery(f, liveOnly, kept)
	if err != nil {
		return nil, fmt.Errorf("store: list current sessions: %w", err)
	}
	return d.listRuns(ctx, "list current sessions", query, args...)
}

// currentRunsQuery reads each kind of current run off its own partial
// index, named for the reason endedUnopenedQuery names its own: an OR of
// them would read every run of the workspace.
func currentRunsQuery(f RunFilter, liveOnly bool, kept []domain.RunID) (string, []any, error) {
	where, args, err := f.where()
	if err != nil {
		return "", nil, err
	}
	ids := `SELECT r.id FROM runs r INDEXED BY idx_runs_live WHERE r.spare = 0 AND ` + liveRun + ` AND ` + where
	all := args
	if !liveOnly {
		keptIDs, jerr := json.Marshal(kept)
		if jerr != nil {
			return "", nil, jerr
		}
		ids += ` UNION SELECT r.id FROM runs r INDEXED BY idx_runs_review WHERE r.spare = 0 AND ` + awaitsReview + ` AND ` + where +
			` UNION SELECT r.id FROM json_each(?) k CROSS JOIN visible_runs r ON r.id = k.value WHERE ` + where
		all = slices.Concat(args, args, []any{string(keptIDs)}, args)
	}
	return runSnapshotQuery("visible_runs", `runs.id IN (`+ids+`)`) + ` ORDER BY runs.created_at, runs.rowid`, all, nil
}

// ListFinishedRuns returns one page of the terminal runs f keeps, across
// its workspaces: those archived, or those not, the last to change status
// first unless f is TopLevel. before is where a previous page ended, nil
// for the first page. With the page come the counts of every terminal run
// f keeps.
func (d *DB) ListFinishedRuns(ctx context.Context, f RunFilter, archived bool, before *RunCursor, limit int) (*FinishedRuns, error) {
	f = d.searchedBy(f)
	where, args, err := f.finished()
	if err != nil {
		return nil, fmt.Errorf("store: list finished sessions: %w", err)
	}
	where += ` AND r.archived_at IS `
	if archived {
		where += `NOT `
	}
	order := runOrder{failedFirst: f.TopLevel && !archived, archived: f.TopLevel && archived}
	page, next, err := d.finishedPage(ctx, "list finished sessions", ``, where+`NULL`, args, order, before, limit)
	if err != nil {
		return nil, err
	}
	counts, err := d.countFinishedRuns(ctx, f, archived, order, next)
	if err != nil {
		return nil, err
	}
	return &FinishedRuns{Page: page, Next: next, Counts: counts}, nil
}

// ListSubsessions returns one page of the terminal runs listed below any
// of parents that reach may read, nil keeping every workspace: the ones
// that ended failed or interrupted first, and the last to change status
// first among them and among the rest.
func (d *DB) ListSubsessions(ctx context.Context, parents []domain.RunID, reach []domain.WorkspaceID, before *RunCursor, limit int) ([]*domain.Run, *RunCursor, error) {
	with, where, args, err := subsessions(parents, reach)
	if err != nil {
		return nil, nil, fmt.Errorf("store: list subsessions: %w", err)
	}
	return d.finishedPage(ctx, "list subsessions", with, where+` AND r.id IN (SELECT id FROM below)`, args, runOrder{failedFirst: true}, before, limit)
}

// finishedPage reads one page of the runs where keeps, in order; with is a
// WITH clause where may name.
func (d *DB) finishedPage(ctx context.Context, what, with, where string, args []any, order runOrder, before *RunCursor, limit int) ([]*domain.Run, *RunCursor, error) {
	if before != nil {
		after, bound, err := order.after(before)
		if err != nil {
			return nil, nil, fmt.Errorf("store: %s: %w", what, err)
		}
		where += ` AND ` + after
		args = append(args, bound...)
	}
	sorted := strings.Join(order.columns(), ` DESC, `) + ` DESC`
	runs, err := d.listRuns(ctx, what,
		runSnapshotQuery("visible_runs", `runs.id IN (`+with+` SELECT r.id FROM visible_runs r WHERE `+where+` ORDER BY `+sorted+` LIMIT ?)`)+
			` ORDER BY `+strings.ReplaceAll(sorted, `r.`, `runs.`),
		append(args, limit+1)...)
	if err != nil || len(runs) <= limit {
		return runs, nil, err
	}
	return runs[:limit], order.cursor(runs[limit-1]), nil
}

// CountSubsessions counts, for each of runs that has any, the terminal runs
// listed below it that reach may read.
func (d *DB) CountSubsessions(ctx context.Context, runs []domain.RunID, reach []domain.WorkspaceID) (map[domain.RunID]SubsessionCounts, error) {
	with, where, args, err := subsessions(runs, reach)
	if err != nil {
		return nil, fmt.Errorf("store: count subsessions: %w", err)
	}
	rows, err := d.db.QueryContext(ctx,
		with+` SELECT b.root, COUNT(*), COALESCE(SUM(`+endedBadly+`), 0) FROM below b JOIN visible_runs r ON r.id = b.id
		 WHERE `+where+` GROUP BY b.root`,
		args...)
	if err != nil {
		return nil, fmt.Errorf("store: count subsessions: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	out := make(map[domain.RunID]SubsessionCounts)
	for rows.Next() {
		var (
			root domain.RunID
			c    SubsessionCounts
		)
		if err := rows.Scan(&root, &c.Finished, &c.Failed); err != nil {
			return nil, fmt.Errorf("store: count subsessions: %w", err)
		}
		out[root] = c
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: count subsessions: %w", err)
	}
	return out, nil
}

// countFinishedRuns counts, per workspace, the terminal runs f keeps. next
// is where a page of the archived rows, or of those not, ended in order:
// one statement counts the rows and those past the page, so no workspace
// with rows left is ever told that none are.
func (d *DB) countFinishedRuns(ctx context.Context, f RunFilter, archived bool, order runOrder, next *RunCursor) (map[domain.WorkspaceID]FinishedRunCounts, error) {
	f = d.searchedBy(f)
	where, kept, err := f.where()
	if err != nil {
		return nil, fmt.Errorf("store: count finished sessions: %w", err)
	}
	var args []any
	listed := `0`
	if f.TopLevel {
		reach, rerr := f.reach()
		if rerr != nil {
			return nil, fmt.Errorf("store: count finished sessions: %w", rerr)
		}
		listed = listedUnder(reach)
		args = append(args, reach...)
	}
	past := `0`
	if next != nil {
		var bound []any
		if past, bound, err = order.after(next); err != nil {
			return nil, fmt.Errorf("store: count finished sessions: %w", err)
		}
		args = append(args, bound...)
	}
	rows, err := d.db.QueryContext(ctx,
		`SELECT r.workspace_id, r.archived_at IS NOT NULL, r.member_id, `+endedBadly+`, `+listed+`, COUNT(*), COALESCE(SUM(`+past+`), 0)
		 FROM visible_runs r WHERE `+where+` AND r.status IN (`+terminalStatuses+`) GROUP BY 1, 2, 3, 4, 5`,
		append(args, kept...)...)
	if err != nil {
		return nil, fmt.Errorf("store: count finished sessions: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	out := make(map[domain.WorkspaceID]FinishedRunCounts)
	for rows.Next() {
		var (
			ws                   domain.WorkspaceID
			owner                domain.MemberID
			shelved, bad, nested bool
			n, older             int
		)
		if err := rows.Scan(&ws, &shelved, &owner, &bad, &nested, &n, &older); err != nil {
			return nil, fmt.Errorf("store: count finished sessions: %w", err)
		}
		c := out[ws]
		if c.Owners == nil {
			c.Owners = make(map[domain.MemberID]RunCounts)
		}
		own := c.Owners[owner]
		switch {
		case nested:
		case shelved:
			c.Archived, own.Archived = c.Archived+n, own.Archived+n
		default:
			c.Finished, own.Finished = c.Finished+n, own.Finished+n
		}
		switch {
		case !bad:
		case shelved:
			c.ArchivedFailed, own.ArchivedFailed = c.ArchivedFailed+n, own.ArchivedFailed+n
		default:
			c.Failed, own.Failed = c.Failed+n, own.Failed+n
		}
		if own != (RunCounts{}) {
			c.Owners[owner] = own
		}
		c.Older = c.Older || !nested && shelved == archived && older > 0
		out[ws] = c
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: count finished sessions: %w", err)
	}
	return out, nil
}

// ListRunsByID returns the runs with these IDs that exist, in no order.
func (d *DB) ListRunsByID(ctx context.Context, ids []domain.RunID) ([]*domain.Run, error) {
	encoded, err := json.Marshal(ids)
	if err != nil {
		return nil, fmt.Errorf("store: list sessions by id: %w", err)
	}
	return d.listRuns(ctx, "list sessions by id",
		runSnapshotQuery("visible_runs", `runs.id IN (SELECT value FROM json_each(?))`), string(encoded))
}
