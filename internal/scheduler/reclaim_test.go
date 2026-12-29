package scheduler

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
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

// asleepACP launches an Enhanced session and puts it to sleep once its
// task's turn ended, then waits for the sleep to let go of the session's
// lifecycle lock, under which disk reclaim skips it.
func (e *testEnv) asleepACP(t *testing.T) domain.RunID {
	t.Helper()
	run := e.launchACP(t, "say pong").ID
	waitItems(t, e.sched, run, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run)
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	e.sched.mu.Unlock()
	entry.lifecycleMu.Lock()
	entry.lifecycleMu.Unlock() //nolint:staticcheck // only waits for the holder
	return run
}

func releasesDue(s *Scheduler) map[domain.RunID]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	due := map[domain.RunID]bool{}
	for id, e := range s.runs {
		if e.releaseDue != "" {
			due[id] = true
		}
	}
	return due
}

// Below the reclaim line the host sweep drops saved memory first, longest
// asleep first and whatever the agent, and stops once that is enough. Only a
// filesystem still short after every saved memory went gets a sandbox
// marked due for release.
func TestTheHostSweepDropsSavedMemoryBeforeItMarksSandboxesDue(t *testing.T) {
	t.Parallel()
	e, _, sr := newSaveEnv(t, false)
	older, newer := e.asleepACP(t), e.asleepACP(t)
	olderCID, newerCID := e.cid(t, older), e.cid(t, newer)
	e.sched.cfg.filesystemCapacity = func(string) (disk.Usage, error) {
		free := uint64(80 << 30)
		if sr.isSaved(olderCID) && sr.isSaved(newerCID) {
			free = 512 << 20
		}
		return disk.Usage{TotalBytes: 100 << 30, FreeBytes: free}, nil
	}
	e.sched.reclaimDisk(t.Context(), "")
	if sr.isSaved(olderCID) || !sr.isSaved(newerCID) || len(releasesDue(e.sched)) != 0 {
		t.Fatalf("with one saved memory enough: older saved %t, newer saved %t, due %v; want only the older's memory dropped and nothing due",
			sr.isSaved(olderCID), sr.isSaved(newerCID), releasesDue(e.sched))
	}

	var free atomic.Uint64
	free.Store(512 << 20)
	setFreeBytes(e, &free)
	e.sched.reclaimDisk(t.Context(), "")
	if due := releasesDue(e.sched); sr.isSaved(newerCID) || !maps.Equal(due, map[domain.RunID]bool{older: true}) {
		t.Fatalf("with every saved memory not enough: newer saved %t, due %v; want its memory dropped, then the session asleep longest due",
			sr.isSaved(newerCID), due)
	}
}

// Below the reclaim line the host sweep frees caches nobody holds before any
// saved memory, and keeps the memory once that is enough.
func TestTheHostSweepFreesCachesBeforeSavedMemory(t *testing.T) {
	t.Parallel()
	e, _, sr := newSaveEnv(t, false)
	run := e.asleepACP(t)
	cid := e.cid(t, run)
	cache := writeCacheFixture(t, e, e.member.ID, memberhome.CachePoolTerminal, 4096)
	e.sched.cfg.filesystemCapacity = func(string) (disk.Usage, error) {
		free := uint64(80 << 30)
		if _, err := os.Stat(cache); err == nil {
			free = 512 << 20
		}
		return disk.Usage{TotalBytes: 100 << 30, FreeBytes: free}, nil
	}
	e.sched.reclaimDisk(t.Context(), "")
	requireCacheExists(t, cache, false)
	if !sr.isSaved(cid) {
		t.Fatal("the host sweep dropped saved memory when removing an unused cache was enough")
	}
}

