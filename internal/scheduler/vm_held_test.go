package scheduler

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

func (e *testEnv) heldIn(run domain.RunID, after time.Duration) []string {
	return e.sched.heldAt(run, time.Now().Add(after)).Lines
}

func TestHeldTellsABrakeFreezeForAnHourAfterItEnds(t *testing.T) {
	t.Parallel()
	e, fr := newFreezeEnv(t)
	vm := e.launchVM(t, fr.memoryRuntime, acpmock.PromptWait, 1<<30)
	run := e.runOf(t, vm)
	e.brake(fr, 4<<30)
	e.brake(fr, 3<<30)
	if want := []string{"This session's VM has been frozen for 2 min: the server was running out of memory. It carries on by itself once memory is free again."}; !slices.Equal(e.heldIn(run, 2*time.Minute), want) {
		t.Fatalf("frozen: lines = %q, want %q", e.heldIn(run, 2*time.Minute), want)
	}

	e.sched.vmFreezes.mu.Lock()
	e.sched.vmFreezes.since[vm] = time.Now().Add(-12*time.Minute - 5*time.Second)
	e.sched.vmFreezes.mu.Unlock()
	e.brake(fr, 4<<30)
	if len(fr.Frozen()) != 0 {
		t.Fatalf("still frozen: %v", fr.Frozen())
	}
	if want := []string{"This session's VM was frozen for 12 min, until 3 min ago: the server was running out of memory."}; !slices.Equal(e.heldIn(run, 3*time.Minute), want) {
		t.Fatalf("thawed: lines = %q, want %q", e.heldIn(run, 3*time.Minute), want)
	}
	if lines := e.heldIn(run, time.Hour); len(lines) != 0 {
		t.Fatalf("an hour after the thaw: lines = %q, want none", lines)
	}
	waitFor(t, "the freeze's seconds counted", func() bool {
		counts, err := e.db.CapacityCounts(t.Context(), time.Now().Add(-time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(counts, func(c domain.CapacityCount) bool { return c.Kind == domain.CapacityFreeze && c.Op == opThawed })
		return i >= 0 && counts[i].Count == 1 && counts[i].Waited >= 12*time.Minute && counts[i].Waited < 13*time.Minute
	})
}

// A freeze the guard makes only to save is no brake freeze; the save is
// told while the VM sleeps and for an hour after it woke.
func TestHeldTellsASaveForMemoryButNotItsFreeze(t *testing.T) {
	t.Parallel()
	e, fr := newFreezeEnv(t)
	vm := e.launchVM(t, fr.memoryRuntime, acpmock.PromptWait, 3<<30)
	run := e.runOf(t, vm)
	fr.saveMu.Lock()
	fr.saving, fr.release = make(chan struct{}), make(chan struct{})
	fr.saveMu.Unlock()
	fr.setAvailable(3 << 30)
	guarded := make(chan struct{})
	go func() {
		defer close(guarded)
		e.guard(t)
	}()
	<-fr.saving
	frozen, during := slices.Contains(fr.Frozen(), vm), e.heldIn(run, 0)
	close(fr.release)
	<-guarded
	if !frozen || len(during) != 0 {
		t.Fatalf("during a freeze to save: frozen %v, lines = %q, want none", frozen, during)
	}
	if !fr.isSaved(vm) || !e.asleep(run) {
		t.Fatal("the guard did not save the working VM")
	}
	if want := []string{"This session's VM was saved to disk 4 min ago: the server was running out of memory. It wakes on its own once memory is free again."}; !slices.Equal(e.heldIn(run, 4*time.Minute), want) {
		t.Fatalf("asleep: lines = %q, want %q", e.heldIn(run, 4*time.Minute), want)
	}

	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	entry.asleepSince, entry.memorySavedAt = entry.asleepSince.Add(-10*time.Minute), entry.memorySavedAt.Add(-10*time.Minute)
	e.sched.mu.Unlock()
	fr.setAvailable(16 << 30)
	e.guard(t)
	if e.asleep(run) {
		t.Fatal("the guard did not wake the VM once memory was back")
	}
	lines := e.heldIn(run, 2*time.Minute)
	if want := []string{"This session's VM was saved to disk for memory for 10 min, until 2 min ago."}; !slices.Equal(lines, want) {
		t.Fatalf("woken: lines = %q, want %q", lines, want)
	}
	if lines := e.heldIn(run, time.Hour); len(lines) != 0 {
		t.Fatalf("an hour after the wake: lines = %q, want none", lines)
	}
	e.sched.vmFreezes.mu.Lock()
	defer e.sched.vmFreezes.mu.Unlock()
	if len(e.sched.vmFreezes.since)+len(e.sched.vmFreezes.last) != 0 {
		t.Fatalf("the freeze to save was recorded as a brake freeze: %v %v", e.sched.vmFreezes.since, e.sched.vmFreezes.last)
	}
}

// A brake freeze that ends in a save is told ended, and the VM saved.
func TestHeldTellsAFrozenVMSavedAsItStood(t *testing.T) {
	t.Parallel()
	e, fr := newFreezeEnv(t)
	vm := e.launchVM(t, fr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, vm)
	e.brake(fr, 4<<30)
	e.brake(fr, 3<<30)
	e.guard(t)
	if !fr.isSaved(vm) {
		t.Fatal("the guard did not save the frozen VM")
	}
	lines := e.heldIn(run, time.Minute)
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "This session's VM was frozen for ") ||
		!strings.HasSuffix(lines[0], ", until 1 min ago: the server was running out of memory.") ||
		lines[1] != "This session's VM was saved to disk 1 min ago: the server was running out of memory. It wakes on its own once memory is free again." {
		t.Fatalf("saved frozen: lines = %q", lines)
	}
}

func TestAwakeVMTimeIsCountedFromTheVMTick(t *testing.T) {
	t.Parallel()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var awake awakeTime
	start := time.Now()
	for i := range 13 {
		c := domain.VMCounts{Awake: 2, Frozen: 1, Saved: 4}
		if i > 6 {
			c = domain.VMCounts{Awake: 1, Paused: 3}
		}
		sum, due := awake.add(c, start.Add(time.Duration(i)*vmCountEvery))
		if due != (i == 12) {
			t.Fatalf("tick %d: due %v", i, due)
		}
		if due {
			countAwake(t.Context(), db, sum, start)
		}
	}
	// A count five minutes late credits the one VM that was there before
	// it, not the ten it finds.
	if sum, due := awake.add(domain.VMCounts{Awake: 10}, start.Add(6*time.Minute)); !due || sum != 5*time.Minute {
		t.Fatalf("a late count: %v, due %v; want the one VM counted before it, for five minutes", sum, due)
	}
	counts, err := db.CapacityCounts(t.Context(), start.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(counts) != 1 || counts[0].Kind != domain.CapacityVMTime || counts[0].Op != opAwake || counts[0].Waited != 2*time.Minute {
		t.Fatalf("counts = %+v, want vm-time awake 120 s: three VMs for 30 s, then one for 30 s", counts)
	}
}
