package store

import (
	"crypto/sha256"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// An image no reader could open stays shown to its member after its
// checkout is unselected and after a later park selects a newer image
// of the same checkout, and only a discard naming both removes either.
func TestShownParksKeepUnreadableImagesBesideLaterSelections(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t)
	db.db.SetMaxOpenConns(1)
	if _, err := db.db.ExecContext(ctx, "PRAGMA synchronous=FULL"); err != nil {
		t.Fatal(err)
	}
	run := mustCreateRun(t, db, mustCreateWorkspace(t, db).ID, mustCreateMember(t, db).ID, domain.RunRunning)
	objects, err := artifact.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	key := run.ID
	park := func(at time.Time, readable bool) artifact.Receipt {
		t.Helper()
		data := "disk at " + at.String()
		p := artifact.Park{
			Point:    artifact.Point{Capture: artifact.Capture{Run: run.ID, At: at, Wake: 1}, Size: int64(len(data)), Disk: sha256.Sum256([]byte(data))},
			Checkout: key, Reason: "the disk could not be mounted", Readable: readable,
		}
		receipt, parkErr := db.ParkCheckout(ctx, objects, p, strings.NewReader(data))
		if parkErr != nil {
			t.Fatal(parkErr)
		}
		if parkErr = db.SelectParks(ctx, run.ID, 0, 1, []domain.RunID{key}, []artifact.Receipt{receipt}); parkErr != nil {
			t.Fatal(parkErr)
		}
		return receipt
	}
	shownSet := func() map[artifact.ParkImage]bool {
		t.Helper()
		parks, shownErr := db.ShownParks(ctx, run.ID)
		if shownErr != nil {
			t.Fatal(shownErr)
		}
		set := make(map[artifact.ParkImage]bool)
		for _, p := range parks {
			set[artifact.ParkImage{Checkout: p.Checkout, Manifest: p.Manifest}] = true
		}
		return set
	}
	at := time.Now().UTC()
	unreadable := artifact.ParkImage{Checkout: key, Manifest: park(at, false).Manifest}
	if err = db.UnselectParks(ctx, run.ID, []domain.RunID{key}); err != nil {
		t.Fatal(err)
	}
	if err = db.SupersedeParks(ctx, run.ID, []domain.RunID{key}); err != nil {
		t.Fatal(err)
	}
	if set := shownSet(); len(set) != 1 || !set[unreadable] {
		t.Fatalf("after the release shown = %v; want the unreadable image", set)
	}

	readable := artifact.ParkImage{Checkout: key, Manifest: park(at.Add(time.Hour), true).Manifest}
	if set := shownSet(); len(set) != 2 || !set[unreadable] || !set[readable] {
		t.Fatalf("after a later park shown = %v; want both images", set)
	}
	if err = db.ForgetShownParks(ctx, run.ID, map[artifact.ParkImage]bool{readable: true}); !errors.Is(err, ErrConflict) {
		t.Fatalf("discard of the later image alone: %v, want a conflict", err)
	}
	if err = db.ForgetShownParks(ctx, run.ID, map[artifact.ParkImage]bool{readable: true, unreadable: true}); err != nil {
		t.Fatal(err)
	}
	if kept, keptErr := db.HasParkedCheckouts(ctx, run.ID); keptErr != nil || kept {
		t.Fatalf("after the discard images kept = %t, %v", kept, keptErr)
	}
}
