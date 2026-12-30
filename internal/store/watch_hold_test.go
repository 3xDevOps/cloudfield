package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// A watch stops being held when it ends, by an evaluation that finds it
// done or by expiry, so nothing refuses a change to an ended watch.
func TestAWatchIsNoLongerHeldOnceItEnds(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	run := &domain.Run{WorkspaceID: ws.ID, MemberID: member.ID, Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	held := func(key string) *Watch {
		w := &Watch{MemberID: member.ID, WorkspaceID: ws.ID, TargetKind: "run", RunID: run.ID, Conditions: []string{"needs_you"},
			Source: "assistant", State: "active", IdempotencyKey: key, CreatedAt: now, UpdatedAt: now, ExpiresAt: now.Add(time.Hour)}
		if err := db.CreateWatch(ctx, w); err != nil {
			t.Fatal(err)
		}
		if err := db.HoldWatch(ctx, w.ID); err != nil {
			t.Fatal(err)
		}
		got, err := db.GetWatch(ctx, w.ID)
		if err != nil || !got.Held {
			t.Fatalf("watch after HoldWatch = %+v, %v; want held", got, err)
		}
		return got
	}

	done := held("done")
	done.State = "done"
	if _, err := db.CommitWatchEvaluation(ctx, done, nil); err != nil {
		t.Fatal(err)
	}
	expiring := held("expiring")
	if _, err := db.ExpireWatches(ctx, now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{done.ID, expiring.ID} {
		// Follow can finish after the evaluation or expiry.
		if err := db.HoldWatch(ctx, id); err != nil {
			t.Fatal(err)
		}
		if got, err := db.GetWatch(ctx, id); err != nil || got.Held {
			t.Fatalf("watch %s once %s = held %v, %v; want released", id, got.State, got.Held, err)
		}
	}
}

// Either transfer path ends the earlier owner's held watch on the session
// in the same transaction, and leaves a watch that is not held alone.
func TestATransferEndsTheEarlierOwnersHeldWatch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada, bob := mustCreateMember(t, db), mustCreateMember(t, db)
	byHandoff := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	byTransfer := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	now := time.Now().UTC()
	watch := func(run domain.RunID, key string, hold bool) string {
		w := &Watch{MemberID: ada.ID, WorkspaceID: ws.ID, TargetKind: "run", RunID: run, Conditions: []string{"needs_you"},
			Source: "assistant", State: "active", IdempotencyKey: key, CreatedAt: now, UpdatedAt: now, ExpiresAt: now.Add(time.Hour)}
		if err := db.CreateWatch(ctx, w); err != nil {
			t.Fatal(err)
		}
		if hold {
			if err := db.HoldWatch(ctx, w.ID); err != nil {
				t.Fatal(err)
			}
		}
		return w.ID
	}
	handed, transferred, asked := watch(byHandoff.ID, "a", true), watch(byTransfer.ID, "b", true), watch(byTransfer.ID, "c", false)
	if err := db.TransferRunWithHandoff(ctx, &HandoffOutbox{ID: "handoff-1", WorkspaceID: ws.ID, RunID: byHandoff.ID,
		ActorID: ada.ID, FromMemberID: ada.ID, ToMemberID: bob.ID}); err != nil {
		t.Fatal(err)
	}
	if err := db.TransferRun(ctx, byTransfer.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{handed: "expired", transferred: "expired", asked: "active"} {
		if got, err := db.GetWatch(ctx, id); err != nil || got.State != want || got.Held {
			t.Fatalf("watch %s after the transfers = %+v, %v; want %s and not held", id, got, err, want)
		}
	}
}

// A watch is held only while its member owns its session, adopted: a
// held create, a held renewal and HoldWatch on a session that changed
// hands are refused and write nothing.
func TestAWatchIsHeldOnlyOnTheMembersOwnSession(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada, bob := mustCreateMember(t, db), mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	now := time.Now().UTC()
	watch := func(key string, held bool) *Watch {
		return &Watch{MemberID: ada.ID, WorkspaceID: ws.ID, TargetKind: "run", RunID: run.ID, Conditions: []string{"needs_you"},
			Source: "assistant", State: "active", IdempotencyKey: key, CreatedAt: now, UpdatedAt: now, ExpiresAt: now.Add(time.Hour), Held: held}
	}
	asked, expired := watch("asked", false), watch("expired", false)
	for _, w := range []*Watch{asked, expired} {
		if err := db.CreateWatch(ctx, w); err != nil {
			t.Fatal(err)
		}
	}
	expired.State = "expired"
	if err := db.UpdateWatch(ctx, expired); err != nil {
		t.Fatal(err)
	}
	if err := db.TransferRun(ctx, run.ID, bob.ID); err != nil {
		t.Fatal(err)
	}

	if err := db.CreateWatch(ctx, watch("new", true)); !errors.Is(err, ErrNotOwned) {
		t.Fatalf("a held watch on a session handed on = %v; want ErrNotOwned", err)
	}
	if _, err := db.GetWatchByIdempotencyKey(ctx, ada.ID, "new"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the refused watch = %v; want none written", err)
	}
	expired.State, expired.Held = "active", true
	if err := db.UpdateWatch(ctx, expired); !errors.Is(err, ErrNotOwned) {
		t.Fatalf("a held renewal on a session handed on = %v; want ErrNotOwned", err)
	}
	if err := db.HoldWatch(ctx, asked.ID); !errors.Is(err, ErrNotOwned) {
		t.Fatalf("holding a watch on a session handed on = %v; want ErrNotOwned", err)
	}
	for id, want := range map[string]string{asked.ID: "active", expired.ID: "expired"} {
		if got, err := db.GetWatch(ctx, id); err != nil || got.State != want || got.Held {
			t.Fatalf("watch %s after the refusals = %+v, %v; want %s and not held", id, got, err, want)
		}
	}
}
