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

func TestParkReceiptWaitsForTheRecordedSession(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t)
	db.db.SetMaxOpenConns(1)
	ws := mustCreateWorkspace(t, db)
	m := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	objects, err := artifact.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const data = "checkout bytes"
	c := artifact.Capture{Run: run.ID, At: time.Now(), Wake: 1}
	park := artifact.Park{
		Point:    artifact.Point{Capture: c, Size: int64(len(data)), Disk: sha256.Sum256([]byte(data))},
		Checkout: run.ID, Reason: "carry failed", Readable: true,
	}
	save := func() (artifact.Receipt, error) {
		return db.ParkCheckout(ctx, objects, park, strings.NewReader(data))
	}
	receipt, err := save()
	if err == nil || receipt != (artifact.Receipt{}) {
		t.Fatal("receipt issued before a durable commit")
	}
	if _, err = db.db.ExecContext(ctx, "PRAGMA synchronous=FULL"); err != nil {
		t.Fatal(err)
	}
	park.Generation++
	if receipt, err = save(); !errors.Is(err, ErrConflict) || receipt != (artifact.Receipt{}) {
		t.Fatalf("wrong generation produced %+v: %v", receipt, err)
	}
	park.Generation--
	if err = db.SetRunAgentSession(ctx, run.ID, "parked"); err != nil {
		t.Fatal(err)
	}
	receipt, err = save()
	if err != nil {
		t.Fatal(err)
	}
	if err = artifact.VerifyDelete(run.ID, 0, 1, artifact.Digest{}, []domain.RunID{park.Checkout}, []artifact.Receipt{receipt}); err != nil {
		t.Fatal(err)
	}
	keys := []domain.RunID{park.Checkout}
	if err = db.SelectParks(ctx, run.ID, 0, 1, keys, []artifact.Receipt{receipt}); err != nil {
		t.Fatal(err)
	}
	if err = db.SetRunAgentSession(ctx, run.ID, "later"); err != nil {
		t.Fatal(err)
	}
	again, err := save()
	if err != nil || receipt != again {
		t.Fatalf("retry: %+v, %v", again, err)
	}
	if got, known, readErr := db.ParkConversation(ctx, run.ID, receipt.Manifest); readErr != nil || !known || got != "parked" {
		t.Fatalf("conversation after retry = %q, known %t, %v; want the original conversation", got, known, readErr)
	}
	if _, err = db.ParkedCheckout(ctx, "another", park.Checkout, receipt.Manifest); !errors.Is(err, ErrNotFound) {
		t.Fatalf("read another session's checkout: %v", err)
	}
	park.Wake++
	park.At = park.At.Add(time.Hour)
	newer, err := save()
	if err != nil {
		t.Fatal(err)
	}
	extra := newer
	extra.Checkout = "extra"
	extra.Manifest[0]++
	both := []artifact.Receipt{newer, extra}
	if err = db.SelectParks(ctx, run.ID, 0, 2, append(keys, extra.Checkout), both); !errors.Is(err, ErrConflict) {
		t.Fatalf("selected incomplete set: %v", err)
	}
	selected, err := db.SelectedParks(ctx, run.ID)
	if err != nil || len(selected) != 1 || selected[park.Checkout].Manifest != receipt.Manifest {
		t.Fatalf("lost previous selection: %v %v", selected, err)
	}
	if err = db.SelectParks(ctx, run.ID, 0, 2, keys, both[:1]); err != nil {
		t.Fatal(err)
	}
	// Neither the old nor the selected image ages out.
	for _, days := range []int{31, 33} {
		if err = objects.Sweep(ctx, time.Now().Add(time.Duration(days)*24*time.Hour), db.RecoveryManifests); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []artifact.Digest{receipt.Manifest, newer.Manifest, park.Disk} {
		if _, err = objects.Get(ctx, id); err != nil {
			t.Fatalf("swept parked image: %v", err)
		}
	}
	if err = db.ForgetPark(ctx, run.ID, park.Checkout, receipt.Manifest); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ParkedCheckout(ctx, run.ID, park.Checkout, receipt.Manifest); !errors.Is(err, ErrNotFound) {
		t.Fatalf("discarded checkout: %v", err)
	}
	got, err := db.ParkedCheckout(ctx, run.ID, park.Checkout, newer.Manifest)
	if err != nil || got.Wake != park.Wake || got.Disk != park.Disk {
		t.Fatalf("new park after discarding the first: %+v, %v", got, err)
	}
	if err = db.DeleteRun(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ParkedCheckout(ctx, run.ID, park.Checkout, newer.Manifest); !errors.Is(err, ErrNotFound) {
		t.Fatalf("park after session deletion: %v", err)
	}
}
