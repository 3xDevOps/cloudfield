package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

func TestStatePointRetention(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t)
	db.db.SetMaxOpenConns(1)
	ws := mustCreateWorkspace(t, db)
	m := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, m.ID, domain.RunRunning)
	objects, err := artifact.Open(t.TempDir(), "team", [32]byte{1})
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
		if _, err := capture(rejected.at, rejected.generation, rejected.data); !errors.Is(err, ErrConflict) {
			t.Fatalf("accepted conflicting capture: %v", err)
		}
	}
	if _, err := capture(4, 0, ""); err == nil {
		t.Fatal("accepted empty disk")
	}
	points, err := db.StatePoints(ctx, run.ID)
	if err != nil || len(points) != 2 {
		t.Fatalf("kept %d points: %v", len(points), err)
	}
	for i, want := range []string{"three", "two"} {
		dir := filepath.Join(t.TempDir(), "restore")
		if err := objects.RestoreState(ctx, points[i], dir); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(dir, "disk.img"))
		if err != nil || string(data) != want {
			t.Fatalf("restored %q: %v", data, err)
		}
	}
	if err := db.DeleteRun(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	if pts, err := db.StatePoints(ctx, run.ID); err != nil || len(pts) != 0 {
		t.Fatalf("points after deletion: %v, %v", pts, err)
	}
}
