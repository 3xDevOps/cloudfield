package scheduler

import (
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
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

// A spare whose removal has not reached its VM still holds its memory, so
// the guard saves no session of a member's until that VM is destroyed.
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
	if m := e.sched.members[e.member.ID]; m != nil {
		for _, slot := range m.slots {
			if len(slot.spares) > 0 {
				return true
			}
		}
	}
	return false
}

// A launch no spare can stand in for leaves the member's kinds of launch
// as they were: the spare that was dropped is made again after it.
func TestALaunchNoSpareCanStandInForMakesTheMissingSpareAgain(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	first := e.launchClaude(t, "say pong", domain.LaunchOptions{})
	e.opened(t, first.ID)
	spare := e.cid(t, e.waitSpare(t))
	e.sched.dropSpares(t.Context(), true, nil)
	if _, err := rt.get(spare); !errors.Is(err, runtime.ErrNotFound) {
		t.Fatalf("the dropped spare's VM: %v, want it gone", err)
	}
	e.sched.launchBegan(e.member.ID)(first, nil, false)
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
	ended(first, &spareTarget{workspace: e.ws.ID, harness: "claude", permission: domain.PermissionRoot}, false)
	e.sched.mu.Lock()
	live := 0
	for _, slot := range e.sched.members[e.member.ID].slots {
		if !slot.last.IsZero() {
			live++
		}
	}
	e.sched.mu.Unlock()
	if live != 0 || e.spareStarted() {
		t.Fatalf("after the drop the member has %d targets and a spare started = %v, want neither", live, e.spareStarted())
	}
}

// A spare that still starts has no VM, so its removal frees nothing, and it
// can wait on its member's cache lock for as long as another holder keeps
// it. The guard neither counts nor waits for it: it saves the idle session.
func TestTheGuardDoesNotWaitForASpareWithNoVMYet(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	session, _ := spareAndSession(t, e, rt)
	e.sched.mu.Lock()
	slots := e.sched.members[e.member.ID].slots
	var target spareTarget
	for kind := range slots {
		target = kind
	}
	e.sched.mu.Unlock()
	// The kind of launch is forgotten with its spare until the cache lock
	// is held: the start that made the spare goes on to make the member's
	// next, which would be another of this kind.
	e.sched.DropSpares(t.Context(), e.member.ID, true)
	unlock := e.sched.cfg.Homes.LockCaches(e.member.ID)
	defer unlock()
	e.sched.mu.Lock()
	slots[target] = &spareSlot{last: time.Now()}
	e.sched.mu.Unlock()
	e.sched.goSpares(e.member.ID)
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

// guardUntilSaved runs the memory guard's check until it has saved session.
func (e *testEnv) guardUntilSaved(t *testing.T, rt *spareRuntime, session runtime.ID) {
	t.Helper()
	waitFor(t, "the guard to save the idle session", func() bool {
		e.sched.guardVMMemory(t.Context())
		return slices.Contains(rt.did(), "save "+string(session))
	})
}

// A spare whose VM is destroyed holds no memory, though the rest of its
// removal waits on its member's cache lock for as long as another holder
// keeps it. The guard does not wait for that: it saves the idle session.
func TestTheGuardDoesNotWaitForASpareWhoseVMIsGone(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	session, spare := spareAndSession(t, e, rt)
	unlock := e.sched.cfg.Homes.LockCaches(e.member.ID)
	defer unlock()
	rt.setAvailable(testFloor - 2<<30)
	e.guardUntilSaved(t, rt, session)
	if got := rt.did(); got[0] != "destroy "+string(spare) {
		t.Fatalf("the guard did %q, want the spare's VM destroyed before the idle session was saved", got)
	}
	if spares, err := e.sched.cfg.Store.ListSpareRuns(t.Context()); err != nil || len(spares) != 1 {
		t.Fatalf("spare sessions = %v, %v; want the spare's removal still waiting on the cache lock", runIDsOf(spares), err)
	}
}

// While the destroy of a spare's VM runs, the VM still holds its memory: the
// guard saves nothing and a caller that waits is held, until the destroy
// returns and no longer, whatever the rest of the removal waits on.
func TestPressureWaitsForASparesVMUntilItsDestroyReturns(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	session, spare := spareAndSession(t, e, rt)
	unlock := e.sched.cfg.Homes.LockCaches(e.member.ID)
	defer unlock()
	entered, gate := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	rt.cacheMu.Lock()
	rt.heldVM, rt.destroyGate, rt.destroyHeld = spare, gate, entered
	rt.cacheMu.Unlock()
	rt.setAvailable(testFloor - 2<<30)
	e.sched.guardVMMemory(t.Context())
	<-entered
	waited := make(chan bool, 1)
	go func() { waited <- e.sched.dropSpares(t.Context(), true, nil) }()
	for range 6 {
		e.sched.guardVMMemory(t.Context())
	}
	select {
	case <-waited:
		t.Fatal("a caller short of memory did not wait for a spare's VM while its destroy ran")
	case <-time.After(100 * time.Millisecond):
	}
	if got := rt.did(); len(got) != 0 {
		t.Fatalf("the guard did %q while the destroy of the spare's VM ran, want nothing", got)
	}
	release()
	select {
	case held := <-waited:
		if !held {
			t.Fatal("the caller that waited was told no spare held a VM")
		}
	case <-time.After(waitTimeout):
		t.Fatal("the caller still waited after the destroy of the spare's VM returned")
	}
	e.guardUntilSaved(t, rt, session)
}

// A destroy that fails has returned too. The spare's VM may still be there,
// which the log says, and the guard goes on to the idle session instead of
// standing behind a VM it cannot remove. A later supervisor pass deletes the
// spare again, as it does every removal that failed, and runs its end again.
func TestTheGuardDoesNotWaitForASpareWhoseDestroyFailed(t *testing.T) {
	t.Parallel()
	clock, advance := movableClock()
	e, rt := newSpareEnv(t, func(cfg *Config) { cfg.Now = clock })
	session, spare := spareAndSession(t, e, rt)
	e.rt.mu.Lock()
	e.rt.destroyErr = errors.New("test: destroy unavailable")
	e.rt.mu.Unlock()
	rt.setAvailable(testFloor - 2<<30)
	e.guardUntilSaved(t, rt, session)
	if _, err := rt.get(spare); err != nil {
		t.Fatalf("the spare's VM after its destroy failed: %v, want it kept", err)
	}
	e.rt.mu.Lock()
	e.rt.destroyErr = nil
	e.rt.mu.Unlock()
	waitFor(t, "the spare deletion to wait", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return len(e.sched.sparesLeft) > 0
	})
	spares, err := e.sched.cfg.Store.ListSpareRuns(t.Context())
	if err != nil || len(spares) != 1 {
		t.Fatalf("waiting spares: %v, %v", spares, err)
	}
	if err := e.sched.DeleteRun(t.Context(), spares[0].ID, ""); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("automatic delete during retry delay = %v, want it to wait", err)
	}
	advance(cleanupRetryBase)
	waitFor(t, "the spare to go once its VM can be destroyed", func() bool {
		e.sched.sweepSpares()
		e.sched.drainOne(t.Context())
		spares, err := e.sched.cfg.Store.ListSpareRuns(t.Context())
		return err == nil && len(spares) == 0
	})
	if _, err := rt.get(spare); !errors.Is(err, runtime.ErrNotFound) {
		t.Fatalf("the spare's VM after the retry: %v, want it gone", err)
	}
}

