package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// v157 adds runs.agent_cost: the cost of a session of an existing database
// is not known, a session created afterwards starts at zero, and a recorded
// cost is read back as known.
func TestRunAgentCostMigrationFromV156(t *testing.T) {
	t.Parallel()
	const previous = 156
	path := filepath.Join(t.TempDir(), "aether.db")
	raw := openLegacy(t, path, previous)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, public_key, color, role, created_at)
			VALUES ('m1', 'Ada', ?, '#e6194b', 'admin', 1);
		INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin)
			VALUES ('w1', 'proj', 1, '{}', 'main', '', '');
		INSERT INTO runs (id, workspace_id, member_id, account_member_id, task, harness, mode, status, branch, worktree, created_at)
			VALUES ('r-old', 'w1', 'm1', 'm1', 'a', 'claude', 'acp', 'running', 'b-old', 'w', 1);`, testKey(t, "")); err != nil {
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
	if cost, known, err := db.RunAgentCost(ctx, "r-old"); err != nil || known || cost != 0 {
		t.Fatalf("a session from before the column: cost %v, known %v, %v; want not known", cost, known, err)
	}
	created := &domain.Run{WorkspaceID: "w1", MemberID: "m1", Task: "b", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunQueued, Branch: "b-new"}
	if err := db.CreateRun(ctx, created); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if cost, known, err := db.RunAgentCost(ctx, created.ID); err != nil || !known || cost != 0 {
		t.Fatalf("a new session: cost %v, known %v, %v; want a known zero", cost, known, err)
	}
	if err := db.SetRunAgentCost(ctx, "r-old", 40.3); err != nil {
		t.Fatalf("SetRunAgentCost: %v", err)
	}
	if cost, known, err := db.RunAgentCost(ctx, "r-old"); err != nil || !known || cost != 40.3 {
		t.Fatalf("a recorded cost: %v, known %v, %v; want a known 40.3", cost, known, err)
	}
	if err := db.SetRunAgentCost(ctx, "missing", 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetRunAgentCost of a missing session: %v, want ErrNotFound", err)
	}
	if _, _, err := db.RunAgentCost(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RunAgentCost of a missing session: %v, want ErrNotFound", err)
	}
}
