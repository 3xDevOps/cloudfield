package store

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// The migration that adds run_publish_refusals keeps an existing database's
// sessions, the table takes a refusal and its later outcome, refuses values
// outside its checks and a session that does not exist, and a session's
// rows go with it.
func TestPublishRefusalsMigration(t *testing.T) {
	t.Parallel()
	const previous = 143
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, previous)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, public_key, color, role, created_at)
			VALUES ('m1', 'Ada', ?, '#e6194b', 'admin', 1);
		INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin)
			VALUES ('w1', 'proj', 1, '{}', 'main', '', '');
		INSERT INTO runs (id, workspace_id, member_id, task, harness, mode, status, branch, worktree, created_at)
			VALUES ('r1', 'w1', 'm1', 'a', 'claude', 'acp', 'abandoned', 'b', 'w', 1);`, testKey(t, "")); err != nil {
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
	ctx := t.Context()
	refusal := domain.PublishRefusal{
		Run: "r1", Key: "r1-r1", Workspace: "w2", Branch: "cloudfield/run-a-r1", Tip: "", Head: "h1",
		Size: 600 << 20, Whole: true, Bound: 512 << 20, Outcome: domain.PublishRefused, UpdatedAt: time.Unix(0, 5).UTC(),
	}
	if err = db.SetPublishRefusal(ctx, refusal); err != nil {
		t.Fatalf("SetPublishRefusal: %v", err)
	}
	refusal.Outcome, refusal.UpdatedAt = domain.PublishBranchDeleted, time.Unix(0, 6).UTC()
	if err = db.SetPublishRefusal(ctx, refusal); err != nil {
		t.Fatalf("SetPublishRefusal of a later outcome: %v", err)
	}
	for _, run := range []domain.RunID{"r1", ""} {
		got, listErr := db.ListPublishRefusals(ctx, run)
		if listErr != nil || len(got) != 1 || got[0] != refusal {
			t.Fatalf("ListPublishRefusals(%q) = %+v, %v; want only %+v", run, got, listErr, refusal)
		}
	}
	for _, bad := range []string{
		`UPDATE run_publish_refusals SET size = -1`,
		`UPDATE run_publish_refusals SET whole = 2`,
		`UPDATE run_publish_refusals SET bound = 0`,
		`UPDATE run_publish_refusals SET outcome = 'published'`,
		`INSERT INTO run_publish_refusals (run_id, repo_key, workspace_id, branch, refused_tip, head, size, whole, bound, outcome, updated_at)
			VALUES ('no-such-run', 'no-such-run', 'w1', 'b', '', 'h', 1, 1, 1, 'refused', 1)`,
	} {
		if _, err = db.db.Exec(bad); err == nil {
			t.Errorf("the table took %s", bad)
		}
	}
	if err = db.DeleteRun(ctx, "r1"); err != nil {
		t.Fatal(err)
	}
	if got, err := db.ListPublishRefusals(ctx, ""); err != nil || len(got) != 0 {
		t.Fatalf("rows of a deleted session = %+v, %v", got, err)
	}
}

// The migration that adds failed commits and publishes to
// run_publish_refusals keeps the rows it finds as they were, takes a
// failure's row without a bound and with git's error, and still refuses a
// refusal without a bound and an error over the limit.
func TestPublishFailuresMigration(t *testing.T) {
	t.Parallel()
	const previous = 150
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, previous)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, public_key, color, role, created_at)
			VALUES ('m1', 'Ada', ?, '#e6194b', 'admin', 1);
		INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin)
			VALUES ('w1', 'proj', 1, '{}', 'main', '', '');
		INSERT INTO runs (id, workspace_id, member_id, task, harness, mode, status, branch, worktree, created_at)
			VALUES ('r1', 'w1', 'm1', 'a', 'claude', 'acp', 'abandoned', 'b', 'w', 1);
		INSERT INTO run_publish_refusals (run_id, repo_key, workspace_id, branch, refused_tip, head, size, whole, bound, outcome, updated_at)
			VALUES ('r1', 'r1', 'w1', 'b', 't1', 'h1', 700, 1, 600, 'refused', 5),
			       ('r1', 'r1-x', 'w1', 'bx', '', 'h2', 0, 0, 600, 'branch-moved', 6);`, testKey(t, "")); err != nil {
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
	ctx := t.Context()
	kept := []domain.PublishRefusal{
		{Run: "r1", Key: "r1", Workspace: "w1", Branch: "b", Tip: "t1", Head: "h1", Size: 700, Whole: true, Bound: 600, Outcome: domain.PublishRefused, UpdatedAt: time.Unix(0, 5).UTC()},
		{Run: "r1", Key: "r1-x", Workspace: "w1", Branch: "bx", Head: "h2", Bound: 600, Outcome: domain.PublishBranchMoved, UpdatedAt: time.Unix(0, 6).UTC()},
	}
	if got, listErr := db.ListPublishRefusals(ctx, "r1"); listErr != nil || len(got) != 2 || got[0] != kept[0] || got[1] != kept[1] {
		t.Fatalf("rows after the migration = %+v, %v; want %+v", got, listErr, kept)
	}
	failed := domain.PublishRefusal{
		Run: "r1", Key: "r1", Workspace: "w1", Branch: "b", Head: "h3", Outcome: domain.PublishFailed,
		Failure: strings.Repeat("e", domain.PublishErrorLimit), UpdatedAt: time.Unix(0, 7).UTC(),
	}
	if err = db.SetPublishRefusal(ctx, failed); err != nil {
		t.Fatalf("SetPublishRefusal of a failed publish: %v", err)
	}
	if got, listErr := db.ListPublishRefusals(ctx, "r1"); listErr != nil || len(got) != 2 || got[0] != failed {
		t.Fatalf("rows = %+v, %v; want the failed publish first", got, listErr)
	}
	if _, err = db.db.Exec(`UPDATE run_publish_refusals SET outcome = 'checkout-kept' WHERE repo_key = 'r1'`); err != nil {
		t.Errorf("the table refused a kept checkout without a bound: %v", err)
	}
	for _, bad := range []string{
		`UPDATE run_publish_refusals SET bound = 0 WHERE repo_key = 'r1-x'`,
		`UPDATE run_publish_refusals SET outcome = 'refused' WHERE repo_key = 'r1'`,
		`UPDATE run_publish_refusals SET error = error || 'e' WHERE repo_key = 'r1'`,
		`UPDATE run_publish_refusals SET outcome = 'published'`,
	} {
		if _, err = db.db.Exec(bad); err == nil {
			t.Errorf("the table took %s", bad)
		}
	}
	if err = db.DeleteRun(ctx, "r1"); err != nil {
		t.Fatal(err)
	}
	if got, err := db.ListPublishRefusals(ctx, ""); err != nil || len(got) != 0 {
		t.Fatalf("rows of a deleted session = %+v, %v", got, err)
	}
}
