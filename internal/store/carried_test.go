package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// launchRule is a CarryLaunch that answers ok with grant-1 at version 3,
// and counts its calls.
func launchRule(ok bool, err error, calls *int) CarryLaunch {
	return func(_ context.Context, _ *sql.Tx, r *domain.Run) (string, int, bool, error) {
		*calls++
		if r.ID == "" {
			return "", 0, false, errors.New("the launch rule saw a session with no id")
		}
		return "grant-1", 3, ok, err
	}
}

func carriedRows(t *testing.T, db *DB) int {
	t.Helper()
	var n int
	if err := db.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM carried_trees`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// childOf starts a subsession of parent for owner.
func childOf(t *testing.T, db *DB, parent *domain.Run, owner domain.MemberID, key string) *domain.Run {
	t.Helper()
	ctx := context.Background()
	c, _, err := db.ReserveChild(ctx, &domain.ChildReservation{ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID),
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

func mustMarked(t *testing.T, db *DB, run domain.RunID, want bool, what string) {
	t.Helper()
	got, err := db.Marked(context.Background(), run)
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	if got != want {
		t.Fatalf("%s: marked = %v, want %v", what, got, want)
	}
}

func mustSetCarried(t *testing.T, db *DB, member domain.MemberID, run domain.RunID, to string, version int) *CarriedTree {
	t.Helper()
	row, err := db.SetCarriedTree(context.Background(), CarryWrite{Member: member, Run: run, To: to, Source: CarrySourcePerson,
		Device: "dev-1", Version: version, At: time.Unix(1_800_000_000, 0)})
	if err != nil {
		t.Fatalf("set %s to %s at version %d: %v", run, to, version, err)
	}
	return row
}

func TestCarryMarkAtLaunchOnlyWithTheLaunchRule(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada := mustCreateMember(t, db)
	var calls int

	db.SetCarryLaunch(launchRule(true, nil, &calls))
	run := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	row, err := db.CarriedTreeOf(ctx, ada.ID, run.ID)
	if err != nil {
		t.Fatalf("a launch the rule carries has no row: %v", err)
	}
	if row.RootRunID != run.ID || row.WorkspaceID != ws.ID || row.State != CarriedCarried || row.Source != CarrySourceLaunch ||
		row.SetBy != CarrySourceLaunch || row.GrantID != "grant-1" || row.GrantVersion != 3 || row.Version != 1 {
		t.Fatalf("launch row = %+v", row)
	}
	mustMarked(t, db, run.ID, true, "carried at launch")

	db.SetCarryLaunch(launchRule(false, nil, &calls))
	other := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	if _, err = db.CarriedTreeOf(ctx, ada.ID, other.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a launch the rule does not carry: %v, want ErrNotFound", err)
	}
	if calls != 2 {
		t.Fatalf("launch rule called %d times, want 2", calls)
	}
}

func TestNoMarkWhileTheLaunchRuleIsUnset(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada := mustCreateMember(t, db)
	var calls int
	db.SetCarryLaunch(launchRule(true, nil, &calls))
	db.SetCarryLaunch(nil)
	run := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	if n := carriedRows(t, db); n != 0 || calls != 0 {
		t.Fatalf("with no launch rule: %d rows, %d rule calls", n, calls)
	}
	mustMarked(t, db, run.ID, false, "no launch rule")
}

func TestNoMarkForAReceivedOrSharedHomeRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada, bob := mustCreateMember(t, db), mustCreateTeammate(t, db)
	parent := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	var calls int
	db.SetCarryLaunch(launchRule(true, nil, &calls))

	base := domain.Run{WorkspaceID: ws.ID, MemberID: ada.ID, Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning, InPerson: true}
	received, shared, spare := base, base, base
	received.AdoptionNeeded = true
	shared.HomeMemberID = bob.ID
	spare.Spare, spare.Status = true, domain.RunQueued
	for name, r := range map[string]*domain.Run{"received": &received, "another member's home": &shared, "spare": &spare} {
		if err := db.CreateRun(ctx, r); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	childOf(t, db, parent, ada.ID, "sub")
	if n := carriedRows(t, db); n != 0 {
		t.Fatalf("%d carried rows for sessions that are never carried at launch", n)
	}
	if calls != 0 {
		t.Fatalf("launch rule asked %d times for sessions it never carries", calls)
	}
}

func TestSubsessionFollowsItsRoot(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada := mustCreateMember(t, db)
	var calls int
	db.SetCarryLaunch(launchRule(true, nil, &calls))
	root := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	child := childOf(t, db, root, ada.ID, "sub")
	if n := carriedRows(t, db); n != 1 {
		t.Fatalf("%d carried rows, want the root's alone", n)
	}
	mustMarked(t, db, child.ID, true, "subsession of a carried root")
	mustSetCarried(t, db, ada.ID, child.ID, CarriedAskFirst, 1)
	mustMarked(t, db, child.ID, true, "subsession of a root that asks first")
	mustMarked(t, db, root.ID, true, "root that asks first")
	mustSetCarried(t, db, ada.ID, child.ID, CarriedTakenOver, 2)
	mustMarked(t, db, child.ID, false, "subsession of a root taken over")
	mustMarked(t, db, root.ID, false, "root taken over")
}

func TestSubsessionOfAnotherOwnerIsNotCarried(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada, bob := mustCreateMember(t, db), mustCreateTeammate(t, db)
	var calls int
	db.SetCarryLaunch(launchRule(true, nil, &calls))
	root := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	bobs := childOf(t, db, root, bob.ID, "bobs")
	handed := childOf(t, db, root, ada.ID, "handed")
	mustMarked(t, db, handed.ID, true, "ada's subsession before the handoff")
	if err := db.TransferRun(ctx, handed.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	mustMarked(t, db, bobs.ID, false, "bob's subsession of ada's carried root")
	mustMarked(t, db, handed.ID, false, "ada's subsession handed to bob")
	mustMarked(t, db, root.ID, true, "ada's root")
}

func TestCarryWriteIsTheHomeMembersOwnTree(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada, bob := mustCreateMember(t, db), mustCreateTeammate(t, db)
	write := func(member domain.MemberID, run domain.RunID) error {
		_, err := db.SetCarriedTree(ctx, CarryWrite{Member: member, Run: run, To: CarriedCarried, Source: CarrySourcePerson,
			Device: "dev-1", At: time.Unix(1_800_000_000, 0)})
		return err
	}
	handed := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	if err := db.TransferRun(ctx, handed.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	if err := write(bob.ID, handed.ID); !errors.Is(err, ErrCarryNotOwn) {
		t.Fatalf("a received root before its adoption: %v, want ErrCarryNotOwn", err)
	}
	if err := db.AdoptRun(ctx, handed.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	if err := write(bob.ID, handed.ID); !errors.Is(err, ErrCarryNotOwn) {
		t.Fatalf("an adopted root of another member's home: %v, want ErrCarryNotOwn", err)
	}
	root := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	child := childOf(t, db, root, bob.ID, "bobs")
	if err := write(bob.ID, child.ID); !errors.Is(err, ErrCarryNotOwn) {
		t.Fatalf("a subsession of another member's root: %v, want ErrCarryNotOwn", err)
	}
	if err := write(bob.ID, root.ID); !errors.Is(err, ErrCarryNotOwn) {
		t.Fatalf("another member's root: %v, want ErrCarryNotOwn", err)
	}
	if n := carriedRows(t, db); n != 0 {
		t.Fatalf("%d carried rows after refused writes", n)
	}
	mustSetCarried(t, db, ada.ID, root.ID, CarriedCarried, 0)
}

func TestCarryWriteIsVersionedWithAudit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)

	refused := func(to string, version int, wantFrom string) {
		t.Helper()
		row, err := db.SetCarriedTree(ctx, CarryWrite{Member: ada.ID, Run: run.ID, To: to, Source: CarrySourcePerson, Device: "dev-1",
			Version: version, At: time.Unix(1_800_000_000, 0)})
		if !errors.Is(err, ErrCarryTransition) {
			t.Fatalf("%s to %s: %v, want ErrCarryTransition", wantFrom, to, err)
		}
		if (wantFrom == "" && row != nil) || (wantFrom != "" && (row == nil || row.State != wantFrom || row.Version != version)) {
			t.Fatalf("%s to %s returned row %+v", wantFrom, to, row)
		}
	}
	refused(CarriedAskFirst, 0, "")
	refused(CarriedTakenOver, 0, "")

	steps := []struct {
		to     string
		refuse []string
	}{
		{to: CarriedCarried, refuse: []string{CarriedCarried, "paused"}},
		{to: CarriedAskFirst, refuse: []string{CarriedAskFirst}},
		{to: CarriedCarried},
		{to: CarriedTakenOver, refuse: []string{CarriedAskFirst, CarriedTakenOver}},
		{to: CarriedCarried},
		{to: CarriedAskFirst},
		{to: CarriedTakenOver},
	}
	var origins []string
	from := ""
	for i, step := range steps {
		row := mustSetCarried(t, db, ada.ID, run.ID, step.to, i)
		if row.Version != i+1 || row.State != step.to || row.SetDevice != "dev-1" || row.Source != CarrySourcePerson {
			t.Fatalf("step %d row = %+v", i, row)
		}
		origins = append(origins, CarryStateWords(from)+"->"+CarryStateWords(step.to))
		from = step.to
		for _, to := range step.refuse {
			refused(to, i+1, from)
		}
	}

	stale, err := db.SetCarriedTree(ctx, CarryWrite{Member: ada.ID, Run: run.ID, To: CarriedCarried, Source: CarrySourcePerson,
		Device: "dev-2", Version: 3, At: time.Unix(1_800_000_000, 0)})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("stale version: %v, want ErrConflict", err)
	}
	if stale == nil || stale.State != CarriedTakenOver || stale.Version != len(steps) {
		t.Fatalf("stale version returned %+v, want the current row", stale)
	}

	entries, err := db.ListAudit(ctx, AuditQuery{Member: ada.ID, Method: AuditCarrySet, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(steps) {
		t.Fatalf("%d audit entries, want one per change (%d)", len(entries), len(steps))
	}
	for i, e := range entries {
		want := origins[len(origins)-1-i]
		if e.Origin != want || e.Client != "dev-1" || e.Target != string(run.ID) || e.WorkspaceID != string(ws.ID) || !e.Security {
			t.Fatalf("audit entry %d = %+v, want origin %q from dev-1", i, e, want)
		}
	}
}

func TestMarkErrorUndoesTheLaunch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada := mustCreateMember(t, db)
	broken := errors.New("grant unreadable")
	var calls int
	db.SetCarryLaunch(launchRule(true, broken, &calls))
	r := &domain.Run{WorkspaceID: ws.ID, MemberID: ada.ID, Task: "undone", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning, InPerson: true}
	if err := db.CreateRun(ctx, r); !errors.Is(err, broken) {
		t.Fatalf("CreateRun = %v, want the launch rule's error", err)
	}
	var runs int
	if err := db.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs WHERE task = 'undone'`).Scan(&runs); err != nil {
		t.Fatal(err)
	}
	if runs != 0 || carriedRows(t, db) != 0 {
		t.Fatalf("after a failed mark: %d sessions, %d carried rows", runs, carriedRows(t, db))
	}
}

