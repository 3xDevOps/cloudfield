package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/memstore"
)

// A retire names the version it read; a rule's entry is never retired or
// undone outside the rule's own changes; a retire reason written in a
// conversation that read a private note marks the entry touched_private.
func TestRetireNamesItsVersionAndLeavesRules(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	e := mustPut(t, db, a, personWrite(memstore.KindLesson, "flaky-ci", "retry once"))
	if _, err := db.RetireMemoryEntry(ctx, a, e.ID, memstore.Retire{By: memstore.ByAssistant, Reason: "old", ExpectedVersion: e.Version + 1}); !errors.Is(err, ErrConflict) {
		t.Fatalf("retire of a version not read = %v; want a conflict", err)
	}

	if err := db.PutAssistantSession(ctx, &AssistantSession{MemberID: a, Agent: "claude", HarnessSessionID: "sess-a"}); err != nil {
		t.Fatal(err)
	}
	if err := db.MarkPrivateRead(ctx, a); err != nil {
		t.Fatal(err)
	}
	got, err := db.RetireMemoryEntry(ctx, a, e.ID, memstore.Retire{By: memstore.ByAssistant, Reason: "the review talk said so",
		ExpectedVersion: e.Version, FromConversation: true})
	if err != nil || got.State != memstore.StateRetired || !got.TouchedPrivate {
		t.Fatalf("retire after a private read = %+v, %v; want retired and touched_private", got, err)
	}

	r, err := db.AddMemberRule(ctx, judged(a, "ask me before merging anything"))
	if err != nil {
		t.Fatal(err)
	}
	re, err := db.GetMemoryEntry(ctx, a, r.EntryID, memstore.AudiencePage)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.RetireMemoryEntry(ctx, a, re.ID, memstore.Retire{By: memstore.ByAssistant, Reason: "old", ExpectedVersion: re.Version}); !errors.Is(err, memstore.ErrEditRule) {
		t.Fatalf("retire of a rule's entry = %v; want the Rules page named", err)
	}
	if _, err = db.UndoMemoryWrite(ctx, a, re.ID, re.Version, "dev-a"); !errors.Is(err, memstore.ErrEditRule) {
		t.Fatalf("undo of a rule's entry = %v; want the Rules page named", err)
	}
	if cur, _ := db.GetMemberRule(ctx, a, r.ID); cur.State != "active" {
		t.Fatalf("rule after refused changes = %+v", cur)
	}
}

// A rule that lapses stores its entry retired, so it no longer counts
// against the member's active entries.
func TestLapsedRuleEntryLeavesTheActiveCount(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	end := time.Now().UTC().Add(-time.Minute)
	w := judged(a, "ask me before merging anything")
	w.UntilAt = &end
	if _, err := db.AddMemberRule(ctx, w); err != nil {
		t.Fatal(err)
	}
	if err := db.lapse(ctx, a, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	counts, err := db.MemoryFolderCounts(ctx, a)
	if err != nil || counts.Active != 0 {
		t.Fatalf("active entries after the rule lapsed = %d, %v; want 0", counts.Active, err)
	}
}

// Undo never makes an entry shareable: only the person's Share does.
func TestUndoNeverSharesAnEntry(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	ws := mustCreateWorkspace(t, db).ID
	if err := db.GrantWorkspace(ctx, ws, a, ""); err != nil {
		t.Fatal(err)
	}
	w := personWrite(memstore.KindLesson, "deploys", "deploys need a second look")
	w.WorkspaceID = ws
	e := mustPut(t, db, a, w)
	e, err := db.SetMemoryShare(ctx, a, e.ID, memstore.ShareShareable, e.Version, "dev-a")
	if err != nil {
		t.Fatal(err)
	}
	body := "deploys need two looks"
	if _, e, err = db.EditMemoryEntry(ctx, a, e.ID, e.Version, memstore.Edit{Body: &body}); err != nil {
		t.Fatal(err)
	}
	tx, err := db.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = unshareLeftWorkspaceTx(ctx, tx, a, ws); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	got, err := db.UndoMemoryWrite(ctx, a, e.ID, e.Version, "dev-a")
	if err != nil || got.Share != memstore.ShareMine {
		t.Fatalf("undo after the share was dropped = %+v, %v; want mine", got, err)
	}
}

// A shared rule's entry goes back to mine when its rule turns off.
func TestRuleOffUnsharesItsEntry(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	a, _ := memoryMembers(t, db)
	ws := mustCreateWorkspace(t, db).ID
	if err := db.GrantWorkspace(ctx, ws, a, ""); err != nil {
		t.Fatal(err)
	}
	w := judged(a, "ask me before merging anything")
	w.Workspace = ws
	r, err := db.AddMemberRule(ctx, w)
	if err != nil {
		t.Fatal(err)
	}
	e, err := db.GetMemoryEntry(ctx, a, r.EntryID, memstore.AudiencePage)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.SetMemoryShare(ctx, a, e.ID, memstore.ShareShareable, e.Version, "dev-a"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.SetMemberRuleState(ctx, a, r.ID, r.ChangedAt, "off", device, time.Now()); err != nil {
		t.Fatalf("Off of a shared rule = %v", err)
	}
	if e, err = db.GetMemoryEntry(ctx, a, r.EntryID, memstore.AudiencePage); err != nil || e.State != memstore.StateRetired || e.Share != memstore.ShareMine {
		t.Fatalf("entry after Off = %+v, %v; want retired and mine", e, err)
	}
}
