package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// v159 adds runs.sandbox_released_at and room_messages.cause: every
// session of an existing database still holds its sandbox and counts toward
// the limit as before, an ended one is not marked released, and no message
// waits with a cause.
func TestSandboxReleasedMigrationFromV158(t *testing.T) {
	t.Parallel()
	const previous = 158
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, previous)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, public_key, color, role, created_at)
			VALUES ('m1', 'Ada', ?, '#e6194b', 'admin', 1);
		INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin)
			VALUES ('w1', 'proj', 1, '{}', 'main', '', '');
		INSERT INTO runs (id, workspace_id, member_id, account_member_id, task, harness, mode, status, branch, worktree, created_at)
			VALUES ('r-open', 'w1', 'm1', 'm1', 'a', 'claude', 'tui', 'running', 'b-open', 'w', 1),
			       ('r-ended', 'w1', 'm1', 'm1', 'b', 'claude', 'tui', 'merged', 'b-ended', 'w', 1);
		INSERT INTO room_messages (id, workspace_id, run_id, actor_id, actor_display_name, kind, body, idempotency_key, state, created_at, updated_at, agent_delivery)
			VALUES ('msg-1', 'w1', 'r-open', 'm1', 'Ada', 'steer_request', 'hello', 'k1', 'sent', 1, 1, 'queued');`, testKey(t, "")); err != nil {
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
	for _, id := range []domain.RunID{"r-open", "r-ended"} {
		if r, err := db.GetRun(ctx, id); err != nil || r.SandboxReleasedAt != nil {
			t.Fatalf("session %s from before the column = %+v, %v; want no released time", id, r, err)
		}
	}
	if err := db.SetMaxLiveSessionsPerMember(ctx, "", 1); err != nil {
		t.Fatal(err)
	}
	var limit *LiveSessionLimitError
	if err := db.CheckLiveSessionLimit(ctx, "m1"); !errors.As(err, &limit) || limit.Live != 1 {
		t.Fatalf("CheckLiveSessionLimit after the migration = %v; want the open session counted", err)
	}
	if m, err := db.GetRoomMessage(ctx, "msg-1"); err != nil || m.Cause != "" || m.AgentDelivery != AgentQueued {
		t.Fatalf("message from before the column = %+v, %v; want it queued with no cause", m, err)
	}
	if held, err := db.ListAwaitingRoomMessages(ctx, "r-open"); err != nil || len(held) != 0 {
		t.Fatalf("ListAwaitingRoomMessages after the migration = %+v, %v; want none", held, err)
	}
}