func TestMarkedImplementsCarryMarks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada, bob := mustCreateMember(t, db), mustCreateTeammate(t, db)
	run := func(state string) domain.RunID {
		r := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
		if state != "" {
			mustSetCarried(t, db, ada.ID, r.ID, CarriedCarried, 0)
			if state != CarriedCarried {
				mustSetCarried(t, db, ada.ID, r.ID, state, 1)
			}
		}
		return r.ID
	}
	lifted := run(CarriedCarried)
	if err := db.LiftCarry(ctx, CarryLift{MemberID: ada.ID, RootRunID: lifted, LiftedAt: time.Unix(1_800_000_000, 0),
		LiftedBy: ada.ID, LiftedDevice: "dev-1"}); err != nil {
		t.Fatal(err)
	}
	received := run(CarriedCarried)
	for _, to := range []domain.MemberID{bob.ID, ada.ID} {
		if err := db.TransferRun(ctx, received, to); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name string
		run  domain.RunID
		want bool
	}{
		{"no row", run(""), false},
		{"carried", run(CarriedCarried), true},
		{"ask first", run(CarriedAskFirst), true},
		{"taken over", run(CarriedTakenOver), false},
		{"lifted", lifted, true},
		{"received back by its launcher", received, false},
		{"no such session", "run-missing", false},
	} {
		mustMarked(t, db, c.run, c.want, c.name)
	}
}

