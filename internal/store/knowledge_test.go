package store

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// seedKnowledgeV130 opens a v130 database with members m-ada (collaborator)
// and m-root (admin), workspaces w1 and w2, sessions r1 and r2 in w1 (r2
// with an extra repository in w2), and the notes given, then migrates it.
func seedKnowledgeV130(t *testing.T, notes string) *DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, 130)
	seed := `
		INSERT INTO members (id, display_name, public_key, color, role, created_at) VALUES
			('m-ada', 'Ada', ?1, '#e6194b', 'collaborator', 1),
			('m-root', 'Root', ?2, '#3cb44b', 'admin', 1);
		INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin) VALUES
			('w1', 'proj', 1, '{}', 'main', '', ''),
			('w2', 'lib', 1, '{}', 'main', '', '');
		INSERT INTO runs (id, workspace_id, member_id, account_member_id, task, harness, mode, status, branch, worktree, created_at) VALUES
			('r1', 'w1', 'm-ada', 'm-ada', 'a', 'claude', 'acp', 'completed', 'b1', 'w', 1),
			('r2', 'w1', 'm-ada', 'm-ada', 'b', 'claude', 'acp', 'completed', 'b2', 'w', 1),
			('r3', 'w1', 'm-ada', 'm-ada', 'c', 'claude', 'acp', 'completed', 'b3', 'w', 1);
		INSERT INTO run_repos (run_id, position, workspace_id, name, mount_path, base_branch, base_commit) VALUES
			('r2', 1, 'w2', 'lib', '/lib', 'main', 'c0');
		` + notes
	if _, err := raw.Exec(seed, testKey(t, "ada"), testKey(t, "root")); err != nil {
		t.Fatalf("seed v130: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open (migration from v130): %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func columnIDs(t *testing.T, db *DB, query string, args ...any) []string {
	t.Helper()
	rows, err := db.db.Query(query, args...)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer func() { _ = rows.Close() }()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	slices.Sort(ids)
	return ids
}

func mustCreateKnowledge(t *testing.T, db *DB, item *KnowledgeItem) *KnowledgeItem {
	t.Helper()
	if err := db.CreateKnowledge(context.Background(), item); err != nil {
		t.Fatalf("CreateKnowledge: %v", err)
	}
	return item
}

// Requirement R3: deleting a session purges, from both stores and the
// full-text indexes, its unpinned notes (one pinned at migration and
// unpinned since included) and its unpinned agent knowledge, and keeps its
// pinned notes, a pinned outcome note at its current report only, a rule it proposed that an admin activated and its proposal
// nobody activated, each with its provenance and stored reach.
func TestDeleteRunPurgesWhatTodayDeletes(t *testing.T) {
	t.Parallel()
	db := seedKnowledgeV130(t, `
		INSERT INTO memory (id, workspace_id, kind, scope, source, source_ref, title, body, author_member_id, run_id, hash,
			pinned_by, pinned_at, created_at, updated_at) VALUES
			('note-loose', 'w1', 'gotcha', 'workspace', 'agent', '', 'Loose zebracorn', 'Loose zebracorn', 'm-ada', 'r1', 'h1', '', NULL, 1, 1),
			('note-unpinned', 'w1', 'gotcha', 'workspace', 'agent', '', 'Was pinned quokkabeam', 'Was pinned quokkabeam', 'm-ada', 'r1', 'h2', 'm-root', 2, 2, 2),
			('note-kept', 'w1', 'gotcha', 'workspace', 'agent', '', 'Still pinned yakshaver', 'Still pinned yakshaver', 'm-ada', 'r1', 'h3', 'm-root', 3, 3, 3),
			('note-outcome', 'w1', 'outcome', 'workspace', 'report', 'rep-1', 'success: narwhalfin', 'narwhalfin', 'm-ada', 'r1', 'h4', '', NULL, 4, 4),
			('note-other', 'w1', 'gotcha', 'workspace', 'agent', '', 'Other session ocelotwing', 'Other session ocelotwing', 'm-ada', 'r2', 'h5', '', NULL, 5, 5),
			('note-report', 'w1', 'outcome', 'workspace', 'report', 'rep-2', 'failure: walrusgrief', 'walrusgrief', 'm-ada', 'r3', 'h6', 'm-root', 6, 6, 6);`)
	ctx := context.Background()
	if _, err := db.UnpinMemory(ctx, "w1", "note-unpinned", nil); err != nil {
		t.Fatalf("UnpinMemory: %v", err)
	}
	if _, err := db.db.ExecContext(ctx, `UPDATE memory SET source_ref = 'rep-3', title = 'success: puffinledger', body = 'puffinledger', updated_at = 7 WHERE id = 'note-report'`); err != nil {
		t.Fatal(err)
	}
	fromRun := func(body string) KnowledgeVersion {
		return KnowledgeVersion{Body: body, Source: MemoryFromAgent, AuthorID: "m-ada", RunID: "r1"}
	}
	rule := mustCreateKnowledge(t, db, &KnowledgeItem{WorkspaceID: "w1", Type: KnowledgeRule, ScopeKind: KnowledgeScopeWorkspace,
		Current: fromRun("Run make lint before pushing gnuwhistle")})
	if _, err := db.ActivateKnowledge(ctx, "w1", rule.ID, 1, "m-root"); err != nil {
		t.Fatalf("ActivateKnowledge: %v", err)
	}
	proposal := mustCreateKnowledge(t, db, &KnowledgeItem{WorkspaceID: "w1", Type: KnowledgeRule, ScopeKind: KnowledgeScopeWorkspace,
		Current: fromRun("Unapproved lemurtide")})
	fact := mustCreateKnowledge(t, db, &KnowledgeItem{WorkspaceID: "w1", Type: KnowledgeFact, ScopeKind: KnowledgeScopeWorkspace,
		Current: fromRun("Agent fact wombatquill")})

	for _, run := range []domain.RunID{"r1", "r3"} {
		if err := db.DeleteRun(ctx, run); err != nil {
			t.Fatalf("DeleteRun(%s): %v", run, err)
		}
	}

	kept := []string{"note-kept", "note-other", "note-report", proposal.ID, rule.ID}
	slices.Sort(kept)
	purged := []string{"note-loose", "note-outcome", "note-unpinned", fact.ID}
	slices.Sort(purged)
	if got := columnIDs(t, db, `SELECT id FROM memory`); !slices.Equal(got, []string{"note-kept", "note-other", "note-report"}) {
		t.Errorf("memory after DeleteRun = %v; want the pinned notes and the other session's", got)
	}
	if got := columnIDs(t, db, `SELECT id FROM knowledge_items`); !slices.Equal(got, kept) {
		t.Errorf("knowledge items after DeleteRun = %v; want %v", got, kept)
	}
	if got := columnIDs(t, db, `SELECT DISTINCT item_id FROM knowledge_versions`); !slices.Equal(got, kept) {
		t.Errorf("knowledge versions after DeleteRun = %v; want %v", got, kept)
	}
	if got := columnIDs(t, db, `SELECT item_id FROM knowledge_purges WHERE reason = 'session deleted' AND run_id = 'r1'`); !slices.Equal(got, purged) {
		t.Errorf("purge tombstones = %v; want %v", got, purged)
	}
	if got := columnIDs(t, db, `SELECT version FROM knowledge_versions WHERE item_id = 'note-report'`); !slices.Equal(got, []string{"2"}) {
		t.Errorf("versions of the pinned outcome note = %v; want only the current report, v2", got)
	}
	for _, word := range []string{"zebracorn", "quokkabeam", "narwhalfin", "wombatquill", "walrusgrief"} {
		for _, index := range []string{"knowledge_fts", "memory_fts"} {
			if got := columnIDs(t, db, `SELECT rowid FROM `+index+` WHERE `+index+` MATCH ?`, word); len(got) != 0 {
				t.Errorf("%s still matches purged %q: %v", index, word, got)
			}
		}
	}
	for _, word := range []string{"yakshaver", "gnuwhistle", "lemurtide", "ocelotwing"} {
		if got := columnIDs(t, db, `SELECT rowid FROM knowledge_fts WHERE knowledge_fts MATCH ?`, word); len(got) != 1 {
			t.Errorf("knowledge_fts matches kept %q %d times; want once", word, len(got))
		}
	}
	if _, _, err := db.GetKnowledge(ctx, "w1", "note-loose", nil); !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "purged: session deleted") {
		t.Errorf("GetKnowledge of a purged note = %v; want not found, purged: session deleted", err)
	}
	if _, _, err := db.GetKnowledge(ctx, "w1", "note-loose", []domain.WorkspaceID{"w1"}); !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "purged") {
		t.Errorf("GetKnowledge of a purged note by a reader inside its reach = %v; want not found, purged", err)
	}
	if _, _, err := db.GetKnowledge(ctx, "w1", "note-loose", []domain.WorkspaceID{"w2"}); !errors.Is(err, ErrNotFound) || strings.Contains(err.Error(), "purged") {
		t.Errorf("GetKnowledge of a purged note by a reader outside its reach = %v; want an ordinary not found", err)
	}
	got, versions, err := db.GetKnowledge(ctx, "w1", rule.ID, []domain.WorkspaceID{"w1"})
	if err != nil {
		t.Fatalf("GetKnowledge(rule) by a member reaching w1: %v", err)
	}
	if got.State != KnowledgeActive || got.Trust != KnowledgeTrustAuthority || versions[0].RunID != "r1" || versions[0].ApprovedBy != "m-root" {
		t.Errorf("rule after DeleteRun = %s %s, run %q approved by %q; want active authority from r1 approved by m-root",
			got.State, got.Trust, versions[0].RunID, versions[0].ApprovedBy)
	}
	if _, _, err := db.GetKnowledge(ctx, "w1", "note-kept", []domain.WorkspaceID{"w1"}); err != nil {
		t.Errorf("pinned note of the deleted session, read by a member reaching w1: %v", err)
	}
}

