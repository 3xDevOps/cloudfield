package vm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// stopsRefused fails the test on a unit stop, which End and a Destroy in a
// frozen slice must never send.
type stopsRefused struct {
	*fakeUnits
	t *testing.T
}

func (u stopsRefused) Stop(_ context.Context, name string) error {
	u.t.Errorf("unit %s stopped through systemd", name)
	return errors.New("refused")
}

// killedByKernel stands in for the kernel: once something writes 1 to the
// unit's cgroup.kill, the unit's processes are gone.
func killedByKernel(t *testing.T, u *fakeUnits, key string) {
	t.Helper()
	kill := filepath.Join(u.cgroup(unitName(key)), "cgroup.kill")
	if err := os.WriteFile(kill, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	go func() {
		for range 1000 {
			if data, _ := os.ReadFile(kill); string(data) == "1" {
				_ = u.Stop(context.Background(), unitName(key))
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
}

func freezeGroup(t *testing.T, u *fakeUnits, value string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(u.cgroups, runtime.SessionSlice, "cgroup.freeze"), []byte(value+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestHostListsAHalfMadeVMThatTheServerNeverSees(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	h.createStarted("run-a", sessionSpec("run-a"))
	if err := os.MkdirAll(filepath.Join(h.engine.root, "run-p"), 0o700); err != nil {
		t.Fatal(err)
	}
	vms, err := host.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(vms) != 2 || vms[0].Key != "run-a" || vms[0].Partial || !vms[0].Booted || !vms[0].UnitActive || vms[0].Exited ||
		vms[1].Key != "run-p" || !vms[1].Partial || vms[1].UnitActive {
		t.Fatalf("list = %+v", vms)
	}
	if !slices.Equal(vms[0].MountTargets, mountTargets(mustLoad(t, h.engine, "run-a"))) || vms[0].Image != "aether/standard:1" || vms[0].Fingerprint != "fp-1" {
		t.Errorf("run-a = %+v", vms[0])
	}
	// A server lists, settles and freezes only VMs with a record.
	if keys, err := h.engine.keys(); err != nil || !slices.Equal(keys, []string{"run-a"}) {
		t.Errorf("keys = %v, %v", keys, err)
	}
	if err := host.Destroy(t.Context(), "run-p"); err != nil {
		t.Fatal(err)
	}
	if _, err := host.State(t.Context(), "run-p"); !errors.Is(err, runtime.ErrNotFound) {
		t.Errorf("state of a destroyed partial VM = %v", err)
	}
}

func TestHostEndKillsTheUnitInAFrozenGroupWithoutStoppingIt(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	h.createStarted("run-a", sessionSpec("run-a"))
	freezeGroup(t, h.units, "1")
	h.engine.units = stopsRefused{h.units, t}
	killedByKernel(t, h.units, "run-a")
	if err := host.End(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	vm, err := host.State(t.Context(), "run-a")
	if err != nil {
		t.Fatal(err)
	}
	if vm.UnitActive || !vm.Exited || vm.ExitCode != killedExitCode {
		t.Errorf("state after end = %+v", vm)
	}
	// Ending an ended VM, or one never made, waits for nothing.
	if err := host.End(t.Context(), "run-a"); err != nil {
		t.Errorf("second end = %v", err)
	}
	if err := host.End(t.Context(), "run-none"); err != nil {
		t.Errorf("end of no VM = %v", err)
	}
}

func TestHostStopIsRefusedWhileTheGroupIsFrozen(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	h.createStarted("run-a", sessionSpec("run-a"))
	freezeGroup(t, h.units, "1")
	if err := host.Stop(t.Context(), "run-a", time.Second); err == nil || err.Error() != "the machine's VMs are frozen; a stop now would run the VM" {
		t.Fatalf("stop in a frozen group = %v", err)
	}
	if up, _ := h.engine.running(t.Context(), "run-a"); !up {
		t.Fatal("a refused stop ended the VM")
	}
	freezeGroup(t, h.units, "0")
	if err := host.Stop(t.Context(), "run-a", time.Second); err != nil {
		t.Fatal(err)
	}
	if vm, err := host.State(t.Context(), "run-a"); err != nil || !vm.Exited {
		t.Errorf("state after stop = %+v, %v", vm, err)
	}
}

func TestHostDestroyInAFrozenGroupKillsFirst(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	h.createStarted("run-a", sessionSpec("run-a"))
	freezeGroup(t, h.units, "1")
	killedByKernel(t, h.units, "run-a")
	if err := host.Destroy(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(h.engine.dir("run-a")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("VM directory after destroy: %v", err)
	}
}

func TestHostCreatesSessionsOnly(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	spec := sessionSpec("run-a")
	spec.CreationKey = "terminal:m-1"
	if err := host.Create(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "a host runs session VMs only") {
		t.Errorf("create of a terminal = %v", err)
	}
	if err := host.Create(t.Context(), sessionSpec("run-b")); err != nil {
		t.Fatal(err)
	}
	if rec := mustLoad(t, h.engine, "run-b"); rec.Key != "run-b" || !rec.session() {
		t.Errorf("record = %+v", rec)
	}
}

func mustLoad(t *testing.T, e *engine, key string) *record {
	t.Helper()
	rec, err := e.load(key)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}
