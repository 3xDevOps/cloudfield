package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// hideCarryTables renames the carry tables and runs.carried_writer, so any
// statement that reads them fails.
func hideCarryTables(t *testing.T, db *DB) {
	t.Helper()
	for _, stmt := range []string{
		`ALTER TABLE carried_trees RENAME TO hidden_carried_trees`,
		`ALTER TABLE carry_sandboxes RENAME TO hidden_carry_sandboxes`,
		`ALTER TABLE runs RENAME COLUMN carried_writer TO hidden_carried_writer`,
	} {
		if _, err := db.db.ExecContext(context.Background(), stmt); err != nil {
			t.Fatal(err)
		}
	}
}

// subsessionIn starts a subsession of parent in root's tree for owner.
func subsessionIn(t *testing.T, db *DB, root domain.RunID, parent *domain.Run, owner domain.MemberID, key string) *domain.Run {
	t.Helper()
	ctx := context.Background()
	c, _, err := db.ReserveChild(ctx, &domain.ChildReservation{ParentRunID: parent.ID, RootRunID: root, TreeKey: string(root),
		WorkspaceID: parent.WorkspaceID, OwnerID: owner, AccountID: owner, Harness: "claude", Mode: domain.LaunchTUI, Purpose: key, Task: key,
		IdempotencyKey: key, RequestHash: key})
	if err != nil {
		t.Fatal(err)
	}
	child := &domain.Run{ID: c.RunID, WorkspaceID: parent.WorkspaceID, MemberID: owner, Harness: "claude", Mode: domain.LaunchTUI,
		Status: domain.RunRunning, Task: key}
	if err = db.CreateRunWithID(ctx, child); err != nil {
		t.Fatal(err)
	}
	return child
}

func carriedWriterColumn(t *testing.T, db *DB, run domain.RunID) domain.MemberID {
	t.Helper()
	var owner *string
	if err := db.db.QueryRowContext(context.Background(), `SELECT carried_writer FROM runs WHERE id = ?`, run).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	if owner == nil {
		return ""
	}
	return domain.MemberID(*owner)
}

