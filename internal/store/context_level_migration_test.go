package store

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// v183 adds session tree marks. Who took part in a tree before then is not
// all on record, so every tree from before the upgrade counts as team,
// its children included; a tree started after it, or a spare claimed
// after it, can be own.
func TestTreeFromBeforeMarksCountsAsTeam(t *testing.T) {
	t.Parallel()
	const previous = 180
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, previous)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, public_key, color, role, created_at)
			VALUES ('m1', 'Ada', ?, '#e6194b', 'admin', 1);
		INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin)
			VALUES ('w1', 'proj', 1, '{}', 'main', '', '');
		INSERT INTO runs (id, workspace_id, member_id, task, harness, mode, status, branch, worktree, created_at)
			VALUES ('r1', 'w1', 'm1', 'a', 'claude', 'acp', 'running', 'b', 'w', 1),
			       ('c1', 'w1', 'm1', 'a', 'claude', 'acp', 'running', 'b2', 'w2', 2);
		INSERT INTO runs (id, workspace_id, member_id, task, harness, mode, status, branch, worktree, created_at, spare)
			VALUES ('s1', 'w1', 'm1', '', 'claude', 'acp', 'running', 'b3', 'w3', 3, 1);
		INSERT INTO run_children (run_id, parent_run_id, root_run_id, tree_key, workspace_id, owner_member_id, account_member_id,
			harness, mode, purpose, task, base_commit, idempotency_key, request_hash, state, created_at)
			VALUES ('c1', 'r1', 'r1', 'r1', 'w1', 'm1', 'm1', 'claude', 'acp', 'p', 't', '', 'k', 'h', 'started', 2);`, testKey(t, "")); err != nil {
		t.Fatalf("seed rows: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw: %v", err)
	}
	for i := range 2 {
		db, err := Open(path)
		if err != nil {
			t.Fatalf("Open (migration from v%d): %v", previous, err)
		}
		r := &contextlevel.Resolver{Trees: db}
		ctx := context.Background()
		for _, rn := range []*domain.Run{{ID: "r1"}, {ID: "c1", RootRunID: "r1"}} {
			if got, lerr := r.Runs(ctx, "m1", []*domain.Run{rn}); lerr != nil || got.Level != contextlevel.Team {
				t.Fatalf("%s after the upgrade = %+v, %v; want team", rn.ID, got, lerr)
			}
		}
		fresh := mustCreateRun(t, db, "w1", "m1", domain.RunRunning)
		if got, lerr := r.Runs(ctx, "m1", []*domain.Run{fresh}); lerr != nil || got.Level != contextlevel.Own {
			t.Fatalf("a tree started after the upgrade = %+v, %v; want own", got, lerr)
		}
		if i == 0 {
			if cerr := db.ClaimSpareRun(ctx, &domain.Run{ID: "s1", Mode: domain.LaunchTUI, Status: domain.RunQueued, Task: "fix it"}); cerr != nil {
				t.Fatal(cerr)
			}
		}
		if got, lerr := r.Runs(ctx, "m1", []*domain.Run{{ID: "s1"}}); lerr != nil || got.Level != contextlevel.Own {
			t.Fatalf("a spare from before the upgrade, claimed after it = %+v, %v; want own", got, lerr)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
