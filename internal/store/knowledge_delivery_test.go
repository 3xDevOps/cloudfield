package store

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// recordPack records body for run as the next pack after its latest
// delivery, as a delivering caller does: read the latest, render at the
// seq it gives, record.
func recordPack(t *testing.T, db *DB, run domain.RunID, event KnowledgeDeliveryEvent, hash, body string, lines ...KnowledgePackLine) *KnowledgeDelivery {
	t.Helper()
	p := &KnowledgePack{RunID: run, Event: event, Channel: "argv", Hash: hash, Body: body, Lines: lines}
	if event != KnowledgeUpdate {
		p.Attempt = "attempt:" + hash + ":" + MemoryHash(body)
	}
	d, err := tryPack(db, p)
	if err != nil {
		t.Fatalf("RecordKnowledgePack(%s, %s): %v", run, hash, err)
	}
	return d
}

// mark takes a resolve mark for run, as a resolve does before it reads.
func mark(t *testing.T, db *DB, run domain.RunID) int64 {
	t.Helper()
	gen, err := db.MarkKnowledgeResolve(context.Background(), run, "test")
	if err != nil {
		t.Fatalf("MarkKnowledgeResolve(%s): %v", run, err)
	}
	return gen
}

// tryPack records p after its session's latest delivery, at the seq that
// gives, under a new resolve mark unless p names one.
func tryPack(db *DB, p *KnowledgePack) (*KnowledgeDelivery, error) {
	if p.Resolve == 0 {
		gen, err := db.MarkKnowledgeResolve(context.Background(), p.RunID, "test")
		if err != nil {
			return nil, err
		}
		p.Resolve = gen
	}
	latest, err := db.LatestKnowledgeDelivery(context.Background(), p.RunID)
	if err != nil {
		return nil, err
	}
	p.Seq = NextKnowledgeSeq(latest, p.Hash)
	if latest != nil {
		p.After = latest.ID
	}
	return db.RecordKnowledgePack(context.Background(), p)
}

func mustDelivery(t *testing.T, db *DB, id int64) *KnowledgeDelivery {
	t.Helper()
	d, err := db.GetKnowledgeDelivery(context.Background(), id)
	if err != nil {
		t.Fatalf("GetKnowledgeDelivery(%d): %v", id, err)
	}
	return d
}

func pendingRuns(t *testing.T, db *DB) []string {
	t.Helper()
	pending, err := db.PendingKnowledgeDeliveries(context.Background())
	if err != nil {
		t.Fatalf("PendingKnowledgeDeliveries: %v", err)
	}
	runs := []string{}
	for _, p := range pending {
		at := "none"
		if p.Latest != nil {
			at = p.Latest.Hash
		}
		runs = append(runs, string(p.RunID)+"@"+at)
	}
	return runs
}