func TestAdoptCarriesOnlyLiveOwnRootsAllOrNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada, bob := mustCreateMember(t, db), mustCreateTeammate(t, db)
	live1 := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	live2 := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunQueued)
	finished := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunCompleted)
	bobs := mustCreateRun(t, db, ws.ID, bob.ID, domain.RunRunning)
	sub := childOf(t, db, live1, ada.ID, "sub")
	carried := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	mustSetCarried(t, db, ada.ID, carried.ID, CarriedCarried, 0)
	at := time.Unix(1_800_000_000, 0)

	if n, err := db.UncarriedLiveRoots(ctx, ada.ID); err != nil || n != 2 {
		t.Fatalf("uncarried live roots = %d, %v; want 2", n, err)
	}
	for _, bad := range []domain.RunID{finished.ID, bobs.ID, sub.ID, carried.ID, "run-missing"} {
		_, err := db.AdoptCarriedTrees(ctx, ada.ID, []domain.RunID{live1.ID, bad, live2.ID}, "dev-1", at)
		var named *CarryAdoptError
		if !errors.As(err, &named) || named.Run != bad {
			t.Fatalf("adopt with %s: %v, want it named", bad, err)
		}
		if n := carriedRows(t, db); n != 1 {
			t.Fatalf("adopt with %s wrote %d rows", bad, n-1)
		}
	}
	rows, err := db.AdoptCarriedTrees(ctx, ada.ID, []domain.RunID{live1.ID, live2.ID}, "dev-1", at)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("adopted %d trees, want 2", len(rows))
	}
	for i, id := range []domain.RunID{live1.ID, live2.ID} {
		if r := rows[i]; r.RootRunID != id || r.State != CarriedCarried || r.Source != CarrySourceAdopt || r.SetDevice != "dev-1" || r.Version != 1 {
			t.Fatalf("adopted row %d = %+v", i, r)
		}
	}
	mustMarked(t, db, sub.ID, true, "subsession of an adopted root")
	if n, err := db.UncarriedLiveRoots(ctx, ada.ID); err != nil || n != 0 {
		t.Fatalf("uncarried live roots after adopt = %d, %v; want 0", n, err)
	}
}

