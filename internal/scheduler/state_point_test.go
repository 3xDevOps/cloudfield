package scheduler

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

type testPoints struct {
	points []artifact.Point
	StatePointStore
}

func (p testPoints) StatePoints(context.Context, domain.RunID) ([]artifact.Point, error) {
	return p.points, nil
}

func TestMissingStateRestoresTheNewestReadablePoint(t *testing.T) {
	ctx := t.Context()
	data := t.TempDir()
	store, err := artifact.OpenLocal(data)
	if err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{ID: "run-a", VMGeneration: 2}
	c := artifact.Capture{Run: run.ID, Generation: 1, Wake: 1, At: time.Now()}
	save := func(r io.Reader) artifact.Point {
		p, saveErr := store.SaveState(ctx, c, []string{"agent/state"}, r)
		if saveErr != nil {
			t.Fatal(saveErr)
		}
		return p
	}
	older := save(strings.NewReader("older"))
	c.Wake++
	c.At = c.At.Add(time.Minute)
	bad := save(strings.NewReader("newer"))
	bad.Disk[0]++
	s := &Scheduler{cfg: Config{StateObjects: store, StatePoints: testPoints{points: []artifact.Point{bad, older}}, StateDir: data}}
	if err = s.restoreMissingState(ctx, run); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.vmDatabasesRoot(), string(run.ID), "disk.img")
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "older" {
		t.Fatalf("restored %q, %v", got, err)
	}
	if err = os.WriteFile(path, []byte("live"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.restoreMissingState(ctx, run); err != nil {
		t.Fatal(err)
	}
	got, err = os.ReadFile(path)
	if err != nil || string(got) != "live" {
		t.Fatalf("existing disk %q, %v", got, err)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err = s.restoreMissingState(ctx, run); err == nil || !strings.Contains(err.Error(), "missing disk.img") {
		t.Fatalf("accepted a partial restore: %v", err)
	}
	if _, err = readStateDirs(filepath.Dir(path)); err != nil {
		t.Fatal(err)
	}
	// The first boot can fail between assigning directories and creating its disk.
	s.cfg.StatePoints = testPoints{}
	if err = s.restoreMissingState(ctx, run); err != nil {
		t.Fatal(err)
	}
}
