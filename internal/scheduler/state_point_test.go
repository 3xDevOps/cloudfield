package scheduler

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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
	if err = s.restoreMissingState(ctx, run); err != nil {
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

type pointRunStore struct {
	store.Store
	run domain.Run
}

func (s pointRunStore) GetRun(context.Context, domain.RunID) (*domain.Run, error) {
	return &s.run, nil
}

type pointRuntime struct {
	runtime.Runtime
	clones int
}

func (r *pointRuntime) CloneRunningState(_ context.Context, _ runtime.ID, path string) (*os.File, uint64, error) {
	r.clones++
	f, err := os.Open(path)
	return f, 3, err
}

type recordedPoints struct {
	testPoints
}

func (p *recordedPoints) CaptureState(ctx context.Context, objects *artifact.Folder, c artifact.Capture, dirs []string, disk io.Reader) (artifact.Point, error) {
	point, err := objects.SaveState(ctx, c, dirs, disk)
	if err == nil {
		p.points = append([]artifact.Point{point}, p.points...)
	}
	return point, err
}

func TestRecoveryPointsFollowTheSessionDiskLifetime(t *testing.T) {
	ctx := t.Context()
	data := t.TempDir()
	objects, err := artifact.OpenLocal(data)
	if err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{ID: "run-a", VMGeneration: 2}
	points := &recordedPoints{}
	s := &Scheduler{cfg: Config{StateObjects: objects, StatePoints: points, StateDir: data}}
	for _, carried := range []bool{true, false} {
		dir := s.vmStateDir(run.ID, carried)
		if err = os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err = writeStateDirs(dir, []string{"agent/state"}); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "disk.img")
		if err = os.WriteFile(path, []byte(filepath.Base(dir)), 0o600); err != nil {
			t.Fatal(err)
		}
		f, openErr := os.Open(path)
		if openErr != nil {
			t.Fatal(openErr)
		}
		_, err = s.saveStatePoint(ctx, run, time.Now().UTC(), f, 3, true)
		_ = f.Close()
		if err != nil || carried && len(points.points) != 0 {
			t.Fatalf("capture carried=%t: %d points, %v", carried, len(points.points), err)
		}
		if err = os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.restoreMissingState(ctx, run); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(s.vmStateDir(run.ID, false), "disk.img"))
	if err != nil || string(got) != string(run.ID) {
		t.Fatalf("restored %q: %v", got, err)
	}
}

func TestLiveStatePointSchedule(t *testing.T) {
	data := t.TempDir()
	objects, err := artifact.OpenLocal(data)
	if err != nil {
		t.Fatal(err)
	}
	vm := &pointRuntime{}
	points := &recordedPoints{}
	run := domain.Run{ID: "session", VMGeneration: 2}
	now := time.Now()
	entry := &supervised{runID: run.ID, startedAt: now, containerID: "sandbox", status: domain.RunRunning}
	s := &Scheduler{
		cfg: Config{
			StateDir: data, StateObjects: objects, StatePoints: points,
			Runtime: vm, Store: pointRunStore{run: run},
		},
		runs: map[domain.RunID]*supervised{run.ID: entry}, superCtx: t.Context(),
	}
	dir := filepath.Join(s.vmDatabasesRoot(), string(run.ID))
	if err = os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err = writeStateDirs(dir, []string{"agent/state"}); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "disk.img"), []byte("conversation"), 0o600); err != nil {
		t.Fatal(err)
	}
	entry.spare = &spare{}
	s.queueLivePoints(now.Add(10 * time.Minute))
	s.wg.Wait()
	if vm.clones != 0 {
		t.Fatal("cloned an unclaimed spare")
	}
	entry.spare = nil
	entry.confined.Confined = true
	s.queueLivePoints(now.Add(10 * time.Minute))
	s.wg.Wait()
	if vm.clones != 0 {
		t.Fatal("cloned a sandbox scratch disk")
	}
	entry.confined.Confined = false
	s.queueLivePoints(now.Add(9 * time.Minute))
	s.wg.Wait()
	if vm.clones != 0 {
		t.Fatal("cloned before the ten minute interval")
	}
	s.queueLivePoints(now.Add(10 * time.Minute))
	s.wg.Wait()
	if vm.clones != 1 || len(points.points) != 1 {
		t.Fatalf("periodic capture: %d clones and %d points", vm.clones, len(points.points))
	}
	p := points.points[0]
	if p.Generation != 2 || p.Wake != 3 || !p.Live || p.Clean || p.Run != run.ID {
		t.Fatalf("incorrect live point: %+v", p)
	}
	turn := func() {
		s.mu.Lock()
		s.queueLivePointLocked(entry, time.Now(), true)
		s.mu.Unlock()
		s.wg.Wait()
	}
	turn()
	if vm.clones != 1 {
		t.Fatal("turn ignored the minimum interval")
	}
	points.points[0].At = now.Add(-2 * time.Minute)
	entry.paused = true
	turn()
	if vm.clones != 1 {
		t.Fatal("cloned a paused session")
	}
	entry.paused = false
	turn()
	if vm.clones != 2 || len(points.points) != 2 {
		t.Fatal("turn did not capture the awake session")
	}
}
