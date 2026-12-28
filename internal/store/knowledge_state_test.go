package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// A rule goes proposed, active, superseded by a go; the go is withdrawn and
// restored. Every step keeps the earlier versions, and a session lists only
// its own proposals.
func TestKnowledgeRuleLifecycle(t *testing.T) {
	db := seedKnowledgeV130(t, "")
	ctx := context.Background()
	hold := mustCreateKnowledge(t, db, &KnowledgeItem{WorkspaceID: "w1", Type: KnowledgeRule, ScopeKind: KnowledgeScopeWorkspace,
		Current: KnowledgeVersion{Body: "Hold merges to main", Source: MemoryFromAgent, AuthorID: "m-ada", RunID: "r1"}})
	if hold.State != KnowledgeProposed {
		t.Fatalf("an agent's rule is %s; want proposed", hold.State)
	}
	listed := func(q KnowledgeQuery) []string {
		t.Helper()
		q.Workspace, q.Limit = "w1", 10
		items, err := db.SearchKnowledge(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, item := range items {
			ids = append(ids, item.ID)
		}
		return ids
	}
	proposed := []KnowledgeState{KnowledgeProposed}
	if got := listed(KnowledgeQuery{States: proposed, Run: "r2"}); len(got) != 0 {
		t.Errorf("session r2 lists proposals %v; want none of r1's", got)
	}
	if got := listed(KnowledgeQuery{States: proposed, Run: "r1"}); !slices.Equal(got, []string{hold.ID}) {
		t.Errorf("session r1 lists proposals %v; want its own", got)
	}
	if got := listed(KnowledgeQuery{States: proposed}); !slices.Equal(got, []string{hold.ID}) {
		t.Errorf("a member lists proposals %v; want r1's", got)
	}
	if _, err := db.InvalidateKnowledge(ctx, "w1", hold.ID, KnowledgeProposed, "m-ada", "m-ada", ""); err != nil {
		t.Fatal(err)
	}
	invalidated := []KnowledgeState{KnowledgeInvalidated}
	if got := listed(KnowledgeQuery{States: invalidated, Run: "r2"}); len(got) != 0 {
		t.Errorf("session r2 lists rejected proposals %v; want none, as no person approved r1's", got)
	}
	if got := listed(KnowledgeQuery{States: invalidated, Run: "r1"}); !slices.Equal(got, []string{hold.ID}) {
		t.Errorf("session r1 lists rejected proposals %v; want its own", got)
	}
	if _, err := db.RestoreKnowledge(ctx, "w1", hold.ID, "m-root"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ActivateKnowledge(ctx, "w1", hold.ID, 1, "m-root"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.InvalidateKnowledge(ctx, "w1", hold.ID, KnowledgeProposed, "m-ada", "m-ada", "mine"); !errors.Is(err, ErrConflict) {
		t.Errorf("rejecting a proposal an admin approved since = %v; want a conflict", err)
	}
	next := &KnowledgeItem{WorkspaceID: "w1", Type: KnowledgeRule, ScopeKind: KnowledgeScopeWorkspace,
		Current: KnowledgeVersion{Body: "Merges to main may resume", Source: MemoryFromMember, AuthorID: "m-root"}}
	old, err := db.SupersedeKnowledge(ctx, "w1", hold.ID, next, "m-root")
	if err != nil {
		t.Fatal(err)
	}
	if old.State != KnowledgeSuperseded || old.SupersededBy != next.ID || old.StateBy != "m-root" {
		t.Errorf("the hold after the go = %s, replaced by %q, by %q; want superseded by %s, by m-root", old.State, old.SupersededBy, old.StateBy, next.ID)
	}
	if next.State != KnowledgeActive || next.Trust != KnowledgeTrustAuthority || next.Current.ApprovedBy != "m-root" {
		t.Errorf("the go = %s %s approved by %q; want active authority approved by m-root", next.State, next.Trust, next.Current.ApprovedBy)
	}
	if got := listed(KnowledgeQuery{}); !slices.Equal(got, []string{next.ID}) {
		t.Errorf("active items = %v; want only the go", got)
	}
	if got := listed(KnowledgeQuery{States: []KnowledgeState{KnowledgeSuperseded}, Run: "r2"}); !slices.Equal(got, []string{hold.ID}) {
		t.Errorf("session r2 lists superseded rules %v; want the hold a person approved", got)
	}
	if _, err = db.SupersedeKnowledge(ctx, "w1", hold.ID, &KnowledgeItem{WorkspaceID: "w1", Type: KnowledgeRule, ScopeKind: KnowledgeScopeWorkspace,
		Current: KnowledgeVersion{Body: "Again", Source: MemoryFromMember}}, "m-root"); !errors.Is(err, ErrConflict) {
		t.Errorf("superseding a superseded rule = %v; want a conflict", err)
	}
	withdrawn, err := db.InvalidateKnowledge(ctx, "w1", next.ID, KnowledgeActive, next.OwnerID, "m-root", "release frozen")
	if err != nil {
		t.Fatal(err)
	}
	if withdrawn.State != KnowledgeInvalidated || withdrawn.StateReason != "release frozen" {
		t.Errorf("withdrawn go = %s %q; want invalidated with its reason", withdrawn.State, withdrawn.StateReason)
	}
	restored, err := db.RestoreKnowledge(ctx, "w1", next.ID, "m-root")
	if err != nil {
		t.Fatal(err)
	}
	if restored.State != KnowledgeActive {
		t.Errorf("restored go is %s; want active again, as a person approved it", restored.State)
	}
	if _, versions, err := db.GetKnowledge(ctx, "w1", hold.ID, nil); err != nil || len(versions) != 1 || versions[0].Body != "Hold merges to main" {
		t.Errorf("the superseded hold keeps %d versions (%v); want its text", len(versions), err)
	}
}

// A directive past its expiry reads as expired before the sweep marks it,
// cannot be activated or restored, and the sweep marks it.
func TestKnowledgeDirectiveExpires(t *testing.T) {
	db := seedKnowledgeV130(t, "")
	ctx := context.Background()
	soon := time.Now().Add(time.Second)
	directive := mustCreateKnowledge(t, db, &KnowledgeItem{WorkspaceID: "w1", Type: KnowledgeRule, Directive: true, ExpiresAt: &soon,
		ScopeKind: KnowledgeScopeWorkspace, Current: KnowledgeVersion{Body: "Freeze internal/edge", Source: MemoryFromMember, AuthorID: "m-root"}})
	if _, err := db.ActivateKnowledge(ctx, "w1", directive.ID, 1, "m-root"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExpireKnowledge(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := db.GetKnowledge(ctx, "w1", directive.ID, nil); got.State != KnowledgeActive {
		t.Fatalf("directive before its expiry is %s; want active", got.State)
	}
	time.Sleep(time.Until(soon) + 10*time.Millisecond)
	if got, _, _ := db.GetKnowledge(ctx, "w1", directive.ID, nil); got.State != KnowledgeExpired {
		t.Errorf("directive past its expiry, before the sweep, reads %s; want expired", got.State)
	}
	if items, _ := db.SearchKnowledge(ctx, KnowledgeQuery{Workspace: "w1", Limit: 10}); len(items) != 0 {
		t.Errorf("active items past the expiry = %d; want none", len(items))
	}
	if items, _ := db.SearchKnowledge(ctx, KnowledgeQuery{Workspace: "w1", States: []KnowledgeState{KnowledgeExpired}, Limit: 10}); len(items) != 1 {
		t.Errorf("expired items before the sweep = %d; want the directive", len(items))
	}
	if n, err := db.ExpireKnowledge(ctx, time.Now()); err != nil || n != 1 {
		t.Errorf("ExpireKnowledge = %d, %v; want the directive marked", n, err)
	}
	var index string
	if err := db.db.QueryRow(`SELECT sql FROM sqlite_master WHERE name = 'idx_knowledge_items_expires'`).Scan(&index); err != nil ||
		!strings.HasSuffix(index, "WHERE "+knowledgeExpiring) {
		t.Errorf("expiry index = %q, %v; want it to hold only what the sweep has yet to mark", index, err)
	}
	if _, err := db.RestoreKnowledge(ctx, "w1", directive.ID, "m-root"); !errors.Is(err, ErrConflict) {
		t.Errorf("restoring a directive past its expiry = %v; want a conflict", err)
	}
}

// Removing a note erases its text from both stores, as today, and leaves a
// tombstone with its reach, the hash of its normalized text and its remover.
func TestRemovedNoteLeavesTextFreeTombstone(t *testing.T) {
	db := seedKnowledgeV130(t, "")
	ctx := context.Background()
	note := &Memory{WorkspaceID: "w1", Kind: MemoryGotcha, Scope: MemoryScopeWorkspace, Source: MemoryFromAgent,
		Body: "Removed platypusfern", AuthorID: "m-ada", RunID: "r2"}
	if _, err := db.InsertMemory(ctx, note, nil); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteMemory(ctx, "w1", note.ID, "m-root", nil); err != nil {
		t.Fatal(err)
	}
	var reason, reach, hash, run, by string
	if err := db.db.QueryRow(`SELECT reason, reach, hash, run_id, removed_by FROM knowledge_purges WHERE item_id = ?`, note.ID).Scan(&reason, &reach, &hash, &run, &by); err != nil {
		t.Fatal(err)
	}
	if reason != "removed" || !strings.Contains(reach, `"w2"`) || hash != MemoryHash("removed   PLATYPUSFERN") || run != "r2" || by != "m-root" {
		t.Errorf("tombstone = %q %s %q %q by %q; want removed, r2's reach, the normalized hash, r2, by m-root", reason, reach, hash, run, by)
	}
	for _, index := range []string{"knowledge_fts", "memory_fts"} {
		if got := columnIDs(t, db, `SELECT rowid FROM `+index+` WHERE `+index+` MATCH 'platypusfern'`); len(got) != 0 {
			t.Errorf("%s still matches the removed note: %v", index, got)
		}
	}
	if _, _, err := db.GetKnowledge(ctx, "w1", note.ID, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetKnowledge of a removed note = %v; want not found", err)
	}
}

// A note's copy changes only through memory, and stays at trust agent
// through a rewrite whatever its source: the source cannot prove a person
// wrote it.
func TestKnowledgeNoteCopies(t *testing.T) {
	db := seedKnowledgeV130(t, `
		INSERT INTO memory (id, workspace_id, kind, scope, source, source_ref, title, body, author_member_id, run_id, hash, created_at, updated_at)
		VALUES ('note-a', 'w1', 'gotcha', 'workspace', 'member', '', 'A person wrote it', 'A person wrote it', 'm-ada', '', 'h1', 1, 1);`)
	ctx := context.Background()
	if _, err := db.InvalidateKnowledge(ctx, "w1", "note-a", KnowledgeActive, "m-ada", "m-root", ""); !errors.Is(err, ErrConflict) {
		t.Errorf("withdrawing a note's copy = %v; want a conflict naming cloudfield memory", err)
	}
	if _, err := db.db.Exec(`UPDATE memory SET body = 'A person rewrote it' WHERE id = 'note-a'`); err != nil {
		t.Fatal(err)
	}
	got, _, err := db.GetKnowledge(ctx, "w1", "note-a", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != 2 || got.Trust != KnowledgeTrustAgent {
		t.Errorf("note rewritten from source member = v%d %s; want v2, still at trust agent", got.Version, got.Trust)
	}
}

// A retried rule write in the same scope is refused while the first stands,
// matched against active rules and the same session's proposals only; a
// run-scope rule reaches only who reaches its session.
func TestKnowledgeEqualRuleRefused(t *testing.T) {
	db := seedKnowledgeV130(t, "")
	ctx := context.Background()
	soon := time.Now().Add(time.Hour)
	hold := func() *KnowledgeItem {
		return &KnowledgeItem{WorkspaceID: "w1", Type: KnowledgeRule, Directive: true, ExpiresAt: &soon, ScopeKind: KnowledgeScopeWorkspace,
			Current: KnowledgeVersion{Body: "Hold merges to main", Source: MemoryFromMember, AuthorID: "m-root"}}
	}
	first := mustCreateKnowledge(t, db, hold())
	if _, err := db.ActivateKnowledge(ctx, "w1", first.ID, 1, "m-root"); err != nil {
		t.Fatal(err)
	}
	retry := hold()
	retry.Current.Body = "  hold MERGES to   main "
	if err := db.CreateKnowledge(ctx, retry); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), first.ID) {
		t.Errorf("an equal hold while the first is active = %v; want a conflict naming %s", err, first.ID)
	}
	later := time.Now().Add(20 * time.Hour)
	renewed := hold()
	renewed.ExpiresAt = &later
	if _, err := db.SupersedeKnowledge(ctx, "w1", first.ID, renewed, "m-root"); err != nil {
		t.Fatalf("renewing the hold with its own words = %v; want the hold superseded", err)
	}
	if _, err := db.InvalidateKnowledge(ctx, "w1", renewed.ID, KnowledgeActive, renewed.OwnerID, "m-root", "lifted"); err != nil {
		t.Fatal(err)
	}
	again := mustCreateKnowledge(t, db, hold())
	if _, err := db.ActivateKnowledge(ctx, "w1", again.ID, 1, "m-root"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RestoreKnowledge(ctx, "w1", renewed.ID, "m-root"); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), again.ID) {
		t.Errorf("restoring a hold beside an equal active one = %v; want a conflict naming %s", err, again.ID)
	}
	proposal := func(run domain.RunID) *KnowledgeItem {
		return &KnowledgeItem{WorkspaceID: "w1", Type: KnowledgeRule, ScopeKind: KnowledgeScopeWorkspace,
			Current: KnowledgeVersion{Body: "Run bun test before pushing", Source: MemoryFromAgent, AuthorID: "m-ada", RunID: run}}
	}
	fromR1 := mustCreateKnowledge(t, db, proposal("r1"))
	if err := db.CreateKnowledge(ctx, proposal("r1")); !errors.Is(err, ErrConflict) {
		t.Errorf("session r1 proposing its proposal again = %v; want a conflict", err)
	}
	fromR3 := proposal("r3")
	if err := db.CreateKnowledge(ctx, fromR3); err != nil {
		t.Errorf("session r3 proposing what r1 proposed = %v; want a proposal of its own, as r1's is private", err)
	}
	if _, err := db.ActivateKnowledge(ctx, "w1", fromR1.ID, 1, "m-root"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ActivateKnowledge(ctx, "w1", fromR3.ID, 1, "m-root"); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), fromR1.ID) {
		t.Errorf("activating r3's proposal beside r1's equal active rule = %v; want a conflict naming %s", err, fromR1.ID)
	}
	byPerson := &KnowledgeItem{WorkspaceID: "w1", Type: KnowledgeRule, ScopeKind: KnowledgeScopeWorkspace,
		Current: KnowledgeVersion{Body: "Run bun test before pushing", Source: MemoryFromMember, AuthorID: "m-root"}}
	if err := db.CreateKnowledge(ctx, byPerson); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), fromR1.ID) {
		t.Errorf("a person writing r1's active rule, which reaches only w1, = %v; want a conflict naming %s", err, fromR1.ID)
	}
	pending := mustCreateKnowledge(t, db, &KnowledgeItem{WorkspaceID: "w1", Type: KnowledgeRule, ScopeKind: KnowledgeScopeWorkspace,
		Current: KnowledgeVersion{Body: "Run the linter first", Source: MemoryFromAgent, AuthorID: "m-ada", RunID: "r1"}})
	if _, err := db.ReviseKnowledge(ctx, "w1", pending.ID, 1, KnowledgeVersion{Body: "Run bun test before pushing", Source: MemoryFromAgent, AuthorID: "m-ada", RunID: "r1"}, ""); !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), fromR1.ID) {
		t.Errorf("editing a proposal to an active rule's words = %v; want a conflict naming %s", err, fromR1.ID)
	}
	freeze := &KnowledgeItem{WorkspaceID: "w1", Type: KnowledgeRule, Directive: true, ExpiresAt: &soon, ScopeKind: KnowledgeScopeWorkspace,
		Current: KnowledgeVersion{Body: "Freeze lib releases", Source: MemoryFromAgent, AuthorID: "m-ada", RunID: "r2"}}
	mustCreateKnowledge(t, db, freeze)
	if _, err := db.ActivateKnowledge(ctx, "w1", freeze.ID, 1, "m-root"); err != nil {
		t.Fatal(err)
	}
	renewedFreeze := &KnowledgeItem{WorkspaceID: "w1", Type: KnowledgeRule, Directive: true, ExpiresAt: &later, ScopeKind: KnowledgeScopeWorkspace,
		Current: KnowledgeVersion{Body: "Freeze lib releases", Source: MemoryFromMember, AuthorID: "m-root"}}
	if _, err := db.SupersedeKnowledge(ctx, "w1", freeze.ID, renewedFreeze, "m-root"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{freeze.ID, renewedFreeze.ID} {
		if _, _, err := db.GetKnowledge(ctx, "w1", id, []domain.WorkspaceID{"w1"}); !errors.Is(err, ErrNotFound) {
			t.Errorf("a w1-only reader reading %s, the hold r2 shaped and its renewal, = %v; want not found", id, err)
		}
	}
	scoped := mustCreateKnowledge(t, db, &KnowledgeItem{WorkspaceID: "w1", Type: KnowledgeRule, ScopeKind: KnowledgeScopeRun, ScopeRef: "r2",
		Current: KnowledgeVersion{Body: "Leave lib alone", Source: MemoryFromMember, AuthorID: "m-root"}})
	if _, _, err := db.GetKnowledge(ctx, "w1", scoped.ID, []domain.WorkspaceID{"w1"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("a rule for session r2, which mounts w2, read with only w1 = %v; want not found", err)
	}
	if _, err := db.ActivateKnowledge(ctx, "w1", scoped.ID, 1, "m-root"); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteRun(ctx, "r2"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SupersedeKnowledge(ctx, "w1", scoped.ID, &KnowledgeItem{WorkspaceID: "w1", Type: KnowledgeRule, ScopeKind: KnowledgeScopeRun, ScopeRef: "r2",
		Current: KnowledgeVersion{Body: "Leave lib to its owners", Source: MemoryFromMember, AuthorID: "m-root"}}, "m-root"); !errors.Is(err, ErrNotFound) {
		t.Errorf("superseding the rule of deleted session r2 = %v; want not found", err)
	}
	if got, _, err := db.GetKnowledge(ctx, "w1", scoped.ID, nil); err != nil || got.State != KnowledgeActive {
		t.Errorf("the rule after a refused supersede = %+v, %v; want it still active", got, err)
	}
}