func TestAdoptRefusesOnlyASessionStartedToContinueABranch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	ws, extraWS := mustCreateWorkspace(t, db), mustCreateWorkspace(t, db)
	ada := mustCreateMember(t, db)
	at := time.Unix(1_800_000_000, 0)
	create := func(r domain.Run) domain.RunID {
		t.Helper()
		r.WorkspaceID, r.MemberID, r.Task, r.Harness, r.Mode, r.Status = ws.ID, ada.ID, "t", "claude", domain.LaunchTUI, domain.RunRunning
		if err := db.CreateRun(ctx, &r); err != nil {
			t.Fatal(err)
		}
		return r.ID
	}
	continued := create(domain.Run{Branch: "backup/a", WorkingBranch: "release/2.4"})
	prStart := create(domain.Run{Branch: "backup/b", WorkingBranch: "feature/billing", BaseCheckedAt: at,
		StartPR: &domain.BranchPR{Repository: "acme/app", Number: 42, HeadBranch: "feature/billing", BaseBranch: "main"}})
	ownBranch, detached := create(domain.Run{Branch: "cloudfield/c"}), create(domain.Run{Branch: "cloudfield/d"})
	extra := create(domain.Run{Branch: "cloudfield/e", Extras: []domain.RunRepo{{WorkspaceID: extraWS.ID, Name: "lib", Path: "/repos/lib", Branch: "cloudfield/e"}}})
	for _, switched := range []struct {
		run    domain.RunID
		repo   domain.WorkspaceID
		branch string
	}{{ownBranch, "", "agent/idea"}, {detached, "", "HEAD"}, {extra, extraWS.ID, "agent/lib-idea"}} {
		if err := db.RecordWorkingBranch(ctx, switched.run, switched.repo, switched.branch); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := db.UncarriedLiveRoots(ctx, ada.ID); err != nil || n != 3 {
		t.Fatalf("uncarried live roots = %d, %v; want 3, the sessions on their own branches", n, err)
	}
	for run, branch := range map[domain.RunID]string{continued: "release/2.4", prStart: "feature/billing"} {
		_, err := db.AdoptCarriedTrees(ctx, ada.ID, []domain.RunID{ownBranch, run}, "dev-1", at)
		var continues *CarryContinuesError
		if !errors.As(err, &continues) || continues.Run != run || continues.Branch != branch ||
			!strings.Contains(err.Error(), "this session continues "+branch) {
			t.Fatalf("adopt %s = %v, want it refused, naming %s", run, err, branch)
		}
		if n := carriedRows(t, db); n != 0 {
			t.Fatalf("a refused adopt wrote %d rows", n)
		}
	}
	if rows, err := db.AdoptCarriedTrees(ctx, ada.ID, []domain.RunID{ownBranch, detached, extra}, "dev-1", at); err != nil || len(rows) != 3 {
		t.Fatalf("adopt the sessions whose agents switched branches = %d rows, %v; want 3", len(rows), err)
	}
}

