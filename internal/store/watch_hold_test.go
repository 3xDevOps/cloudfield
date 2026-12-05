package store

import (
	"context"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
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
		if got, err := db.GetWatch(ctx, id); err != nil || got.Held {
			t.Fatalf("watch %s once %s = held %v, %v; want released", id, got.State, got.Held, err)
		}
	}
}
