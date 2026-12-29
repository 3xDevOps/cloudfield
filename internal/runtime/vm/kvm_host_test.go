//go:build kvm

package vm

import (
	"context"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// TestKVMEndKillsAFrozenVMAtOnce freezes a booted VM, whose processes then
// handle no SIGTERM, and ends it: the unit must be gone well before a
// systemctl stop's timeout, with the record saying the VM was killed.
func TestKVMEndKillsAFrozenVMAtOnce(t *testing.T) {
	e := kvmEngine(t)
	host := &Host{e: e}
	const key = "run-host-end"
	t.Cleanup(func() { _ = e.destroy(context.Background(), key) })
	spec := runtime.Spec{
		Image: "docker.io/library/ubuntu:24.04", CreationKey: key, Command: []string{"sleep", "infinity"},
		Env: map[string]string{"CLOUDFIELD_RUN_ID": key}, CPULimit: 1, MemoryLimitBytes: 1 << 30,
	}
	if _, err := e.create(t.Context(), key, spec, options{Kind: vmkind.Session, Offline: true}); err != nil {
		t.Fatal(err)
	}
	if err := e.start(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if froze, err := e.freeze(key); !froze || err != nil {
		t.Fatalf("freeze = %v, %v", froze, err)
	}
	started := time.Now()
	if err := host.End(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	took := time.Since(started)
	t.Logf("end took %s", took)
	if took > 3*time.Second {
		t.Errorf("end took %s", took)
	}
	vm, err := host.State(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("after end: unit active %v, exited %v, exit code %d", vm.UnitActive, vm.Exited, vm.ExitCode)
	if vm.UnitActive || !vm.Exited || vm.ExitCode != killedExitCode {
		t.Errorf("state after end = %+v", vm)
	}
}

// TestKVMEndCutsABootStuckInItsSetupScript ends a VM whose boot waits on a
// setup script that never ends, with the boot's context never cancelled:
// the end must not wait for the boot, which holds the VM's lock, and the
// boot must fail once its guest is gone.
func TestKVMEndCutsABootStuckInItsSetupScript(t *testing.T) {
	e := kvmEngine(t)
	host := &Host{e: e}
	const key = "run-host-stuck"
	t.Cleanup(func() { _ = e.destroy(context.Background(), key) })
	spec := runtime.Spec{
		Image: "docker.io/library/ubuntu:24.04", CreationKey: key, Command: []string{"sleep", "infinity"},
		SetupScript: "sleep 3600", Env: map[string]string{"CLOUDFIELD_RUN_ID": key}, CPULimit: 1, MemoryLimitBytes: 1 << 30,
	}
	if _, err := e.create(t.Context(), key, spec, options{Kind: vmkind.Session, Offline: true}); err != nil {
		t.Fatal(err)
	}
	booted := make(chan error, 1)
	go func() { booted <- e.start(context.Background(), key) }()
	for deadline := time.Now().Add(2 * time.Minute); !e.flag(e.booting, key); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the boot never reached its setup script")
		}
	}
	started := time.Now()
	if err := host.End(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	took := time.Since(started)
	t.Logf("end took %s", took)
	if took > 3*time.Second {
		t.Errorf("end took %s", took)
	}
	select {
	case err := <-booted:
		t.Logf("boot returned %v", err)
		if err == nil {
			t.Error("the stuck boot succeeded after its VM was ended")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the boot still runs 30 s after its VM was ended")
	}
	vm, err := host.State(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	if vm.UnitActive || !vm.Exited || vm.ExitCode != killedExitCode {
		t.Errorf("state after end = %+v", vm)
	}
}
