//go:build kvm

package vm

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

func benchEnv(name string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil {
		return v
	}
	return def
}

// TestKVMBenchWakeUnderLoad is not part of the change: it measures a wake
// from saved state, and commands in the woken guest, with CPUFIRST_BUSY
// 8-vCPU VMs burning CPU.
func TestKVMBenchWakeUnderLoad(t *testing.T) {
	busy, runs := benchEnv("CPUFIRST_BUSY", 0), benchEnv("CPUFIRST_RUNS", 6)
	e := kvmEngine(t)
	cgroup := func(key, file string) string {
		data, _ := os.ReadFile(filepath.Join(e.cgroupRoot, runtime.SessionSlice, unitName(key), file))
		return strings.TrimSpace(string(data))
	}
	usage := func(key string) float64 {
		for _, line := range strings.Split(cgroup(key, "cpu.stat"), "\n") {
			if v, ok := strings.CutPrefix(line, "usage_usec "); ok {
				n, _ := strconv.ParseFloat(v, 64)
				return n / 1e6
			}
		}
		return 0
	}
	normal := func(key string) {
		t.Helper()
		if cgroup(key, "cpu.weight") == "100" {
			return
		}
		if out, err := exec.Command("systemctl", "set-property", "--runtime", unitName(key), "CPUWeight=100").CombinedOutput(); err != nil {
			t.Fatalf("set-property: %v %s", err, out)
		}
	}
	boot := func(key string, memory int64) {
		t.Helper()
		t.Cleanup(func() { _ = e.destroy(context.Background(), key) })
		spec := runtime.Spec{
			Image: "docker.io/library/ubuntu:24.04", CreationKey: key, Command: []string{"/bin/sh", "-c", "exec sleep infinity"},
			Env: map[string]string{"AETHER_RUN_ID": key}, CPULimit: 8, MemoryLimitBytes: memory,
		}
		if _, err := e.create(t.Context(), key, spec, options{Offline: true}); err != nil {
			t.Fatal(err)
		}
		if err := e.start(t.Context(), key); err != nil {
			t.Fatal(err)
		}
	}
	var burners []string
	for i := range busy {
		key := "run-bench-busy-" + strconv.Itoa(i)
		boot(key, 1<<30)
		normal(key)
		const burn = `for i in 1 2 3 4 5 6 7 8; do setsid sh -c 'while :; do :; done' >/dev/null 2>&1 </dev/null & done`
		if out, code := vmRun(t, e, key, burn); code != 0 {
			t.Fatalf("start the burners: %d %s", code, out)
		}
		burners = append(burners, key)
	}
	load := func() string {
		var before []float64
		for _, key := range burners {
			before = append(before, usage(key))
		}
		time.Sleep(3 * time.Second)
		var cores []string
		total := 0.0
		for i, key := range burners {
			c := (usage(key) - before[i]) / 3
			total += c
			cores = append(cores, fmt.Sprintf("%.1f", c))
		}
		avg, _ := os.ReadFile("/proc/loadavg")
		psi, _ := os.ReadFile("/proc/pressure/cpu")
		return fmt.Sprintf("busy VMs use %.1f cores (%s); loadavg %s; %s", total, strings.Join(cores, " "), strings.TrimSpace(string(avg)), strings.SplitN(string(psi), "\n", 2)[0])
	}
	key := "run-bench-wake"
	boot(key, 4<<30)
	out, code := vmRun(t, e, key, "mount -o remount,size=90% /dev/shm && head -c 300M /dev/urandom >/dev/shm/fill && id -u && ls -lL /proc/1/exe; /proc/1/exe version 2>&1 | head -3; echo exit $?")
	t.Logf("subject ready (%d): %s", code, strings.TrimSpace(out))
	if busy > 0 {
		time.Sleep(20 * time.Second)
	}
	t.Logf("before the runs: %s", load())
	// What a reattach does in the guest: seven starts of the server binary,
	// after a read of memory the guest held before the save.
	const work = `cksum </dev/shm/fill >/dev/null; for i in 1 2 3 4 5 6 7; do /proc/1/exe version >/dev/null 2>&1; done; true`
	var restores, totals []time.Duration
	for i := range runs {
		normal(key)
		if err := e.save(t.Context(), key); err != nil {
			t.Fatalf("save %d: %v", i, err)
		}
		time.Sleep(time.Second)
		start := time.Now()
		if err := e.restore(t.Context(), key); err != nil {
			t.Fatalf("restore %d: %v", i, err)
		}
		restored := time.Since(start)
		during := cgroup(key, "cpu.weight")
		// The unit is new, so its counters began with this wake.
		waited := func() float64 {
			for _, line := range strings.Split(cgroup(key, "cpu.pressure"), "\n") {
				if i := strings.Index(line, "total="); i >= 0 && strings.HasPrefix(line, "some ") {
					n, _ := strconv.ParseFloat(line[i+len("total="):], 64)
					return n / 1e3
				}
			}
			return 0
		}
		restoreWaited, restoreUsed := waited(), usage(key)*1e3
		if out, code := vmRun(t, e, key, work); code != 0 {
			t.Fatalf("work after wake %d: %d %s", i, code, out)
		}
		total := time.Since(start)
		t.Logf("RUN %d busy=%d restore_ms=%d work_ms=%d total_ms=%d weight=%s restore_cpu_ms=%.0f restore_cpu_wait_ms=%.0f work_cpu_ms=%.0f work_cpu_wait_ms=%.0f", i, busy, restored.Milliseconds(), (total - restored).Milliseconds(), total.Milliseconds(), during,
			restoreUsed, restoreWaited, usage(key)*1e3-restoreUsed, waited()-restoreWaited)
		restores, totals = append(restores, restored), append(totals, total)
	}
	t.Logf("after the runs: %s", load())
	slices.Sort(restores)
	slices.Sort(totals)
	t.Logf("SUMMARY busy=%d runs=%d wake (restore, helper answers): min %s median %s max %s; wake and the work after it: min %s median %s max %s",
		busy, runs, restores[0].Round(time.Millisecond), restores[len(restores)/2].Round(time.Millisecond), restores[len(restores)-1].Round(time.Millisecond),
		totals[0].Round(time.Millisecond), totals[len(totals)/2].Round(time.Millisecond), totals[len(totals)-1].Round(time.Millisecond))
}
