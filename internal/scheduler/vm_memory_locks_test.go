package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// lockedVMs gives freezeRuntime the marker each VM's file service keeps,
// a read of it that fails, and a VM whose every save fails.
type lockedVMs struct {
	*freezeRuntime
	lockMu   sync.Mutex
	held     map[runtime.ID]bool
	readErr  map[runtime.ID]error
	reads    int
	failSave runtime.ID
	failed   int
}

func (r *lockedVMs) HoldsHomeLock(id runtime.ID) (bool, error) {
	r.lockMu.Lock()
	defer r.lockMu.Unlock()
	r.reads++
	if err := r.readErr[id]; err != nil {
		return false, err
	}
	return r.held[id] && slices.Contains(r.Frozen(), id), nil
}

func (r *lockedVMs) Save(ctx context.Context, id runtime.ID) error {
	r.lockMu.Lock()
	fail := id == r.failSave
	if fail {
		r.failed++
	}
	r.lockMu.Unlock()
	if fail {
		return errors.New("cannot save VM: the snapshot failed")
	}
	return r.freezeRuntime.Save(ctx, id)
}

func newLockEnv(t *testing.T) (*testEnv, *lockedVMs) {
	t.Helper()
	var lr *lockedVMs
	e, _ := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime {
		lr = &lockedVMs{freezeRuntime: &freezeRuntime{memoryRuntime: mr, savedFrozen: map[runtime.ID]bool{}}, held: map[runtime.ID]bool{}, readErr: map[runtime.ID]error{}}
		return lr
	})
	return e, lr
}

func (r *lockedVMs) launch(t *testing.T, e *testEnv, task string, memory uint64) runtime.ID {
	t.Helper()
	return e.launchVM(t, r.memoryRuntime, task, memory)
}

// hold sets cid's marker to say it holds a home file lock.
func (r *lockedVMs) hold(_ *testing.T, cid runtime.ID) {
	r.lockMu.Lock()
	defer r.lockMu.Unlock()
	r.held[cid] = true
}

// frozenFor dates the brake's freeze of each VM d ago.
func (e *testEnv) frozenFor(d time.Duration, cids ...runtime.ID) {
	e.sched.vmFreezes.mu.Lock()
	defer e.sched.vmFreezes.mu.Unlock()
	for _, cid := range cids {
		e.sched.vmFreezes.since[cid] = time.Now().Add(-d)
	}
}

func TestTheMemoryGuardSavesAVMFrozenWithAHomeLockFirstOncePastTheLease(t *testing.T) {
	e, lr := newLockEnv(t)
	// In the usual order, the longest idle first: oldest, idle, holderA,
	// holderB.
	oldest := lr.launch(t, e, "say pong", 1<<30)
	idle := lr.launch(t, e, "say pong", 1<<30)
	holderA := lr.launch(t, e, "say pong", 1<<30)
	holderB := lr.launch(t, e, "say pong", 1<<30)
	lr.hold(t, holderA)
	lr.hold(t, holderB)
	e.brake(lr.freezeRuntime, 4<<30)
	e.brake(lr.freezeRuntime, 3<<30)
	if len(lr.Frozen()) != 4 {
		t.Fatalf("the brake froze %v, want all four VMs", lr.Frozen())
	}

	e.frozenFor(frozenLockLimit-time.Second, oldest, idle, holderA, holderB)
	e.guard(t)
	if !lr.isSaved(oldest) || lr.isSaved(holderA) || lr.isSaved(holderB) {
		t.Fatalf("within the lease the guard saved oldest %v, holderA %v, holderB %v; want the longest idle VM, as before", lr.isSaved(oldest), lr.isSaved(holderA), lr.isSaved(holderB))
	}
	e.frozenFor(frozenLockLimit, idle, holderA)
	e.frozenFor(frozenLockLimit+time.Minute, holderB)
	e.guard(t)
	if !lr.isSaved(holderB) || !lr.foundFrozen(holderB) || lr.isSaved(holderA) || lr.isSaved(idle) {
		t.Fatalf("past the lease the guard saved holderB %v (frozen %v), holderA %v, idle %v; want the holder frozen longest first, as it stood",
			lr.isSaved(holderB), lr.foundFrozen(holderB), lr.isSaved(holderA), lr.isSaved(idle))
	}
	e.guard(t)
	if !lr.isSaved(holderA) || lr.isSaved(idle) {
		t.Fatalf("the next check saved holderA %v, idle %v; want the other holder before the VM that holds no lock", lr.isSaved(holderA), lr.isSaved(idle))
	}
}

