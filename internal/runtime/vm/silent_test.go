package vm

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

const testSilentProbe = 10 * time.Millisecond

func silentVM(t *testing.T) (*harness, *fakeVMM) {
	t.Helper()
	h := newHarness(t)
	h.engine.silentProbe = testSilentProbe
	h.createStarted("run-a", sessionSpec("run-a"))
	h.guest("run-a").unresponsive = true
	return h, h.units.vmm("run-a")
}

func nmis(v *fakeVMM) int {
	return len(slices.DeleteFunc(v.called(), func(call string) bool { return call != "vm.nmi" }))
}

func TestWaitEndsAVMWhoseGuestStoppedAnswering(t *testing.T) {
	h, vmm := silentVM(t)
	r := &Runtime{vms: h.engine}
	st, err := r.Wait(t.Context(), "vm-run-a")
	if err != nil || st.Code != lostExitCode {
		t.Fatalf("wait on a silent guest = %+v, %v", st, err)
	}
	if h.units.vmm("run-a") != nil {
		t.Error("a VM whose guest stopped answering kept running")
	}
	if n := nmis(vmm); n != 1 {
		t.Errorf("the guest got %d NMIs before its VM ended, want 1", n)
	}
	f, err := r.SandboxFailure(t.Context(), "vm-run-a", st.Code)
	if err != nil || f.Reason != "VM stopped answering for 5 minutes; Cloudfield stopped it" {
		t.Errorf("failure = %+v, %v", f, err)
	}
	if carry.SessionReason("Sandbox stopped: "+f.Reason, "") {
		t.Errorf("%q reads as the session's text", f.Reason)
	}
	if err = r.Start(t.Context(), "vm-run-a"); err != nil {
		t.Fatal(err)
	}
	if rec := mustLoad(t, h.engine, "run-a"); rec.Lost || rec.Silent {
		t.Errorf("the next boot still reads lost %v, silent %v", rec.Lost, rec.Silent)
	}
}

func TestWaitKeepsAVMThatMayStillRun(t *testing.T) {
	for _, tt := range []struct {
		name string
		set  func(*harness, *fakeVMM) error
	}{
		{"frozen by the memory brake", func(h *harness, _ *fakeVMM) error {
			_, err := h.engine.freeze("run-a")
			return err
		}},
		{"paused", func(_ *harness, v *fakeVMM) error { v.state = "Paused"; return nil }},
		{"disk moving", func(_ *harness, v *fakeVMM) error { v.moving = "root"; return nil }},
		{"network sending", func(_ *harness, v *fakeVMM) error { v.moving = "net0"; return nil }},
		{"hypervisor not answering", func(_ *harness, v *fakeVMM) error { v.close(); return nil }},
		{"an error reply", func(h *harness, _ *fakeVMM) error {
			g := h.guest("run-a")
			g.unresponsive, g.statsErr = false, errors.New("read /proc/meminfo")
			return nil
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h, vmm := silentVM(t)
			if err := tt.set(h, vmm); err != nil {
				t.Fatal(err)
			}
			waitsOn(t, h)
			if n := nmis(vmm); n != 0 {
				t.Errorf("the guest got %d NMIs", n)
			}
		})
	}
}

func TestWaitKeepsAVMAnNMIWakes(t *testing.T) {
	h, vmm := silentVM(t)
	g := h.guest("run-a")
	vmm.onNMI = func() {
		g.mu.Lock()
		g.unresponsive = false
		g.mu.Unlock()
	}
	waitsOn(t, h)
	if n := nmis(vmm); n != 1 {
		t.Errorf("the guest got %d NMIs, want 1", n)
	}
}

// waitsOn checks that a wait lasts for several times the silence that ends
// a VM.
func waitsOn(t *testing.T, h *harness) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*silentEnd*testSilentProbe)
	defer cancel()
	if st, err := h.engine.wait(ctx, "run-a"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("wait = %+v, %v, want it to go on", st, err)
	}
	if h.units.vmm("run-a") == nil {
		t.Error("the VM was stopped")
	}
}

func TestWaitLeavesASilentVMToWhoHoldsItsLock(t *testing.T) {
	h, vmm := silentVM(t)
	again := make(chan struct{}, 100)
	vmm.onNMI = func() { again <- struct{}{} }
	unlock := h.engine.lock("run-a")
	done := make(chan runtime.ExitStatus, 1)
	go func() {
		st, _ := h.engine.wait(t.Context(), "run-a")
		done <- st
	}()
	// A second NMI means the first count reached its end and started over.
	<-again
	<-again
	if h.units.vmm("run-a") == nil {
		t.Error("the VM was stopped under another's lock")
	}
	unlock()
	select {
	case st := <-done:
		if st.Code != lostExitCode {
			t.Errorf("wait = %+v", st)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the VM was not stopped once its lock was free")
	}
}

func TestWaitReportsMainsExitFromAGuestThatFellSilent(t *testing.T) {
	h, _ := silentVM(t)
	h.guest("run-a").procs[guest.MainID].exit(7)
	if st, err := h.engine.wait(t.Context(), "run-a"); err != nil || st.Code != 7 {
		t.Errorf("wait = %+v, %v, want Main's exit", st, err)
	}
}
