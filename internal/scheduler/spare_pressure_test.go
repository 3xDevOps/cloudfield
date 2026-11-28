package scheduler

import (
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// holdSpareRemoval holds the removal of a spare before its VM is touched.
// entered is closed once one is held, until wait returns.
func (e *testEnv) holdSpareRemoval(wait func()) (entered <-chan struct{}) {
	held := make(chan struct{})
	var once sync.Once
	e.git.mu.Lock()
	e.git.releaseHook = func(domain.RunID) {
		once.Do(func() { close(held) })
		wait()
	}
	e.git.mu.Unlock()
	return held
}

// A spare is no session of anybody's, so the count of session VMs every
// member reads leaves it out.
func TestASpareIsInNoCountOfSessionVMs(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	spareAndSession(t, e, rt)
	if got := e.sched.VMs(); got != (domain.VMCounts{Awake: 1}) {
		t.Fatalf("session VMs beside a spare = %+v, want the member's one awake", got)
	}
}

// A launch that names no permission tier asks for the default one, as a
// template's launch does, and claims the spare a launch that named it left.
func TestALaunchWithNoTierNamedClaimsTheDefaultTiersSpare(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{Permission: domain.PermissionDefault}).ID)
	spare := e.waitSpare(t)
	if run := e.launchClaude(t, "say pong again", domain.LaunchOptions{}); run.ID != spare {
		t.Fatalf("the launch is %s, want the spare %s", run.ID, spare)
	}
}

// A server that stops does not wait for a spare's removal, which cannot end
// then: nothing finishes a session once the server stops supervising.
func TestAStoppingServerDoesNotWaitForASparesRemoval(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	spareAndSession(t, e, rt)
	entered := e.holdSpareRemoval(func() { <-e.sched.superCtx.Done() })
	e.sched.DropSpares(t.Context(), e.member.ID, false)
	<-entered
	closed := make(chan error, 1)
	go func() { closed <- e.sched.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the shutdown waited for the removal of a spare")
	}
}

// A spare whose removal has not ended still holds its memory, so the guard
// saves no session of a member's until it is gone.
func TestTheGuardSavesNothingWhileASpareIsBeingRemoved(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	session, spare := spareAndSession(t, e, rt)
	gone := make(chan struct{})
	release := sync.OnceFunc(func() { close(gone) })
	defer release()
	entered := e.holdSpareRemoval(func() { <-gone })
	rt.setAvailable(testFloor - 2<<30)
	e.sched.guardVMMemory(t.Context())
	<-entered
	e.sched.guardVMMemory(t.Context())
	if got := rt.did(); len(got) != 0 {
		t.Fatalf("the guard did %q while the spare's VM was still there, want nothing", got)
	}
	release()
	e.waitNoSpares(t)
	waitFor(t, "the spare's removal to end", func() bool { return !e.sched.dropSpares(t.Context(), false, nil) })
	e.sched.guardVMMemory(t.Context())
	if got := rt.did(); got[0] != "destroy "+string(spare) || !slices.Contains(got, "save "+string(session)) {
		t.Fatalf("the guard's check after the spare went did %q, want the idle session saved", got)
	}
}

// Disk reclaim removes spares below the reserve plus its headroom, so none
// is made there.
func TestNoSpareIsMadeBelowTheLineDiskReclaimRemovesItAt(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t, func(cfg *Config) { cfg.MinFreeBytes = 10 << 30 })
	free := uint64(10<<30) + disk.ReclaimHeadroom + startupDiskBytes
	e.sched.cfg.filesystemCapacity = func(string) (disk.Usage, error) {
		return disk.Usage{TotalBytes: 100 << 30, FreeBytes: free - 1}, nil
	}
	if _, err := e.sched.reserveSpare(t.Context()); !errors.Is(err, ErrDiskFull) {
		t.Fatalf("a spare's admission one byte below the line = %v, want %v", err, ErrDiskFull)
	}
	e.sched.cfg.filesystemCapacity = func(string) (disk.Usage, error) {
		return disk.Usage{TotalBytes: 100 << 30, FreeBytes: free}, nil
	}
	release, err := e.sched.reserveSpare(t.Context())
	if err != nil {
		t.Fatalf("a spare's admission at the line: %v", err)
	}
	release()
}