// A spare the next server kept holds its VM as one it made does, so a
// caller short of memory waits for that VM's destroy as for any spare's.
func TestTheGuardWaitsForTheVMOfASpareTheLastServerLeft(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	first := e.launchClaude(t, "say pong", domain.LaunchOptions{})
	waitItems(t, e.sched, first.ID, "the first task's turn", turnEnded("end_turn", 1))
	session, spare := e.cid(t, first.ID), e.cid(t, e.waitSpare(t))
	rt.memMu.Lock()
	rt.vm[session], rt.vm[spare] = 2<<30, 1<<30
	rt.memMu.Unlock()
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	entered := make(chan struct{})
	rt.cacheMu.Lock()
	rt.heldVM, rt.destroyGate, rt.destroyHeld = spare, gate, entered
	rt.cacheMu.Unlock()
	next := e.restartACP(t)
	waitFor(t, "the member's session adopted", func() bool { return next.acp.session(first.ID) != nil })
	waitFor(t, "the agent idle", func() bool {
		next.mu.Lock()
		defer next.mu.Unlock()
		return next.runs[first.ID] != nil && next.liveFactsLocked(next.runs[first.ID]).busy == ""
	})
	rt.setAvailable(testFloor - 2<<30)
	for range 6 {
		next.guardVMMemory(t.Context())
	}
	select {
	case <-entered:
	case <-time.After(waitTimeout):
		t.Fatal("the kept spare's destroy never began")
	}
	if slices.Contains(rt.did(), "save "+string(session)) {
		t.Fatalf("the guard saved the member's session while the kept spare's VM was not destroyed yet: %q", rt.did())
	}
	release()
	waitFor(t, "the guard to save the idle session once the spare's VM is gone", func() bool {
		next.guardVMMemory(t.Context())
		return slices.Contains(rt.did(), "save "+string(session))
	})
}

// A spare whose supervisor could not be written has no VM for a caller short
// of memory to wait on.
func TestASpareWhoseSupervisorIsNotWrittenHoldsNoVM(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	var refused atomic.Bool
	var writes atomic.Int32
	e.sched.coordination.svc.(*fakeCoordinator).failWrite = func(files map[string][]byte) error {
		if _, ok := files[coordtransport.SupervisorFileName]; !ok || writes.Add(1) == 1 {
			return nil
		}
		refused.Store(true)
		return errors.New("test: no space left on device")
	}
	e.launchClaude(t, "say pong", domain.LaunchOptions{})
	waitFor(t, "the spare to fail", func() bool {
		spares, err := e.sched.cfg.Store.ListSpareRuns(t.Context())
		return refused.Load() && err == nil && len(spares) == 0
	})
	if e.sched.dropSpares(t.Context(), false, nil) {
		t.Fatal("a spare that got no VM is counted as holding one")
	}
}
