package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Every ownership move marks a session, a hand-back to its launcher
// included, and only its owner's adopt clears the mark.
func TestRunAdoptionMark(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w := mustCreateWorkspace(t, db)
	ada, bob := mustCreateMember(t, db), mustCreateMember(t, db)
	run := mustCreateRun(t, db, w.ID, ada.ID, domain.RunRunning)
	marked := func(step string, want bool) {
		t.Helper()
		got, err := db.GetRun(ctx, run.ID)
		if err != nil {
			t.Fatalf("%s: GetRun: %v", step, err)
		}
		if got.AdoptionNeeded != want {
			t.Fatalf("%s: adoption needed = %v; want %v", step, got.AdoptionNeeded, want)
		}
	}
	marked("launched", false)
	if err := db.TransferRunWithHandoff(ctx, &HandoffOutbox{ID: "handoff-1", WorkspaceID: w.ID, RunID: run.ID,
		ActorID: ada.ID, FromMemberID: ada.ID, ToMemberID: bob.ID}); err != nil {
		t.Fatal(err)
	}
	marked("handed to bob", true)
	if err := db.AdoptRun(ctx, run.ID, ada.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("adopt by the former owner = %v; want ErrNotFound", err)
	}
	marked("adopted by the former owner", true)
	if err := db.AdoptRun(ctx, run.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	marked("adopted by bob", false)
	if err := db.TransferRun(ctx, run.ID, ada.ID); err != nil {
		t.Fatal(err)
	}
	marked("handed back to its launcher", true)
	if err := db.AdoptRun(ctx, run.ID, ada.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.TransferRun(ctx, run.ID, ada.ID); err != nil {
		t.Fatal(err)
	}
	marked("handed to its own owner", false)
}

// The migration marks every session of an existing database that a
// handoff moved, or whose owner is not its launcher, and leaves the rest.
func TestRunAdoptionMigration(t *testing.T) {
	t.Parallel()
	const previous = 140
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, previous)
	if _, err := raw.Exec(`
		INSERT INTO members (id, display_name, public_key, color, role, created_at)
			VALUES ('m1', 'Ada', ?, '#e6194b', 'admin', 1), ('m2', 'Bob', ?, '#3cb44b', 'admin', 1);
		INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin)
			VALUES ('w1', 'proj', 1, '{}', 'main', '', '');
		INSERT INTO runs (id, workspace_id, member_id, account_member_id, home_member_id, task, harness, mode, status, branch, worktree, created_at)
			VALUES ('r-own', 'w1', 'm1', 'm1', 'm1', 'a', 'claude', 'acp', 'running', 'b-own', 'w', 1),
			       ('r-received', 'w1', 'm2', 'm1', 'm1', 'a', 'claude', 'acp', 'running', 'b-received', 'w', 1),
			       ('r-old', 'w1', 'm1', 'm1', NULL, 'a', 'claude', 'acp', 'running', 'b-old', 'w', 1),
			       ('r-back', 'w1', 'm1', 'm1', 'm1', 'a', 'claude', 'acp', 'running', 'b-back', 'w', 1),
			       ('r-child', 'w1', 'm1', 'm1', 'm1', 'a', 'claude', 'acp', 'running', 'b-child', 'w', 1),
			       ('r-detached', 'w1', 'm1', 'm1', 'm1', 'a', 'claude', 'acp', 'running', 'b-detached', 'w', 1);
		INSERT INTO run_children (run_id, parent_run_id, root_run_id, tree_key, workspace_id, owner_member_id, account_member_id,
		                          harness, mode, purpose, task, base_commit, idempotency_key, request_hash, state, detached, created_at)
			VALUES ('r-child', 'r-back', 'r-back', 'r-back', 'w1', 'm1', 'm1', 'claude', 'acp', 'p', 't', 'c', 'k1', 'h', 'started', 0, 1),
			       ('r-detached', 'r-back', 'r-back', 'r-back', 'w1', 'm1', 'm1', 'claude', 'acp', 'p', 't', 'c', 'k2', 'h', 'started', 1, 1);
		INSERT INTO handoff_outbox (id, workspace_id, run_id, actor_id, from_member_id, to_member_id,
		                            evidence_state, publication_state, created_at, updated_at)
			VALUES ('h1', 'w1', 'r-back', 'm2', 'm2', 'm1', 'pending', 'pending', 1, 1);`,
		testKey(t, ""), testKey(t, "")); err != nil {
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
	for id, want := range map[domain.RunID]bool{"r-own": false, "r-received": true, "r-old": true, "r-back": true, "r-child": true, "r-detached": false} {
		r, err := db.GetRun(context.Background(), id)
		if err != nil {
			t.Fatalf("GetRun(%s): %v", id, err)
		}
		if r.AdoptionNeeded != want {
			t.Errorf("session %s: adoption needed = %v; want %v", id, r.AdoptionNeeded, want)
		}
	}
}

// A subsession started from a session waiting to be adopted waits too,
// whether it starts cold or claims a spare, and the parent's adopt clears
// both.
func TestSubsessionCarriesItsParentsAdoption(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w := mustCreateWorkspace(t, db)
	ada, bob := mustCreateMember(t, db), mustCreateMember(t, db)
	parent := mustCreateRun(t, db, w.ID, ada.ID, domain.RunRunning)
	for _, to := range []domain.MemberID{bob.ID, ada.ID} {
		if err := db.TransferRun(ctx, parent.ID, to); err != nil {
			t.Fatal(err)
		}
	}
	reserve := func(key string, id domain.RunID) domain.RunID {
		t.Helper()
		c, _, err := db.ReserveChild(ctx, &domain.ChildReservation{RunID: id, ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID),
			WorkspaceID: w.ID, OwnerID: ada.ID, AccountID: ada.ID, Harness: "claude", Mode: domain.LaunchTUI, Purpose: key, Task: key,
			IdempotencyKey: key, RequestHash: key})
		if err != nil {
			t.Fatal(err)
		}
		return c.RunID
	}
	cold := &domain.Run{ID: reserve("cold", ""), WorkspaceID: w.ID, MemberID: ada.ID, Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunQueued, Task: "cold"}
	if err := db.CreateRunWithID(ctx, cold); err != nil {
		t.Fatal(err)
	}
	spare := &domain.Run{WorkspaceID: w.ID, MemberID: ada.ID, Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunQueued, Spare: true}
	if err := db.CreateRun(ctx, spare); err != nil {
		t.Fatal(err)
	}
	reserve("spare", spare.ID)
	if err := db.ClaimSpareRun(ctx, &domain.Run{ID: spare.ID, Mode: domain.LaunchTUI, Status: domain.RunQueued, Task: "spare"}); err != nil {
		t.Fatal(err)
	}
	marked := func(step string, want bool) {
		t.Helper()
		for _, id := range []domain.RunID{cold.ID, spare.ID} {
			got, err := db.GetRun(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if got.AdoptionNeeded != want {
				t.Fatalf("%s: subsession %s adoption needed = %v; want %v", step, id, got.AdoptionNeeded, want)
			}
		}
	}
	marked("started from the unadopted parent", true)
	if err := db.AdoptRun(ctx, parent.ID, ada.ID); err != nil {
		t.Fatal(err)
	}
	marked("after the parent's adopt", false)
}

// Adopting a session does not adopt a subsession of it that was handed to
// the member on its own.
func TestAdoptLeavesASeparatelyReceivedSubsession(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w := mustCreateWorkspace(t, db)
	ada, bob := mustCreateMember(t, db), mustCreateMember(t, db)
	parent := mustCreateRun(t, db, w.ID, bob.ID, domain.RunRunning)
	c, _, err := db.ReserveChild(ctx, &domain.ChildReservation{ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID),
		WorkspaceID: w.ID, OwnerID: bob.ID, AccountID: bob.ID, Harness: "claude", Mode: domain.LaunchTUI, Purpose: "c", Task: "c",
		IdempotencyKey: "c", RequestHash: "c"})
	if err != nil {
		t.Fatal(err)
	}
	child := &domain.Run{ID: c.RunID, WorkspaceID: w.ID, MemberID: bob.ID, Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning, Task: "c"}
	if err = db.CreateRunWithID(ctx, child); err != nil {
		t.Fatal(err)
	}
	for i, id := range []domain.RunID{child.ID, parent.ID} {
		if err = db.TransferRunWithHandoff(ctx, &HandoffOutbox{ID: fmt.Sprintf("handoff-%d", i), WorkspaceID: w.ID, RunID: id,
			ActorID: bob.ID, FromMemberID: bob.ID, ToMemberID: ada.ID}); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.AdoptRun(ctx, parent.ID, ada.ID); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetRun(ctx, child.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.AdoptionNeeded {
		t.Fatalf("the subsession handed over on its own lost its mark when its parent was adopted (detached %v)", got.Detached)
	}
}
