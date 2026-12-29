package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestCarryHoldLifecycle(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada := mustCreateMember(t, db)
	bob := mustCreateTeammate(t, db)
	run := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	other := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	bobs := mustCreateRun(t, db, ws.ID, bob.ID, domain.RunRunning)
	arose := time.Unix(1_800_000_000, 0)
	hold := func(member domain.MemberID, run domain.RunID, key string) *CarryHold {
		t.Helper()
		h := &CarryHold{MemberID: member, NeedKey: key, RunID: run, ItemVersion: 2, AroseAt: arose,
			ClaimBy: arose.Add(5 * time.Minute), CapAt: arose.Add(15 * time.Minute), UntilAt: arose.Add(5 * time.Minute)}
		if err := db.InsertCarryHold(ctx, h); err != nil {
			t.Fatalf("insert hold %s: %v", key, err)
		}
		return h
	}

	hold(ada.ID, run.ID, "question:q1")
	if err := db.InsertCarryHold(ctx, &CarryHold{MemberID: ada.ID, NeedKey: "question:q1", RunID: run.ID, AroseAt: arose,
		ClaimBy: arose, CapAt: arose, UntilAt: arose}); !errors.Is(err, ErrConflict) {
		t.Fatalf("second hold of one need: %v, want ErrConflict", err)
	}
	got, err := db.GetCarryHold(ctx, ada.ID, "question:q1")
	if err != nil || got.State != CarryHolding || got.TreeRoot != run.ID || got.ItemVersion != 2 ||
		!got.UntilAt.Equal(arose.Add(5*time.Minute)) || got.ReleasedAt != nil || got.PushedAt != nil {
		t.Fatalf("hold = %+v, %v", got, err)
	}
	if _, err = db.GetCarryHold(ctx, bob.ID, "question:q1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another member's hold: %v, want ErrNotFound", err)
	}

	t.Run("a wake moves until to the cap only", func(t *testing.T) {
		moved, err := db.HoldCarryToCap(ctx, ada.ID, "question:q1")
		if err != nil || !moved {
			t.Fatalf("to cap: %v %v", moved, err)
		}
		got, _ := db.GetCarryHold(ctx, ada.ID, "question:q1")
		if !got.UntilAt.Equal(got.CapAt) {
			t.Fatalf("until = %v, want the cap %v", got.UntilAt, got.CapAt)
		}
		if _, err = db.db.ExecContext(ctx, `UPDATE carry_holds SET until_at = cap_at + 1 WHERE need_key = 'question:q1'`); err == nil {
			t.Fatal("until past the cap was accepted")
		}
	})

	t.Run("due rows are the holding ones whose until passed", func(t *testing.T) {
		hold(ada.ID, other.ID, "input:"+string(other.ID)+":r1")
		due, err := db.DueCarryHolds(ctx, arose.Add(6*time.Minute), 10)
		if err != nil || len(due) != 1 || due[0].NeedKey != "input:"+string(other.ID)+":r1" {
			t.Fatalf("due = %+v, %v", due, err)
		}
	})

	t.Run("release keeps why and error and is not owed until pushed", func(t *testing.T) {
		at := arose.Add(2 * time.Minute)
		released, err := db.ReleaseCarryHolds(ctx, CarryHoldRelease{Member: ada.ID, NeedKey: "question:q1", Why: "wake_failed", Error: "it could not start", At: at})
		if err != nil || len(released) != 1 || released[0].RunID != run.ID {
			t.Fatalf("release = %+v, %v", released, err)
		}
		got, _ := db.GetCarryHold(ctx, ada.ID, "question:q1")
		if got.State != CarryHoldReleased || got.ReleasedAt == nil || !got.ReleasedAt.Equal(at) ||
			got.ReleasedWhy != "wake_failed" || got.ReleasedError != "it could not start" {
			t.Fatalf("released hold = %+v", got)
		}
		again, err := db.ReleaseCarryHolds(ctx, CarryHoldRelease{Member: ada.ID, NeedKey: "question:q1", Why: "cap", At: at.Add(time.Minute)})
		if err != nil || len(again) != 0 {
			t.Fatalf("second release = %+v, %v", again, err)
		}
		if got, _ = db.GetCarryHold(ctx, ada.ID, "question:q1"); got.ReleasedWhy != "wake_failed" {
			t.Fatalf("second release changed why to %q", got.ReleasedWhy)
		}
		owed, err := db.CarryHoldOwed(ctx, ada.ID, "question:q1")
		if err != nil || !owed {
			t.Fatalf("owed = %v, %v; want owed", owed, err)
		}
		if err = db.MarkCarryHoldPushed(ctx, ada.ID, "question:q1", at.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		if owed, err = db.CarryHoldOwed(ctx, ada.ID, "question:q1"); err != nil || owed {
			t.Fatalf("owed after the push = %v, %v", owed, err)
		}
		if owed, err = db.CarryHoldOwed(ctx, ada.ID, "question:none"); err != nil || owed {
			t.Fatalf("owed with no row = %v, %v", owed, err)
		}
	})

	t.Run("release by member, by tree, and every row", func(t *testing.T) {
		hold(ada.ID, run.ID, "question:q2")
		hold(bob.ID, bobs.ID, "question:q3")
		released, err := db.ReleaseCarryHolds(ctx, CarryHoldRelease{Member: ada.ID, Tree: other.ID, Why: "carry_changed", At: arose})
		if err != nil || len(released) != 1 || released[0].RunID != other.ID {
			t.Fatalf("tree release = %+v, %v", released, err)
		}
		released, err = db.ReleaseCarryHolds(ctx, CarryHoldRelease{Member: ada.ID, Why: "authority_changed", At: arose})
		if err != nil || len(released) != 1 || released[0].NeedKey != "question:q2" {
			t.Fatalf("member release = %+v, %v", released, err)
		}
		released, err = db.ReleaseCarryHolds(ctx, CarryHoldRelease{Why: "restart", At: arose})
		if err != nil || len(released) != 1 || released[0].MemberID != bob.ID {
			t.Fatalf("restart release = %+v, %v", released, err)
		}
		if _, err = db.ReleaseCarryHolds(ctx, CarryHoldRelease{NeedKey: "question:q2", Why: "cap", At: arose}); err == nil {
			t.Fatal("a need key with no member was accepted")
		}
	})
}