// TestUpgradeRefusesToCarryASessionStartedToContinueABranch: a session
// started before the upgrade to continue a branch or from a pull request
// is refused as one started after it is; a session whose agent switched to
// a branch of its own is carried.
func TestUpgradeRefusesToCarryASessionStartedToContinueABranch(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	before := slices.IndexFunc(migrations, func(m string) bool { return strings.Contains(m, "ADD COLUMN continued_branch") })
	raw := openLegacy(t, path, before)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, public_key, color, role, created_at) VALUES ('ada', 'Ada', ?, '#e6194b', 'admin', 1);
		INSERT INTO workspaces (id, name, environment, base_branch, steer_others, origin, created_at) VALUES ('w1', 'app', '{}', 'main', '', '', 1);
		INSERT INTO runs (id, workspace_id, member_id, account_member_id, task, harness, mode, status, reason, branch, branch_source,
		                  working_branch, start_pr, worktree, protected, created_at)
			VALUES ('continued', 'w1', 'ada', 'ada', 't', 'claude', 'tui', 'running', '', 'backup/a', 'launch', 'release/2.4', '', '', 0, 1),
			       ('pr', 'w1', 'ada', 'ada', 't', 'claude', 'tui', 'running', '', 'backup/b', 'launch', 'feature/billing',
			        '{"number":42,"repository":"acme/app","head_branch":"feature/billing","base_branch":"main"}', '', 0, 1),
			       ('switched', 'w1', 'ada', 'ada', 't', 'claude', 'tui', 'running', '', 'cloudfield/c', 'agent', 'agent/idea', '', '', 0, 1);
	`, testKey(t, "ada")); err != nil {
		_ = raw.Close()
		t.Fatalf("seed: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	ctx, at := context.Background(), time.Unix(1_800_000_000, 0)
	for run, branch := range map[domain.RunID]string{"continued": "release/2.4", "pr": "feature/billing"} {
		_, err = db.AdoptCarriedTrees(ctx, "ada", []domain.RunID{run}, "dev-1", at)
		var continues *CarryContinuesError
		if !errors.As(err, &continues) || continues.Run != run || continues.Branch != branch {
			t.Fatalf("adopt %s after the upgrade = %v, want it refused, naming %s", run, err, branch)
		}
	}
	if rows, err := db.AdoptCarriedTrees(ctx, "ada", []domain.RunID{"switched"}, "dev-1", at); err != nil || len(rows) != 1 {
		t.Fatalf("adopt the session whose agent switched branches = %v, %v; want it carried", rows, err)
	}
}

func mustWroteCarried(t *testing.T, db *DB, run domain.RunID, want domain.MemberID, what string) {
	t.Helper()
	got, err := db.WroteCarried(context.Background(), run)
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	if got != want {
		t.Fatalf("%s: wrote carried for %q, want %q", what, got, want)
	}
}

// searchFinds reports whether member's search for word finds run.
func searchFinds(t *testing.T, db *DB, ws domain.WorkspaceID, member domain.MemberID, word string, run domain.RunID) bool {
	t.Helper()
	runs, err := db.SearchRuns(context.Background(), RunFilter{Workspace: ws, Searcher: member}, []string{word}, 50)
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(runs, func(r *domain.Run) bool { return r.ID == run })
}

func TestWhatACarriedSessionWroteStaysItsTreesAfterItsMarkChanges(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada, bob := mustCreateMember(t, db), mustCreateTeammate(t, db)

	before := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	if err := db.SetRunTitle(ctx, before.ID, "wombat title before the mark"); err != nil {
		t.Fatal(err)
	}
	root := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	mustSetCarried(t, db, ada.ID, before.ID, CarriedCarried, 0)
	mustSetCarried(t, db, ada.ID, root.ID, CarriedCarried, 0)
	if err := db.SetRunTitle(ctx, root.ID, "narwhal title while carried"); err != nil {
		t.Fatal(err)
	}
	child := childOf(t, db, root, ada.ID, "pangolin task the carried root gave")
	mustSetCarried(t, db, ada.ID, before.ID, CarriedTakenOver, 1)
	mustSetCarried(t, db, ada.ID, root.ID, CarriedTakenOver, 1)
	mustMarked(t, db, root.ID, false, "a root taken over")
	mustWroteCarried(t, db, root.ID, ada.ID, "a root that wrote while carried, taken over")
	mustWroteCarried(t, db, before.ID, ada.ID, "a root whose title was set before it was carried, taken over")
	if err := db.TransferRun(ctx, child.ID, bob.ID); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		what, word string
		run        domain.RunID
		bobFinds   bool
	}{
		{"the title a carried session set", "narwhal", root.ID, false},
		{"the task a carried session gave its detached subsession", "pangolin", child.ID, false},
		{"a title written before the tree was carried", "wombat", before.ID, false},
	} {
		if got := searchFinds(t, db, ws.ID, bob.ID, c.word, c.run); got != c.bobFinds {
			t.Errorf("another member's search finds %s = %v, want %v", c.what, got, c.bobFinds)
		}
		if !searchFinds(t, db, ws.ID, ada.ID, c.word, c.run) {
			t.Errorf("the tree's owner's search does not find %s", c.what)
		}
	}

	// Handed off, the root's text stays with the owner it was written for.
	if err := db.TransferRun(ctx, root.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	mustWroteCarried(t, db, root.ID, ada.ID, "a root that wrote while carried, handed off")
	if searchFinds(t, db, ws.ID, bob.ID, "narwhal", root.ID) || !searchFinds(t, db, ws.ID, ada.ID, "narwhal", root.ID) {
		t.Error("after a handoff, want only the search of the owner the title was written for to find it")
	}
}

// TestMarkedReadsEveryRunOfACarriedTree holds that the in-memory scope
// never answers "not carried" for a run of a carried tree: a subsession
// reserved before or after its root was carried, a subsession of a
// subsession, and the same runs after the database is opened again.
func TestMarkedReadsEveryRunOfACarriedTree(t *testing.T) {
	t.Parallel()
	path := templateDBPath(t)
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ws := mustCreateWorkspace(t, db)
	ada := mustCreateMember(t, db)
	root := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	before := childOf(t, db, root, ada.ID, "before")
	mustMarked(t, db, before.ID, false, "a subsession before its root is carried")
	mustSetCarried(t, db, ada.ID, root.ID, CarriedCarried, 0)
	after := childOf(t, db, root, ada.ID, "after")
	grand, _, err := db.ReserveChild(context.Background(), &domain.ChildReservation{ParentRunID: after.ID, RootRunID: root.ID, TreeKey: string(root.ID),
		WorkspaceID: ws.ID, OwnerID: ada.ID, AccountID: ada.ID, Harness: "claude", Mode: domain.LaunchTUI, Purpose: "grand", Task: "grand",
		IdempotencyKey: "grand", RequestHash: "grand"})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.CreateRunWithID(context.Background(), &domain.Run{ID: grand.RunID, WorkspaceID: ws.ID, MemberID: ada.ID, Harness: "claude",
		Mode: domain.LaunchTUI, Status: domain.RunRunning, Task: "grand"}); err != nil {
		t.Fatal(err)
	}
	runs := map[string]domain.RunID{"root": root.ID, "subsession reserved before": before.ID, "subsession reserved after": after.ID, "its subsession": grand.RunID}
	for what, id := range runs {
		mustMarked(t, db, id, true, what)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if db, err = Open(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for what, id := range runs {
		mustMarked(t, db, id, true, what+", opened again")
	}
}

// TestALiftAndItsUndoEachAdvanceTheMarkVersion: the mark's version is the
// one revision of the tree that every mark change, lift and undo advances,
// so a press on a line read before any of them is refused.
func TestALiftAndItsUndoEachAdvanceTheMarkVersion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	v := mustSetCarried(t, db, ada.ID, run.ID, CarriedCarried, 0).Version
	at := time.Unix(1_800_000_000, 0)
	version := func(want int, what string) {
		t.Helper()
		row, err := db.CarriedTreeOf(ctx, ada.ID, run.ID)
		if err != nil || row.Version != want {
			t.Fatalf("%s: mark = %+v, %v; want version %d", what, row, err, want)
		}
	}
	lift := func(seen int) error {
		return db.LiftCarry(ctx, CarryLift{MemberID: ada.ID, RootRunID: run.ID, LiftedAt: at, LiftedBy: ada.ID, LiftedDevice: "dev-1", Seen: &seen})
	}

	if err := lift(v); err != nil {
		t.Fatal(err)
	}
	version(v+1, "after a lift")
	if err := db.UndoCarryLift(ctx, ada.ID, run.ID, ada.ID, "dev-2", at.Add(time.Second), &v); !errors.Is(err, ErrCarryChanged) {
		t.Fatalf("an undo pressed on the line before the lift: %v", err)
	}
	seen := v + 1
	if err := db.UndoCarryLift(ctx, ada.ID, run.ID, ada.ID, "dev-2", at.Add(time.Second), &seen); err != nil {
		t.Fatal(err)
	}
	version(v+2, "after an undo")
	if err := lift(v); !errors.Is(err, ErrCarryChanged) {
		t.Fatalf("a lift pressed on the line before the lift and its undo: %v", err)
	}
	if _, lifted, err := db.CarryLifted(ctx, ada.ID, run.ID); err != nil || lifted {
		t.Fatalf("a refused lift holds: %v, %v", lifted, err)
	}
	if _, err := db.SetCarriedTree(ctx, CarryWrite{Member: ada.ID, Run: run.ID, To: CarriedAskFirst, Source: CarrySourcePerson,
		Device: "dev-1", Version: v + 1, At: at}); !errors.Is(err, ErrConflict) {
		t.Fatalf("a mark change pressed on the line before the undo: %v", err)
	}
	version(v+2, "after refused presses")
}

// TestCarriedSinceIsWhenTheCarriedTreesMigrationRan: CarriedSince is the
// time the migration that creates carried_trees was applied, and a reopen
// keeps it.
func TestCarriedSinceIsWhenTheCarriedTreesMigrationRan(t *testing.T) {
	t.Parallel()
	path := templateDBPath(t)
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	var creates string
	if err = db.db.QueryRow(`SELECT sql FROM sqlite_master WHERE name = 'carried_trees'`).Scan(&creates); err != nil || !strings.Contains(migrations[carriedTreesVersion-1], creates) {
		t.Fatalf("migration %d does not create carried_trees (%v)", carriedTreesVersion, err)
	}
	const at = 1_700_000_000
	if _, err = db.db.Exec(`UPDATE schema_migrations SET applied_at = ? WHERE version = ?`, at, carriedTreesVersion); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if db, err = Open(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if got := db.CarriedSince(); !got.Equal(time.Unix(at, 0)) || !db.WithSpares().CarriedSince().Equal(got) {
		t.Fatalf("CarriedSince after a reopen = %s, want %s", got, time.Unix(at, 0))
	}
}