// An image only a stopped terminal held goes in the same pass that removes
// that terminal, before any sandbox is marked due for release.
func TestTheHostSweepRemovesTheImageAStoppedTerminalHeld(t *testing.T) {
	t.Parallel()
	e, _, _ := newSaveEnv(t, false, func(cfg *Config) {
		cfg.Runtime = cacheEnvironmentSaveRuntime{cfg.Runtime.(*saveRuntime)}
	})
	e.asleepACP(t)
	if _, err := e.sched.EnsureTerminal(t.Context(), e.member.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.StopTerminal(t.Context(), e.member.ID); err != nil {
		t.Fatal(err)
	}
	terminal, err := e.rt.FindByCreationKey(t.Context(), terminalCreationKey(e.member.ID))
	if err != nil {
		t.Fatal(err)
	}
	const held = "sha256:held"
	e.rt.mu.Lock()
	e.rt.untagged = map[string]string{held: terminalCreationKey(e.member.ID)}
	e.rt.destroyHook = func(id runtime.ID) {
		if id == terminal {
			e.rt.holdImage(held, false)
		}
	}
	e.rt.mu.Unlock()
	e.rt.holdImage(held, true)
	e.sched.cfg.filesystemCapacity = func(string) (disk.Usage, error) {
		free := uint64(80 << 30)
		if e.rt.hasImage(held) {
			free = 512 << 20
		}
		return disk.Usage{TotalBytes: 100 << 30, FreeBytes: free}, nil
	}
	e.sched.reclaimDisk(t.Context(), "")
	if due := releasesDue(e.sched); e.rt.hasImage(held) || len(due) != 0 {
		t.Fatalf("image kept %t, due %v; want the image the stopped terminal held removed and nothing due", e.rt.hasImage(held), due)
	}
}

// cacheEnvironmentSaveRuntime reads an image's cache settings, as Docker and
// the VM runtime do, so the pressure sweep reaches a member's images.
type cacheEnvironmentSaveRuntime struct{ *saveRuntime }

func (cacheEnvironmentSaveRuntime) ImageCacheEnvironment(context.Context, string) (map[string]string, error) {
	return map[string]string{}, nil
}

// The host sweep marks one sandbox at a time: the largest sleeping one,
// before one asleep longer and whatever its clock, past a larger one whose
// saved memory holds a turn.
func TestTheHostSweepMarksTheLargestIdleSandboxFirst(t *testing.T) {
	t.Parallel()
	var rt *savedDiskRuntime
	e, _, _ := newSaveEnv(t, false, func(cfg *Config) {
		sr := cfg.Runtime.(*saveRuntime)
		rt = &savedDiskRuntime{saveRuntime: sr, disks: &diskRuntime{acpRuntime: sr.acpRuntime, use: map[runtime.ID]int64{}, held: map[runtime.ID]bool{}}}
		cfg.Runtime = rt
	})
	small, large, working := e.asleepACP(t), e.asleepACP(t), e.asleepACP(t)
	rt.disks.mu.Lock()
	rt.disks.use[e.cid(t, small)], rt.disks.use[e.cid(t, large)], rt.disks.use[e.cid(t, working)] = 1<<30, 4<<30, 8<<30
	rt.disks.mu.Unlock()
	e.sched.mu.Lock()
	e.sched.runs[working].memorySaved = 1 << 20
	e.sched.mu.Unlock()
	var free atomic.Uint64
	free.Store(512 << 20)
	setFreeBytes(e, &free)
	e.sched.reclaimDisk(t.Context(), "")
	if due := releasesDue(e.sched); !maps.Equal(due, map[domain.RunID]bool{large: true}) {
		t.Fatalf("sandboxes due %v, want only the largest one nothing holds, %s", due, large)
	}
}

// A launch refused for disk does not wait for the release its reclaim
// marked due: it is refused at once and says what cleanup does, and the
// release runs off the request, from the supervisor's pass.
func TestAdmissionDoesNotWaitForARelease(t *testing.T) {
	t.Parallel()
	e, _, _ := newSaveEnv(t, false)
	run := e.asleepACP(t)
	var free atomic.Uint64
	free.Store(512 << 20)
	setFreeBytes(e, &free)
	_, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "a new session", "fake", domain.LaunchACP)
	if !errors.Is(err, ErrDiskFull) || !strings.Contains(err.Error(), "disk cleanup is saving the work of a sleeping session and removing its sandbox") {
		t.Fatalf("a launch below the reclaim line = %v, want %v saying a sandbox is being released", err, ErrDiskFull)
	}
	if state := e.sched.Sandbox(run); !releasesDue(e.sched)[run] || state.State != protocol.SandboxAsleep {
		t.Fatalf("after the refusal the sleeping session is due %t with its sandbox %+v; want it due and its sandbox still asleep", releasesDue(e.sched)[run], state)
	}
	e.sched.releaseIdle(t.Context())
	waitFor(t, "the marked sandbox released", func() bool { return e.sched.Sandbox(run).State == protocol.SandboxNone })
}
