package scheduler

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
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
	e := newTestEnv(t, nil)
	var free atomic.Uint64
	free.Store(80 << 30)
	setFreeBytes(e, &free)
	cache := writeCacheFixture(t, e, e.member.ID, "runs", 4096)
	e.sched.reclaimDisk(t.Context(), "")
	requireCacheExists(t, cache, true)
}

func TestReclaimDiskIgnoresAFloorLargerThanTheDisk(t *testing.T) {
	e := newTestEnv(t, nil)
	e.sched.cfg.MinFreeBytes = 200 << 30
	useLedger(e.sched, 0)
	var free atomic.Uint64
	free.Store(50 << 30)
	setFreeBytes(e, &free)
	cache := writeCacheFixture(t, e, e.member.ID, "runs", 4096)
	e.sched.reclaimDisk(t.Context(), "")
	requireCacheExists(t, cache, true)
}

// Reclaim starts once a filesystem is 85% full: it frees what nobody loses,
// then the checkout disks kept for the next launch.
func TestReclaimDiskRunsByWatermarks(t *testing.T) {
	dropped := 0
	e := newTestEnv(t, func(cfg *Config) {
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
	var free atomic.Uint64
	free.Store(16 << 30)
	setFreeBytes(e, &free)
	e.sched.reclaimDisk(t.Context(), "")
	if _, err := os.Stat(scratch); err != nil || dropped != 0 {
		t.Fatalf("reclaim ran on a filesystem 84%% full: scratch %v, kept checkout disks dropped %d times", err, dropped)
	}
	free.Store(14 << 30)
	e.sched.reclaimDisk(t.Context(), "")
	if _, err := os.Stat(scratch); !os.IsNotExist(err) || dropped != 1 {
		t.Fatalf("reclaim on a filesystem 86%% full: scratch %v, kept checkout disks dropped %d times; want both gone", err, dropped)
	}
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

func TestReclaimDiskStopsOnceTheKeptCheckoutDisksAreEnough(t *testing.T) {
	var free atomic.Uint64
	e := newTestEnv(t, func(cfg *Config) {
		cfg.Runtime = &keptDiskRuntime{fakeRuntime: cfg.Runtime.(*fakeRuntime), dropped: func() { free.Store(80 << 30) }}
	})
	free.Store(1 << 30)
	setFreeBytes(e, &free)
	cache := writeCacheFixture(t, e, e.member.ID, "runs", 4096)
	e.sched.reclaimDisk(t.Context(), "")
	if free.Load() != 80<<30 {
		t.Fatal("reclaim below the floor kept the prepared checkout disks")
	}
	requireCacheExists(t, cache, true)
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
