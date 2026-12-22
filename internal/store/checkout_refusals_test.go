package store

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// A refusal keeps when it began and whether its owner was told while its
// error changes; once the diff is current a refusal again begins untold,
// and when a push last told of one stays until the row is deleted with the
// checkout or the session.
func TestACheckoutRefusalKeepsWhenItBeganAndWasTold(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := t.Context()
	run := mustCreateRun(t, db, mustCreateWorkspace(t, db).ID, mustCreateMember(t, db).ID, domain.RunRunning)
	extra := run.ID + "-x"
	began := time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)
	read := func() (CheckoutRefusal, bool) {
		t.Helper()
		r, ok, err := db.CheckoutRefusal(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		return r, ok
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	must(db.SetCheckoutRefused(ctx, run.ID, run.ID, began, "cut short", ""))
	if r, ok := read(); !ok || !r.Since.Equal(began) || r.Told || !r.LastPushed.IsZero() {
		t.Fatalf("a refusal that began = %+v, %v; want it since %s, untold", r, ok, began)
	}
	pushed := began.Add(time.Minute)
	must(db.TellCheckoutRefusal(ctx, run.ID, run.ID, began, pushed))
	must(db.SetCheckoutRefused(ctx, run.ID, run.ID, began.Add(time.Hour), "another file cut short", "the VM's words"))
	if r, ok := read(); !ok || !r.Since.Equal(began) || !r.Told || r.Error != "another file cut short" || r.Reported != "the VM's words" || !r.LastPushed.Equal(pushed) {
		t.Fatalf("a refusal whose error changed = %+v, %v; want the new error since %s, told, pushed at %s", r, ok, began, pushed)
	}

	must(db.EndCheckoutRefusal(ctx, run.ID))
	if r, ok := read(); ok {
		t.Fatalf("a refusal that ended reads as %+v", r)
	}
	again := began.Add(2 * time.Hour)
	must(db.SetCheckoutRefused(ctx, run.ID, run.ID, again, "cut short", ""))
	if r, ok := read(); !ok || !r.Since.Equal(again) || r.Told || !r.LastPushed.Equal(pushed) {
		t.Fatalf("a refusal again = %+v, %v; want it since %s, untold, with the last push at %s", r, ok, again, pushed)
	}
	must(db.TellCheckoutRefusal(ctx, run.ID, run.ID, began, again))
	if r, _ := read(); r.Told {
		t.Fatal("telling a refusal that ended told the one after it")
	}

	later := again.Add(time.Minute)
	must(db.SetCheckoutRefused(ctx, run.ID, extra, later, "pack refused", ""))
	if r, _ := read(); r.Key != extra || !r.Since.Equal(later) {
		t.Fatalf("with two refusals the read is %+v; want the one that began last", r)
	}
	if untold, err := db.UntoldCheckouts(ctx); err != nil || !slices.Equal(untold, []domain.RunID{run.ID}) {
		t.Fatalf("UntoldCheckouts = %v, %v", untold, err)
	}

	must(db.DeleteCheckoutRefusal(ctx, extra))
	must(db.DeleteCheckoutRefusal(ctx, run.ID))
	if r, ok := read(); ok {
		t.Fatalf("a deleted refusal reads as %+v", r)
	}
	must(db.SetCheckoutRefused(ctx, run.ID, run.ID, again, "cut short", ""))
	if r, _ := read(); !r.LastPushed.IsZero() {
		t.Fatalf("a refusal after its row was deleted keeps the last push %s", r.LastPushed)
	}
	must(db.DeleteRun(ctx, run.ID))
	var left int
	must(db.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM run_checkout_refusals`).Scan(&left))
	if left != 0 {
		t.Fatalf("%d refusal rows outlive their session", left)
	}
	if err := db.SetCheckoutRefused(ctx, "run-missing", "run-missing", began, "cut short", ""); err == nil {
		t.Fatal("a refusal of a session that does not exist was recorded")
	}
}

// A kept checkout is told once: recorded again with the same outcome it
// stays told, and kept anew after another outcome it is untold.
func TestAKeptCheckoutIsToldOnceInTheStore(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := t.Context()
	ws := mustCreateWorkspace(t, db)
	run := mustCreateRun(t, db, ws.ID, mustCreateMember(t, db).ID, domain.RunInterrupted)
	keep := func(key domain.RunID, outcome domain.PublishOutcome) {
		t.Helper()
		if err := db.SetPublishRefusal(ctx, domain.PublishRefusal{Run: run.ID, Key: key, Workspace: ws.ID, Branch: "cloudfield/b",
			Outcome: outcome, Failure: "a stash holds work", UpdatedAt: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
	}
	told := func() []bool {
		t.Helper()
		rows, err := db.ListPublishRefusals(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		var out []bool
		for _, r := range rows {
			out = append(out, r.Told)
		}
		return out
	}
	keep(run.ID, domain.PublishCheckoutKept)
	keep(run.ID+"-x", domain.PublishCheckoutKept)
	if err := db.TellKeptCheckouts(ctx, run.ID, []domain.RunID{run.ID}, time.Now()); err != nil {
		t.Fatal(err)
	}
	keep(run.ID, domain.PublishCheckoutKept)
	if got := told(); !slices.Equal(got, []bool{true, false}) {
		t.Fatalf("told = %v; want the told one kept told and the other untold", got)
	}
	if untold, err := db.UntoldCheckouts(ctx); err != nil || !slices.Equal(untold, []domain.RunID{run.ID}) {
		t.Fatalf("UntoldCheckouts = %v, %v", untold, err)
	}
	keep(run.ID, domain.PublishFailed)
	keep(run.ID, domain.PublishCheckoutKept)
	if got := told(); !slices.Equal(got, []bool{false, false}) {
		t.Fatalf("told after another outcome = %v; want both untold", got)
	}
}

// A checkout kept before the told state existed is told already, so only a
// checkout kept after the upgrade is pushed.
func TestCheckoutsKeptBeforeTheUpgradeAreToldAlready(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "aether.db")
	raw := openLegacy(t, path, 175)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, public_key, color, role, created_at)
			VALUES ('m1', 'Ada', ?, '#e6194b', 'admin', 1);
		INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin)
			VALUES ('w1', 'proj', 1, '{}', 'main', '', '');
		INSERT INTO runs (id, workspace_id, member_id, task, harness, mode, status, branch, worktree, created_at)
			VALUES ('r1', 'w1', 'm1', 'a', 'claude', 'acp', 'interrupted', 'b', 'w', 1);
		INSERT INTO run_publish_refusals (run_id, repo_key, workspace_id, branch, refused_tip, head, size, whole, bound, outcome, updated_at)
			VALUES ('r1', 'r1', 'w1', 'b', '', 'h', 0, 0, 0, 'checkout-kept', 1);`, testKey(t, "")); err != nil {
		t.Fatalf("seed rows: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open (migration from v175): %v", err)
	}
	defer func() { _ = db.Close() }()
	if untold, err := db.UntoldCheckouts(t.Context()); err != nil || len(untold) != 0 {
		t.Fatalf("UntoldCheckouts after the migration = %v, %v; want none", untold, err)
	}
	if rows, err := db.ListPublishRefusals(t.Context(), "r1"); err != nil || len(rows) != 1 || !rows[0].Told {
		t.Fatalf("the kept checkout after the migration = %+v, %v; want it told", rows, err)
	}
}

// The upgrade that has a parent settle its subsessions' kept checkouts has
// each open parent told of those it finds, and their owner untold, so that
// the person hears of them once the parent ends. An ended parent's stay
// told to the owner, and no parent is told of them.
func TestTheUpgradeLeavesKeptCheckoutsToTheirOpenParents(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "aether.db")
	raw := openLegacy(t, path, 210)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, public_key, color, role, created_at)
			VALUES ('m1', 'Ada', ?, '#e6194b', 'admin', 1);
		INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin)
			VALUES ('w1', 'proj', 1, '{}', 'main', '', '');
		INSERT INTO runs (id, workspace_id, member_id, task, harness, mode, status, branch, worktree, created_at) VALUES
			('open', 'w1', 'm1', 'a', 'claude', 'acp', 'running', 'b', 'w', 1), ('over', 'w1', 'm1', 'a', 'claude', 'acp', 'completed', 'b', 'w', 1),
			('c1', 'w1', 'm1', 'a', 'claude', 'acp', 'completed', 'b', 'w', 1), ('c2', 'w1', 'm1', 'a', 'claude', 'acp', 'completed', 'b', 'w', 1);
		INSERT INTO run_children (run_id, parent_run_id, root_run_id, tree_key, workspace_id, owner_member_id, account_member_id,
			harness, mode, purpose, task, base_commit, base_branch, idempotency_key, request_hash, state, created_at)
			SELECT id, CASE id WHEN 'c1' THEN 'open' ELSE 'over' END, 'open', 'k', 'w1', 'm1', 'm1', 'claude', 'acp', 'p', 't', 'c', 'main', id, id, 'started', 1
			FROM runs WHERE id IN ('c1', 'c2');
		INSERT INTO run_publish_refusals (run_id, repo_key, workspace_id, branch, refused_tip, head, size, whole, bound, outcome, updated_at, told_at)
			SELECT run_id, run_id, 'w1', 'b', '', 'h', 0, 0, 0, 'checkout-kept', 1, 1 FROM run_children;`, testKey(t, "")); err != nil {
		t.Fatalf("seed rows: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open (migration from v210): %v", err)
	}
	defer func() { _ = db.Close() }()
	rows, err := db.KeptUntoldParents(t.Context())
	if err != nil || len(rows) != 1 || rows[0].Run != "c1" || rows[0].Told {
		t.Fatalf("parents to tell after the upgrade = %+v, %v; want c1's alone, its owner untold", rows, err)
	}
	if err = db.TellKeptParent(t.Context(), "c1", []domain.RunID{"c1"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if rows, err = db.KeptUntoldParents(t.Context()); err != nil || len(rows) != 0 {
		t.Fatalf("parents to tell once told = %+v, %v; want none", rows, err)
	}
	if rows, err = db.ListPublishRefusals(t.Context(), "c2"); err != nil || !rows[0].Told {
		t.Fatalf("an ended parent's = %+v, %v; want its owner told still", rows, err)
	}
}