// With no VM holding a lock the guard's order is the one memoryCandidates
// gives, closed and asleep, then idle, then the rest by memory, though the
// lock table was read.
func TestTheMemoryGuardKeepsItsOrderWhenNoFrozenVMHoldsALock(t *testing.T) {
	e, lr := newLockEnv(t)
	idleOld := lr.launch(t, e, "say pong", 1<<30)
	idleNew := lr.launch(t, e, "say pong", 1<<30)
	small := lr.launch(t, e, acpmock.PromptWait, 1<<30)
	large := lr.launch(t, e, acpmock.PromptWait, 2<<30)
	e.brake(lr.freezeRuntime, 4<<30)
	e.brake(lr.freezeRuntime, 3<<30)
	e.frozenFor(time.Hour, idleOld, idleNew, small, large)

	e.sched.vmMemoryMu.Lock()
	candidates := e.sched.memoryCandidates(t.Context())
	want := make([]runtime.ID, len(candidates))
	for i, c := range candidates {
		want[i] = c.cid
	}
	var got []runtime.ID
	for _, c := range e.sched.lockHoldersFirst(slices.Clone(candidates), true) {
		got = append(got, c.cid)
	}
	e.sched.vmMemoryMu.Unlock()
	if !slices.Equal(want, []runtime.ID{idleOld, idleNew, large, small}) || !slices.Equal(got, want) {
		t.Fatalf("order without a lock = %v, memoryCandidates %v; want %v", got, want, []runtime.ID{idleOld, idleNew, large, small})
	}
	lr.lockMu.Lock()
	reads := lr.reads
	lr.lockMu.Unlock()
	if reads == 0 {
		t.Fatal("the guard did not look for the frozen VMs' monitors")
	}

	// A holder whose agent works moves only when working VMs are saved,
	// and one no longer frozen does not move.
	lr.hold(t, small)
	e.sched.vmMemoryMu.Lock()
	working := e.sched.lockHoldersFirst(slices.Clone(candidates), true)[0].cid
	idleOnly := e.sched.lockHoldersFirst(slices.Clone(candidates), false)[0].cid
	if err := lr.Thaw(small); err != nil {
		t.Fatal(err)
	}
	thawed := e.sched.lockHoldersFirst(slices.Clone(candidates), true)[0].cid
	e.sched.vmMemoryMu.Unlock()
	if working != small || idleOnly != idleOld || thawed != idleOld {
		t.Fatalf("first with a working holder: saving working VMs %s, idle ones %s, once thawed %s; want %s, %s, %s", working, idleOnly, thawed, small, idleOld, idleOld)
	}
	e.guard(t)
	if !lr.isSaved(idleOld) || lr.isSaved(idleNew) {
		t.Fatal("the guard did not save the longest idle VM first")
	}
}

