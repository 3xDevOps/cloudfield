package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// v162 adds runs.branch_source: a session from before it keeps its
// branch's name, a spare and a new session may still be named, and a
// subsession started from one ends that.
func TestBranchSourceMigrationFromV161(t *testing.T) {
	t.Parallel()
	const previous = 161
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, previous)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, public_key, color, role, created_at)
			VALUES ('m1', 'Ada', ?, '#e6194b', 'admin', 1);
		INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin)
			VALUES ('w1', 'proj', 1, '{}', 'main', '', '');
		INSERT INTO runs (id, workspace_id, member_id, account_member_id, task, harness, mode, status, branch, worktree, created_at, spare)
			VALUES ('r-open', 'w1', 'm1', 'm1', 'a', 'claude', 'tui', 'running', 'cloudfield/run-a-open', 'w', 1, 0),
			       ('r-spare', 'w1', 'm1', 'm1', '', 'claude', 'acp', 'running', 'cloudfield/run-spare', 'w', 1, 1);`, testKey(t, "")); err != nil {
		t.Fatalf("seed rows: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw: %v", err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open (migration from v%d): %v", previous, err)
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	if why, finalErr := db.BranchFinal(ctx, "r-open"); finalErr != nil || why == "" {
		t.Fatalf("BranchFinal of a session from before the migration = %q, %v; want its name final", why, finalErr)
	}
	var source string
	if err = db.db.QueryRowContext(ctx, `SELECT branch_source FROM runs WHERE id = 'r-spare'`).Scan(&source); err != nil || source != "" {
		t.Fatalf("spare's branch source = %q, %v; want none", source, err)
	}
	if err = db.SetRunBranch(ctx, "r-spare", "cloudfield/x", "someone"); err == nil {
		t.Fatal("SetRunBranch stored a source the column does not take")
	}

	parent := mustCreateRun(t, db, "w1", "m1", domain.RunRunning)
	if why, finalErr := db.BranchFinal(ctx, parent.ID); finalErr != nil || why != "" {
		t.Fatalf("BranchFinal of a new session = %q, %v; want none", why, finalErr)
	}
	if _, _, err = db.ReserveChild(ctx, &domain.ChildReservation{ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID),
		WorkspaceID: "w1", OwnerID: "m1", AccountID: "m1", Harness: "claude", Mode: domain.LaunchTUI, Purpose: "c", Task: "c",
		IdempotencyKey: "c", RequestHash: "c"}); err != nil {
		t.Fatal(err)
	}
	if why, finalErr := db.BranchFinal(ctx, parent.ID); finalErr != nil || why != "a subsession was started from it" {
		t.Fatalf("BranchFinal after a subsession = %q, %v", why, finalErr)
	}
}

func TestBranchFinalWithPullRequestInExtraRepository(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := t.Context()
	run := mustCreateRun(t, db, mustCreateWorkspace(t, db).ID, mustCreateMember(t, db).ID, domain.RunRunning)
	extra := mustCreateWorkspace(t, db)
	if err := db.SetRunBranch(ctx, run.ID, "cloudfield/fix-login", domain.BranchFallback); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordRunPullRequest(ctx, &RunPullRequest{
		RunID: run.ID, RepoWorkspace: extra.ID, Repository: "acme/lib", HeadBranch: "cloudfield/fix-lib",
		Number: 7, URL: "https://github.com/acme/lib/pull/7", State: "open", ObservedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if why, err := db.BranchFinal(ctx, run.ID); err != nil || why != "a pull request was recorded for this session" {
		t.Fatalf("BranchFinal with a pull request in another repository = %q, %v", why, err)
	}
}

// A server that stopped after a rename moved a session's branch brings the
// stored name to it at start; a spare's placeholder is left alone.
func TestSetRunBranchesFollowsTheRepository(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	if _, err := db.db.ExecContext(ctx, `
		INSERT INTO members (id, display_name, public_key, color, role, created_at)
			VALUES ('m1', 'Ada', ?, '#e6194b', 'admin', 1);
		INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin)
			VALUES ('w1', 'proj', 1, '{}', 'main', '', '');
		INSERT INTO runs (id, workspace_id, member_id, account_member_id, task, harness, mode, status, branch, worktree, created_at, spare)
			VALUES ('r-moved', 'w1', 'm1', 'm1', 'a', 'claude', 'tui', 'running', 'cloudfield/a-task', 'w', 1, 0),
			       ('r-same', 'w1', 'm1', 'm1', 'b', 'claude', 'tui', 'running', 'cloudfield/b-task', 'w', 1, 0),
			       ('r-spare', 'w1', 'm1', 'm1', '', 'claude', 'acp', 'running', 'cloudfield/run-spare', 'w', 1, 1);`, testKey(t, "")); err != nil {
		t.Fatalf("seed rows: %v", err)
	}
	changed, err := db.SetRunBranches(ctx, map[domain.RunID]string{
		"r-moved": "cloudfield/fix-login", "r-same": "cloudfield/b-task", "r-spare": "cloudfield/other", "r-gone": "cloudfield/x",
	})
	if err != nil || changed != 1 {
		t.Fatalf("SetRunBranches = %d, %v; want one session changed", changed, err)
	}
	for id, want := range map[string]string{"r-moved": "cloudfield/fix-login", "r-same": "cloudfield/b-task", "r-spare": "cloudfield/run-spare"} {
		var branch string
		if err = db.db.QueryRowContext(ctx, `SELECT branch FROM runs WHERE id = ?`, id).Scan(&branch); err != nil || branch != want {
			t.Fatalf("branch of %s = %q, %v; want %q", id, branch, err, want)
		}
	}
}