// Every memory row becomes an item with its id, state, trust, pin and
// stored reach, and version 1 holds its text and provenance.
func TestKnowledgeMigrationFromV130(t *testing.T) {
	t.Parallel()
	db := seedKnowledgeV130(t, `
		UPDATE members SET merged_into = 'm-root' WHERE id = 'm-ada';
		INSERT INTO memory (id, workspace_id, kind, scope, source, source_ref, title, body, files, author_member_id, run_id,
			harness, commit_sha, hash, superseded_by, invalid_at, pinned_by, pinned_at, created_at, updated_at) VALUES
			('note-old', 'w1', 'convention', 'workspace', 'member', '', 'Old', 'Old', '', 'm-root', '', '', '', 'h1', 'note-new', 5, '', NULL, 1, 5),
			('note-new', 'w1', 'decision', 'workspace', 'member', '', 'New', 'New', 'a.go' || char(10) || 'b.go', 'm-root', '', '', 'c1', 'h2', '', NULL, 'm-root', 6, 2, 6),
			('note-mine', 'w1', 'preference', 'member', 'agent', '', 'Mine', 'Mine', '', 'm-ada', 'r2', 'codex', '', 'h3', '', NULL, '', NULL, 3, 3),
			('note-gone', 'w1', 'outcome', 'workspace', 'report', 'rep-9', 'success: gone', 'gone', '', 'm-ada', 'r-deleted', 'claude', '', 'h4', '', NULL, '', NULL, 4, 4);`)
	type row struct{ typ, scopeKind, scopeRef, state, trust, superseded, owner, pinnedBy, noteKind, reach string }
	rows, err := db.db.Query(`SELECT id, type, scope_kind, scope_ref, state, trust, superseded_by, owner_member_id, pinned_by, note_kind,
		CASE WHEN reach IS NULL THEN 'NULL' ELSE (SELECT json_group_array(value) FROM (SELECT value FROM json_each(reach) ORDER BY value)) END
		FROM knowledge_items`)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]row{}
	for rows.Next() {
		var id string
		var r row
		if scanErr := rows.Scan(&id, &r.typ, &r.scopeKind, &r.scopeRef, &r.state, &r.trust, &r.superseded, &r.owner, &r.pinnedBy, &r.noteKind, &r.reach); scanErr != nil {
			t.Fatal(scanErr)
		}
		got[id] = r
	}
	if err = rows.Close(); err != nil {
		t.Fatal(err)
	}
	want := map[string]row{
		"note-old":  {"knowledge", "workspace", "", "superseded", "agent", "note-new", "m-root", "", "convention", "[]"},
		"note-new":  {"decision", "workspace", "", "active", "agent", "", "m-root", "m-root", "decision", "[]"},
		"note-mine": {"knowledge", "member", "m-root", "active", "agent", "", "m-root", "", "preference", `["w1","w2"]`},
		"note-gone": {"knowledge", "workspace", "", "active", "agent", "", "m-root", "", "outcome", "NULL"},
	}
	if len(got) != len(want) {
		t.Errorf("migrated %d items; want %d", len(got), len(want))
	}
	for id, w := range want {
		if g := got[id]; g != w {
			t.Errorf("%s: migrated as %+v; want %+v", id, g, w)
		}
	}
	ctx := context.Background()
	item, versions, err := db.GetKnowledge(ctx, "w1", "note-new", nil)
	if err != nil {
		t.Fatalf("GetKnowledge: %v", err)
	}
	v := versions[0]
	if len(versions) != 1 || v.Version != 1 || v.Body != "New" || !slices.Equal(v.Files, []string{"a.go", "b.go"}) ||
		v.Commit != "c1" || v.Source != MemoryFromMember || v.Hash != "h2" || item.Current.Body != "New" {
		t.Errorf("note-new versions = %+v; want one version with its text, files, commit, source and hash", versions)
	}
	if _, versions, err = db.GetKnowledge(ctx, "w1", "note-gone", nil); err != nil || versions[0].SourceRef != "rep-9" || versions[0].RunID != "r-deleted" {
		t.Errorf("outcome note of a deleted session = %+v, %v; want report rep-9 from r-deleted", versions, err)
	}
	if _, _, err = db.GetKnowledge(ctx, "w1", "note-gone", []domain.WorkspaceID{"w1", "w2"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("note of a session deleted before the migration, read by a member = %v; want not found, as memory hides it", err)
	}
	if _, _, err = db.GetKnowledge(ctx, "w1", "note-mine", []domain.WorkspaceID{"w1"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("note of a session with a repository in w2, read by a member reaching w1 only = %v; want not found", err)
	}
	if ids := knowledgeIDs(t, db, KnowledgeQuery{Workspace: "w1", Words: "new old"}); !slices.Equal(ids, []string{"note-new"}) {
		t.Errorf("search after migration = %v; want the live note only", ids)
	}
}

func knowledgeIDs(t *testing.T, db *DB, q KnowledgeQuery) []string {
	t.Helper()
	if q.Limit == 0 {
		q.Limit = 10
	}
	items, err := db.SearchKnowledge(context.Background(), q)
	if err != nil {
		t.Fatalf("SearchKnowledge(%+v): %v", q, err)
	}
	ids := []string{}
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	return ids
}

// The knowledge switch is off on a workspace that existed before it and on
// a new one, and only its own setter turns it on.
func TestWorkspaceKnowledgeSwitchStartsOff(t *testing.T) {
	t.Parallel()
	db := seedKnowledgeV130(t, "")
	ctx := t.Context()
	fresh := &domain.Workspace{Name: "fresh", BaseBranch: domain.DefaultBaseBranch}
	if err := db.CreateWorkspace(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	for _, id := range []domain.WorkspaceID{"w1", fresh.ID} {
		if ws, err := db.GetWorkspace(ctx, id); err != nil || ws.Knowledge {
			t.Fatalf("workspace %s = %+v, %v; want the knowledge switch off", id, ws, err)
		}
	}
	before, readErr := db.GetWorkspace(ctx, "w1")
	if readErr != nil {
		t.Fatal(readErr)
	}
	if err := db.SetWorkspaceKnowledge(ctx, "w1", true); err != nil {
		t.Fatal(err)
	}
	if ws, err := db.GetWorkspace(ctx, "w1"); err != nil || !ws.Knowledge || ws.Questions != before.Questions {
		t.Fatalf("w1 after turning knowledge on = %+v, %v; want knowledge on and questions untouched", ws, err)
	}
	if err := db.SetWorkspaceKnowledge(ctx, "missing", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetWorkspaceKnowledge on a missing workspace = %v, want ErrNotFound", err)
	}
}

// Every write to memory lands on its item in the same transaction: an add,
// a replacement, a pin and unpin, an outcome rewrite as a new version, a
// removal and a member merge.
func TestKnowledgeMirrorsMemory(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	w := mustCreateWorkspace(t, db)
	ada, bob := mustCreateMember(t, db), mustCreateTeammate(t, db)
	run := mustCreateRun(t, db, w.ID, ada.ID, domain.RunRunning)
	item := func(id string) *KnowledgeItem {
		t.Helper()
		got, _, err := db.GetKnowledge(ctx, w.ID, id, nil)
		if err != nil {
			t.Fatalf("GetKnowledge(%s): %v", id, err)
		}
		return got
	}
	old := mustAddNote(t, db, &Memory{WorkspaceID: w.ID, RunID: run.ID, AuthorID: ada.ID, Body: "Hold the lease first."})
	if got := item(old.ID); got.State != KnowledgeActive || got.Trust != KnowledgeTrustAgent || got.NoteKind != MemoryGotcha || got.Current.RunID != run.ID {
		t.Fatalf("added note's item = %+v; want an active agent gotcha from the session", got)
	}
	if _, err := db.PinMemory(ctx, w.ID, old.ID, ada.ID, "", nil); err != nil {
		t.Fatal(err)
	}
	if got := item(old.ID); got.PinnedBy != ada.ID || got.PinnedAt == nil {
		t.Fatalf("pinned note's item pinned by %q at %v; want Ada", got.PinnedBy, got.PinnedAt)
	}
	replacement := &Memory{WorkspaceID: w.ID, Kind: MemoryGotcha, Source: MemoryFromMember, AuthorID: ada.ID, Body: "Hold the lease, then reattach."}
	if _, _, err := db.SupersedeMemory(ctx, old.ID, replacement, false, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := item(old.ID); got.State != KnowledgeSuperseded || got.SupersededBy != replacement.ID || got.PinnedAt != nil {
		t.Errorf("replaced note's item = %s by %q pinned %v; want superseded by %s, unpinned", got.State, got.SupersededBy, got.PinnedAt, replacement.ID)
	}
	if got := item(replacement.ID); got.PinnedBy != ada.ID || got.Trust != KnowledgeTrustAgent {
		t.Errorf("replacement's item pinned by %q trust %s; want Ada's pin and agent: a member source may be a connector", got.PinnedBy, got.Trust)
	}
	mine := mustAddNote(t, db, &Memory{WorkspaceID: w.ID, Scope: MemoryScopeMember, Source: MemoryFromMember, AuthorID: ada.ID, Body: "Prefer tables."})
	if _, err := db.PinMemory(ctx, w.ID, mine.ID, ada.ID, "", nil); err != nil {
		t.Fatal(err)
	}
	tx, err := db.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = mergeRows(ctx, tx, *bob, *ada, domain.RoleCollaborator, false, time.Now()); err != nil {
		t.Fatalf("mergeRows: %v", err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{replacement.ID, mine.ID} {
		if got := item(id); got.PinnedBy != bob.ID || got.OwnerID != bob.ID {
			t.Errorf("%s after merging Ada into Bob: pinned by %q, owner %q; want Bob", id, got.PinnedBy, got.OwnerID)
		}
	}
	if _, err = db.UnpinMemory(ctx, w.ID, mine.ID, nil); err != nil {
		t.Fatal(err)
	}
	if got := item(mine.ID); got.ScopeKind != KnowledgeScopeMember || got.ScopeRef != string(bob.ID) || got.PinnedAt != nil {
		t.Errorf("member note unpinned after the merge: scope %s %q pinned %v; want Bob's, unpinned", got.ScopeKind, got.ScopeRef, got.PinnedAt)
	}

	tx, err = db.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	outcome := &Memory{WorkspaceID: w.ID, Kind: MemoryOutcome, Scope: MemoryScopeWorkspace, Source: MemoryFromReport,
		SourceRef: "rep-1", Title: "success: first", Body: "first", RunID: run.ID}
	first, err := upsertReportMemory(ctx, tx, outcome)
	if err != nil {
		t.Fatal(err)
	}
	outcome.SourceRef, outcome.Title, outcome.Body = "rep-2", "success: second", "second"
	if _, err = upsertReportMemory(ctx, tx, outcome); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	got, versions, err := db.GetKnowledge(ctx, w.ID, first.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != 2 || len(versions) != 2 || versions[0].Body != "first" || versions[1].Body != "second" || versions[1].SourceRef != "rep-2" {
		t.Errorf("rewritten outcome = v%d %+v; want two versions, the second from rep-2", got.Version, versions)
	}
	if ids := knowledgeIDs(t, db, KnowledgeQuery{Workspace: w.ID, Words: "first second"}); len(ids) != 0 {
		t.Errorf("default search = %v; want no session outcome", ids)
	}
	if ids := knowledgeIDs(t, db, KnowledgeQuery{Workspace: w.ID, Words: "first second", Sessions: true}); !slices.Equal(ids, []string{first.ID}) {
		t.Errorf("session search = %v; want the outcome at its latest version only", ids)
	}

	if err := db.DeleteMemory(ctx, w.ID, mine.ID, "", nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.GetKnowledge(ctx, w.ID, mine.ID, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("removed note's item = %v; want not found", err)
	}
	if ids := knowledgeIDs(t, db, KnowledgeQuery{Workspace: w.ID, Words: "tables"}); len(ids) != 0 {
		t.Errorf("search for a removed note = %v; want none", ids)
	}
	if err := db.DeleteRun(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteWorkspace(ctx, w.ID); err != nil {
		t.Fatal(err)
	}
	if got := columnIDs(t, db, `SELECT rowid FROM knowledge_fts`); len(got) != 0 {
		t.Errorf("knowledge_fts after the workspace is deleted = %v; want empty", got)
	}
}

// The policy table decides what a write becomes: an agent's rule is a
// proposal until a person activates it with authority, a directive expires
// within a day, knowledge is active at once and capped at confirmed, and a
// revision needs the version it was made from.
func TestKnowledgeWritesFollowPolicy(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	w := mustCreateWorkspace(t, db)
	ada, bob := mustCreateMember(t, db), mustCreateTeammate(t, db)
	byAgent := func(body string) KnowledgeVersion {
		return KnowledgeVersion{Body: body, Source: MemoryFromAgent, AuthorID: ada.ID}
	}
	rule := mustCreateKnowledge(t, db, &KnowledgeItem{WorkspaceID: w.ID, Type: KnowledgeRule, ScopeKind: KnowledgeScopeWorkspace,
		Current: byAgent("Never force-push main\n\n1. Rebase\n\t2. Push")})
	if rule.State != KnowledgeProposed || rule.Trust != KnowledgeTrustAgent || !strings.HasPrefix(rule.ID, "kn-") || rule.Current.Title != "Never force-push main" {
		t.Fatalf("agent rule = %s %s %s %q; want a kn- proposal at agent titled by its first line", rule.ID, rule.State, rule.Trust, rule.Current.Title)
	}
	if ids := knowledgeIDs(t, db, KnowledgeQuery{Workspace: w.ID, Words: "force"}); len(ids) != 0 {
		t.Errorf("default search found the proposal %v; want active items only", ids)
	}
	if _, err := db.ReviseKnowledge(ctx, w.ID, rule.ID, 1, byAgent("Never force-push main or release"), ""); err != nil {
		t.Fatalf("agent revision of its proposal: %v", err)
	}
	stale, err := db.ActivateKnowledge(ctx, w.ID, rule.ID, 1, bob.ID)
	if !errors.Is(err, ErrConflict) || stale != nil ||
		err.Error() != "store: conflict: rule "+rule.ID+" changed since you reviewed it (now v2); review v2 and activate it again" {
		t.Errorf("activation of the version Bob reviewed after the author revised it = %v; want the changed-since conflict", err)
	}
	if got, _, _ := db.GetKnowledge(ctx, w.ID, rule.ID, nil); got.State != KnowledgeProposed || got.Trust != KnowledgeTrustAgent {
		t.Errorf("rule after the refused activation = %s %s; want still a proposal at agent", got.State, got.Trust)
	}
	activated, err := db.ActivateKnowledge(ctx, w.ID, rule.ID, 2, bob.ID)
	if err != nil {
		t.Fatal(err)
	}
	if activated.State != KnowledgeActive || activated.Trust != KnowledgeTrustAuthority || activated.Current.ApprovedBy != bob.ID ||
		activated.Current.ApprovedAt == nil || activated.OwnerID != bob.ID || activated.Current.AuthorID != ada.ID {
		t.Errorf("activated rule = %+v; want active authority approved and owned by Bob, written by Ada", activated)
	}
	if _, err = db.ActivateKnowledge(ctx, w.ID, rule.ID, 2, bob.ID); !errors.Is(err, ErrConflict) {
		t.Errorf("second activation = %v; want conflict", err)
	}
	byMember := KnowledgeVersion{Body: "Never push main", Source: MemoryFromMember, AuthorID: ada.ID}
	if _, err = db.ReviseKnowledge(ctx, w.ID, rule.ID, 3, byMember, bob.ID); !errors.Is(err, ErrConflict) ||
		err.Error() != "store: conflict: rule "+rule.ID+" changed since you opened it (now v2); review v2 and save again" {
		t.Errorf("revision from a version that does not exist = %v; want the changed-since conflict", err)
	}
	for name, c := range map[string]struct {
		v  KnowledgeVersion
		by domain.MemberID
	}{
		"agent's change, approved":      {byAgent("Push main freely"), bob.ID},
		"person's change, not approved": {byMember, ""},
	} {
		if _, err = db.ReviseKnowledge(ctx, w.ID, rule.ID, 2, c.v, c.by); !errors.Is(err, ErrConflict) {
			t.Errorf("%s to an active rule = %v; want conflict", name, err)
		}
	}
	revised, err := db.ReviseKnowledge(ctx, w.ID, rule.ID, 2, byMember, bob.ID)
	if err != nil {
		t.Fatal(err)
	}
	if revised.Version != 3 || revised.Current.Body != "Never push main" || revised.State != KnowledgeActive || revised.Current.ApprovedBy != bob.ID {
		t.Errorf("revised rule = v%d %q %s approved by %q; want v3 with the new body, active, approved by Bob", revised.Version, revised.Current.Body, revised.State, revised.Current.ApprovedBy)
	}
	if ids := knowledgeIDs(t, db, KnowledgeQuery{Workspace: w.ID, Words: "force"}); len(ids) != 0 {
		t.Errorf("search for the old version's word = %v; want only the current version indexed", ids)
	}
	if ids := knowledgeIDs(t, db, KnowledgeQuery{Workspace: w.ID, Words: "push", Type: KnowledgeRule}); !slices.Equal(ids, []string{rule.ID}) {
		t.Errorf("rule search = %v; want %s", ids, rule.ID)
	}

	fact := mustCreateKnowledge(t, db, &KnowledgeItem{WorkspaceID: w.ID, Type: KnowledgeFact, ScopeKind: KnowledgeScopeWorkspace,
		Current: KnowledgeVersion{Body: "The scheduler owns containers.", Source: MemoryFromMember, AuthorID: ada.ID}})
	if fact.State != KnowledgeActive || fact.Trust != KnowledgeTrustConfirmed || fact.OwnerID != ada.ID {
		t.Errorf("member knowledge = %s %s owner %q; want active confirmed owned by Ada", fact.State, fact.Trust, fact.OwnerID)
	}
	if _, err = db.ActivateKnowledge(ctx, w.ID, fact.ID, 1, ada.ID); !errors.Is(err, ErrConflict) {
		t.Errorf("activating active knowledge = %v; want conflict", err)
	}
	if _, err = db.ReviseKnowledge(ctx, w.ID, fact.ID, 1, byAgent("The scheduler owns VMs."), bob.ID); err == nil {
		t.Error("approved revision of knowledge without authority succeeded; want refused")
	}

	soon, late := time.Now().Add(time.Hour), time.Now().Add(25*time.Hour)
	for _, c := range []struct {
		name string
		item KnowledgeItem
		want string
	}{
		{"long directive", KnowledgeItem{Type: KnowledgeRule, Directive: true, ExpiresAt: &late, ScopeKind: KnowledgeScopeWorkspace}, "a directive expires within 24h0m0s"},
		{"directive knowledge", KnowledgeItem{Type: KnowledgeFact, Directive: true, ExpiresAt: &soon, ScopeKind: KnowledgeScopeWorkspace}, "only a rule can be a directive"},
		{"unknown type", KnowledgeItem{Type: "preference", ScopeKind: KnowledgeScopeWorkspace}, `type must be rule, knowledge, lesson or decision; got "preference"`},
		{"member scope without member", KnowledgeItem{Type: KnowledgeFact, ScopeKind: KnowledgeScopeMember}, "a member scope names what it applies to"},
		{"workspace scope with ref", KnowledgeItem{Type: KnowledgeFact, ScopeKind: KnowledgeScopeWorkspace, ScopeRef: "x"}, "a workspace scope names nothing"},
		{"long knowledge", KnowledgeItem{Type: KnowledgeLesson, ScopeKind: KnowledgeScopeWorkspace, Current: KnowledgeVersion{Body: strings.Repeat("a", 1025)}}, "a lesson holds at most 1024 bytes; got 1025"},
	} {
		c.item.WorkspaceID = w.ID
		if c.item.Current.Body == "" {
			c.item.Current.Body = "Hold merges."
		}
		c.item.Current.Source = MemoryFromMember
		if err := db.CreateKnowledge(ctx, &c.item); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: CreateKnowledge = %v; want %q", c.name, err, c.want)
		}
	}
	directive := mustCreateKnowledge(t, db, &KnowledgeItem{WorkspaceID: w.ID, Type: KnowledgeRule, Directive: true, ExpiresAt: &soon,
		ScopeKind: KnowledgeScopeWorkspace, Current: KnowledgeVersion{Body: strings.Repeat("Hold merges. ", 150), Source: MemoryFromMember}})
	if !directive.Directive || directive.ExpiresAt == nil || directive.State != KnowledgeProposed {
		t.Errorf("directive = %+v; want a proposed directive with its expiry", directive)
	}
}

// An outcome note rewritten after a handoff belongs to the new owner, as
// it would had the server upgraded after the handoff; version 1 keeps the
// first owner as its author.
func TestKnowledgeOutcomeOwnerFollowsHandoff(t *testing.T) {
	db := seedKnowledgeV130(t, "")
	ctx := context.Background()
	report := func(ref, body string) OutcomeNote {
		t.Helper()
		tx, err := db.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		note, err := upsertReportMemory(ctx, tx, &Memory{WorkspaceID: "w1", Kind: MemoryOutcome, Scope: MemoryScopeWorkspace,
			Source: MemoryFromReport, SourceRef: ref, Title: "failure: " + body, Body: body, RunID: "r1"})
		if err != nil {
			t.Fatal(err)
		}
		if err = tx.Commit(); err != nil {
			t.Fatal(err)
		}
		return note
	}
	note := report("rep-1", "first")
	// The owner change TransferRunWithHandoff makes.
	if _, err := db.db.ExecContext(ctx, `UPDATE runs SET member_id = 'm-root' WHERE id = 'r1'`); err != nil {
		t.Fatal(err)
	}
	report("rep-2", "second")
	item, versions, err := db.GetKnowledge(ctx, "w1", note.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if item.OwnerID != "m-root" || len(versions) != 2 || versions[0].AuthorID != "m-ada" || versions[1].AuthorID != "m-root" {
		t.Errorf("outcome after a handoff: owner %q, versions %+v; want owner m-root, v1 by m-ada, v2 by m-root", item.OwnerID, versions)
	}
}

// A reader who reaches the replaced note but not its replacement does not
// learn the replacement's id; one who reaches both does.
func TestKnowledgeHidesReplacementOutOfReach(t *testing.T) {
	db := seedKnowledgeV130(t, "")
	ctx := context.Background()
	old := mustAddNote(t, db, &Memory{WorkspaceID: "w1", RunID: "r1", AuthorID: "m-ada", Body: "Only w1 saw this."})
	replacement := &Memory{WorkspaceID: "w1", Kind: MemoryGotcha, Source: MemoryFromAgent, RunID: "r2", AuthorID: "m-ada", Body: "w2 shaped this."}
	if _, _, err := db.SupersedeMemory(ctx, old.ID, replacement, false, nil, nil); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		reach []domain.WorkspaceID
		want  string
	}{
		{[]domain.WorkspaceID{"w1"}, ""},
		{[]domain.WorkspaceID{"w1", "w2"}, replacement.ID},
		{nil, replacement.ID},
	} {
		got, _, err := db.GetKnowledge(ctx, "w1", old.ID, c.reach)
		if err != nil {
			t.Fatalf("GetKnowledge(%v): %v", c.reach, err)
		}
		if got.SupersededBy != c.want {
			t.Errorf("replaced note read by a member reaching %v names %q; want %q", c.reach, got.SupersededBy, c.want)
		}
		listed, err := db.SearchKnowledge(ctx, KnowledgeQuery{Workspace: "w1", Workspaces: c.reach, States: []KnowledgeState{KnowledgeSuperseded}, Limit: 10})
		if err != nil || len(listed) != 1 || listed[0].SupersededBy != c.want {
			t.Errorf("replaced notes listed by a member reaching %v = %+v, %v; want the note naming %q", c.reach, listed, err, c.want)
		}
	}
}

// An active item without authority takes the trust of its newest text's
// source, so deleting the session that wrote version 1 keeps knowledge a
// person rewrote and erases knowledge an agent rewrote. A proposal keeps
// its trust until a person activates it.
func TestKnowledgeRevisionTrustFollowsSource(t *testing.T) {
	db := seedKnowledgeV130(t, "")
	ctx := context.Background()
	fact := func(source MemorySource, body string) *KnowledgeItem {
		return mustCreateKnowledge(t, db, &KnowledgeItem{WorkspaceID: "w1", Type: KnowledgeFact, ScopeKind: KnowledgeScopeWorkspace,
			Current: KnowledgeVersion{Body: body, Source: source, AuthorID: "m-ada", RunID: "r1"}})
	}
	byAgent := fact(MemoryFromAgent, "The agent wrote this first.")
	byMember := fact(MemoryFromMember, "A person wrote this first.")
	proposal := mustCreateKnowledge(t, db, &KnowledgeItem{WorkspaceID: "w1", Type: KnowledgeRule, ScopeKind: KnowledgeScopeWorkspace,
		Current: KnowledgeVersion{Body: "Proposed by an agent.", Source: MemoryFromAgent, RunID: "r1"}})
	for _, c := range []struct {
		item   *KnowledgeItem
		source MemorySource
		want   KnowledgeTrust
	}{
		{byAgent, MemoryFromMember, KnowledgeTrustConfirmed},
		{byMember, MemoryFromAgent, KnowledgeTrustAgent},
		{proposal, MemoryFromMember, KnowledgeTrustAgent},
	} {
		got, err := db.ReviseKnowledge(ctx, "w1", c.item.ID, 1, KnowledgeVersion{Body: "Rewritten: " + c.item.Current.Body, Source: c.source, AuthorID: "m-root"}, "")
		if err != nil {
			t.Fatalf("ReviseKnowledge(%s): %v", c.item.ID, err)
		}
		if got.Trust != c.want || got.State != c.item.State {
			t.Errorf("%s %s rewritten by %s = %s %s; want %s, still %s", c.item.State, c.item.ID, c.source, got.State, got.Trust, c.want, c.item.State)
		}
	}
	revisedInR2 := fact(MemoryFromMember, "A person wrote this; an agent in r2 rewrote it.")
	if _, err := db.ReviseKnowledge(ctx, "w1", revisedInR2.ID, 1, KnowledgeVersion{Body: "Rewritten in r2.", Source: MemoryFromAgent,
		AuthorID: "m-ada", RunID: "r2"}, ""); err != nil {
		t.Fatal(err)
	}
	// Deleting a session judges each item by the session that wrote its
	// current text: none of these is r1's now.
	if err := db.DeleteRun(ctx, "r1"); err != nil {
		t.Fatal(err)
	}
	if got := columnIDs(t, db, `SELECT id FROM knowledge_items`); !slices.Equal(got, sortedIDs(byAgent.ID, byMember.ID, proposal.ID, revisedInR2.ID)) {
		t.Errorf("items after deleting r1 = %v; want every rewritten item and the proposal", got)
	}
	if err := db.DeleteRun(ctx, "r2"); err != nil {
		t.Fatal(err)
	}
	if got := columnIDs(t, db, `SELECT id FROM knowledge_items`); !slices.Equal(got, sortedIDs(byAgent.ID, byMember.ID, proposal.ID)) {
		t.Errorf("items after deleting r2 = %v; want the item r2's agent rewrote purged", got)
	}
}

func sortedIDs(ids ...string) []string {
	slices.Sort(ids)
	return ids
}
