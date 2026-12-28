package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// v157 adds runs.agent_cost and leaves the sessions of an existing database
// to CopyAgentCosts: one gets the cost passed for it, zero included, and one
// with none passed has a cost that is not known. A second copy changes
// nothing. A session created afterwards starts at zero, and a recorded cost
// is read back as known.
func TestRunAgentCostMigrationFromV156(t *testing.T) {
	t.Parallel()
	const previous = 156
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, previous)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, public_key, color, role, created_at)
			VALUES ('m1', 'Ada', ?, '#e6194b', 'admin', 1);
		INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin)
			VALUES ('w1', 'proj', 1, '{}', 'main', '', '');
		INSERT INTO runs (id, workspace_id, member_id, account_member_id, task, harness, mode, status, branch, worktree, created_at)
			VALUES ('r-old', 'w1', 'm1', 'm1', 'a', 'claude', 'acp', 'running', 'b-old', 'w', 1),
				('r-charged', 'w1', 'm1', 'm1', 'a', 'claude', 'acp', 'running', 'b-charged', 'w', 1),
				('r-first-turn', 'w1', 'm1', 'm1', 'a', 'claude', 'acp', 'running', 'b-first-turn', 'w', 1);`, testKey(t, "")); err != nil {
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
	if cost, known, err := db.RunAgentCost(ctx, "r-charged"); err != nil || known || cost != 0 {
		t.Fatalf("a session before the copy: cost %v, known %v, %v; want not known", cost, known, err)
	}
	for _, costs := range []map[domain.RunID]float64{
		{"r-charged": 12.5, "r-first-turn": 0, "missing": 3},
		{"r-old": 9, "r-charged": 1, "r-first-turn": 1},
	} {
		if err := db.CopyAgentCosts(ctx, costs); err != nil {
			t.Fatalf("CopyAgentCosts: %v", err)
		}
		if cost, known, err := db.RunAgentCost(ctx, "r-old"); err != nil || known || cost != 0 {
			t.Fatalf("a session with no cost to copy: cost %v, known %v, %v; want not known", cost, known, err)
		}
		if cost, known, err := db.RunAgentCost(ctx, "r-charged"); err != nil || !known || cost != 12.5 {
			t.Fatalf("a session with a cost to copy: cost %v, known %v, %v; want a known 12.5", cost, known, err)
		}
		if cost, known, err := db.RunAgentCost(ctx, "r-first-turn"); err != nil || !known || cost != 0 {
			t.Fatalf("a session with a zero to copy: cost %v, known %v, %v; want a known zero", cost, known, err)
		}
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
