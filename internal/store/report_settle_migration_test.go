package store

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// The migration settles the reports a session had already moved past: a
// report the session changed status after, open or in the inbox, is
// handled, and its batch starts
// no turn; a report the session has not changed since stays open and wakes.
func TestUpgradeSettlesTheReportsASessionMovedPast(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	seq := slices.IndexFunc(migrations, func(m string) bool { return strings.Contains(m, "ADD COLUMN status_changed_seq") })
	raw := openLegacy(t, path, seq)
	at := func(d time.Duration) int64 { return wakeT0.Add(d).UnixNano() }
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, public_key, color, role, created_at) VALUES ('m1', 'Ada', ?1, '#e6194b', 'collaborator', 1);
		INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin) VALUES ('w1', 'proj', 1, '{}', 'main', '', '');
		INSERT INTO workspace_grants (workspace_id, member_id, granted_by, created_at) VALUES ('w1', 'm1', '', 1);
		INSERT INTO runs (id, workspace_id, member_id, task, harness, mode, status, reason, branch, worktree, account_member_id, created_at, status_seq, status_changed_at)
			VALUES ('done', 'w1', 'm1', 'a', 'claude', 'acp', 'completed', '', 'b1', 'w', 'm1', 1, 3, ?3),
			       ('blocked', 'w1', 'm1', 'a', 'claude', 'acp', 'needs-attention', 'blocked: the tests need a database', 'b2', 'w', 'm1', 1, 2, ?4);
		INSERT INTO wake_batches (id, member_id, state, blocking, opened_at, closes_at, tree_root, level)
			VALUES ('wb-done', 'm1', 'open', 1, ?2, ?5, 'done', 'own'), ('wb-blocked', 'm1', 'open', 1, ?2, ?5, 'blocked', 'own');
		INSERT INTO member_events (id, member_id, need_key, kind, priority, run_id, payload, state, created_at, batch_id, tree_root, level)
			VALUES ('me-done', 'm1', 'report:done:2', 'report', ?6, 'done', '{"workspace_id":"w1"}', 'open', ?2, 'wb-done', 'done', 'own'),
			       ('me-inbox', 'm1', 'report:done:1', 'report', ?6, 'done', '{"workspace_id":"w1"}', 'inbox', ?2, NULL, 'done', 'own'),
			       ('me-blocked', 'm1', 'report:blocked:2', 'report', ?6, 'blocked', '{"workspace_id":"w1"}', 'open', ?2, 'wb-blocked', 'blocked', 'own');`,
		testKey(t, "m1"), at(0), at(time.Minute), at(-time.Minute), at(2*time.Minute), BlockingPriority); err != nil {
		_ = raw.Close()
		t.Fatalf("seed: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open (migration from v%d): %v", seq, err)
	}
	defer func() { _ = db.Close() }()

	state := func(id string) (string, string) {
		t.Helper()
		var s, b string
		if serr := db.db.QueryRowContext(ctx, `SELECT state, COALESCE(batch_id, '') FROM member_events WHERE id = ?`, id).Scan(&s, &b); serr != nil {
			t.Fatal(serr)
		}
		return s, b
	}
	for _, id := range []string{"me-done", "me-inbox"} {
		if s, b := state(id); s != MemberEventHandled || b != "" {
			t.Fatalf("report %s the session moved past before the upgrade = %s in %q; want handled, out of its batch", id, s, b)
		}
	}
	if s, b := state("me-blocked"); s != MemberEventOpen || b != "wb-blocked" {
		t.Fatalf("report the session has not moved past = %s in %q; want open in its batch", s, b)
	}

	later := wakeT0.Add(3 * time.Minute)
	if _, err = db.CloseWakeBatches(ctx, later); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ClaimWake(ctx, "wb-done", later); err != nil {
		t.Fatal(err)
	}
	start, err := db.StartWake(ctx, "wb-done", later, 100)
	if err != nil || start.Started || start.Used != 0 || start.State != WakeSkipped {
		t.Fatalf("turn for the report the session moved past = %+v, %v; want skipped, nothing used", start, err)
	}
	if ws, werr := db.WakeState(ctx, "m1", "wb-done"); werr == nil && slices.ContainsFunc(ws.Events, func(e *MemberEvent) bool { return e.ID == "me-done" }) {
		t.Fatalf("packed state of the skipped turn = %+v; want no report the session moved past", ws.Events)
	}

	if _, err = db.ClaimWake(ctx, "wb-blocked", later); err != nil {
		t.Fatal(err)
	}
	start, err = db.StartWake(ctx, "wb-blocked", later, 100)
	if err != nil || !start.Started || start.Used != 1 {
		t.Fatalf("turn for the report the session has not moved past = %+v, %v; want started", start, err)
	}
	ws, err := db.WakeState(ctx, "m1", "wb-blocked")
	if err != nil || len(ws.Events) != 1 || ws.Events[0].NeedKey != domain.ReportNeed("blocked", 2) {
		t.Fatalf("packed state of the started turn = %+v, %v; want the open report", ws, err)
	}
}
