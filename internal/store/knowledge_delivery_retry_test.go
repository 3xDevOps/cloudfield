package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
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
		return KnowledgePackLine{Form: KnowledgeFormFile, ItemID: id, Version: 1, Block: "reference", Shown: "title"}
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
	if _, err = tryPack(db, &KnowledgePack{Member: packMember, RunID: run, Event: KnowledgeUpdate, Channel: "argv", Hash: "h1", Body: "pack v1", Resolve: first}); err != nil {
		t.Fatal(err)
	}
	if err = db.FailKnowledgeResolve(ctx, run, first, errors.New("stale failure")); err != nil {
		t.Fatal(err)
	}
	if got := resolve(); got == nil || got.Cause != "directive kn-2 expired" || got.Error != "read the knowledge store: disk I/O error" {
		t.Errorf("pending after an older resolve and failure = %+v; want the newer mark, the last real error", got)
	}
	if _, err = tryPack(db, &KnowledgePack{Member: packMember, RunID: run, Event: KnowledgeUpdate, Channel: "argv", Hash: "h1", Body: "pack v1", Resolve: second}); err != nil {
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
// channel, owing no notice, also on one channel while the first's write
// failed; only a retry of the same attempt adds nothing. An update with
// the newest pack's bytes adds nothing.
func TestReopenRecordsItsOwnDelivery(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, member.ID, domain.RunRunning).ID
	pack := func(event KnowledgeDeliveryEvent, channel, attempt string) *KnowledgeDelivery {
		t.Helper()
		d, err := tryPack(db, &KnowledgePack{Member: packMember, RunID: run, Event: event, Channel: channel, Attempt: attempt, Hash: "h1", Body: "pack v1"})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	launch := pack(KnowledgeLaunch, "argv", "launch-1")
	if retry := pack(KnowledgeLaunch, "argv", "launch-1"); retry.ID != launch.ID {
		t.Errorf("a retried launch = delivery %d; want %d", retry.ID, launch.ID)
	}
	if err := db.RecordKnowledgeWrite(ctx, launch.ID, nil); err != nil {
		t.Fatal(err)
	}
	first := pack(KnowledgeOpen, "system_prompt", "open-1")
	if first.ID == launch.ID || first.Channel != "system_prompt" || first.Seq != 1 || first.Notice != KnowledgeNoticeNone || first.File != KnowledgeFilePending {
		t.Errorf("an open with the launch's bytes = delivery %d on %s, seq %d, notice %s, file %s; want its own, on system_prompt, seq 1, no notice, pending",
			first.ID, first.Channel, first.Seq, first.Notice, first.File)
	}
	if err := db.RecordKnowledgeWrite(ctx, first.ID, errors.New("write context.md: disk full")); err != nil {
		t.Fatal(err)
	}
	if retry := pack(KnowledgeOpen, "system_prompt", "open-1"); retry.ID != first.ID {
		t.Errorf("a retry of the first open = delivery %d; want %d", retry.ID, first.ID)
	}
	second := pack(KnowledgeOpen, "system_prompt", "open-2")
	if second.ID == first.ID {
		t.Errorf("a second open on the same channel before any write = delivery %d; want its own", second.ID)
	}
	if got := mustDelivery(t, db, first.ID); got.File != KnowledgeFileSuperseded {
		t.Errorf("the first open's failed write after the second open = %s; want superseded", got.File)
	}
	if retry := pack(KnowledgeOpen, "system_prompt", "open-2"); retry.ID != second.ID {
		t.Errorf("a retry of the second open = delivery %d; want %d", retry.ID, second.ID)
	}
	if update := pack(KnowledgeUpdate, "file", ""); update.ID != second.ID {
		t.Errorf("an update with the newest bytes = delivery %d; want %d, nothing new", update.ID, second.ID)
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
	if _, err := tryPack(db, &KnowledgePack{Member: packMember, RunID: run, Event: KnowledgeLaunch, Channel: "argv", Attempt: "launch-1", Hash: "h1", Body: "pack v1"}); err != nil {
		t.Fatal(err)
	}
	gen, err := db.MarkKnowledgeResolve(ctx, run, "rule kn-1 activated")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.db.ExecContext(ctx, `CREATE TABLE commit_probe (member TEXT REFERENCES members(id) DEFERRABLE INITIALLY DEFERRED);
		CREATE TRIGGER commit_probe_fail AFTER UPDATE ON knowledge_resolves BEGIN INSERT INTO commit_probe VALUES ('m-missing'); END;`); err != nil {
		t.Fatal(err)
	}
	d, err := tryPack(db, &KnowledgePack{Member: packMember, RunID: run, Event: KnowledgeLaunch, Channel: "argv", Attempt: "launch-1", Hash: "h1", Body: "pack v1", Resolve: gen})
	if d != nil || err == nil || !strings.Contains(err.Error(), "record context pack for session "+string(run)) || !strings.Contains(err.Error(), "commit") {
		t.Errorf("record again with a failing commit = %+v, %v; want no delivery and the commit error naming the session", d, err)
	}
}

// A pack from a resolve whose mark a newer resolve settled is refused,
// also when the newer one changed nothing and created no delivery.
func TestSupersededResolveIsRefused(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, member.ID, domain.RunRunning).ID
	launch := recordPack(t, db, run, KnowledgeLaunch, "h1", "pack A")
	if err := db.RecordKnowledgeWrite(ctx, launch.ID, nil); err != nil {
		t.Fatal(err)
	}
	older, err := db.MarkKnowledgeResolve(ctx, run, "run.diff matches path:migrations/**")
	if err != nil {
		t.Fatal(err)
	}
	newer, err := db.MarkKnowledgeResolve(ctx, run, "run.diff no longer matches path:migrations/**")
	if err != nil {
		t.Fatal(err)
	}
	again, err := tryPack(db, &KnowledgePack{Member: packMember, RunID: run, Event: KnowledgeUpdate, Channel: "file", Hash: "h1", Body: "pack A", Resolve: newer})
	if err != nil {
		t.Fatalf("the newer resolve, which changed nothing: %v", err)
	}
	if again.ID != launch.ID {
		t.Fatalf("the newer resolve, which changed nothing = delivery %d; want %d", again.ID, launch.ID)
	}
	stale := &KnowledgePack{Member: packMember, RunID: run, After: launch.ID, Resolve: older, Seq: 2, Hash: "h2", Event: KnowledgeUpdate, Channel: "file", Body: "pack B"}
	if _, err = db.RecordKnowledgePack(ctx, stale); !errors.Is(err, ErrConflict) {
		t.Errorf("the older resolve's changed pack after the newer settled = %v; want a conflict", err)
	}
	latest, err := db.LatestKnowledgeDelivery(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	if latest.ID != launch.ID {
		t.Errorf("newest delivery after the refusal = %d; want delivery %d", latest.ID, launch.ID)
	}
}

// An open whose route does not give the running agent the pack, as for an
// adopted session or a memory-restored VM, keeps the notice owed across a
// restart under the same key; an open whose route does retires it.
func TestUnreachedOpenKeepsTheNotice(t *testing.T) {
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
	if err = db.RecordKnowledgeWrite(ctx, launch.ID, nil); err != nil {
		t.Fatal(err)
	}
	rule := recordPack(t, db, run, KnowledgeUpdate, "h2", "pack v2, rule")
	if err = db.RecordKnowledgeWrite(ctx, rule.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if db, err = Open(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	adopted, err := tryPack(db, &KnowledgePack{Member: packMember, RunID: run, Event: KnowledgeOpen, Channel: "system_prompt", Attempt: "adopt-1", Unreached: true,
		Hash: "h2", Body: "pack v2, rule, on adopt"})
	if err != nil {
		t.Fatal(err)
	}
	if adopted.Seq != 2 || adopted.Notice != KnowledgeNoticeOwed || adopted.NoticeKey != rule.NoticeKey {
		t.Errorf("an adopted open after the restart = seq %d, notice %s %q; want seq 2 owed under %q", adopted.Seq, adopted.Notice, adopted.NoticeKey, rule.NoticeKey)
	}
	resumed, err := tryPack(db, &KnowledgePack{Member: packMember, RunID: run, Event: KnowledgeOpen, Channel: "system_prompt", Attempt: "resume-1",
		Hash: "h2", Body: "pack v2, rule, on resume"})
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Notice != KnowledgeNoticeNone {
		t.Errorf("an open whose route gives the agent the pack = notice %s; want none", resumed.Notice)
	}
	if got := mustDelivery(t, db, adopted.ID); got.Notice != KnowledgeNoticeRetired {
		t.Errorf("the adopted open's notice after a resume = %s; want retired", got.Notice)
	}
}

// A withdrawn line quotes its version's text, so a pack rendered before a
// purge of that version is refused; a purged line, which a resolve
// renders only for a version already missing, is accepted.
func TestWithdrawnLineNeedsItsVersion(t *testing.T) {
	t.Parallel()
	db := seedKnowledgeV130(t, `
		INSERT INTO runs (id, workspace_id, member_id, account_member_id, task, harness, mode, status, branch, worktree, created_at) VALUES
			('r4', 'w1', 'm-ada', 'm-ada', 'd', 'claude', 'acp', 'running', 'b4', 'w', 1);`)
	ctx := context.Background()
	rule := mustCreateKnowledge(t, db, &KnowledgeItem{WorkspaceID: "w1", Type: KnowledgeRule, ScopeKind: KnowledgeScopeWorkspace,
		Current: KnowledgeVersion{Body: "Rule with a secret okapiquartz", Source: MemoryFromMember, AuthorID: "m-root"}})
	if _, err := db.ActivateKnowledge(ctx, "w1", rule.ID, 1, "m-root"); err != nil {
		t.Fatal(err)
	}
	shown := recordPack(t, db, "r4", KnowledgeLaunch, "h1", "pack: okapiquartz", KnowledgePackLine{Form: KnowledgeFormFile, ItemID: rule.ID, Version: 1, Block: "authority", Shown: "full"})
	if err := db.RecordKnowledgeWrite(ctx, shown.ID, nil); err != nil {
		t.Fatal(err)
	}
	built := &KnowledgePack{Member: packMember, RunID: "r4", After: shown.ID, Resolve: mark(t, db, "r4"), Seq: 2, Event: KnowledgeUpdate, Channel: "file",
		Hash: "h2", Body: "pack: withdrawn since okapiquartz",
		Lines: []KnowledgePackLine{{Form: KnowledgeFormFile, ItemID: rule.ID, Version: 1, Block: "authority", Shown: "withdrawn"}}}
	if _, err := db.db.ExecContext(ctx, `DELETE FROM knowledge_versions WHERE item_id = ? AND version = 1`, rule.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.ExecContext(ctx, `UPDATE knowledge_items SET state = 'invalidated', state_reason = 'secret purged' WHERE id = ?`, rule.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RecordKnowledgePack(ctx, built); !errors.Is(err, ErrConflict) {
		t.Fatalf("a withdrawn line rendered before its version was purged = %v; want a conflict", err)
	}
	purged, err := tryPack(db, &KnowledgePack{Member: packMember, RunID: "r4", Event: KnowledgeUpdate, Channel: "file", Hash: "h3", Body: "pack: rule v1 purged",
		Lines: []KnowledgePackLine{{Form: KnowledgeFormFile, ItemID: rule.ID, Version: 1, Block: "authority", Shown: "purged"}}})
	if err != nil {
		t.Fatalf("a purged line for the missing version: %v", err)
	}
	if err = db.RecordKnowledgeWrite(ctx, purged.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err = db.RecordKnowledgeNotice(ctx, purged.ID, nil); err != nil {
		t.Fatal(err)
	}
	if got := pendingRuns(t, db); len(got) != 0 {
		t.Errorf("pending once the purged pack is written = %v; want none", got)
	}
}

// A resolve that records its pack settles every older mark even while a
// newer mark is still pending, so an older resolve's pack is refused
// after it; the newer mark stays pending.
func TestRecordedResolveFencesUnderAPendingMark(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, member.ID, domain.RunRunning).ID
	launch := recordPack(t, db, run, KnowledgeLaunch, "h1", "pack A")
	if err := db.RecordKnowledgeWrite(ctx, launch.ID, nil); err != nil {
		t.Fatal(err)
	}
	first := mark(t, db, run)
	second := mark(t, db, run)
	third := mark(t, db, run)
	again, err := tryPack(db, &KnowledgePack{Member: packMember, RunID: run, Event: KnowledgeUpdate, Channel: "file", Hash: "h1", Body: "pack A", Resolve: second})
	if err != nil || again.ID != launch.ID {
		t.Fatalf("resolve 2, which changed nothing = %+v, %v; want delivery %d", again, err, launch.ID)
	}
	stale := &KnowledgePack{Member: packMember, RunID: run, After: launch.ID, Resolve: first, Seq: 2, Hash: "h2", Event: KnowledgeUpdate, Channel: "file", Body: "pack B"}
	if _, err = db.RecordKnowledgePack(ctx, stale); !errors.Is(err, ErrConflict) {
		t.Errorf("resolve 1's pack after resolve 2 recorded = %v; want a conflict", err)
	}
	pending, err := db.PendingKnowledgeDeliveries(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].Resolve == nil || pending[0].Resolve.Generation != third {
		t.Errorf("pending after resolve 2 = %+v; want resolve 3 still pending", pending)
	}
}

// Every pack names a resolve mark taken before it read, so an open that
// read before a settled update is refused.
func TestUnmarkedOrDelayedOpenIsRefused(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, member.ID, domain.RunRunning).ID
	launch := recordPack(t, db, run, KnowledgeLaunch, "h1", "pack A")
	if err := db.RecordKnowledgeWrite(ctx, launch.ID, nil); err != nil {
		t.Fatal(err)
	}
	unmarked := &KnowledgePack{Member: packMember, RunID: run, After: launch.ID, Seq: 2, Hash: "h2", Event: KnowledgeOpen, Channel: "system_prompt", Attempt: "open-0", Body: "pack B"}
	if _, err := db.RecordKnowledgePack(ctx, unmarked); err == nil {
		t.Error("an open with no resolve mark was recorded; want a refusal")
	}
	open := mark(t, db, run)
	update := mark(t, db, run)
	if _, err := tryPack(db, &KnowledgePack{Member: packMember, RunID: run, Event: KnowledgeUpdate, Channel: "file", Hash: "h1", Body: "pack A", Resolve: update}); err != nil {
		t.Fatal(err)
	}
	delayed := &KnowledgePack{Member: packMember, RunID: run, After: launch.ID, Resolve: open, Seq: 2, Hash: "h2", Event: KnowledgeOpen, Channel: "system_prompt", Attempt: "open-1", Body: "pack B"}
	if _, err := db.RecordKnowledgePack(ctx, delayed); !errors.Is(err, ErrConflict) {
		t.Errorf("an open that read before a settled update = %v; want a conflict", err)
	}
}

// Replaying an open attempt that a later delivery superseded is refused
// as superseded and leaves the later delivery's notice owed.
func TestReplayedOpenAttemptChangesNothing(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ws := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, member.ID, domain.RunRunning).ID
	launch := recordPack(t, db, run, KnowledgeLaunch, "h1", "pack A")
	if err := db.RecordKnowledgeWrite(ctx, launch.ID, nil); err != nil {
		t.Fatal(err)
	}
	open, err := tryPack(db, &KnowledgePack{Member: packMember, RunID: run, Event: KnowledgeOpen, Channel: "system_prompt", Attempt: "open-x", Hash: "h1", Body: "pack A, on open"})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.RecordKnowledgeWrite(ctx, open.ID, nil); err != nil {
		t.Fatal(err)
	}
	update := recordPack(t, db, run, KnowledgeUpdate, "h2", "pack B")
	if err = db.RecordKnowledgeWrite(ctx, update.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err = db.RecordKnowledgeNotice(ctx, update.ID, ErrInboxFull); err != nil {
		t.Fatal(err)
	}
	replay := &KnowledgePack{Member: packMember, RunID: run, Event: KnowledgeOpen, Channel: "system_prompt", Attempt: "open-x", Hash: "h2", Body: "pack B, on open"}
	if _, err = tryPack(db, replay); !errors.Is(err, ErrKnowledgeAttemptSuperseded) {
		t.Errorf("replay of open attempt X after an update = %v; want ErrKnowledgeAttemptSuperseded", err)
	}
	if got := mustDelivery(t, db, update.ID); got.Notice != KnowledgeNoticeOwed || got.NoticeKey != update.NoticeKey {
		t.Errorf("the update's notice after the replay = %s %q; want owed under %q", got.Notice, got.NoticeKey, update.NoticeKey)
	}
	latest, err := db.LatestKnowledgeDelivery(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	if latest.ID != update.ID {
		t.Errorf("newest delivery after the replay = %d; want %d", latest.ID, update.ID)
	}
}
