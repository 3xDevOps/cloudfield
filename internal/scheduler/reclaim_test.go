package scheduler

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
)

func setFreeBytes(e *testEnv, free *atomic.Uint64) {
	e.sched.cfg.filesystemCapacity = func(string) (disk.Usage, error) {
		return disk.Usage{TotalBytes: 100 << 30, FreeBytes: free.Load()}, nil
	}
}

func closeRetained(t *testing.T, e *testEnv, task string) *domain.Run {
	t.Helper()
	run, _ := e.launchFake(t, task)
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunMerged)
	return run
}

func TestReclaimDiskLeavesDataAboveTarget(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) { cfg.RunContainerTTL = time.Hour })
	run := closeRetained(t, e, "healthy host")
	var free atomic.Uint64
	free.Store(80 << 30)
	setFreeBytes(e, &free)
	cache := writeCacheFixture(t, e, e.member.ID, "runs", 4096)
	e.sched.reclaimDisk(t.Context(), "")
	if e.rt.byName(string(run.ID)) == nil {
		t.Fatal("retained container removed while disk was healthy")
	}
	requireCacheExists(t, cache, true)
}

func TestReclaimDiskIgnoresAFloorLargerThanTheDisk(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) { cfg.RunContainerTTL = time.Hour })
	run := closeRetained(t, e, "unreachable floor")
	e.sched.cfg.MinFreeBytes = 200 << 30
	useLedger(e.sched, 0)
	var free atomic.Uint64
	free.Store(50 << 30)
	setFreeBytes(e, &free)
	e.sched.reclaimDisk(t.Context(), "")
	if e.rt.byName(string(run.ID)) == nil {
		t.Fatal("retained container removed toward a floor larger than the disk")
	}
}

// Reclaim starts once a filesystem is 85% full: it frees what nobody loses,
// then the checkout disks kept for the next launch, then closed sessions'
// sandboxes.
func TestReclaimDiskRunsByWatermarks(t *testing.T) {
	dropped := 0
	e := newTestEnv(t, func(cfg *Config) {
		cfg.RunContainerTTL = time.Hour
		cfg.Runtime = &keptDiskRuntime{fakeRuntime: cfg.Runtime.(*fakeRuntime), dropped: func() { dropped++ }}
	})
	scratch := filepath.Join(e.sched.scratchRoot(), "run-orphan")
	old := time.Now().Add(-2 * scratchOrphanAge)
	if err := os.MkdirAll(scratch, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(scratch, old, old); err != nil {
		t.Fatal(err)
	}
	run := closeRetained(t, e, "closed session")
	var free atomic.Uint64
	free.Store(16 << 30)
	setFreeBytes(e, &free)
	e.sched.reclaimDisk(t.Context(), "")
	if _, err := os.Stat(scratch); err != nil || dropped != 0 || e.rt.byName(string(run.ID)) == nil {
		t.Fatalf("reclaim ran on a filesystem 84%% full: scratch %v, kept checkout disks dropped %d times, sandbox kept %t",
			err, dropped, e.rt.byName(string(run.ID)) != nil)
	}
	free.Store(14 << 30)
	e.sched.reclaimDisk(t.Context(), "")
	if _, err := os.Stat(scratch); !os.IsNotExist(err) || dropped != 1 || e.rt.byName(string(run.ID)) != nil {
		t.Fatalf("reclaim on a filesystem 86%% full: scratch %v, kept checkout disks dropped %d times, sandbox kept %t; want all three gone",
			err, dropped, e.rt.byName(string(run.ID)) != nil)
	}
}

func TestReclaimDiskRemovesClosedRunContainerFirstAndStopsWhenRecovered(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) { cfg.RunContainerTTL = time.Hour })
	run := closeRetained(t, e, "closed session")
	var free atomic.Uint64
	free.Store(1 << 30)
	e.sched.cfg.filesystemCapacity = func(string) (disk.Usage, error) {
		if e.rt.byName(string(run.ID)) == nil {
			free.Store(80 << 30)
		}
		return disk.Usage{TotalBytes: 100 << 30, FreeBytes: free.Load()}, nil
	}
	cache := writeCacheFixture(t, e, e.member.ID, "runs", 4096)
	e.sched.reclaimDisk(t.Context(), "")
	if e.rt.byName(string(run.ID)) != nil {
		t.Fatal("retained container of the closed session survived reclaim")
	}
	if row, err := e.db.GetRun(t.Context(), run.ID); err != nil || row.Reason != retainedReclaimedReason {
		t.Fatalf("reclaimed run = %+v, %v; want reason %q", row, err, retainedReclaimedReason)
	}
	requireCacheExists(t, cache, true)
}

type keptDiskRuntime struct {
	*fakeRuntime
	dropped func()
}

func (r *keptDiskRuntime) SweepImages() error { return nil }

func (r *keptDiskRuntime) DropKeptCheckoutDisks() error {
	r.dropped()
	return nil
}

func TestReclaimDiskDropsKeptCheckoutDisksBeforeAClosedSession(t *testing.T) {
	var free atomic.Uint64
	e := newTestEnv(t, func(cfg *Config) {
		cfg.RunContainerTTL = time.Hour
		cfg.Runtime = &keptDiskRuntime{fakeRuntime: cfg.Runtime.(*fakeRuntime), dropped: func() { free.Store(80 << 30) }}
	})
	run := closeRetained(t, e, "closed session")
	free.Store(1 << 30)
	setFreeBytes(e, &free)
	e.sched.reclaimDisk(t.Context(), "")
	if free.Load() != 80<<30 {
		t.Fatal("reclaim below the floor kept the prepared checkout disks")
	}
	if e.rt.byName(string(run.ID)) == nil {
		t.Fatal("reclaim removed a closed session's container when dropping the kept checkout disks was enough")
	}
}

func TestReclaimDiskSkipsRunNoLongerRetained(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) { cfg.RunContainerTTL = time.Hour })
	run := closeRetained(t, e, "reopened after snapshot")
	sub := e.subscribe(t)
	var free atomic.Uint64
	free.Store(1 << 30)
	setFreeBytes(e, &free)
	e.sched.mu.Lock()
	e.sched.runs[run.ID].retained = false
	e.sched.mu.Unlock()
	e.sched.reclaimDiskLocked(t.Context(), "")
	if e.rt.byName(string(run.ID)) == nil {
		t.Fatal("container of a session that is no longer retained was removed")
	}
	for {
		select {
		case ev := <-sub.Events():
			if p, ok := ev.Payload.(events.TimelinePayload); ok && ev.RunID == run.ID && strings.Contains(p.Message, "Removed this closed session's container") {
				t.Fatalf("posted removal note: %q", p.Message)
			}
		default:
			return
		}
	}
}

func TestReclaimDiskRemovesLegacyCachesOnlyUnderPressureWhileRunIsOpen(t *testing.T) {
	e := newTestEnv(t, func(cfg *Config) { cfg.Runtime = &cacheImageRuntime{fakeRuntime: cfg.Runtime.(*fakeRuntime)} })
	e.launchFake(t, "open session")
	home, err := e.sched.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(home, ".npm", "_cacache")
	if err = os.MkdirAll(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	e.sched.sweepCaches(t.Context(), false)
	requireCacheExists(t, legacy, true)

	var free atomic.Uint64
	free.Store(1 << 30)
	setFreeBytes(e, &free)
	e.sched.reclaimDisk(t.Context(), "")
	requireCacheExists(t, legacy, false)
}
