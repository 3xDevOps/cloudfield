//go:build kvm

package vm

import (
	"context"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/runtime"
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
		Env: map[string]string{"AETHER_RUN_ID": key}, CPULimit: 1, MemoryLimitBytes: 1 << 30,
	}
	if _, err := e.create(t.Context(), key, spec, options{Offline: true}); err != nil {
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
