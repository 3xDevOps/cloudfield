package store

import (
	"context"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// TestEveryHeldStartMovesTheStatusTime: a start held again with the same
// status and reason moves the run's StatusChangedAt, while its
// HeldForOwnerAt keeps the first hold; the same status and reason written
// with no hold keep StatusChangedAt.
func TestEveryHeldStartMovesTheStatusTime(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunProvisioning)
	const held = "a start held for its owner"
	read := func() *domain.Run {
		t.Helper()
		row, err := db.GetRun(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	hold := func() *domain.Run {
		t.Helper()
		if _, err := db.HoldRunForOwner(ctx, run.ID, domain.RunNeedsAttention, held, domain.ActivityNeedsYou, nil, nil, "lfs"); err != nil {
			t.Fatal(err)
		}
		return read()
	}
	first := hold()
	if _, err := db.UpdateRunStatus(ctx, run.ID, domain.RunNeedsAttention, held, domain.ActivityNeedsYou, nil, nil); err != nil {
		t.Fatal(err)
	}
	if kept := read(); !kept.StatusChangedAt.Equal(*first.StatusChangedAt) {
		t.Fatalf("a write with no hold moved the status time from %s to %s", first.StatusChangedAt, kept.StatusChangedAt)
	}
	again := hold()
	if !again.StatusChangedAt.After(*first.StatusChangedAt) {
		t.Fatalf("a second held start left the status time at %s, want it after %s", again.StatusChangedAt, first.StatusChangedAt)
	}
	if again.HeldForOwnerAt == nil || !again.HeldForOwnerAt.Equal(*first.HeldForOwnerAt) {
		t.Fatalf("a second held start moved the first hold from %s to %v", first.HeldForOwnerAt, again.HeldForOwnerAt)
	}
}

// TestAHoldAfterTheRunRanIsANewHold: HeldForOwnerAt is when the current
// hold began. Once the run is running it holds none, and a start held
// after that begins a new hold.
func TestAHoldAfterTheRunRanIsANewHold(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunProvisioning)
	const held = "a start held for its owner"
	hold := func() *domain.Run {
		t.Helper()
		if _, err := db.HoldRunForOwner(ctx, run.ID, domain.RunNeedsAttention, held, domain.ActivityNeedsYou, nil, nil, "lfs"); err != nil {
			t.Fatal(err)
		}
		row, err := db.GetRun(ctx, run.ID)
		if err != nil || row.HeldForOwnerAt == nil {
			t.Fatalf("a held start: %+v, %v; want a hold time", row, err)
		}
		return row
	}
	first := hold()
	started := time.Now()
	if _, err := db.UpdateRunStatus(ctx, run.ID, domain.RunRunning, "", domain.ActivityWorking, &started, nil); err != nil {
		t.Fatal(err)
	}
	if row, err := db.GetRun(ctx, run.ID); err != nil || row.HeldForOwnerAt != nil {
		t.Fatalf("a running run: %+v, %v; want no hold time", row, err)
	}
	if _, err := db.UpdateRunStatus(ctx, run.ID, domain.RunProvisioning, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	second := hold()
	if !second.HeldForOwnerAt.After(*first.HeldForOwnerAt) || !second.StatusSince().Equal(*second.HeldForOwnerAt) {
		t.Fatalf("a start held after the run ran waits since %v (status since %v), want after the first hold %s",
			second.HeldForOwnerAt, second.StatusSince(), first.HeldForOwnerAt)
	}
}

// TestAStatusWriteReturnsTheHoldItsEventShows: every status write while a
// run is held for its owner returns the start of the hold, which its event
// carries, and a write that runs it returns none.
func TestAStatusWriteReturnsTheHoldItsEventShows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunProvisioning)
	stamp, err := db.HoldRunForOwner(ctx, run.ID, domain.RunNeedsAttention, "a start held for its owner", domain.ActivityNeedsYou, nil, nil, "lfs")
	if err != nil {
		t.Fatal(err)
	}
	row, err := db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stamp.HeldSince == nil || !stamp.HeldSince.Equal(*row.HeldForOwnerAt) {
		t.Fatalf("a held start returned %v, want the hold's start %s", stamp.HeldSince, row.HeldForOwnerAt)
	}
	stamp, err = db.UpdateRunStatus(ctx, run.ID, domain.RunNeedsAttention, "another reason", domain.ActivityNeedsYou, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if stamp.HeldSince == nil || !stamp.HeldSince.Equal(*row.HeldForOwnerAt) {
		t.Fatalf("a new reason while held returned %v, want the hold's start %s", stamp.HeldSince, row.HeldForOwnerAt)
	}
	started := time.Now()
	if stamp, err = db.UpdateRunStatus(ctx, run.ID, domain.RunRunning, "", domain.ActivityWorking, &started, nil); err != nil {
		t.Fatal(err)
	}
	if stamp.HeldSince != nil {
		t.Fatalf("a running run returned the hold %s", stamp.HeldSince)
	}
}

// TestAHoldThatEndsWithoutRunningShowsNoHoldTime: once a held run is
// stopped, failed or interrupted, its status write returns no hold and
// the run's status age is the stop's, as the snapshot reads it.
func TestAHoldThatEndsWithoutRunningShowsNoHoldTime(t *testing.T) {
	t.Parallel()
	for _, to := range []domain.RunStatus{domain.RunAbandoned, domain.RunFailed, domain.RunInterrupted} {
		t.Run(string(to), func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			db := openTestDB(t)
			ws := mustCreateWorkspace(t, db)
			ada := mustCreateMember(t, db)
			run := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunProvisioning)
			if _, err := db.HoldRunForOwner(ctx, run.ID, domain.RunNeedsAttention, "a start held for its owner", domain.ActivityNeedsYou, nil, nil, "lfs"); err != nil {
				t.Fatal(err)
			}
			ended := time.Now()
			stamp, err := db.UpdateRunStatus(ctx, run.ID, to, "stopped", "", nil, &ended)
			if err != nil {
				t.Fatal(err)
			}
			if stamp.HeldSince != nil {
				t.Fatalf("a %s run returned the hold %s", to, stamp.HeldSince)
			}
			row, err := db.GetRun(ctx, run.ID)
			if err != nil {
				t.Fatal(err)
			}
			if since := row.StatusSince(); since == nil || !since.Equal(*row.StatusChangedAt) {
				t.Fatalf("a %s run's status age is %v, want its status change %s", to, since, row.StatusChangedAt)
			}
		})
	}
}

