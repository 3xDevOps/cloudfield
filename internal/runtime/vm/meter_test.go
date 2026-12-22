package vm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/vmkind"
)

type meteredGuest struct {
	helper
	slots func() ([]guest.HelperSample, error)
}

func (g meteredGuest) HelperStats(context.Context) ([]guest.HelperSample, error) {
	return g.slots()
}

func TestSessionMeters(t *testing.T) {
	h := newTeamHarness(t)
	host := &Host{e: h.engine}
	active, stopped := teamA+"-run-a", teamB+"-run-a"
	h.stoppedWithState(stopped)
	h.createStarted(active, sessionSpec(active))
	rec := mustLoad(t, h.engine, active)
	var err error
	if rec.Instance, err = newInstance(); err != nil {
		t.Fatal(err)
	}
	rec.Helpers = true
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	dir := h.engine.cgroup(active)
	if err = errors.Join(
		os.WriteFile(filepath.Join(dir, "cpu.stat"), []byte("usage_usec 902\n"), 0o600),
		os.WriteFile(filepath.Join(dir, "memory.current"), []byte("1000\n"), 0o600),
		os.WriteFile(filepath.Join(dir, "memory.stat"), []byte("inactive_file 250\n"), 0o600),
		os.WriteFile(h.engine.path(stopped, dataDisk), make([]byte, 1<<16), 0o600),
	); err != nil {
		t.Fatal(err)
	}
	calls := 0
	g := meteredGuest{helper: h.guest(active), slots: func() ([]guest.HelperSample, error) {
		calls++
		return []guest.HelperSample{{Run: "run-b"}, {Run: "run-c"}}, nil
	}}
	h.engine.dial = func(string) (helper, error) { return g, nil }
	meters, err := host.SessionMeters(t.Context())
	if err != nil || len(meters) != 2 || calls != 0 {
		t.Fatalf("meters = %+v, %v, guest calls %d", meters, err, calls)
	}
	a, b := meters[0], meters[1]
	if a.VM.Key != active || !a.VM.UnitActive || b.VM.Key != stopped || b.VM.UnitActive {
		t.Fatalf("meters = %+v", meters)
	}
	use, err := b.Read(t.Context())
	if err != nil || use.CPUUsec != nil || use.MemoryBytes != nil || use.Helpers != nil || use.DiskBytes == nil || *use.DiskBytes == 0 {
		t.Fatalf("stopped = %+v, %v", use, err)
	}
	use, err = a.Read(t.Context())
	if err != nil || use.CPUUsec == nil || *use.CPUUsec != 902 || use.MemoryBytes == nil || *use.MemoryBytes != 750 ||
		use.Helpers == nil || *use.Helpers != 2 || use.DiskBytes == nil || calls != 1 {
		t.Fatalf("active = %+v, %v, guest calls %d", use, err, calls)
	}
	g.slots = func() ([]guest.HelperSample, error) { return nil, nil }
	if use, err = a.Read(t.Context()); err != nil || use.Helpers == nil || *use.Helpers != 0 {
		t.Fatalf("no helpers = %+v, %v", use, err)
	}
	if err = errors.Join(os.Remove(filepath.Join(dir, "cpu.stat")), os.Remove(rec.Data.Path)); err != nil {
		t.Fatal(err)
	}
	g.slots = func() ([]guest.HelperSample, error) { return nil, errors.New("guest unavailable") }
	use, err = a.Read(t.Context())
	if err != nil || use.MemoryBytes == nil || *use.MemoryBytes != 750 || use.Helpers != nil || use.DiskBytes != nil || use.CPUUsec != nil {
		t.Fatalf("partial = %+v, %v", use, err)
	}
	g.slots = func() ([]guest.HelperSample, error) {
		next := *rec
		next.Instance = "replacement"
		if storeErr := h.engine.store(&next); storeErr != nil {
			t.Fatal(storeErr)
		}
		return nil, nil
	}
	for range 2 {
		if use, err = a.Read(t.Context()); !errors.Is(err, runtime.ErrNotFound) || use != (SessionUsage{}) {
			t.Fatalf("replaced = %+v, %v", use, err)
		}
	}
}

func TestSessionMetersPaused(t *testing.T) {
	h := newTeamHarness(t)
	host := &Host{e: h.engine}
	key := teamA + "-run-a"
	h.createStarted(key, sessionSpec(key))
	rec := mustLoad(t, h.engine, key)
	rec.Frozen = true
	if err := h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	meters, err := host.SessionMeters(t.Context())
	if err != nil || len(meters) != 1 || !meters[0].VM.Paused {
		t.Fatalf("paused = %+v, %v", meters, err)
	}
	if use, readErr := meters[0].Read(t.Context()); readErr != nil || use.MemoryBytes == nil {
		t.Fatalf("paused memory = %+v, %v", use, readErr)
	}
	dir := h.engine.dir(key)
	if err = os.Rename(dir, dir+".old"); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err = meters[0].Read(t.Context()); !errors.Is(err, runtime.ErrNotFound) {
		t.Fatalf("replacement directory = %v", err)
	}
	rec.Kind = vmkind.Bare
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	if meters, err = host.SessionMeters(t.Context()); err != nil || len(meters) != 0 {
		t.Fatalf("bare VM = %+v, %v", meters, err)
	}
}

func TestSessionMetersSkipUnfinishedCreate(t *testing.T) {
	h := newTeamHarness(t)
	host := &Host{e: h.engine}
	if err := os.MkdirAll(h.engine.dir(teamA+"-run-a"), 0o700); err != nil {
		t.Fatal(err)
	}
	key := teamB + "-run-b"
	h.createStarted(key, sessionSpec(key))
	meters, err := host.SessionMeters(t.Context())
	if err != nil || len(meters) != 1 || meters[0].VM.Key != key {
		t.Fatalf("meters beside a VM without a record = %+v, %v", meters, err)
	}
	if use, err := meters[0].Read(t.Context()); err != nil || use.MemoryBytes == nil {
		t.Fatalf("other team = %+v, %v", use, err)
	}
}
