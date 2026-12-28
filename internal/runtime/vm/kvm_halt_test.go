//go:build kvm

package vm

import (
	"context"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// TestKVMHaltedVMSavesAsItStandsAndWakes halts a VM whose main process
// counts, as the sleep of an idle session does. Frozen by the memory brake
// on top, an unhalt must still run it again. Halted and frozen again, as
// the memory guard saves a VM asleep in memory, a save must write it as it
// stands, and the restore must bring back the same boot and main process,
// counting on from where the halt stopped it.
func TestKVMHaltedVMSavesAsItStandsAndWakes(t *testing.T) {
	e := kvmEngine(t)
	const (
		key   = "run-halt"
		count = "i=0; while :; do i=$((i+1)); echo $i >/dev/shm/n; sleep 0.1; done"
		state = "cat /proc/sys/kernel/random/boot_id /dev/shm/n; pgrep -o -f /dev/shm/n"
	)
	t.Cleanup(func() { _ = e.destroy(context.Background(), key) })
	spec := runtime.Spec{
		Image: "docker.io/library/ubuntu:24.04", CreationKey: key, Command: []string{"/bin/sh", "-c", count},
		Env: map[string]string{"CLOUDFIELD_RUN_ID": key}, CPULimit: 1, MemoryLimitBytes: 1 << 30,
	}
	if _, err := e.create(t.Context(), key, spec, options{Kind: vmkind.Session, Offline: true}); err != nil {
		t.Fatal(err)
	}
	if err := e.start(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	read := func() (boot, pid string, n uint64) {
		t.Helper()
		f := guestFields(t, e, key, state, 3)
		return f[0], f[2], parseUint(t, f[1])
	}
	boot, pid, first := read()

	if err := e.halt(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if !e.halted(t.Context(), key) {
		t.Fatal("a halted VM does not read halted")
	}
	if froze, err := e.freeze(key); !froze || err != nil {
		t.Fatalf("freeze a halted VM = %v, %v", froze, err)
	}
	if err := e.unhalt(t.Context(), key); err != nil {
		t.Fatalf("unhalt a halted VM the brake froze: %v", err)
	}
	_, _, before := read()
	for deadline := time.Now().Add(10 * time.Second); before <= first; _, _, before = read() {
		if time.Now().After(deadline) {
			t.Fatalf("10 s after the unhalt the count is %d, as before the halt", before)
		}
		time.Sleep(100 * time.Millisecond)
	}

	if err := e.halt(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second)
	if froze, err := e.freeze(key); !froze || err != nil {
		t.Fatalf("freeze a halted VM = %v, %v", froze, err)
	}
	saving := time.Now()
	if err := e.save(t.Context(), key); err != nil {
		t.Fatalf("save a halted VM: %v", err)
	}
	saveTook := time.Since(saving)
	saved, err := e.savedMemory(context.Background(), key)
	if up, upErr := e.running(t.Context(), key); err != nil || saved == 0 || upErr != nil || up {
		t.Fatalf("the saved VM holds %d bytes on disk (%v) and runs %v (%v)", saved, err, up, upErr)
	}
	waking := time.Now()
	if err = e.restore(t.Context(), key); err != nil {
		t.Fatalf("wake the VM saved halted: %v", err)
	}
	wakeTook := time.Since(waking)
	gotBoot, gotPID, after := read()
	// Three seconds halted are thirty counts the loop must not have made.
	if gotBoot != boot || gotPID != pid || after < before || after > before+15 {
		t.Fatalf("after the wake: boot %s, main process %s, count %d; want boot %s, process %s and a count just past %d", gotBoot, gotPID, after, boot, pid, before)
	}
	t.Logf("the halted VM was saved as it stood in %s, %d MiB on disk, and woke in %s with its count at %d, %d before the halt",
		saveTook.Round(time.Millisecond), saved>>20, wakeTook.Round(time.Millisecond), after, before)
}
