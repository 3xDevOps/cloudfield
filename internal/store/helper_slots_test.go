package store

import (
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func helperSlotRuns(t *testing.T, db *DB, n int) []domain.RunID {
	t.Helper()
	ws, member := mustCreateWorkspace(t, db).ID, mustCreateMember(t, db).ID
	runs := make([]domain.RunID, n)
	for i := range runs {
		run := &domain.Run{WorkspaceID: ws, MemberID: member, Mode: domain.LaunchTUI, Status: domain.RunQueued}
		if err := db.CreateRun(t.Context(), run); err != nil {
			t.Fatal(err)
		}
		runs[i] = run.ID
	}
	return runs
}

func TestHelperSlotsTakeDistinctPlacesInAVM(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := t.Context()
	runs := helperSlotRuns(t, db, 6)
	host, other := runs[0], runs[1]
	at := time.Unix(100, 0).UTC()
	place := func(run, in domain.RunID, life string) (*HelperSlot, error) {
		return db.PlaceHelper(ctx, run, in, 0, life, 2, at)
	}
	first, err := place(runs[2], host, "a")
	if err != nil || first.Place != 0 || first.State != HelperStarting {
		t.Fatalf("first slot: %+v, %v", first, err)
	}
	second, err := place(runs[3], host, "a")
	if err != nil || second.Place != 1 {
		t.Fatalf("second slot: %+v, %v", second, err)
	}
	if _, err = place(runs[4], host, "a"); !errors.Is(err, ErrLimit) {
		t.Fatalf("third slot in a VM with room for two: %v", err)
	}
	if elsewhere, placeErr := place(runs[4], other, "a"); placeErr != nil || elsewhere.Place != 0 {
		t.Fatalf("slot in another VM: %+v, %v", elsewhere, placeErr)
	}
	if _, err = place(runs[2], host, "b"); !errors.Is(err, ErrConflict) {
		t.Fatalf("second life of a live slot: %v", err)
	}
	if _, err = place(runs[5], runs[2], "a"); !errors.Is(err, ErrConflict) {
		t.Fatalf("slot in the VM of a helper: %v", err)
	}
	if _, err = place(host, runs[5], "a"); !errors.Is(err, ErrConflict) {
		t.Fatalf("slot for a session that hosts one: %v", err)
	}
	if _, err = place(helperSlotRuns(t, db, 1)[0], other, "a"); !errors.Is(err, ErrConflict) {
		t.Fatalf("slot in the VM of another owner's session: %v", err)
	}

	if err = db.MoveHelperSlot(ctx, runs[2], "a", HelperPlaced, at, HelperStarting); err != nil {
		t.Fatal(err)
	}
	if err = db.MoveHelperSlot(ctx, runs[2], "a", HelperPlaced, at, HelperStarting); !errors.Is(err, ErrConflict) {
		t.Fatalf("move from a state the slot has left: %v", err)
	}
	if err = db.MoveHelperSlot(ctx, runs[2], "old", HelperEnding, at, HelperPlaced); !errors.Is(err, ErrConflict) {
		t.Fatalf("move by another life: %v", err)
	}
	if err = db.SetHelperSlotParked(ctx, runs[2], "a", "c0ffee", "refs/cloudfield/helpers/x/a/b", true, at); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetHelperSlot(ctx, runs[2])
	if err != nil || got.State != HelperPlaced || got.Head != "c0ffee" || got.KeptRef != "refs/cloudfield/helpers/x/a/b" || !got.LeftBehind {
		t.Fatalf("slot: %+v, %v", got, err)
	}

	if err = db.MoveHelperSlot(ctx, runs[2], "a", HelperRemoved, at, HelperPlaced, HelperEnding); err != nil {
		t.Fatal(err)
	}
	live, err := db.LiveHelperSlots(ctx)
	if err != nil || len(live) != 2 || live[0].Run != runs[3] && live[1].Run != runs[3] {
		t.Fatalf("live slots: %+v, %v", live, err)
	}
	// The place a removed helper held is the next one given, and its run
	// starts a new life from nothing.
	again, err := place(runs[2], host, "b")
	if err != nil || again.Place != 0 {
		t.Fatalf("slot after a removal: %+v, %v", again, err)
	}
	if got, err = db.GetHelperSlot(ctx, runs[2]); err != nil || got.Incarnation != "b" || got.Head != "" || got.KeptRef != "" || got.LeftBehind {
		t.Fatalf("second life: %+v, %v", got, err)
	}
	if _, err = db.GetHelperSlot(ctx, runs[5]); !errors.Is(err, ErrNotFound) {
		t.Fatalf("slot of a session without one: %v", err)
	}
}

func TestASessionThatSharesItsVMKeepsItsOwner(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := t.Context()
	runs := helperSlotRuns(t, db, 3)
	host, helper, alone := runs[0], runs[1], runs[2]
	to := mustCreateMember(t, db).ID
	at := time.Unix(100, 0).UTC()
	if _, err := db.PlaceHelper(ctx, helper, host, 0, "a", 8, at); err != nil {
		t.Fatal(err)
	}
	for _, run := range []domain.RunID{host, helper} {
		if shares, err := db.SharesVM(ctx, run); err != nil || !shares {
			t.Fatalf("SharesVM(%s) = %v, %v", run, shares, err)
		}
		if err := db.TransferRun(ctx, run, to); !errors.Is(err, ErrSharedVM) {
			t.Fatalf("transfer of %s: %v", run, err)
		}
		owner, err := db.GetRun(ctx, run)
		if err != nil || owner.MemberID == to {
			t.Fatalf("owner of %s after a refused transfer: %+v, %v", run, owner, err)
		}
		err = db.TransferRunWithHandoff(ctx, &HandoffOutbox{
			ID: "op-" + string(run), WorkspaceID: owner.WorkspaceID, RunID: run, ActorID: owner.MemberID, FromMemberID: owner.MemberID, ToMemberID: to,
			EvidenceState: HandoffEvidencePending, PublicationState: HandoffPublicationPending,
		})
		if !errors.Is(err, ErrSharedVM) {
			t.Fatalf("handoff of %s: %v", run, err)
		}
	}
	if shares, err := db.SharesVM(ctx, alone); err != nil || shares {
		t.Fatalf("SharesVM of a session alone in its VM = %v, %v", shares, err)
	}
	if err := db.MoveHelperSlot(ctx, helper, "a", HelperRemoved, at, HelperStarting); err != nil {
		t.Fatal(err)
	}
	if err := db.TransferRun(ctx, host, to); err != nil {
		t.Fatalf("transfer once the helper is removed: %v", err)
	}
}
