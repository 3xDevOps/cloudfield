package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// formsEnv is a store with a live session, an ended one and a workspace
// rule.
func formsEnv(t *testing.T) (*DB, domain.RunID, domain.RunID, string) {
	t.Helper()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, member.ID, domain.RunRunning).ID
	other := mustCreateRun(t, db, ws.ID, member.ID, domain.RunCompleted).ID
	rule := mustCreateKnowledge(t, db, &KnowledgeItem{WorkspaceID: ws.ID, Type: KnowledgeRule, ScopeKind: KnowledgeScopeWorkspace,
		Current: KnowledgeVersion{Body: "Run make vet.", Source: MemoryFromMember, AuthorID: member.ID}})
	return db, run, other, rule.ID
}

// A delivery holds the whole pack and what its route gave, each with its
// own lines numbered within it. A retry whose route form differs is a new
// delivery, and an inline line needs an inline form.
func TestKnowledgePackKeepsBothForms(t *testing.T) {
	t.Parallel()
	db, run, other, rule := formsEnv(t)
	ctx := context.Background()
	line := func(form, shown string) KnowledgePackLine {
		return KnowledgePackLine{Form: form, ItemID: rule, Version: 1, Block: "authority", Shown: shown}
	}
	p := &KnowledgePack{Member: packMember, RunID: run, Event: KnowledgeLaunch, Channel: "developer instructions", Attempt: "launch",
		Hash: "h1", Body: "whole pack", InlineBody: "quoted pack",
		Lines: []KnowledgePackLine{line(KnowledgeFormInline, "indexed"), line(KnowledgeFormFile, "full"), {Form: KnowledgeFormFile, RunID: other, Block: "reference", Shown: "title"}}}
	d, err := tryPack(db, p)
	if err != nil {
		t.Fatal(err)
	}
	got := mustDelivery(t, db, d.ID)
	if got.Body != "whole pack" || got.InlineBody != "quoted pack" || len(got.Lines) != 3 ||
		got.Lines[0].Form != KnowledgeFormFile || got.Lines[0].Shown != "full" || got.Lines[1].RunID != other ||
		got.Lines[2].Form != KnowledgeFormInline || got.Lines[2].Shown != "indexed" {
		t.Fatalf("stored delivery %+v; want both forms with their own lines", got)
	}
	var positions []int
	rows, err := db.db.QueryContext(ctx, `SELECT position FROM knowledge_delivery_items WHERE delivery_id = ? ORDER BY form, position`, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var n int
		if err = rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		positions = append(positions, n)
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(positions) != 3 || positions[0] != 0 || positions[1] != 1 || positions[2] != 0 {
		t.Errorf("line positions %v; want 0, 1 in the file form and 0 in the inline form", positions)
	}
	retry := *p
	retry.Lines, retry.Resolve, retry.InlineBody = nil, 0, "another quoted pack"
	again, err := tryPack(db, &retry)
	if err != nil {
		t.Fatal(err)
	}
	if again.ID == d.ID {
		t.Error("a retry of the attempt with another route form counted as the same delivery")
	}
	none := &KnowledgePack{Member: packMember, RunID: run, Event: KnowledgeOpen, Channel: "system prompt", Attempt: "open-1", Unreached: true,
		Hash: "h1", Body: "whole pack", Lines: []KnowledgePackLine{line(KnowledgeFormInline, "full")}}
	if _, err = tryPack(db, none); err == nil {
		t.Error("a pack with no inline form took an inline line")
	}
}

// A purge of a version a pack shows only in its route form deletes that
// pack, both forms.
func TestKnowledgePurgeOfAnInlineOnlyVersionDeletesThePack(t *testing.T) {
	t.Parallel()
	db, run, _, rule := formsEnv(t)
	ctx := context.Background()
	d, err := tryPack(db, &KnowledgePack{Member: packMember, RunID: run, Event: KnowledgeLaunch, Channel: "system prompt", Attempt: "launch",
		Hash: "h1", Body: "whole pack", InlineBody: "route pack",
		Lines: []KnowledgePackLine{{Form: KnowledgeFormInline, ItemID: rule, Version: 1, Block: "authority", Shown: "full"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.db.ExecContext(ctx, `DELETE FROM knowledge_versions WHERE item_id = ?`, rule); err != nil {
		t.Fatal(err)
	}
	if got := mustDelivery(t, db, d.ID); !got.Purged || got.Body != "" || got.InlineBody != "" || len(got.Lines) != 1 {
		t.Fatalf("after the purge the delivery is %+v; want its pack deleted and its line kept", got)
	}
}

// A pack recorded before the two forms was given whole on its route: the
// migration keeps it as both forms, its lines in each.
func TestKnowledgeFormsMigrationKeepsEarlierPacks(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, 147)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, public_key, color, role, created_at) VALUES ('m-ada', 'Ada', ?1, '#e6194b', 'collaborator', 1);
		INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin) VALUES ('w1', 'proj', 1, '{}', 'main', '', '');
		INSERT INTO runs (id, workspace_id, member_id, account_member_id, task, harness, mode, status, branch, worktree, created_at) VALUES
			('r1', 'w1', 'm-ada', 'm-ada', 'a', 'claude', 'acp', 'running', 'b1', 'w', 1),
			('r2', 'w1', 'm-ada', 'm-ada', 'b', 'claude', 'acp', 'completed', 'b2', 'w', 1);
		INSERT INTO knowledge_deliveries (id, run_id, member_id, seq, hash, event, channel, attempt, file_state, notice_state, created_at) VALUES
			(1, 'r1', 'm-ada', 1, 'h1', 'launch', 'system prompt', 'launch', 'written', 'none', 1);
		INSERT INTO knowledge_packs (delivery_id, body) VALUES (1, 'launch pack');
		INSERT INTO knowledge_delivery_items (delivery_id, position, run_id, block, shown) VALUES (1, 0, 'r2', 'reference', 'title');`,
		testKey(t, "ada")); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	got := mustDelivery(t, db, 1)
	if got.Body != "launch pack" || got.InlineBody != "launch pack" || len(got.Lines) != 2 ||
		got.Lines[0].Form != KnowledgeFormFile || got.Lines[1].Form != KnowledgeFormInline || got.Lines[1].RunID != "r2" {
		t.Fatalf("the earlier delivery is %+v; want it as both forms", got)
	}
	if err = db.DeleteRun(context.Background(), domain.RunID("r2")); err != nil {
		t.Fatal(err)
	}
	if got = mustDelivery(t, db, 1); !got.Purged {
		t.Fatal("deleting a session the earlier pack names kept the pack: the purge triggers do not see the rebuilt lines")
	}
}

// An open whose route failed while its agent went on owes a notice, unless
// the agent already holds that pack. A notice the open retired with the
// same pack is owed again under its own key, and a delivery a newer one
// replaced is refused.
func TestKnowledgeReopenNotice(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, member.ID, domain.RunRunning).ID
	open := func(attempt, hash string, unreached bool) *KnowledgeDelivery {
		t.Helper()
		d, err := tryPack(db, &KnowledgePack{Member: packMember, RunID: run, Event: KnowledgeOpen, Channel: "system prompt", Attempt: attempt,
			Unreached: unreached, Hash: hash, Body: "pack " + hash})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	h1 := recordPack(t, db, run, KnowledgeLaunch, "h1", "pack h1")
	same := open("open-1", "h1", false)
	if err := db.ReopenKnowledgeNotice(ctx, run, same.ID); err != nil {
		t.Fatal(err)
	}
	if got := mustDelivery(t, db, same.ID); got.Notice != KnowledgeNoticeNone {
		t.Errorf("a failed open with the pack the agent holds owes %s; want nothing", got.Notice)
	}
	changed := open("open-2", "h2", false)
	if err := db.ReopenKnowledgeNotice(ctx, run, changed.ID); err != nil {
		t.Fatal(err)
	}
	got := mustDelivery(t, db, changed.ID)
	if got.Notice != KnowledgeNoticeOwed || got.NoticeKey == "" {
		t.Fatalf("a failed open with a new pack is %s (%q); want a notice owed", got.Notice, got.NoticeKey)
	}
	if err := db.ReopenKnowledgeNotice(ctx, run, h1.ID); !errors.Is(err, ErrKnowledgeAttemptSuperseded) {
		t.Errorf("owing a notice for a replaced delivery = %v; want it superseded", err)
	}

	owed := open("open-3", "h3", true)
	retiring := open("open-4", "h3", false)
	if got = mustDelivery(t, db, owed.ID); got.Notice != KnowledgeNoticeRetired {
		t.Fatalf("the unreached open's notice after a reached open = %s; want retired", got.Notice)
	}
	if err := db.ReopenKnowledgeNotice(ctx, run, retiring.ID); err != nil {
		t.Fatal(err)
	}
	if got = mustDelivery(t, db, retiring.ID); got.Notice != KnowledgeNoticeOwed || got.NoticeKey != owed.NoticeKey {
		t.Errorf("a failed open that retired a notice with the same pack is %s (%q); want owed again under %q", got.Notice, got.NoticeKey, owed.NoticeKey)
	}
}