// Requirement R1, at the store: each change ends with one pack to write,
// the newest, and when its hash changed one notice owed for its seq under
// one key, across a failed write (a), a refused notice (b) and a restart
// (c). An older pack is never recorded or marked written over a newer
// one, also at the same seq, and a retry adds nothing.
func TestKnowledgeDeliveryOnceInOrder(t *testing.T) {
	t.Parallel()
	path := templateDBPath(t)
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, member.ID, domain.RunRunning).ID

	launch := recordPack(t, db, run, KnowledgeLaunch, "h1", "pack v1")
	if launch.Seq != 1 || launch.File != KnowledgeFilePending || launch.Notice != KnowledgeNoticeNone {
		t.Fatalf("launch = seq %d, file %s, notice %s; want seq 1, pending, no notice", launch.Seq, launch.File, launch.Notice)
	}
	if err = db.RecordKnowledgeWrite(ctx, launch.ID, nil); err != nil {
		t.Fatal(err)
	}

	// (a) The write of a rule change fails; a reference-only change after
	// it keeps the seq, takes over the owed notice, and is the one written.
	rule := recordPack(t, db, run, KnowledgeUpdate, "h2", "pack v2, rule")
	if rule.Seq != 2 || rule.Notice != KnowledgeNoticeOwed || rule.NoticeKey == "" {
		t.Fatalf("rule change = seq %d, notice %s %q; want seq 2, owed under a key", rule.Seq, rule.Notice, rule.NoticeKey)
	}
	if err = db.RecordKnowledgeWrite(ctx, rule.ID, errors.New("write context.md: disk full")); err != nil {
		t.Fatal(err)
	}
	if err = db.RecordKnowledgeNotice(ctx, rule.ID, nil); !errors.Is(err, ErrConflict) {
		t.Errorf("notice before the file is written = %v; want a conflict", err)
	}
	if got := mustDelivery(t, db, rule.ID); got.File != KnowledgeFileFailed || got.FileError != "write context.md: disk full" {
		t.Errorf("failed write = %s %q; want failed with the error", got.File, got.FileError)
	}
	ref := recordPack(t, db, run, KnowledgeUpdate, "h2", "pack v2, reference changed")
	if ref.Seq != 2 || ref.Notice != KnowledgeNoticeOwed || ref.NoticeKey != rule.NoticeKey {
		t.Errorf("reference change = seq %d, notice %s %q; want seq 2 owed under the rule's key %q", ref.Seq, ref.Notice, ref.NoticeKey, rule.NoticeKey)
	}
	if got := mustDelivery(t, db, rule.ID); got.File != KnowledgeFileSuperseded || got.Notice != KnowledgeNoticeRetired {
		t.Errorf("the rule change after the reference change = %s, notice %s; want superseded, retired", got.File, got.Notice)
	}
	if err = db.RecordKnowledgeWrite(ctx, rule.ID, nil); !errors.Is(err, ErrConflict) {
		t.Errorf("retried write of the older pack = %v; want a conflict", err)
	}
	if err = db.RecordKnowledgeWrite(ctx, ref.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err = db.RecordKnowledgeNotice(ctx, ref.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err = db.RecordKnowledgeNotice(ctx, ref.ID, nil); err != nil {
		t.Errorf("a retried notice record = %v; want nothing new", err)
	}
	if got := pendingRuns(t, db); len(got) != 0 {
		t.Errorf("pending after (a) = %v; want none", got)
	}
	stale := &KnowledgePack{RunID: run, After: rule.ID, Resolve: mark(t, db, run), Seq: 2, Hash: "h2", Event: KnowledgeUpdate, Channel: "argv", Body: "pack v2, resolved before the reference change"}
	if _, err = db.RecordKnowledgePack(ctx, stale); !errors.Is(err, ErrConflict) {
		t.Errorf("a pack resolved before the newest delivery = %v; want a conflict", err)
	}
	if again := recordPack(t, db, run, KnowledgeUpdate, "h2", "pack v2, reference changed"); again.ID != ref.ID {
		t.Errorf("the same pack again = delivery %d; want %d, nothing new", again.ID, ref.ID)
	}
	retry := &KnowledgePack{RunID: run, After: rule.ID, Resolve: mark(t, db, run), Seq: 2, Hash: "h2", Event: KnowledgeUpdate, Channel: "argv", Body: "pack v2, reference changed"}
	again, err := db.RecordKnowledgePack(ctx, retry)
	if err != nil {
		t.Fatalf("a retry of a record that committed: %v", err)
	}
	if again.ID != ref.ID {
		t.Errorf("a retry of a record that committed = delivery %d; want %d", again.ID, ref.ID)
	}
	wrong := &KnowledgePack{RunID: run, After: ref.ID, Resolve: mark(t, db, run), Seq: 2, Hash: "h3", Event: KnowledgeUpdate, Channel: "argv", Body: "pack v3"}
	if _, err = db.RecordKnowledgePack(ctx, wrong); err == nil || !strings.Contains(err.Error(), "seq 3") {
		t.Errorf("a pack whose hash changed at the same seq = %v; want refused, naming seq 3", err)
	}

	// (b) The inbox is full: the notice stays owed with the error, and a
	// reference-only change keeps one notice for the new seq.
	full := recordPack(t, db, run, KnowledgeUpdate, "h3", "pack v3, rule")
	if err = db.RecordKnowledgeWrite(ctx, full.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err = db.RecordKnowledgeNotice(ctx, full.ID, ErrInboxFull); err != nil {
		t.Fatal(err)
	}
	if got := mustDelivery(t, db, full.ID); got.Notice != KnowledgeNoticeOwed || got.NoticeError != ErrInboxFull.Error() {
		t.Errorf("refused notice = %s %q; want owed with the error", got.Notice, got.NoticeError)
	}
	inboxRef := recordPack(t, db, run, KnowledgeUpdate, "h3", "pack v3, reference changed")
	if inboxRef.Seq != 3 || inboxRef.Notice != KnowledgeNoticeOwed || inboxRef.NoticeKey != full.NoticeKey || inboxRef.NoticeKey == ref.NoticeKey {
		t.Errorf("reference change behind a full inbox = seq %d, notice %s %q; want seq 3 owed under %q, not seq 2's key",
			inboxRef.Seq, inboxRef.Notice, inboxRef.NoticeKey, full.NoticeKey)
	}
	if got := pendingRuns(t, db); !slices.Equal(got, []string{string(run) + "@h3"}) {
		t.Errorf("pending behind a full inbox = %v; want the run's newest delivery only", got)
	}
	if err = db.RecordKnowledgeWrite(ctx, inboxRef.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err = db.RecordKnowledgeNotice(ctx, inboxRef.ID, nil); err != nil {
		t.Fatal(err)
	}

	// (c) The server stops after a rule change commits and before its
	// notice; a directive expires while it is down. After the restart the
	// stored pack is not written: the re-resolved one is, with one notice.
	down := recordPack(t, db, run, KnowledgeUpdate, "h4", "pack v4, rule and directive")
	if err = db.RecordKnowledgeWrite(ctx, down.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if db, err = Open(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if got := pendingRuns(t, db); !slices.Equal(got, []string{string(run) + "@h4"}) {
		t.Errorf("pending after the restart = %v; want the run's owed notice", got)
	}
	repaired := recordPack(t, db, run, KnowledgeUpdate, "h5", "pack v5, directive expired")
	if repaired.Seq != 5 || repaired.Notice != KnowledgeNoticeOwed || repaired.NoticeKey == down.NoticeKey {
		t.Errorf("catch-up = seq %d, notice %s %q; want seq 5 owed under a new key", repaired.Seq, repaired.Notice, repaired.NoticeKey)
	}
	if got := mustDelivery(t, db, down.ID); got.Notice != KnowledgeNoticeRetired || got.File != KnowledgeFileWritten {
		t.Errorf("the pack from before the restart = %s, notice %s; want written, notice retired", got.File, got.Notice)
	}
	if err = db.RecordKnowledgeNotice(ctx, down.ID, nil); !errors.Is(err, ErrConflict) {
		t.Errorf("notice of the pack from before the restart = %v; want a conflict", err)
	}
	if err = db.RecordKnowledgeWrite(ctx, down.ID, nil); !errors.Is(err, ErrConflict) {
		t.Errorf("rewrite of the pack from before the restart = %v; want a conflict", err)
	}

	// A launch or open carries the pack on its route: it owes no notice
	// and retires one owed before it.
	open := recordPack(t, db, run, KnowledgeOpen, "h5", "pack v5, on resume")
	if open.Seq != 5 || open.Notice != KnowledgeNoticeNone {
		t.Errorf("open = seq %d, notice %s; want seq 5, none", open.Seq, open.Notice)
	}
	if got := mustDelivery(t, db, repaired.ID); got.Notice != KnowledgeNoticeRetired {
		t.Errorf("owed notice after an open = %s; want retired", got.Notice)
	}
}

// An open whose route failed while the agent went on owes a notice when
// its pack differs from the one before it, owes none when it is the same,
// and is refused once a newer delivery replaced it.
func TestReopenKnowledgeNotice(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, member.ID, domain.RunRunning).ID

	recordPack(t, db, run, KnowledgeLaunch, "h1", "pack v1")
	same := recordPack(t, db, run, KnowledgeOpen, "h1", "pack v1, on open")
	if err := db.ReopenKnowledgeNotice(ctx, run, same.ID); err != nil {
		t.Fatal(err)
	}
	if got := mustDelivery(t, db, same.ID); got.Notice != KnowledgeNoticeNone {
		t.Errorf("failed open of the pack the agent holds = notice %s; want none", got.Notice)
	}

	changed := recordPack(t, db, run, KnowledgeOpen, "h2", "pack v2")
	if err := db.ReopenKnowledgeNotice(ctx, run, changed.ID); err != nil {
		t.Fatal(err)
	}
	got := mustDelivery(t, db, changed.ID)
	if got.Notice != KnowledgeNoticeOwed || got.NoticeKey == "" {
		t.Errorf("failed open of a changed pack = notice %s, key %q; want owed under a key", got.Notice, got.NoticeKey)
	}

	recordPack(t, db, run, KnowledgeUpdate, "h3", "pack v3")
	if err := db.ReopenKnowledgeNotice(ctx, run, changed.ID); !errors.Is(err, ErrKnowledgeAttemptSuperseded) {
		t.Errorf("failed open a newer delivery replaced = %v; want superseded", err)
	}
}

// What a stored pack names: its items in order with how each was shown,
// the whole overflow index included, and the session lines.
func TestKnowledgePackKeepsItsLines(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, member.ID, domain.RunRunning).ID
	other := mustCreateRun(t, db, ws.ID, member.ID, domain.RunCompleted).ID
	var lines []KnowledgePackLine
	for i, body := range []string{"Rule one", "Rule two", "Rule three"} {
		item := mustCreateKnowledge(t, db, &KnowledgeItem{WorkspaceID: ws.ID, Type: KnowledgeRule, ScopeKind: KnowledgeScopeWorkspace,
			Current: KnowledgeVersion{Body: body, Source: MemoryFromMember, AuthorID: member.ID}})
		shown := "full"
		if i > 0 {
			shown = "indexed"
		}
		lines = append(lines, KnowledgePackLine{ItemID: item.ID, Version: 1, Form: "file", Block: "authority", Shown: shown, Why: "always on for this workspace"})
	}
	lines = append(lines, KnowledgePackLine{RunID: other, Form: "file", Block: "reference", Shown: "title", Why: "finished in the last 24h"})
	d := recordPack(t, db, run, KnowledgeLaunch, "h1", "pack", lines...)
	got := mustDelivery(t, db, d.ID)
	if got.Body != "pack" || got.Purged || !slices.Equal(got.Lines, lines) {
		t.Errorf("stored pack = %q purged %v, lines %+v; want the body and %+v", got.Body, got.Purged, got.Lines, lines)
	}
	for _, bad := range []KnowledgePackLine{
		{ItemID: "kn-missing", Version: 1, Form: "file", Block: "authority", Shown: "full"},
		{ItemID: lines[0].ItemID, Version: 2, Form: "file", Block: "authority", Shown: "full"},
		{RunID: "run-missing", Form: "file", Block: "reference", Shown: "title"},
	} {
		p := &KnowledgePack{RunID: run, After: d.ID, Resolve: mark(t, db, run), Seq: 1, Hash: "h1", Event: KnowledgeUpdate, Channel: "file", Body: "other pack", Lines: []KnowledgePackLine{bad}}
		if _, err := db.RecordKnowledgePack(ctx, p); !errors.Is(err, ErrConflict) {
			t.Errorf("a pack naming %+v, which is not stored = %v; want a conflict", bad, err)
		}
	}
}

// Requirement R3 and section 8.2 for stored packs: deleting a session
// deletes its deliveries, and every other session's pack that holds a
// version it purges or names the session; removing a note deletes every
// pack that holds it. A pack holding only what stays is kept, and every
// delivery left keeps its text-free lines. The text is in neither the
// database file nor its write-ahead log after a checkpoint.
func TestStoredPacksFollowPurges(t *testing.T) {
	t.Parallel()
	db := seedKnowledgeV130(t, `
		INSERT INTO runs (id, workspace_id, member_id, account_member_id, task, harness, mode, status, branch, worktree, created_at) VALUES
			('r4', 'w1', 'm-ada', 'm-ada', 'd', 'claude', 'acp', 'running', 'b4', 'w', 1);
		INSERT INTO memory (id, workspace_id, kind, scope, source, source_ref, title, body, author_member_id, run_id, hash,
			pinned_by, pinned_at, created_at, updated_at) VALUES
			('note-loose', 'w1', 'gotcha', 'workspace', 'agent', '', 'Loose zebracorn', 'Loose zebracorn', 'm-ada', 'r1', 'h1', '', NULL, 1, 1),
			('note-kept', 'w1', 'gotcha', 'workspace', 'agent', '', 'Still pinned yakshaver', 'Still pinned yakshaver', 'm-ada', 'r1', 'h3', 'm-root', 3, 3, 3),
			('note-gone', 'w1', 'gotcha', 'workspace', 'agent', '', 'Removed platypusfern', 'Removed platypusfern', 'm-ada', 'r2', 'h5', 'm-root', 5, 5, 5),
			('note-report', 'w1', 'outcome', 'workspace', 'report', 'rep-2', 'failure: walrusgrief', 'walrusgrief', 'm-ada', 'r3', 'h6', 'm-root', 6, 6, 6);`)
	ctx := context.Background()
	var path string
	if err := db.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&path); err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.ExecContext(ctx, `UPDATE memory SET source_ref = 'rep-3', title = 'success: puffinledger', body = 'puffinledger', updated_at = 7 WHERE id = 'note-report'`); err != nil {
		t.Fatal(err)
	}
	rule := mustCreateKnowledge(t, db, &KnowledgeItem{WorkspaceID: "w1", Type: KnowledgeRule, ScopeKind: KnowledgeScopeWorkspace,
		Current: KnowledgeVersion{Body: "Run make lint gnuwhistle", Source: MemoryFromAgent, AuthorID: "m-ada", RunID: "r1"}})
	if _, err := db.ActivateKnowledge(ctx, "w1", rule.ID, 1, "m-root"); err != nil {
		t.Fatal(err)
	}
	item := func(id string, version int, block, shown string) KnowledgePackLine {
		return KnowledgePackLine{ItemID: id, Version: version, Form: "file", Block: block, Shown: shown}
	}
	own := recordPack(t, db, "r1", KnowledgeLaunch, "h-own", "pack-own: gnuwhistle", item(rule.ID, 1, "authority", "full"))
	loose := recordPack(t, db, "r4", KnowledgeLaunch, "h-a", "pack-loose: Loose zebracorn", item(rule.ID, 1, "authority", "full"), item("note-loose", 1, "reference", "title"))
	inline := recordPack(t, db, "r4", KnowledgeUpdate, "h-a", "pack-inline: gnuwhistle", item(rule.ID, 1, "authority", "full"),
		KnowledgePackLine{ItemID: "note-loose", Version: 1, Form: "inline", Block: "reference", Shown: "title"})
	named := recordPack(t, db, "r4", KnowledgeUpdate, "h-a", "pack-named: session r1, task a",
		item(rule.ID, 1, "authority", "full"), KnowledgePackLine{RunID: "r1", Form: "file", Block: "reference", Shown: "title"})
	oldReport := recordPack(t, db, "r4", KnowledgeUpdate, "h-a", "pack-report: walrusgrief", item("note-report", 1, "reference", "title"))
	removed := recordPack(t, db, "r4", KnowledgeUpdate, "h-a", "pack-removed: Removed platypusfern", item("note-gone", 1, "reference", "title"))
	kept := recordPack(t, db, "r4", KnowledgeUpdate, "h-a", "pack with gnuwhistle, Still pinned yakshaver and puffinledger",
		item(rule.ID, 1, "authority", "full"), item("note-kept", 1, "reference", "title"), item("note-report", 2, "reference", "title"))

	if err := db.DeleteMemory(ctx, "w1", "note-gone", "m-root", nil); err != nil {
		t.Fatal(err)
	}
	for _, run := range []domain.RunID{"r1", "r3"} {
		if err := db.DeleteRun(ctx, run); err != nil {
			t.Fatalf("DeleteRun(%s): %v", run, err)
		}
	}

	if _, err := db.GetKnowledgeDelivery(ctx, own.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("the deleted session's own delivery = %v; want not found", err)
	}
	for name, d := range map[string]*KnowledgeDelivery{"purged note": loose, "note shown inline only": inline, "deleted session line": named, "erased report": oldReport, "removed note": removed} {
		got := mustDelivery(t, db, d.ID)
		if !got.Purged || got.Body != "" || len(got.Lines) == 0 {
			t.Errorf("pack holding a %s = purged %v, body %q, %d lines; want purged, no body, its lines kept", name, got.Purged, got.Body, len(got.Lines))
		}
	}
	if got := mustDelivery(t, db, kept.ID); got.Purged || !strings.Contains(got.Body, "yakshaver") {
		t.Errorf("pack holding only what stays = purged %v, body %q; want kept", got.Purged, got.Body)
	}
	if err := db.CheckpointWAL(ctx); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{path, path + "-wal"} {
		b, err := os.ReadFile(file)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		for _, canary := range []string{"pack-loose", "pack-named", "pack-report", "pack-removed", "pack-own"} {
			if bytes.Contains(b, []byte(canary)) {
				t.Errorf("%s still holds %q", file, canary)
			}
		}
	}
}
