package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// A purge that deletes a live session's newest pack, written and noticed
// or not yet written, makes the session pending again, and a worker
// still holding the purged pack can record neither its write nor its
// notice.
func TestPurgedPackIsResolvedAgain(t *testing.T) {
	t.Parallel()
	db := seedKnowledgeV130(t, `
		INSERT INTO runs (id, workspace_id, member_id, account_member_id, task, harness, mode, status, branch, worktree, created_at) VALUES
			('r4', 'w1', 'm-ada', 'm-ada', 'd', 'claude', 'acp', 'running', 'b4', 'w', 1);
		INSERT INTO memory (id, workspace_id, kind, scope, source, source_ref, title, body, author_member_id, run_id, hash,
			pinned_by, pinned_at, created_at, updated_at) VALUES
			('note-a', 'w1', 'gotcha', 'workspace', 'agent', '', 'Pinned capybara', 'Pinned capybara', 'm-ada', 'r2', 'h1', 'm-root', 1, 1, 1),
			('note-b', 'w1', 'gotcha', 'workspace', 'agent', '', 'Pinned tapir', 'Pinned tapir', 'm-ada', 'r2', 'h2', 'm-root', 2, 2, 2);`)
	ctx := context.Background()
	line := func(id string) KnowledgePackLine {
		return KnowledgePackLine{ItemID: id, Version: 1, Block: "reference", Shown: "title"}
	}
	settle := func(d *KnowledgeDelivery) {
		t.Helper()
		if err := db.RecordKnowledgeWrite(ctx, d.ID, nil); err != nil {
			t.Fatal(err)
		}
		if d.Notice == KnowledgeNoticeOwed {
			if err := db.RecordKnowledgeNotice(ctx, d.ID, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	settle(recordPack(t, db, "r4", KnowledgeLaunch, "h1", "pack: Pinned capybara", line("note-a")))
	sent := recordPack(t, db, "r4", KnowledgeUpdate, "h2", "pack: Pinned capybara, Pinned tapir", line("note-a"), line("note-b"))
	settle(sent)
	if got := pendingRuns(t, db); len(got) != 0 {
		t.Fatalf("pending before the purge = %v; want none", got)
	}

	if err := db.DeleteMemory(ctx, "w1", "note-b", "m-root", nil); err != nil {
		t.Fatal(err)
	}
	if got := pendingRuns(t, db); !slices.Equal(got, []string{"r4@h2"}) {
		t.Errorf("pending after a purge of the written pack = %v; want r4, to be resolved again", got)
	}
	if err := db.RecordKnowledgeWrite(ctx, sent.ID, nil); !errors.Is(err, ErrConflict) {
		t.Errorf("rewrite of the purged pack = %v; want a conflict", err)
	}
	if err := db.RecordKnowledgeNotice(ctx, sent.ID, nil); !errors.Is(err, ErrConflict) {
		t.Errorf("notice of the purged pack = %v; want a conflict", err)
	}

	inFlight := recordPack(t, db, "r4", KnowledgeUpdate, "h3", "pack: Pinned capybara again", line("note-a"))
	if err := db.DeleteMemory(ctx, "w1", "note-a", "m-root", nil); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordKnowledgeWrite(ctx, inFlight.ID, nil); !errors.Is(err, ErrConflict) {
		t.Errorf("write of a pack purged in flight = %v; want a conflict", err)
	}
	pending, err := db.PendingKnowledgeDeliveries(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].Latest == nil || pending[0].Latest.ID != inFlight.ID || !pending[0].Latest.Purged {
		t.Errorf("pending after a purge in flight = %+v; want r4's delivery %d, purged", pending, inFlight.ID)
	}
	settle(recordPack(t, db, "r4", KnowledgeUpdate, "h4", "pack: nothing pinned"))
	if got := pendingRuns(t, db); len(got) != 0 {
		t.Errorf("pending once resolved again = %v; want none", got)
	}
}

// A resolve that fails leaves its session pending with the error, across
// a restart of the reader, until a pack resolved after the newest mark is
// recorded; an older resolve or failure never clears or overwrites a
// newer mark.
func TestFailedResolveStaysPending(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, member.ID, domain.RunRunning).ID
	launch := recordPack(t, db, run, KnowledgeLaunch, "h1", "pack v1")
	if err := db.RecordKnowledgeWrite(ctx, launch.ID, nil); err != nil {
		t.Fatal(err)
	}
	resolve := func() *KnowledgeResolve {
		t.Helper()
		pending, err := db.PendingKnowledgeDeliveries(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(pending) == 0 {
			return nil
		}
		return pending[0].Resolve
	}

	first, err := db.MarkKnowledgeResolve(ctx, run, "rule kn-1 activated")
	if err != nil {
		t.Fatal(err)
	}
	if got := resolve(); got == nil || got.Cause != "rule kn-1 activated" || got.Error != "" {
		t.Fatalf("pending after a mark = %+v; want the mark, no error", got)
	}
	if err = db.FailKnowledgeResolve(ctx, run, first, errors.New("read the knowledge store: disk I/O error")); err != nil {
		t.Fatal(err)
	}
	if got := resolve(); got == nil || got.Error != "read the knowledge store: disk I/O error" {
		t.Errorf("pending after a failed resolve = %+v; want the error", got)
	}
	second, err := db.MarkKnowledgeResolve(ctx, run, "directive kn-2 expired")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tryPack(db, &KnowledgePack{RunID: run, Event: KnowledgeUpdate, Channel: "argv", Hash: "h1", Body: "pack v1", Resolve: first}); err != nil {
		t.Fatal(err)
	}
	if err = db.FailKnowledgeResolve(ctx, run, first, errors.New("stale failure")); err != nil {
		t.Fatal(err)
	}
	if got := resolve(); got == nil || got.Cause != "directive kn-2 expired" || got.Error != "read the knowledge store: disk I/O error" {
		t.Errorf("pending after an older resolve and failure = %+v; want the newer mark, the last real error", got)
	}
	if _, err = tryPack(db, &KnowledgePack{RunID: run, Event: KnowledgeUpdate, Channel: "argv", Hash: "h1", Body: "pack v1", Resolve: second}); err != nil {
		t.Fatal(err)
	}
	if got := resolve(); got != nil {
		t.Errorf("pending after a pack resolved after the newest mark = %+v; want none", got)
	}
	if err = db.FailKnowledgeResolve(ctx, run, second, errors.New("late failure")); err != nil {
		t.Fatal(err)
	}
	if got := resolve(); got != nil {
		t.Errorf("pending after a failure reported after its resolve was recorded = %+v; want none", got)
	}
}

// Two opens with the same pack bytes are two deliveries, each with its
// channel, owing no notice; only a retry of one not yet written, by the
// same event on the same channel, adds nothing. An update with the
// newest pack's bytes adds nothing.
func TestReopenRecordsItsOwnDelivery(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, member.ID, domain.RunRunning).ID
	pack := func(event KnowledgeDeliveryEvent, channel string) *KnowledgeDelivery {
		t.Helper()
		d, err := tryPack(db, &KnowledgePack{RunID: run, Event: event, Channel: channel, Hash: "h1", Body: "pack v1"})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	launch := pack(KnowledgeLaunch, "argv")
	if retry := pack(KnowledgeLaunch, "argv"); retry.ID != launch.ID {
		t.Errorf("a retried launch not yet written = delivery %d; want %d", retry.ID, launch.ID)
	}
	if err := db.RecordKnowledgeWrite(ctx, launch.ID, nil); err != nil {
		t.Fatal(err)
	}
	open := pack(KnowledgeOpen, "system_prompt")
	if open.ID == launch.ID || open.Channel != "system_prompt" || open.Seq != 1 || open.Notice != KnowledgeNoticeNone || open.File != KnowledgeFilePending {
		t.Errorf("an open with the launch's bytes = delivery %d on %s, seq %d, notice %s, file %s; want its own, on system_prompt, seq 1, no notice, pending",
			open.ID, open.Channel, open.Seq, open.Notice, open.File)
	}
	if err := db.RecordKnowledgeWrite(ctx, open.ID, nil); err != nil {
		t.Fatal(err)
	}
	if again := pack(KnowledgeOpen, "system_prompt"); again.ID == open.ID {
		t.Errorf("a second open after the first was written = delivery %d; want a new one", again.ID)
	} else if err := db.RecordKnowledgeWrite(ctx, again.ID, nil); err != nil {
		t.Fatal(err)
	}
	latest, err := db.LatestKnowledgeDelivery(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	if update := pack(KnowledgeUpdate, "file"); update.ID != latest.ID {
		t.Errorf("an update with the newest bytes = delivery %d; want %d, nothing new", update.ID, latest.ID)
	}
}

// A commit that fails on the path that returns the newest delivery again
// returns no delivery and the error, naming the session and operation.
func TestRecordAgainReportsItsCommitError(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, member.ID, domain.RunRunning).ID
	recordPack(t, db, run, KnowledgeLaunch, "h1", "pack v1")
	gen, err := db.MarkKnowledgeResolve(ctx, run, "rule kn-1 activated")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.db.ExecContext(ctx, `CREATE TABLE commit_probe (member TEXT REFERENCES members(id) DEFERRABLE INITIALLY DEFERRED);
		CREATE TRIGGER commit_probe_fail AFTER UPDATE ON knowledge_resolves BEGIN INSERT INTO commit_probe VALUES ('m-missing'); END;`); err != nil {
		t.Fatal(err)
	}
	d, err := tryPack(db, &KnowledgePack{RunID: run, Event: KnowledgeLaunch, Channel: "argv", Hash: "h1", Body: "pack v1", Resolve: gen})
	if d != nil || err == nil || !strings.Contains(err.Error(), "record context pack for session "+string(run)) || !strings.Contains(err.Error(), "commit") {
		t.Errorf("record again with a failing commit = %+v, %v; want no delivery and the commit error naming the session", d, err)
	}
}
