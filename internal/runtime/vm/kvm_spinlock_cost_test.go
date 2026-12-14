//go:build kvm

package vm

// Scratch measurement for CLO-204, not for merge: what guest spinlock
// variant costs a session VM with twice as many vCPUs as host CPUs.

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

func TestKVMSpinlockCost(t *testing.T) {
	e := kvmEngine(t)
	e.hostCPUs = 8
	if os.Getenv("AETHER_VM_TEST_NOPVSPIN") == "1" {
		cmdlineBase += " nopvspin"
	}
	const key = "run-spincost"
	t.Cleanup(func() { _ = e.destroy(context.Background(), key) })
	spec := runtime.Spec{
		Image: "docker.io/library/ubuntu:24.04", CreationKey: key, Command: []string{"/bin/sh", "-c", "exec sleep infinity"},
		Env: map[string]string{"AETHER_RUN_ID": key}, CPULimit: 8, MemoryLimitBytes: 2 << 30,
	}
	if _, err := e.create(t.Context(), key, spec, options{Offline: true}); err != nil {
		t.Fatal(err)
	}
	if err := e.start(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	lock, _ := vmRun(t, e, key, "dmesg | grep -i -m1 'spinlock' || echo 'no PV spinlock line'")
	// 12 fork loops and 4 page allocation loops for 60 s on 8 vCPUs; each
	// loop counts its rounds.
	load := `end=$(( $(cut -d. -f1 /proc/uptime) + 60 ))
for i in $(seq 12); do ( n=0; while [ $(cut -d. -f1 /proc/uptime) -lt $end ]; do /bin/true; n=$((n+1)); done; echo $n >/tmp/f$i ) & done
for i in $(seq 4); do ( n=0; while [ $(cut -d. -f1 /proc/uptime) -lt $end ]; do head -c 32M /dev/zero >/dev/shm/a$i; rm /dev/shm/a$i; n=$((n+1)); done; echo $n >/tmp/a$i ) & done
wait; echo $(cat /tmp/f* | awk '{s+=$1} END {print s}') $(cat /tmp/a* | awk '{s+=$1} END {print s}')`
	done := make(chan string, 1)
	go func() {
		_, out, errOut, err := e.exec(context.Background(), key, []string{"/bin/sh", "-c", load}, "")
		if err != nil {
			out = err.Error() + errOut
		}
		done <- strings.TrimSpace(out)
	}()
	var lat []time.Duration
	var result string
	for result == "" {
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		_, _, _, err := e.exec(ctx, key, []string{"/bin/true"}, "")
		cancel()
		if err == nil {
			lat = append(lat, time.Since(start))
		}
		select {
		case result = <-done:
		case <-time.After(2 * time.Second):
		}
	}
	slices.Sort(lat)
	pct := func(p int) time.Duration {
		if len(lat) == 0 {
			return 0
		}
		return lat[min(len(lat)-1, len(lat)*p/100)].Round(time.Millisecond)
	}
	t.Logf("RESULT variant=%s rounds(fork alloc)=%s exec_latency n=%d p50=%s p90=%s max=%s (%s)",
		os.Getenv("AETHER_VM_TEST_VARIANT"), result, len(lat), pct(50), pct(90), pct(100), strings.TrimSpace(lock))
}