// TestCarryingATreeRecordsItsSessionsWriter: each way a session comes to
// be carried records the tree owner as its carried writer at that moment,
// so an outside agent's read of it changes with no write of its own.
func TestCarryingATreeRecordsItsSessionsWriter(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	// A launch rule is set, as while the server carries sessions, and it
	// carries no launch: each tree here is carried by hand.
	var calls int
	db.SetCarryLaunch(launchRule(false, nil, &calls))
	ws := mustCreateWorkspace(t, db)
	ada := mustCreateMember(t, db)
	at := time.Unix(1_800_000_000, 0)
	tree := func(key string) (root, child, ended *domain.Run) {
		root = mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
		child = childOf(t, db, root, ada.ID, key+"-live")
		ended = childOf(t, db, root, ada.ID, key+"-ended")
		if _, err := db.UpdateRunStatus(ctx, ended.ID, domain.RunCompleted, "", "", nil, nil); err != nil {
			t.Fatal(err)
		}
		for _, r := range []*domain.Run{root, child, ended} {
			mustWroteCarried(t, db, r.ID, "", key+": a session before its tree is carried")
		}
		return root, child, ended
	}

	root, child, ended := tree("adopt")
	if _, err := db.AdoptCarriedTrees(ctx, ada.ID, []domain.RunID{root.ID}, "dev-1", at); err != nil {
		t.Fatal(err)
	}
	for _, r := range []*domain.Run{root, child, ended} {
		mustWroteCarried(t, db, r.ID, ada.ID, "a session of an adopted tree")
	}

	root, child, ended = tree("carried")
	mustSetCarried(t, db, ada.ID, root.ID, CarriedCarried, 0)
	for _, r := range []*domain.Run{root, child, ended} {
		mustWroteCarried(t, db, r.ID, ada.ID, "a session of a tree set to carried")
	}

	root, child, ended = tree("ask-first")
	mustSetCarried(t, db, ada.ID, root.ID, CarriedCarried, 0)
	if _, err := db.db.ExecContext(ctx, `UPDATE runs SET carried_writer = NULL WHERE id IN (?, ?, ?)`, root.ID, child.ID, ended.ID); err != nil {
		t.Fatal(err)
	}
	mustSetCarried(t, db, ada.ID, root.ID, CarriedAskFirst, 1)
	for _, r := range []*domain.Run{root, child, ended} {
		mustWroteCarried(t, db, r.ID, ada.ID, "a session of a tree set to ask first")
	}

	db.SetCarryLaunch(launchRule(true, nil, &calls))
	launched := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	db.SetCarryLaunch(launchRule(false, nil, &calls))
	mustWroteCarried(t, db, launched.ID, ada.ID, "a root carried at its launch")

	carried := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	mustSetCarried(t, db, ada.ID, carried.ID, CarriedCarried, 0)
	mustWroteCarried(t, db, childOf(t, db, carried, ada.ID, "under-carried").ID, ada.ID, "a subsession started in a carried tree")
	spare := &domain.Run{WorkspaceID: ws.ID, MemberID: ada.ID, Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunQueued, Spare: true}
	if err := db.CreateRun(ctx, spare); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.ReserveChild(ctx, &domain.ChildReservation{RunID: spare.ID, ParentRunID: carried.ID, RootRunID: carried.ID,
		TreeKey: string(carried.ID), WorkspaceID: ws.ID, OwnerID: ada.ID, AccountID: ada.ID, Harness: "claude", Mode: domain.LaunchTUI,
		Purpose: "spare", Task: "spare", IdempotencyKey: "spare", RequestHash: "spare"}); err != nil {
		t.Fatal(err)
	}
	if got := carriedWriterColumn(t, db, spare.ID); got != ada.ID {
		t.Fatalf("a spare session a subsession in a carried tree takes has carried writer %q, want %q", got, ada.ID)
	}

	plain := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	mid := childOf(t, db, plain, ada.ID, "confined-parent")
	if err := db.RecordCarrySandbox(ctx, CarrySandbox{RunID: mid.ID, Sandbox: "sb-mid", Confined: true, StartedAt: at}); err != nil {
		t.Fatal(err)
	}
	mustWroteCarried(t, db, mid.ID, ada.ID, "a session whose sandbox started confined")
	mustWroteCarried(t, db, plain.ID, "", "the root of a confined subsession")
	under := subsessionIn(t, db, plain.ID, mid, ada.ID, "under-confined")
	mustWroteCarried(t, db, under.ID, ada.ID, "a subsession started under a confined parent")

	unconfined := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	if err := db.RecordCarrySandbox(ctx, CarrySandbox{RunID: unconfined.ID, Sandbox: "sb-open", Reason: "a reason", StartedAt: at}); err != nil {
		t.Fatal(err)
	}
	mustWroteCarried(t, db, unconfined.ID, "", "a session whose sandbox started unconfined")
}

// TestASessionThatOnlyPrintsKeepsItsCarriedWriter: a terminal session and
// an ACP session that never set a title or reported read as carried once
// their tree is carried, and stay so after it is taken over.
func TestASessionThatOnlyPrintsKeepsItsCarriedWriter(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada := mustCreateMember(t, db)
	for _, mode := range []domain.LaunchMode{domain.LaunchTUI, domain.LaunchACP} {
		r := &domain.Run{WorkspaceID: ws.ID, MemberID: ada.ID, Task: "quokka " + string(mode), Harness: "claude", Mode: mode, Status: domain.RunRunning}
		if err := db.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		mustSetCarried(t, db, ada.ID, r.ID, CarriedCarried, 0)
		mustSetCarried(t, db, ada.ID, r.ID, CarriedTakenOver, 1)
		mustWroteCarried(t, db, r.ID, ada.ID, string(mode)+" session taken over")
	}
}

// TestARolledBackCarryLeavesItsSessionsOrdinary: an adopt whose second
// root cannot be carried writes nothing, and its first root and that
// root's subsession then read as ordinary sessions with no carry
// statement.
func TestARolledBackCarryLeavesItsSessionsOrdinary(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada := mustCreateMember(t, db)
	first := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	child := childOf(t, db, first, ada.ID, "sub")
	ended := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunCompleted)
	_, err := db.AdoptCarriedTrees(ctx, ada.ID, []domain.RunID{first.ID, ended.ID}, "dev-1", time.Unix(1_800_000_000, 0))
	var named *CarryAdoptError
	if !errors.As(err, &named) || named.Run != ended.ID {
		t.Fatalf("adopt = %v, want %s named", err, ended.ID)
	}
	hideCarryTables(t, db)
	for what, id := range map[string]domain.RunID{"the first root": first.ID, "its subsession": child.ID} {
		if marked, merr := db.Marked(ctx, id); merr != nil || marked {
			t.Errorf("mark of %s = %v, %v; want false with no carry statement", what, marked, merr)
		}
		if owner, werr := db.WroteCarried(ctx, id); werr != nil || owner != "" {
			t.Errorf("carried writer of %s = %q, %v; want none with no carry statement", what, owner, werr)
		}
	}
}