// TestAHoldAfterAStopAndReopenIsANewHold: a held run that is stopped,
// then reopened and held again, waits from the second hold, which the
// status write, the event's hold and the status age all give.
func TestAHoldAfterAStopAndReopenIsANewHold(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunProvisioning)
	const held = "a start held for its owner"
	if _, err := db.HoldRunForOwner(ctx, run.ID, domain.RunNeedsAttention, held, domain.ActivityNeedsYou, nil, nil, "lfs"); err != nil {
		t.Fatal(err)
	}
	first, err := db.GetRun(ctx, run.ID)
	if err != nil || first.HeldForOwnerAt == nil {
		t.Fatalf("the first hold: %+v, %v", first, err)
	}
	time.Sleep(10 * time.Millisecond)
	ended := time.Now()
	if _, err = db.UpdateRunStatus(ctx, run.ID, domain.RunAbandoned, "stopped", "", nil, &ended); err != nil {
		t.Fatal(err)
	}
	reopened := time.Now()
	if _, err = db.UpdateRunStatus(ctx, run.ID, domain.RunProvisioning, "", "", &reopened, nil); err != nil {
		t.Fatal(err)
	}
	if row, getErr := db.GetRun(ctx, run.ID); getErr != nil || row.HeldSince() != nil {
		t.Fatalf("a reopened run: %+v, %v; want no hold", row, getErr)
	}
	time.Sleep(10 * time.Millisecond)
	stamp, err := db.HoldRunForOwner(ctx, run.ID, domain.RunNeedsAttention, held, domain.ActivityNeedsYou, nil, nil, "lfs")
	if err != nil {
		t.Fatal(err)
	}
	second, err := db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if second.HeldForOwnerAt == nil || !second.HeldForOwnerAt.After(reopened) {
		t.Fatalf("the second hold began %v, want after the reopen %s", second.HeldForOwnerAt, reopened)
	}
	if stamp.HeldSince == nil || !stamp.HeldSince.Equal(*second.HeldForOwnerAt) || !second.StatusSince().Equal(*second.HeldForOwnerAt) {
		t.Fatalf("the second hold's write returned %v and the status age is %v, want both %s", stamp.HeldSince, second.StatusSince(), second.HeldForOwnerAt)
	}
}
