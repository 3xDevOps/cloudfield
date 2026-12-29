package vm

import (
	"errors"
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

func TestMemoryLimitLeavesSavedAndSharedVMsAlone(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	if err := h.engine.stop(t.Context(), "run-a", time.Second); err != nil {
		t.Fatal(err)
	}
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
		if got := mustLoad(t, h.engine, "run-a"); got.MemoryMiB != rec.MemoryMiB || got.SwapMiB != 0 {
			t.Fatal("refused resize changed the persisted limits")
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
