package store

import (
	"crypto/sha256"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// A checkout removed after its check passed is no longer restored from its
// image, and a verified carry forgets each readable image of the checkouts
// it verified, selected or not. Other checkouts, other sessions and images
// no guest could read keep theirs.
func TestParkSelectionAndSupersededImages(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t)
	db.db.SetMaxOpenConns(1)
	if _, err := db.db.ExecContext(ctx, "PRAGMA synchronous=FULL"); err != nil {
		t.Fatal(err)
	}
	ws := mustCreateWorkspace(t, db)
	m := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	other := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	objects, err := artifact.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	park := func(r domain.RunID, key domain.RunID, wake uint64, data string, readable bool) artifact.Receipt {
		t.Helper()
		p := artifact.Park{
			Point:    artifact.Point{Capture: artifact.Capture{Run: r, At: at.Add(time.Duration(wake) * time.Minute), Wake: wake}, Size: int64(len(data)), Disk: sha256.Sum256([]byte(data))},
			Checkout: key, Reason: "carry failed", Readable: readable,
		}
		receipt, parkErr := db.ParkCheckout(ctx, objects, p, strings.NewReader(data))
		if parkErr != nil {
			t.Fatal(parkErr)
		}
		return receipt
	}
	const extra = domain.RunID("extra")
	a := park(run.ID, "main", 1, "first image", true)
	unreadable := park(run.ID, "main", 2, "image no guest read", false)
	b := park(run.ID, "main", 3, "second image", true)
	b2 := park(run.ID, extra, 3, "second image of the extra", true)
	elsewhere := park(other.ID, "main", 1, "another session's image", true)
	keys := []domain.RunID{"main", extra}
	if err = db.SelectParks(ctx, run.ID, 0, 3, keys, []artifact.Receipt{b, b2}); err != nil {
		t.Fatal(err)
	}

	if err = db.UnselectParks(ctx, run.ID, []domain.RunID{"main"}); err != nil {
		t.Fatal(err)
	}
	selected, err := db.SelectedParks(ctx, run.ID)
	if err != nil || len(selected) != 1 || selected[extra].Manifest != b2.Manifest {
		t.Fatalf("selection after unselecting main: %v, %v", selected, err)
	}
	if _, err = db.ParkedCheckout(ctx, run.ID, "main", b.Manifest); err != nil {
		t.Fatalf("unselected image: %v", err)
	}

	if err = db.SupersedeParks(ctx, run.ID, []domain.RunID{"main"}); err != nil {
		t.Fatal(err)
	}
	roots, err := db.RecoveryManifests(ctx)
	if err != nil {
		t.Fatal(err)
	}
	live := make(map[artifact.Digest]bool)
	for _, id := range roots {
		live[id] = true
	}
	if live[a.Manifest] || live[b.Manifest] || !live[unreadable.Manifest] || !live[b2.Manifest] || !live[elsewhere.Manifest] {
		t.Fatalf("recovery roots after a verified carry: %v", roots)
	}
	for _, days := range []int{31, 33} {
		if err = objects.Sweep(ctx, time.Now().Add(time.Duration(days)*24*time.Hour), db.RecoveryManifests); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []artifact.Digest{a.Manifest, b.Manifest, sha256.Sum256([]byte("first image")), sha256.Sum256([]byte("second image"))} {
		if _, err = objects.Get(ctx, id); err == nil {
			t.Fatalf("kept superseded object %x", id)
		}
	}
	for _, id := range []artifact.Digest{unreadable.Manifest, b2.Manifest, elsewhere.Manifest} {
		if _, err = objects.Get(ctx, id); err != nil {
			t.Fatalf("swept a kept image: %v", err)
		}
	}
}
