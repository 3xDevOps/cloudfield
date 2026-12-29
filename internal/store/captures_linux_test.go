package store

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestCapturedWorkNeedsTheRecordedStatePoint(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t)
	db.db.SetMaxOpenConns(1)
	if _, err := db.db.ExecContext(ctx, "PRAGMA synchronous=FULL"); err != nil {
		t.Fatal(err)
	}
	ws := mustCreateWorkspace(t, db)
	m := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	objects, err := artifact.Open(t.TempDir(), "team", [32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Unix(100, 0).UTC()
	point, err := db.CaptureState(ctx, objects, artifact.Capture{Run: run.ID, Wake: 2, At: at, Clean: true}, []string{"state"}, strings.NewReader("disk"))
	if err != nil {
		t.Fatal(err)
	}
	keys := []domain.RunID{run.ID}
	receipts := func(generation int64, state artifact.Point) []artifact.Receipt {
		out := []artifact.Receipt{
			{Run: run.ID, Generation: generation, Wake: 2, Checkout: run.ID, Kind: "tree", Manifest: artifact.Digest{1}, At: at},
			{Run: run.ID, Generation: generation, Wake: 2, Checkout: run.ID, Kind: "carry", Manifest: artifact.Digest{2}, At: at},
		}
		return append(out, artifact.Receipt{
			Run: run.ID, Generation: generation, Wake: 2, Kind: "state",
			Manifest: state.Manifest, Size: state.Size, At: state.At, Clean: state.Clean, Disk: state.Disk,
		})
	}
	other := point
	other.Manifest = artifact.Digest{9}
	if err = db.RecordCapture(ctx, run.ID, 0, 2, keys, point.Disk, receipts(0, other)); !errors.Is(err, ErrConflict) {
		t.Fatalf("recorded a state receipt with no point: %v", err)
	}
	if err = db.RecordCapture(ctx, run.ID, 1, 2, keys, point.Disk, receipts(1, point)); !errors.Is(err, ErrConflict) {
		t.Fatalf("recorded another generation's work: %v", err)
	}
	if err = db.RecordCapture(ctx, run.ID, 0, 2, keys, point.Disk, receipts(0, point)); err != nil {
		t.Fatal(err)
	}
	if got, err := db.CapturedWork(ctx, run.ID); err != nil || len(got) != 3 {
		t.Fatalf("captured work %+v, %v", got, err)
	}
	if _, found, err := db.ReleasedTree(ctx, run.ID); err != nil || found {
		t.Fatalf("a capture no release used: %t, %v", found, err)
	}
}