// TestAnOrdinaryWriteMakesNoCarryStatement: once one member carried a
// tree and confined a sandbox, another member's session's launch,
// subsession, status write, title write, update, mark and carried writer
// read run no statement on the carry tables or runs.carried_writer, which
// this test renames, while the mark and carried writer reads of the
// carried tree's root, of a subsession started in it and of the confined
// session do. The same holds for the sessions the store reads at open.
func TestAnOrdinaryWriteMakesNoCarryStatement(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	var calls int
	db.SetCarryLaunch(launchRule(false, nil, &calls))
	ws := mustCreateWorkspace(t, db)
	ada, bo := mustCreateMember(t, db), mustCreateMember(t, db)
	root := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	if _, err := db.SetCarriedTree(ctx, CarryWrite{Member: ada.ID, Run: root.ID, To: CarriedCarried, Source: CarrySourcePerson,
		Device: "dev-test", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	child := childOf(t, db, root, ada.ID, "carried-child")
	confined := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	if err := db.RecordCarrySandbox(ctx, CarrySandbox{RunID: confined.ID, Sandbox: "sb-test", Confined: true, StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	opened, err := readCarryScope(db.db)
	if err != nil {
		t.Fatal(err)
	}
	hideCarryTables(t, db)
	for name, scope := range map[string]*carryScope{"as written": db.scope, "as read at open": opened} {
		d := &DB{db: db.db, launch: db.launch, scope: scope}
		run := mustCreateRun(t, d, ws.ID, bo.ID, domain.RunRunning)
		sub := childOf(t, d, run, bo.ID, "ordinary-child-"+name)
		if _, err = d.UpdateRunStatus(ctx, run.ID, domain.RunNeedsAttention, "blocked: a reason", "", nil, nil); err != nil {
			t.Fatalf("%s: status write: %v", name, err)
		}
		if err = d.SetRunTitle(ctx, run.ID, "a title"); err != nil {
			t.Fatalf("%s: title write: %v", name, err)
		}
		run.Task = "a new task"
		if err = d.UpdateRun(ctx, run); err != nil {
			t.Fatalf("%s: update: %v", name, err)
		}
		for _, id := range []domain.RunID{run.ID, sub.ID} {
			if marked, merr := d.Marked(ctx, id); merr != nil || marked {
				t.Errorf("%s: mark of an ordinary session = %v, %v", name, marked, merr)
			}
			if owner, werr := d.WroteCarried(ctx, id); werr != nil || owner != "" {
				t.Errorf("%s: carried writer of an ordinary session = %q, %v", name, owner, werr)
			}
		}
		for what, id := range map[string]domain.RunID{"the carried root": root.ID, "its subsession": child.ID, "the confined session": confined.ID} {
			if _, err = d.WroteCarried(ctx, id); err == nil || !strings.Contains(err.Error(), "no such column") {
				t.Errorf("%s: the carried writer read of %s = %v, want the carry statement's error", name, what, err)
			}
			if _, err = d.Marked(ctx, id); err == nil || !strings.Contains(err.Error(), "no such table") {
				t.Errorf("%s: the mark read of %s = %v, want the carry statement's error", name, what, err)
			}
		}
	}
}

// TestANewSubsessionOfAnOldMarkIsNoWriterWithNoLaunchRule: reopened with
// no launch rule, a new subsession of a tree carried earlier whose root
// ran in fallback writes as an ordinary session, while one whose parent's
// newest sandbox started confined still writes as carried.
func TestANewSubsessionOfAnOldMarkIsNoWriterWithNoLaunchRule(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := templateDBPath(t)
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetCarryLaunch(LaunchRule(time.Now))
	w, m, _ := levelGrantMember(t, db)
	fallback, confined := mustCreateRun(t, db, w.ID, m.ID, domain.RunRunning), mustCreateRun(t, db, w.ID, m.ID, domain.RunRunning)
	for run, sb := range map[domain.RunID]CarrySandbox{
		fallback.ID: {RunID: fallback.ID, Sandbox: "sb-fallback", Reason: "no_proxy", StartedAt: time.Now()},
		confined.ID: {RunID: confined.ID, Sandbox: "sb-confined", Confined: true, StartedAt: time.Now()},
	} {
		mustMarked(t, db, run, true, "a root carried from its launch")
		if err = db.RecordCarrySandbox(ctx, sb); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if db, err = Open(path); err != nil {
		t.Fatal(err)
	}
	var unruled *domain.Run
	for parent, want := range map[*domain.Run]domain.MemberID{fallback: "", confined: m.ID} {
		child := childOf(t, db, parent, m.ID, "after "+string(parent.ID))
		if got, werr := db.WroteCarried(ctx, child.ID); werr != nil || got != want {
			t.Fatalf("a new subsession of %s writes as carried for %q, %v; want %q", parent.ID, got, werr, want)
		}
		if parent == fallback {
			unruled = child
		}
	}

	// Started carrying again, the subsession started without the rule
	// writes as carried, as written and as read at the next open.
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if db, err = Open(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	mustMarked(t, db, unruled.ID, true, "a subsession of a tree carried earlier")
	if err = db.StartCarrying(ctx, LaunchRule(time.Now)); err != nil {
		t.Fatal(err)
	}
	mustWroteCarried(t, db, unruled.ID, m.ID, "a subsession started without the rule, once carrying starts again")
	opened, err := readCarryScope(db.db)
	if err != nil {
		t.Fatal(err)
	}
	if !opened.wrote(unruled.ID) {
		t.Error("the carry scope read at open does not hold the subsession started without the rule")
	}
}

// TestStartCarryingRecordsTheWriterOfADeletedRoot: once carrying starts
// again, the sessions started without the launch rule in a tree whose root
// was deleted write as carried for the member the root's row marks, as
// written and as read at the next open. A confined sandbox of a session no
// writer is named for leaves it out of the writer scope.
func TestStartCarryingRecordsTheWriterOfADeletedRoot(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := templateDBPath(t)
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetCarryLaunch(LaunchRule(time.Now))
	w, m, _ := levelGrantMember(t, db)
	root := mustCreateRun(t, db, w.ID, m.ID, domain.RunRunning)
	mustMarked(t, db, root.ID, true, "a root carried from its launch")
	if err = db.RecordCarrySandbox(ctx, CarrySandbox{RunID: root.ID, Sandbox: "sb-fallback", Reason: "no_proxy", StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	reopen := func() {
		t.Helper()
		if err = db.Close(); err != nil {
			t.Fatal(err)
		}
		if db, err = Open(path); err != nil {
			t.Fatal(err)
		}
	}
	reopen()
	child := childOf(t, db, root, m.ID, "without the rule")
	key := "under the subsession"
	c, _, err := db.ReserveChild(ctx, &domain.ChildReservation{ParentRunID: child.ID, RootRunID: root.ID, TreeKey: string(root.ID),
		WorkspaceID: w.ID, OwnerID: m.ID, AccountID: m.ID, Harness: "claude", Mode: domain.LaunchTUI, Purpose: key, Task: key,
		IdempotencyKey: key, RequestHash: key})
	if err != nil {
		t.Fatal(err)
	}
	grandchild := &domain.Run{ID: c.RunID, WorkspaceID: w.ID, MemberID: m.ID, Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning, Task: key}
	if err = db.CreateRunWithID(ctx, grandchild); err != nil {
		t.Fatal(err)
	}
	unmarked := mustCreateRun(t, db, w.ID, m.ID, domain.RunRunning)
	ownerless := childOf(t, db, unmarked, m.ID, "under a root never carried")
	for _, run := range []domain.RunID{child.ID, grandchild.ID} {
		mustWroteCarried(t, db, run, "", "a session started without the rule")
	}
	for _, gone := range []domain.RunID{root.ID, unmarked.ID} {
		if err = db.DeleteRun(ctx, gone); err != nil {
			t.Fatal(err)
		}
	}
	reopen()
	if err = db.StartCarrying(ctx, LaunchRule(time.Now)); err != nil {
		t.Fatal(err)
	}
	for _, run := range []domain.RunID{child.ID, grandchild.ID} {
		mustWroteCarried(t, db, run, m.ID, "a session of a deleted root, once carrying starts again")
	}
	if err = db.RecordCarrySandbox(ctx, CarrySandbox{RunID: ownerless.ID, Sandbox: "sb-confined", Confined: true, StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if db.scope.wrote(ownerless.ID) {
		t.Error("the carry scope holds as a writer a session no carried writer was recorded for")
	}
	reopen()
	t.Cleanup(func() { _ = db.Close() })
	for _, run := range []domain.RunID{child.ID, grandchild.ID} {
		mustWroteCarried(t, db, run, m.ID, "a session of a deleted root, at the next open")
	}
}