// A lock holder the guard leaves out, or cannot save for want of disk,
// stays where it is, and the guard saves the next VM in its order.
func TestTheMemoryGuardsExclusionsStillLeaveOutALockHolder(t *testing.T) {
	for _, tc := range []struct {
		name    string
		memory  uint64
		exclude func(*testEnv, *supervised)
	}{
		{"failed within the retry window", 1 << 30, func(e *testEnv, entry *supervised) {
			e.sched.mu.Lock()
			entry.saveFailedAt = time.Now().UTC()
			e.sched.mu.Unlock()
		}},
		{"background", 1 << 30, func(e *testEnv, entry *supervised) {
			e.sched.mu.Lock()
			entry.launchMode = domain.LaunchHeadless
			e.sched.mu.Unlock()
		}},
		// 7 GiB free of 100 keeps 5: 1 GiB fits, 4 do not.
		{"no room on disk", 4 << 30, func(e *testEnv, _ *supervised) {
			var free atomic.Uint64
			free.Store(7 << 30)
			setFreeBytes(e, &free)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, lr := newLockEnv(t)
			first := lr.launch(t, e, "say pong", 1<<30)
			holder := lr.launch(t, e, "say pong", tc.memory)
			lr.hold(t, holder)
			e.brake(lr.freezeRuntime, 4<<30)
			e.brake(lr.freezeRuntime, 3<<30)
			e.frozenFor(time.Hour, first, holder)
			run := e.runOf(t, holder)
			e.sched.mu.Lock()
			entry := e.sched.runs[run]
			e.sched.mu.Unlock()
			tc.exclude(e, entry)

			e.guard(t)
			if lr.isSaved(holder) || !slices.Contains(lr.Frozen(), holder) || !lr.isSaved(first) {
				t.Fatalf("the guard saved holder %v (still frozen %v), first %v; want the holder left untouched and the next VM saved", lr.isSaved(holder), slices.Contains(lr.Frozen(), holder), lr.isSaved(first))
			}
		})
	}
}

// A lock holder whose save fails is tried once and then left out for
// memorySaveRetry, as any VM; the check it failed in saves the next VM.
func TestALockHolderWhoseSaveFailsHoldsUpNoOtherSave(t *testing.T) {
	e, lr := newLockEnv(t)
	first := lr.launch(t, e, "say pong", 1<<30)
	second := lr.launch(t, e, "say pong", 1<<30)
	holder := lr.launch(t, e, "say pong", 1<<30)
	lr.hold(t, holder)
	lr.failSave = holder
	e.brake(lr.freezeRuntime, 4<<30)
	e.brake(lr.freezeRuntime, 3<<30)
	e.frozenFor(time.Hour, first, second, holder)

	e.guard(t)
	if !lr.isSaved(first) || lr.isSaved(second) {
		t.Fatalf("after the holder's save failed the check saved first %v, second %v; want the next VM", lr.isSaved(first), lr.isSaved(second))
	}
	e.brake(lr.freezeRuntime, 4<<30)
	e.brake(lr.freezeRuntime, 3<<30)
	e.frozenFor(time.Hour, holder)
	e.guard(t)
	lr.lockMu.Lock()
	failed := lr.failed
	lr.lockMu.Unlock()
	if !lr.isSaved(second) || failed != 1 {
		t.Fatalf("the next check saved second %v after %d tries of the holder; want it saved and one try", lr.isSaved(second), failed)
	}
}

// A marker read that fails counts as no lock, and is logged once for each
// VM until a read of it succeeds.
func TestAFailedMarkerReadLeavesTheGuardsOrderAndLogsOncePerVM(t *testing.T) {
	logs := captureLog(t)
	e, lr := newLockEnv(t)
	first := lr.launch(t, e, "say pong", 1<<30)
	second := lr.launch(t, e, "say pong", 1<<30)
	holder := lr.launch(t, e, "say pong", 1<<30)
	lr.hold(t, holder)
	readErr := errors.New("vm runtime: read whether VM test holds a home file lock: home-locks has mode 100644")
	lr.lockMu.Lock()
	lr.readErr[holder] = readErr
	lr.readErr[second] = readErr
	lr.lockMu.Unlock()
	e.brake(lr.freezeRuntime, 4<<30)
	e.brake(lr.freezeRuntime, 3<<30)
	e.frozenFor(time.Hour, first, second, holder)

	const msg = "scheduler: memory guard: read whether a frozen VM holds a home file lock; saving it in the usual order"
	count := func() int {
		logs.mu.Lock()
		defer logs.mu.Unlock()
		return strings.Count(logs.buf.String(), msg)
	}
	e.guard(t)
	e.guard(t)
	if !lr.isSaved(first) || !lr.isSaved(second) || lr.isSaved(holder) {
		t.Fatalf("with the reads failing the guard saved first %v, second %v, holder %v; want the usual order", lr.isSaved(first), lr.isSaved(second), lr.isSaved(holder))
	}
	logs.mu.Lock()
	logged := logs.buf.String()
	logs.mu.Unlock()
	if n := count(); n != 2 || !strings.Contains(logged, "mode 100644") || !strings.Contains(logged, string(holder)) {
		t.Fatalf("two VMs' failed reads over two checks were logged %d times, want once each with the error:\n%s", n, logged)
	}
	third := lr.launch(t, e, "say pong", 1<<30)
	e.brake(lr.freezeRuntime, 4<<30)
	e.brake(lr.freezeRuntime, 3<<30)
	e.frozenFor(time.Hour, third, holder)
	lr.lockMu.Lock()
	delete(lr.readErr, holder)
	lr.lockMu.Unlock()
	e.guard(t)
	if !lr.isSaved(holder) || lr.isSaved(third) {
		t.Fatalf("once its marker reads, the guard saved holder %v, third %v; want the holder first", lr.isSaved(holder), lr.isSaved(third))
	}
	if n := count(); n != 2 {
		t.Fatalf("the failed reads were logged %d times in all, want 2", n)
	}

	// A VM whose read fails again after one succeeded is logged again.
	order := func(fail bool) {
		lr.lockMu.Lock()
		lr.readErr[third] = nil
		if fail {
			lr.readErr[third] = readErr
		}
		lr.lockMu.Unlock()
		e.sched.vmMemoryMu.Lock()
		defer e.sched.vmMemoryMu.Unlock()
		e.sched.lockHoldersFirst(e.sched.memoryCandidates(t.Context()), true)
	}
	order(true)
	order(true)
	order(false)
	order(true)
	if n := count(); n != 4 {
		t.Fatalf("third's reads failing, failing, succeeding and failing were logged %d times in all, want 4", n)
	}
}

