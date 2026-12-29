package store

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestStatePointRetention(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t)
	db.db.SetMaxOpenConns(1)
	ws := mustCreateWorkspace(t, db)
	m := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	root := t.TempDir()
	objects, err := artifact.Open(root, "team", [32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	capture := func(at int64, generation int64, data string) (artifact.Point, error) {
		t.Helper()
		c := artifact.Capture{Run: run.ID, At: time.Unix(at, 0), Generation: generation}
		return db.CaptureState(ctx, objects, c, []string{"state"}, strings.NewReader(data))
	}
	if p, captureErr := capture(1, 0, "one"); captureErr == nil || p != (artifact.Point{}) {
		t.Fatal("receipt before a durable commit")
	}
	if _, err = db.db.ExecContext(ctx, "PRAGMA synchronous=FULL"); err != nil {
		t.Fatal(err)
	}
	spare := &domain.Run{WorkspaceID: ws.ID, MemberID: m.ID, Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunQueued, Spare: true}
	if err = db.CreateRun(ctx, spare); err != nil {
		t.Fatal(err)
	}
	c := artifact.Capture{Run: spare.ID, At: time.Unix(1, 0), Generation: spare.VMGeneration}
	if _, err = db.CaptureState(ctx, objects, c, []string{"state"}, strings.NewReader("spare")); !errors.Is(err, ErrConflict) {
		t.Fatalf("capture for unclaimed spare: %v", err)
	}
	for i, data := range []string{"one", "two", "three", "three"} {
		if _, err = capture(min(int64(i+1), 3), 0, data); err != nil {
			t.Fatal(err)
		}
	}
	for _, rejected := range []struct {
		at, generation int64
		data           string
	}{
		{4, 1, "wrong generation"},
		{1, 0, "late arrival"},
		{3, 0, "different bytes"},
	} {
		if _, err = capture(rejected.at, rejected.generation, rejected.data); !errors.Is(err, ErrConflict) {
			t.Fatalf("accepted conflicting capture: %v", err)
		}
	}
	if _, err = capture(4, 0, ""); err == nil {
		t.Fatal("accepted empty disk")
	}
	points, err := db.StatePoints(ctx, run.ID)
	if err != nil || len(points) != 2 {
		t.Fatalf("kept %d points: %v", len(points), err)
	}
	for i, want := range []string{"three", "two"} {
		dir := filepath.Join(t.TempDir(), "restore")
		if err = objects.RestoreState(ctx, points[i], dir); err != nil {
			t.Fatal(err)
		}
		data, readErr := os.ReadFile(filepath.Join(dir, "disk.img"))
		if readErr != nil || string(data) != want {
			t.Fatalf("restored %q: %v", data, readErr)
		}
	}
	// Lose a block of the newest point, then take another. A restore must
	// still have the older good point as its fallback.
	blocks, err := filepath.Glob(filepath.Join(root, "*", hex.EncodeToString(points[0].Disk[:])))
	if err != nil || len(blocks) != 1 {
		t.Fatalf("newest disk block: %v, %v", blocks, err)
	}
	if err = os.Remove(blocks[0]); err != nil {
		t.Fatal(err)
	}
	if _, err = capture(4, 0, "four"); err != nil {
		t.Fatal(err)
	}
	kept, err := db.StatePoints(ctx, run.ID)
	if err != nil || len(kept) != 2 || kept[1] != points[1] {
		t.Fatalf("lost the last good fallback: %v, %v", kept, err)
	}
	// The stopped capture read the list before the live point at 4
	// committed. Recheck its fallback against the new head.
	stopped, err := objects.SaveState(ctx, artifact.Capture{Run: run.ID, At: time.Unix(5, 0), Clean: true}, []string{"state"}, strings.NewReader("stopped"))
	if err != nil {
		t.Fatal(err)
	}
	if err = db.retainStatePoint(ctx, objects, stopped, points); err != nil {
		t.Fatalf("stopped capture after overlapping live save: %v", err)
	}
	latest, err := db.StatePoints(ctx, run.ID)
	if err != nil || len(latest) != 2 || latest[0] != stopped || latest[1] != kept[0] {
		t.Fatalf("overlapping saves: %v, %v", latest, err)
	}
	if err := db.DeleteRun(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	if pts, err := db.StatePoints(ctx, run.ID); err != nil || len(pts) != 0 {
		t.Fatalf("points after deletion: %v, %v", pts, err)
	}
}

// A point a save goes with stays, however many are taken after it, until
// another is kept in its place.
func TestAPointThatIsKeptOutlivesLaterOnes(t *testing.T) {
	ctx := t.Context()
	db, err := OpenDurable(filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	run := mustCreateRun(t, db, mustCreateWorkspace(t, db).ID, mustCreateMember(t, db).ID, domain.RunRunning)
	objects, err := artifact.Open(t.TempDir(), "team", [32]byte{1})
	if err != nil {
		t.Fatal(err)
	}
	take := func(at int64) artifact.Point {
		t.Helper()
		p, takeErr := db.CaptureState(ctx, objects, artifact.Capture{Run: run.ID, At: time.Unix(at, 0), Wake: 1}, []string{"state"}, strings.NewReader(fmt.Sprint("disk ", at)))
		if takeErr != nil {
			t.Fatal(takeErr)
		}
		return p
	}
	has := func(want ...artifact.Point) {
		t.Helper()
		if points, readErr := db.StatePoints(ctx, run.ID); readErr != nil || !slices.EqualFunc(points, want, func(a, b artifact.Point) bool { return a.Manifest == b.Manifest }) {
			t.Fatalf("the points are %+v, %v; want %+v", points, readErr, want)
		}
	}
	first := take(1)
	if err = db.KeepStatePoints(ctx, run.ID, first.Manifest); err != nil {
		t.Fatal(err)
	}
	take(2)
	third, fourth := take(3), take(4)
	has(fourth, third, first)
	if err = db.KeepStatePoints(ctx, run.ID, third.Manifest); err != nil {
		t.Fatal(err)
	}
	fifth, sixth := take(5), take(6)
	has(sixth, fifth, third)

	// The state that goes with the selected parked checkout stays too.
	const checkout = "checkout"
	park := artifact.Park{Point: artifact.Point{Capture: fifth.Capture, Size: int64(len(checkout)), Disk: sha256.Sum256([]byte(checkout))},
		Checkout: run.ID, Reason: "no carry", Readable: true}
	receipt, err := db.ParkCheckout(ctx, objects, park, strings.NewReader(checkout))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.db.ExecContext(ctx, `UPDATE parked_checkouts SET selected = 1 WHERE run_id = ? AND manifest = ?`, run.ID, receipt.Manifest[:]); err != nil {
		t.Fatal(err)
	}
	if err = db.KeepStatePoints(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	take(7)
	eighth, ninth := take(8), take(9)
	has(ninth, eighth, fifth)
}

func TestStatePointSweep(t *testing.T) {
	ctx := t.Context()
	db, err := OpenDurable(filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	ws := mustCreateWorkspace(t, db)
	member := mustCreateMember(t, db)
	dir := t.TempDir()
	objects, err := artifact.OpenLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	save := func() artifact.Point {
		t.Helper()
		r := mustCreateRun(t, db, ws.ID, member.ID, domain.RunRunning)
		p, captureErr := db.CaptureState(ctx, objects, artifact.Capture{Run: r.ID, At: time.Now()}, []string{"state"}, strings.NewReader("shared"))
		if captureErr != nil {
			t.Fatal(captureErr)
		}
		return p
	}
	first, other := save(), save()
	if deleteErr := db.DeleteRun(ctx, first.Run); deleteErr != nil {
		t.Fatal(deleteErr)
	}
	sweep := func(at time.Time) {
		t.Helper()
		if sweepErr := objects.Sweep(ctx, at, db.RecoveryManifests); sweepErr != nil {
			t.Fatal(sweepErr)
		}
	}
	check := func(id artifact.Digest, want bool) {
		t.Helper()
		_, readErr := objects.Get(ctx, id)
		if (want && readErr != nil) || (!want && !errors.Is(readErr, os.ErrNotExist)) {
			t.Fatalf("block %x, want present %v: %v", id, want, readErr)
		}
	}
	const day = 24 * time.Hour
	now := time.Now()
	sweep(now)
	sweep(now.Add(2 * day))
	check(first.Manifest, true)
	sweep(now.Add(31 * day))
	sweep(now.Add(32*day - time.Second))
	check(first.Manifest, true)
	// The second pass must remember the first across a controller restart.
	objects, err = artifact.OpenLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	release := objects.Hold()
	sweep(now.Add(32 * day))
	release()
	check(first.Manifest, true)
	sweep(now.Add(32 * day))
	check(first.Manifest, false)
	check(other.Manifest, true)
	check(first.Disk, true)
	if err := db.DeleteRun(ctx, other.Run); err != nil {
		t.Fatal(err)
	}
	sweep(now.Add(33 * day))
	check(other.Disk, true)
	sweep(now.Add(34 * day))
	check(other.Disk, false)
	check(other.Manifest, false)
}
