package store

import (
	"context"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestReplaceCarryRequestIsOneStep(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	owner := mustCreateMember(t, db)
	at := time.Unix(1_800_000_000, 0)
	pair := func(run domain.RunID, kind, n string) *CarryRequest {
		return &CarryRequest{RunID: run, WorkspaceID: ws.ID, Kind: kind, Repository: "acme/app",
			Ref: "refs/heads/b", Old: "o1", New: n, CreatedAt: at}
	}
	waitingOf := func(run domain.RunID) []CarryRequest {
		t.Helper()
		w, err := db.WaitingCarryRequestsOf(ctx, run)
		if err != nil {
			t.Fatal(err)
		}
		return w
	}

	t.Run("replaces a waiting request", func(t *testing.T) {
		run := mustCreateRun(t, db, ws.ID, owner.ID, domain.RunRunning).ID
		old := pair(run, "force_push", "n1")
		if err := db.CreateCarryRequest(ctx, old); err != nil {
			t.Fatal(err)
		}
		next := pair(run, "force_push", "n2")
		if err := db.ReplaceCarryRequest(ctx, old.ID, next, at.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		if w := waitingOf(run); len(w) != 1 || w[0].ID != next.ID || next.ID == old.ID || w[0].New != "n2" {
			t.Fatalf("waiting %+v, want only %s", w, next.ID)
		}
		got, err := db.GetCarryRequest(ctx, old.ID)
		if err != nil || got.State != "withdrawn" || got.Result != "replaced" {
			t.Fatalf("old %+v %v", got, err)
		}
	})

	// A person's answer to the pair they saw stands; the new pair was never
	// shown to them, so it waits for its own answer.
	for _, state := range []string{"allowed", "denied"} {
		t.Run("keeps a request "+state+" before the replace", func(t *testing.T) {
			run := mustCreateRun(t, db, ws.ID, owner.ID, domain.RunRunning).ID
			old := pair(run, "force_push", "n1")
			if err := db.CreateCarryRequest(ctx, old); err != nil {
				t.Fatal(err)
			}
			if err := db.DecideCarryRequest(ctx, old.ID, state, owner.ID, "laptop", at); err != nil {
				t.Fatal(err)
			}
			next := pair(run, "force_push", "n2")
			if err := db.ReplaceCarryRequest(ctx, old.ID, next, at.Add(time.Minute)); err != nil {
				t.Fatal(err)
			}
			got, err := db.GetCarryRequest(ctx, old.ID)
			if err != nil || got.State != state || got.Result != "" || got.New != "n1" {
				t.Fatalf("old %+v %v, want %s", got, err, state)
			}
			if w := waitingOf(run); len(w) != 1 || w[0].ID != next.ID {
				t.Fatalf("waiting %+v, want only %s", w, next.ID)
			}
		})
	}

	t.Run("a refused insert leaves the old request waiting", func(t *testing.T) {
		run := mustCreateRun(t, db, ws.ID, owner.ID, domain.RunRunning).ID
		old := pair(run, "force_push", "n1")
		if err := db.CreateCarryRequest(ctx, old); err != nil {
			t.Fatal(err)
		}
		if err := db.ReplaceCarryRequest(ctx, old.ID, pair(run, "tag", "n2"), at.Add(time.Minute)); err == nil {
			t.Fatal("replaced with a kind the table refuses")
		}
		if w := waitingOf(run); len(w) != 1 || w[0].ID != old.ID {
			t.Fatalf("waiting %+v, want only %s", w, old.ID)
		}
	})
}

// TestReplaceCarryMergesIsOneStep: the waiting merge requests of a pull
// request are withdrawn as replaced together with the new one's insert; a
// refused insert leaves them waiting, and another pull request's stays.
func TestReplaceCarryMergesIsOneStep(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	owner := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, owner.ID, domain.RunRunning).ID
	at := time.Unix(1_800_000_000, 0)
	merge := func(number int, kind string) *CarryRequest {
		return &CarryRequest{RunID: run, WorkspaceID: ws.ID, Kind: kind, Repository: "acme/app", PRNumber: number, Base: "main", CreatedAt: at}
	}
	old, other := merge(7, "merge"), merge(8, "merge")
	for _, r := range []*CarryRequest{old, other} {
		if err := db.CreateCarryRequest(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	if gone, err := db.ReplaceCarryMerges(ctx, merge(7, "tag"), "replaced", at.Add(time.Minute)); err == nil {
		t.Fatalf("replaced with a kind the table refuses: withdrew %+v", gone)
	}
	if w, err := db.WaitingCarryRequestsOf(ctx, run); err != nil || len(w) != 2 {
		t.Fatalf("waiting after the refused insert = %+v, %v; want both", w, err)
	}
	next := merge(7, "merge")
	gone, err := db.ReplaceCarryMerges(ctx, next, "replaced", at.Add(time.Minute))
	if err != nil || len(gone) != 1 || gone[0].ID != old.ID || gone[0].State != "withdrawn" || gone[0].Result != "replaced" {
		t.Fatalf("ReplaceCarryMerges = %+v, %v; want %s withdrawn as replaced", gone, err, old.ID)
	}
	w, err := db.WaitingCarryRequestsOf(ctx, run)
	if err != nil || len(w) != 2 || w[0].ID == old.ID || w[1].ID == old.ID {
		t.Fatalf("waiting = %+v, %v; want %s and %s", w, err, other.ID, next.ID)
	}
}