// A VM that a check does not read, a working one in a check that saves
// only idle VMs, keeps its failed read until one succeeds, and loses it
// once its run is gone.
func TestAFailedMarkerReadIsLoggedOnceAcrossChecksThatSkipTheVM(t *testing.T) {
	logs := captureLog(t)
	e, lr := newLockEnv(t)
	busy := lr.launch(t, e, acpmock.PromptWait, 1<<30)
	lr.hold(t, busy)
	e.brake(lr.freezeRuntime, 4<<30)
	e.brake(lr.freezeRuntime, 3<<30)
	e.frozenFor(time.Hour, busy)
	lr.lockMu.Lock()
	lr.readErr[busy] = errors.New("vm runtime: read whether VM test holds a home file lock: home-locks has mode 100644")
	lr.lockMu.Unlock()

	order := func(candidates []memoryCandidate, working bool) {
		e.sched.vmMemoryMu.Lock()
		defer e.sched.vmMemoryMu.Unlock()
		e.sched.lockHoldersFirst(candidates, working)
	}
	e.sched.vmMemoryMu.Lock()
	candidates := e.sched.memoryCandidates(t.Context())
	e.sched.vmMemoryMu.Unlock()
	if len(candidates) != 1 || candidates[0].cid != busy || candidates[0].idle {
		t.Fatalf("candidates = %+v, want the working VM %s alone", candidates, busy)
	}
	for _, working := range []bool{true, false, true, false, true} {
		order(slices.Clone(candidates), working)
	}
	lr.lockMu.Lock()
	reads := lr.reads
	lr.lockMu.Unlock()
	logs.mu.Lock()
	logged := strings.Count(logs.buf.String(), "scheduler: memory guard: read whether a frozen VM holds a home file lock")
	logs.mu.Unlock()
	if reads != 3 || logged != 1 {
		t.Fatalf("checks saving working, idle, working, idle and working VMs read the marker %d times and logged %d failures; want 3 reads, logged once", reads, logged)
	}

	run := e.runOf(t, busy)
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	delete(e.sched.runs, run)
	e.sched.mu.Unlock()
	order(nil, true)
	e.sched.mu.Lock()
	e.sched.runs[run] = entry
	e.sched.mu.Unlock()
	e.sched.vmMemoryMu.Lock()
	kept := len(e.sched.vmLockReadFailing)
	e.sched.vmMemoryMu.Unlock()
	if kept != 0 {
		t.Fatalf("with its run gone the guard still keeps %d failed reads, want none", kept)
	}
}
