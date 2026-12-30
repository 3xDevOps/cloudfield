package vm

import (
	"context"
	"errors"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestOnlyAStoppedVMTakesANewMemoryLimit(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	if err := h.engine.setMemoryLimit(t.Context(), "run-a", 4<<30); err == nil || !strings.Contains(err.Error(), "only a stopped VM") {
		t.Fatalf("a new memory limit for a running VM = %v, want it refused", err)
	}
	if err := h.engine.stop(t.Context(), "run-a", time.Second); err != nil {
		t.Fatal(err)
	}
	original := mustLoad(t, h.engine, "run-a")
	original.Helpers = true
	if err := h.engine.store(original); err != nil {
		t.Fatal(err)
	}
	for _, limit := range []int64{4 << 30, 8 << 30, 2 << 30} {
		if err := h.engine.setMemoryLimit(t.Context(), "run-a", limit); err != nil {
			t.Fatal(err)
		}
		rec := mustLoad(t, h.engine, "run-a")
		if !reflect.DeepEqual(rec.Data, original.Data) || !reflect.DeepEqual(rec.Root, original.Root) {
			t.Fatal("resize changed the session disks")
		}
		if limit == 8<<30 {
			h.units.failNext = true
			h.guest("run-a").pingErr = errors.New("connection refused")
			if err := h.engine.start(t.Context(), "run-a"); err == nil || !strings.Contains(err.Error(), "KvmNotAvailable") {
				t.Fatalf("start at increased limit = %v", err)
			}
			h.guest("run-a").pingErr = nil
		}
		if rec.MemoryMiB != limit>>20 || rec.SwapMiB != 2<<10 {
			t.Fatalf("record after a limit of %d: memory %d MiB, swap sized for %d MiB; want the new limit and the swap of the first, 2048 MiB", limit, rec.MemoryMiB, rec.SwapMiB)
		}
	}
	if err := h.engine.start(t.Context(), "run-a"); err != nil {
		t.Fatalf("restart at the original limit: %v", err)
	}
	if err := h.engine.setMemoryLimit(t.Context(), "run-a", 0); err == nil {
		t.Fatal("a memory limit of 0 was taken")
	}
}

func TestFinishSizeStopMakesTheStateDiskReadableBeforeResize(t *testing.T) {
	h := newHarness(t)
	h.lingering("run-a")
	rt := &Runtime{vms: h.engine}
	original := mustLoad(t, h.engine, "run-a")
	if err := os.WriteFile(original.State.Path, []byte("state"), 0o600); err != nil {
		t.Fatal(err)
	}
	visited := false
	visit := func(disk *os.File, wake uint64, clean bool) error {
		visited = true
		if disk == nil || wake != original.WakeCount || !clean {
			t.Fatalf("state disk %v at wake %d, clean=%t", disk, wake, clean)
		}
		if data, err := io.ReadAll(disk); err != nil || string(data) != "state" {
			t.Fatalf("stopped state = %q, %v", data, err)
		}
		return nil
	}
	ctx := t.Context()
	if err := rt.WithStoppedState(ctx, "vm-run-a", visit); err == nil || visited {
		t.Fatal("read the state disk while the VM still served its checkout")
	}
	if err := rt.FinishSizeStop(ctx, "vm-run-a"); err != nil {
		t.Fatal(err)
	}
	if err := rt.WithStoppedState(ctx, "vm-run-a", visit); err != nil || !visited {
		t.Fatalf("read after shutdown: visited=%t, err=%v", visited, err)
	}
	if rec := mustLoad(t, h.engine, "run-a"); rec.MemoryMiB != original.MemoryMiB || rec.SwapMiB != original.SwapMiB {
		t.Fatal("finishing the stop changed the memory or swap limit")
	}
	if err := rt.SetMemoryLimit(ctx, "vm-run-a", 4<<30); err != nil {
		t.Fatal(err)
	}
}

func TestMemoryLimitEndsCheckoutLingerBeforeChangingTheLimit(t *testing.T) {
	h := newHarness(t)
	h.lingering("run-a")
	original := mustLoad(t, h.engine, "run-a")
	// Recovery can find Main exited but the checkout still serving Git.
	e := h.newEngine(h.engine.cfg.DataDir)
	h.guest("run-a").unresponsive = true
	h.units.mu.Lock()
	h.units.stopHangs = true
	h.units.mu.Unlock()
	short, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	err := e.setMemoryLimit(short, "run-a", 4<<30)
	cancel()
	if err == nil || h.units.vmm("run-a") == nil {
		t.Fatalf("resize when the unit could not stop = %v, want the VM still up", err)
	}
	if rec := mustLoad(t, e, "run-a"); rec.MemoryMiB != original.MemoryMiB || rec.SwapMiB != original.SwapMiB {
		t.Fatal("a failed shutdown changed the limits")
	}
	h.units.mu.Lock()
	h.units.stopHangs = false
	h.units.mu.Unlock()
	h.guest("run-a").unresponsive = false
	for _, mib := range []int64{4096, 4096, original.MemoryMiB} {
		if err := e.setMemoryLimit(t.Context(), "run-a", mib<<20); err != nil {
			t.Fatal(err)
		}
		rec := mustLoad(t, e, "run-a")
		if h.units.vmm("run-a") != nil || !rec.CacheSynced || rec.Boots != original.Boots {
			t.Fatal("the checkout VM did not finish its shutdown before the limit changed")
		}
		if rec.MemoryMiB != mib || rec.SwapMiB != original.MemoryMiB || !reflect.DeepEqual(rec.CheckoutDisks, original.CheckoutDisks) {
			t.Fatalf("after resize to %d MiB: memory %d, swap %d, checkouts %+v", mib, rec.MemoryMiB, rec.SwapMiB, rec.CheckoutDisks)
		}
	}
}

func TestMemoryLimitLeavesProtectedCheckoutsAlone(t *testing.T) {
	h := newHarness(t)
	h.lingering("run-a")
	freezeGroup(t, h.units, "1")
	if err := h.engine.setMemoryLimit(t.Context(), "run-a", 4<<30); !errors.Is(err, ErrGroupFrozen) {
		t.Fatalf("resize in a frozen group = %v", err)
	}
	freezeGroup(t, h.units, "0")
	h.engine.setFlag(h.engine.captured, "run-a", true)
	if err := h.engine.setMemoryLimit(t.Context(), "run-a", 4<<30); err == nil {
		t.Fatal("accepted resize during capture")
	}
	h.engine.setFlag(h.engine.captured, "run-a", false)
	for _, saved := range []bool{true, false} {
		rec := mustLoad(t, h.engine, "run-a")
		rec.Saved = saved
		if !saved {
			rec.HelperEnv = map[string][]string{"helper": nil}
		}
		if err := h.engine.store(rec); err != nil {
			t.Fatal(err)
		}
		if err := h.engine.setMemoryLimit(t.Context(), "run-a", 4<<30); err == nil {
			t.Fatalf("accepted resize with saved=%t helpers=%t", saved, !saved)
		}
		if got := mustLoad(t, h.engine, "run-a"); got.MemoryMiB != rec.MemoryMiB || got.SwapMiB != 0 || h.units.vmm("run-a") == nil {
			t.Fatal("refused resize changed the limits or stopped the checkout VM")
		}
	}
}

// The host memory a VM may hold is its unit's MemoryMax: for a 32 GiB
// limit, the limit, a 32nd of it for the guest's page structures and
// watermarks, and what the guest and its unit keep around it.
func TestHostMemoryIsTheUnitsMemoryMax(t *testing.T) {
	var r *Runtime
	if got, want := r.HostMemory(32<<30), int64(32768+1024+guestOverheadMiB+unitOverheadMiB)<<20; got != want || got != unitMemoryMiB(&record{MemoryMiB: 32768})<<20 {
		t.Fatalf("host memory of a 32 GiB VM = %d, want %d, its unit's MemoryMax", got, want)
	}
}
