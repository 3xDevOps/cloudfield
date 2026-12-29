//go:build kvm

package vm

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// TestKVMACaptureTakenBackHaltsTheSessionInMemory boots a saved and a
// halted session VM for capture, as an end does, then takes the end back as
// the scheduler does: the VM is halted and the capture let go of. It holds
// no saved state, and the next wake, which finds it running, resumes the
// session it froze.
func TestKVMACaptureTakenBackHaltsTheSessionInMemory(t *testing.T) {
	for _, slept := range []string{"saved", "halted"} {
		t.Run(slept, func(t *testing.T) {
			h := newCheckoutHost(t)
			ws := domain.WorkspaceID("wstake" + slept)
			base := h.workspace(t, ws, 10)
			key := fmt.Sprintf("run-vmtb%s-%x", slept[:1], time.Now().Unix())
			h.session(t, ws, key, base)
			run, ctx := domain.RunID(key), t.Context()
			h.sh(t, key, "date +%s%N > tick; (while :; do date +%s%N > tick.new && mv tick.new tick; sleep 0.05; done) >/dev/null 2>&1 &")
			rt, id := &Runtime{vms: h.e}, runtime.ID(idPrefix+key)
			var err error
			if slept == "saved" {
				err = rt.Save(ctx, id)
			} else {
				err = rt.Halt(ctx, id)
			}
			if err != nil {
				t.Fatal(err)
			}
			h.git.StopDiffWatch(run)
			if err = rt.BootForCapture(ctx, id); err != nil {
				t.Fatal(err)
			}
			if rt.CaptureCold(id) || rt.Halted(ctx, id) {
				t.Fatalf("after the capture boot: cold %v, halted %v; want the session's guest with its vCPUs running", rt.CaptureCold(id), rt.Halted(ctx, id))
			}
			if err = rt.Halt(ctx, id); err != nil {
				t.Fatalf("halt the VM of a taken-back capture: %v", err)
			}
			rt.EndCapture(id)
			if !rt.Halted(ctx, id) {
				t.Fatal("the VM of a taken-back capture is not halted")
			}
			if n, savedErr := rt.SavedMemory(ctx, id); savedErr != nil || n != 0 {
				t.Fatalf("saved memory of a taken-back capture's VM = %d, %v; want none: the guest runs from it", n, savedErr)
			}
			if info, inspectErr := rt.Inspect(ctx, id); inspectErr != nil || info.Exited {
				t.Fatalf("inspect = %+v, %v; want the VM running", info, inspectErr)
			}

			// The wake of a session asleep in memory, as restoreAsleep runs it.
			if err = rt.Restore(ctx, id); !errors.Is(err, runtime.ErrNotSaved) {
				t.Fatalf("restore of the halted VM = %v, want ErrNotSaved", err)
			}
			if err = rt.Resume(ctx, id); err != nil {
				t.Fatalf("resume of the halted VM = %v", err)
			}
			tick := func() string {
				t.Helper()
				got, readErr := h.git.FilesRead(ctx, ws, run, "", "tick", 0)
				if readErr != nil {
					t.Fatal(readErr)
				}
				return strings.TrimSpace(string(got.Content))
			}
			first := tick()
			deadline := time.Now().Add(10 * time.Second)
			for tick() == first {
				if time.Now().After(deadline) {
					t.Fatal("the woken session does not run: its writer stays frozen")
				}
				time.Sleep(100 * time.Millisecond)
			}
		})
	}
}

// TestKVMStopColdPowersOffACaptureFromTheDisks boots a stopped session VM
// for capture, which starts it from its disks with captureMain, and stops
// it as a taken-back release does: the VM does not linger for its
// checkout, so its unit and the memory it holds are gone at once.
func TestKVMStopColdPowersOffACaptureFromTheDisks(t *testing.T) {
	h := newCheckoutHost(t)
	ws := domain.WorkspaceID("wstakecold")
	base := h.workspace(t, ws, 10)
	key := fmt.Sprintf("run-vmtbc-%x", time.Now().Unix())
	h.session(t, ws, key, base)
	ctx := t.Context()
	rt, id := &Runtime{vms: h.e}, runtime.ID(idPrefix+key)
	if err := h.e.stop(ctx, key, time.Second); err != nil {
		t.Fatal(err)
	}
	if err := rt.BootForCapture(ctx, id); err != nil {
		t.Fatal(err)
	}
	rt.EndCapture(id)
	if !rt.CaptureCold(id) {
		t.Fatal("a stopped VM booted for capture reads not cold")
	}
	if err := rt.StopCold(ctx, id, time.Second); err != nil {
		t.Fatal(err)
	}
	if up, err := h.e.running(ctx, key); err != nil || up {
		t.Fatalf("the unit of a VM StopCold stopped runs %v, %v; want it down", up, err)
	}
	if info, err := rt.Inspect(ctx, id); err != nil || !info.Exited || rt.CaptureCold(id) {
		t.Fatalf("inspect = %+v, %v, cold %v; want it exited and not cold", info, err, rt.CaptureCold(id))
	}
}