// The guard removes spares for a stall on memory, so none is made while the
// host stalls or the guard works. Not parallel: it points procRoot at a
// fake procfs.
func TestNoSpareIsMadeWhileTheHostStallsOnMemory(t *testing.T) {
	proc := t.TempDir()
	procRoot = proc
	t.Cleanup(func() { procRoot = isolatedProcRoot })
	e, rt := newSpareEnv(t)
	rt.setAvailable(20 << 30)
	admit := func() error {
		release, err := e.sched.reserveSpare(t.Context())
		if err == nil {
			release()
		}
		return err
	}
	writeMemoryStall(t, proc, "80.00")
	if err := admit(); !errors.Is(err, ErrMemoryPressure) {
		t.Fatalf("a spare's admission while the host stalls = %v, want %v", err, ErrMemoryPressure)
	}
	writeMemoryStall(t, proc, "0.00")
	if err := admit(); err != nil {
		t.Fatalf("a spare's admission once the stall eased: %v", err)
	}
	e.sched.vmMemoryMu.Lock()
	e.sched.vmMemoryLow = true
	e.sched.vmMemoryMu.Unlock()
	if err := admit(); !errors.Is(err, ErrMemoryPressure) {
		t.Fatalf("a spare's admission while the guard works = %v, want %v", err, ErrMemoryPressure)
	}
}

func (e *testEnv) spareStarted() bool {
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	m := e.sched.members[e.member.ID]
	return m != nil && m.spare != nil
}

// Only a launch a spare can stand in for leaves one: a subsession's or a
// connector's launch starts none for the launch before it.
func TestALaunchThatSetsNoTargetStartsNoSpare(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	first := e.launchClaude(t, "say pong", domain.LaunchOptions{})
	e.opened(t, first.ID)
	spare := e.cid(t, e.waitSpare(t))
	e.sched.dropSpares(t.Context(), true, nil)
	if _, err := rt.get(spare); !errors.Is(err, runtime.ErrNotFound) {
		t.Fatalf("the dropped spare's VM: %v, want it gone", err)
	}
	e.sched.launchBegan(e.member.ID)(first, nil)
	if e.spareStarted() {
		t.Fatal("a launch no spare can stand in for started a spare")
	}
	e.sched.launchBegan(e.member.ID)(first, &spareTarget{workspace: e.ws.ID, harness: "claude"})
	e.waitSpare(t)
}

// A launch that was running when its member's spares were dropped, for a
// role change or a revoked grant, leaves no spare of what the member was.
func TestALaunchThatRanThroughADropLeavesNoSpare(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	first := e.launchClaude(t, "say pong", domain.LaunchOptions{})
	e.opened(t, first.ID)
	e.waitSpare(t)
	ended := e.sched.launchBegan(e.member.ID)
	e.sched.DropSpares(t.Context(), e.member.ID, true)
	ended(first, &spareTarget{workspace: e.ws.ID, harness: "claude", permission: domain.PermissionRoot})
	e.sched.mu.Lock()
	target := e.sched.members[e.member.ID].target
	e.sched.mu.Unlock()
	if target != nil || e.spareStarted() {
		t.Fatalf("after the drop the member has target %+v and a spare started = %v, want neither", target, e.spareStarted())
	}
}

// A spare that still starts has no VM, so its removal frees nothing, and it
// can wait on its member's cache lock for as long as another holder keeps
// it. The guard neither counts nor waits for it: it saves the idle session.
func TestTheGuardDoesNotWaitForASpareWithNoVMYet(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	session, _ := spareAndSession(t, e, rt)
	e.sched.dropSpares(t.Context(), true, nil)
	unlock := e.sched.cfg.Homes.LockCaches(e.member.ID)
	defer unlock()
	e.sched.goSpare(e.member.ID)
	waitFor(t, "the spare's start to reach the cache lock", func() bool {
		spares, err := e.sched.cfg.Store.ListSpareRuns(t.Context())
		return err == nil && len(spares) == 1 && spares[0].Worktree != ""
	})
	rt.setAvailable(testFloor - 2<<30)
	for range 6 {
		e.sched.guardVMMemory(t.Context())
	}
	if got := rt.did(); !slices.Contains(got, "save "+string(session)) {
		t.Fatalf("the guard did %q while a spare with no VM waited on the cache lock, want the idle session saved", got)
	}
}
