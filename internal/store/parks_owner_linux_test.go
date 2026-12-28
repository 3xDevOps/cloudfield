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

// A discard removes the selected parks only when it names exactly the set
// the server holds: a stale manifest, a part of the set and an added
// checkout each remove nothing.
func TestForgetShownParksTakesOnlyTheExactSet(t *testing.T) {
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
	keys := []domain.RunID{run.ID, domain.RepoKey(run.ID, 1)}
	park := func(at time.Time) []artifact.Receipt {
		t.Helper()
		var receipts []artifact.Receipt
		for _, key := range keys {
			data := "disk of " + string(key)
			p := artifact.Park{
				Point:    artifact.Point{Capture: artifact.Capture{Run: run.ID, At: at, Wake: 1}, Size: int64(len(data)), Disk: sha256.Sum256([]byte(data))},
				Checkout: key, Reason: "carry failed", Readable: true,
			}
			receipt, parkErr := db.ParkCheckout(ctx, objects, p, strings.NewReader(data))
			if parkErr != nil {
				t.Fatal(parkErr)
			}
			receipts = append(receipts, receipt)
		}
		if selectErr := db.SelectParks(ctx, run.ID, 0, 1, keys, receipts); selectErr != nil {
			t.Fatal(selectErr)
		}
		return receipts
	}
	shown := func(receipts []artifact.Receipt) map[artifact.ParkImage]bool {
		set := make(map[artifact.ParkImage]bool)
		for _, r := range receipts {
			set[artifact.ParkImage{Checkout: r.Checkout, Manifest: r.Manifest}] = true
		}
		return set
	}
	at := time.Now().UTC()
	oldReceipts := park(at)
	old := shown(oldReceipts)
	currentReceipts := park(at.Add(time.Hour))
	current := shown(currentReceipts)

	part := shown(currentReceipts[:1])
	more := shown(currentReceipts)
	more[artifact.ParkImage{Checkout: "another", Manifest: currentReceipts[0].Manifest}] = true
	for name, set := range map[string]map[artifact.ParkImage]bool{"an earlier park": old, "part of the set": part, "an added checkout": more, "nothing": {}} {
		if err = db.ForgetShownParks(ctx, run.ID, set); !errors.Is(err, ErrConflict) {
			t.Fatalf("discard of %s: %v, want a conflict", name, err)
		}
	}
	if err = db.ForgetShownParks(ctx, "another", current); !errors.Is(err, ErrConflict) {
		t.Fatalf("discard through another session: %v, want a conflict", err)
	}
	if selected, readErr := db.SelectedParks(ctx, run.ID); readErr != nil || len(selected) != 2 || selected[keys[0]].Manifest != currentReceipts[0].Manifest {
		t.Fatalf("after the refused discards: %+v, %v", selected, readErr)
	}
	if err = db.ForgetShownParks(ctx, run.ID, current); err != nil {
		t.Fatal(err)
	}
	if selected, readErr := db.SelectedParks(ctx, run.ID); readErr != nil || len(selected) != 0 {
		t.Fatalf("after the discard: %+v, %v", selected, readErr)
	}
	if _, err = db.ParkedCheckout(ctx, run.ID, keys[0], oldReceipts[0].Manifest); err != nil {
		t.Fatalf("the discard removed an earlier park it was not shown: %v", err)
	}
	if err = db.ForgetShownParks(ctx, run.ID, current); !errors.Is(err, ErrConflict) {
		t.Fatalf("a second discard: %v, want a conflict", err)
	}
}
