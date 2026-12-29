package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/memstore"
)

// v190: on a person-trust entry that is not a rule, a reason stays only
// when the member wrote it, in the entry and in every stored version; a
// reason at any other trust stays, and a rule keeps the reason the member
// saved it with. An Undo after the upgrade restores no person-trust version
// with a reason the member did not write.
func TestPersonTrustKeepsOnlyTheMembersReason(t *testing.T) {
	t.Parallel()
	const previous = 189
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, previous)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, public_key, color, role, created_at)
			VALUES ('m1', 'Ada', ?, '#e6194b', 'admin', 1);
		INSERT INTO assistant_memory (id, member_id, kind, slug, state, written_by, source_kind, trust, confirmed, reason, reason_by, version, body, created_at, updated_at)
			VALUES ('e1', 'm1', 'lesson', 'a', 'active', 'person', 'settings', 'person', 1, 'a teammate said so', 'assistant', 2, 'squash first', 1, 2),
			       ('e2', 'm1', 'lesson', 'b', 'active', 'person', 'settings', 'person', 1, 'the team agreed', 'person', 1, 'rebase first', 1, 1),
			       ('e3', 'm1', 'lesson', 'c', 'active', 'assistant', 'message', 'server', 0, 'seen in a review', 'assistant', 1, 'tag, then promote', 1, 1),
			       ('e4', 'm1', 'rule', 'migrations', 'active', 'person', 'card', 'person', 1, 'the deploy broke last time', 'assistant', 2, 'ask me before migrations', 1, 2);
		INSERT INTO assistant_memory_versions (entry_id, version, change, body, reason, reason_by, state, share, written_by, source_kind, trust, changed_by, created_at)
			VALUES ('e1', 1, 'create', 'prefer rebasing', 'a teammate said so', 'assistant', 'quarantined', 'mine', 'assistant', 'message', 'team', 'assistant', 1),
			       ('e1', 2, 'edit', 'squash first', 'a teammate said so', 'assistant', 'active', 'mine', 'person', 'settings', 'person', 'person', 2),
			       ('e2', 1, 'create', 'rebase first', 'the team agreed', 'person', 'active', 'mine', 'person', 'settings', 'person', 'person', 1),
			       ('e3', 1, 'create', 'tag, then promote', 'seen in a review', 'assistant', 'active', 'mine', 'assistant', 'message', 'server', 'assistant', 1),
			       ('e4', 1, 'create', 'ask me first', 'the deploy broke last time', 'assistant', 'active', 'mine', 'person', 'card', 'person', 'person', 1),
			       ('e4', 2, 'edit', 'ask me before migrations', 'the deploy broke last time', 'assistant', 'active', 'mine', 'person', 'card', 'person', 'person', 2);`,
		testKey(t, "")); err != nil {
		t.Fatalf("seed rows: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw: %v", err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open (migration from v%d): %v", previous, err)
	}
	t.Cleanup(func() { _ = db.Close() })
	type reason struct{ text, by string }
	rule := reason{"the deploy broke last time", "assistant"}
	for _, tc := range []struct {
		query string
		args  []any
		want  reason
	}{
		{`SELECT reason, reason_by FROM assistant_memory WHERE id = ?`, []any{"e1"}, reason{}},
		{`SELECT reason, reason_by FROM assistant_memory WHERE id = ?`, []any{"e2"}, reason{"the team agreed", "person"}},
		{`SELECT reason, reason_by FROM assistant_memory WHERE id = ?`, []any{"e3"}, reason{"seen in a review", "assistant"}},
		{`SELECT reason, reason_by FROM assistant_memory_versions WHERE entry_id = ? AND version = ?`, []any{"e1", 1}, reason{"a teammate said so", "assistant"}},
		{`SELECT reason, reason_by FROM assistant_memory_versions WHERE entry_id = ? AND version = ?`, []any{"e1", 2}, reason{}},
		{`SELECT reason, reason_by FROM assistant_memory_versions WHERE entry_id = ? AND version = ?`, []any{"e2", 1}, reason{"the team agreed", "person"}},
		{`SELECT reason, reason_by FROM assistant_memory_versions WHERE entry_id = ? AND version = ?`, []any{"e3", 1}, reason{"seen in a review", "assistant"}},
		{`SELECT reason, reason_by FROM assistant_memory WHERE id = ?`, []any{"e4"}, rule},
		{`SELECT reason, reason_by FROM assistant_memory_versions WHERE entry_id = ? AND version = ?`, []any{"e4", 1}, rule},
		{`SELECT reason, reason_by FROM assistant_memory_versions WHERE entry_id = ? AND version = ?`, []any{"e4", 2}, rule},
	} {
		var got reason
		if qerr := db.db.QueryRow(tc.query, tc.args...).Scan(&got.text, &got.by); qerr != nil {
			t.Fatalf("%v: %v", tc.args, qerr)
		}
		if got != tc.want {
			t.Errorf("%v after the upgrade: reason %q by %q; want %q by %q", tc.args, got.text, got.by, tc.want.text, tc.want.by)
		}
	}

	ctx := context.Background()
	body := "squash, then rebase"
	if _, _, err = db.EditMemoryEntry(ctx, "m1", "e1", 2, memstore.Edit{Body: &body}); err != nil {
		t.Fatal(err)
	}
	if _, err = db.UndoMemoryWrite(ctx, "m1", "e1", 3, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err = db.EditMemoryEntry(ctx, "m1", "e4", 2, memstore.Edit{Body: &body}); !errors.Is(err, memstore.ErrEditRule) {
		t.Errorf("edit of a rule entry = %v; want %v", err, memstore.ErrEditRule)
	}
	if _, err = db.UndoMemoryWrite(ctx, "m1", "e4", 2, ""); !errors.Is(err, memstore.ErrEditRule) {
		t.Errorf("undo on a rule entry = %v; want %v", err, memstore.ErrEditRule)
	}
	var kept int
	if err = db.db.QueryRow(`SELECT (SELECT COUNT(*) FROM assistant_memory WHERE id = 'e4' AND reason = 'the deploy broke last time' AND reason_by = 'assistant')
		+ (SELECT COUNT(*) FROM assistant_memory_versions WHERE entry_id = 'e4' AND reason = 'the deploy broke last time' AND reason_by = 'assistant')`).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if kept != 3 {
		t.Errorf("after the refused edit and Undo, %d of the rule entry's 3 rows keep its reason; want 3", kept)
	}
	var n int
	if err = db.db.QueryRow(`SELECT (SELECT COUNT(*) FROM assistant_memory WHERE id = 'e1' AND trust = 'person' AND reason <> '' AND reason_by <> 'person')
		+ (SELECT COUNT(*) FROM assistant_memory_versions WHERE entry_id = 'e1' AND trust = 'person' AND reason <> '' AND reason_by <> 'person')`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("after an edit and its Undo, %d person-trust rows of e1 carry a reason the member did not write; want 0", n)
	}
}
