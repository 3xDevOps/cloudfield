package store

import (
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// v163: no ended session reads as keeping its sandbox any more. The retained
// suffix goes and the three reasons for a kept sandbox that went read closed,
// each with any cleanup note after it. "killed", a cleanup note on its own
// and an open session are left as they are.
func TestClosedReasonMigrationFromV162(t *testing.T) {
	t.Parallel()
	const (
		previous = 162
		missing  = "evidence unavailable: session checkout missing"
		gone     = "work could not be captured: the session VM stopped before its final commit and is gone"
	)
	cases := []struct{ id, status, reason, want string }{
		{"r-closed", "merged", "closed; retained container", "closed"},
		{"r-closed-noted", "abandoned", "closed; retained container; " + missing, "closed; " + missing},
		{"r-success", "completed", "agent reported success; retained container", "agent reported success"},
		{"r-failure", "failed", "agent reported failure; retained container", "agent reported failure"},
		{"r-expired", "completed", "retained container expired", "closed"},
		{"r-unavailable", "merged", "retained container unavailable", "closed"},
		{"r-reclaimed-noted", "abandoned", "retained container reclaimed for disk space; " + gone, "closed; " + gone},
		{"r-killed", "abandoned", "killed", "killed"},
		{"r-note", "completed", missing, missing},
		{"r-open", "needs-attention", "closed; retained container", "closed; retained container"},
	}
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, previous)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, public_key, color, role, created_at)
			VALUES ('m1', 'Ada', ?, '#e6194b', 'admin', 1);
		INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin)
			VALUES ('w1', 'proj', 1, '{}', 'main', '', '');`, testKey(t, "")); err != nil {
		t.Fatalf("seed rows: %v", err)
	}
	for _, c := range cases {
		if _, err := raw.Exec(`INSERT INTO runs (id, workspace_id, member_id, account_member_id, task, harness, mode, status, reason, branch, worktree, created_at)
			VALUES (?, 'w1', 'm1', 'm1', 'a', 'claude', 'tui', ?, ?, ?, 'w', 1)`, c.id, c.status, c.reason, c.id); err != nil {
			t.Fatalf("seed %s: %v", c.id, err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw: %v", err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open (migration from v%d): %v", previous, err)
	}
	defer func() { _ = db.Close() }()
	for _, c := range cases {
		r, getErr := db.GetRun(t.Context(), domain.RunID(c.id))
		if getErr != nil {
			t.Fatalf("GetRun %s: %v", c.id, getErr)
		}
		if r.Reason != c.want {
			t.Errorf("%s (%s) %q migrated to %q, want %q", c.id, c.status, c.reason, r.Reason, c.want)
		}
	}
}
