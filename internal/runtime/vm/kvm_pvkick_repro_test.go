//go:build kvm

package vm

// Scratch reproduction for CLO-204, not for merge: a lost paravirtual
// spinlock kick halts a vCPU with interrupts off for good.

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

const tracefs = "/sys/kernel/tracing/instances"

var vcpuName = regexp.MustCompile(`^vcpu(\d+)$`)

func TestKVMPVKickRepro(t *testing.T) {
	e := kvmEngine(t)
	e.hostCPUs = 8
	if os.Getenv("AETHER_VM_TEST_NOPVSPIN") == "1" {
		cmdlineBase += " nopvspin"
	}
	minutes, _ := strconv.Atoi(os.Getenv("AETHER_VM_TEST_REPRO_MINUTES"))
	deadline := time.Now().Add(time.Duration(max(minutes, 5)) * time.Minute)
	const key = "run-pvkick"
	t.Cleanup(func() { _ = e.destroy(context.Background(), key) })
	work := `dd if=/dev/urandom of=/dev/shm/big bs=1M count=768 status=none
for i in 1 2 3 4 5 6 7 8; do (while :; do /bin/true; done) & done
for i in 1 2 3 4; do (while :; do cat /dev/shm/big >/dev/null; done) & done
for i in 1 2 3 4; do (while :; do head -c 64M /dev/zero >/dev/shm/t$i; rm -f /dev/shm/t$i; done) & done
wait`
	spec := runtime.Spec{
		Image: "docker.io/library/ubuntu:24.04", CreationKey: key, Command: []string{"/bin/sh", "-c", work},
		Env: map[string]string{"AETHER_RUN_ID": key}, CPULimit: 8, MemoryLimitBytes: 2 << 30,
	}
	if _, err := e.create(t.Context(), key, spec, options{Offline: true}); err != nil {
		t.Fatal(err)
	}
	if err := e.start(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	out, _ := vmRun(t, e, key, "uname -r; nproc; cat /proc/cmdline; dmesg 2>&1 | grep -i -E 'spinlock|kvm-guest|async' | head")
	t.Logf("host %s, guest:\n%s", hostKernel(), out)

	traceOn(t, "cloall", 16384, map[string]string{
		"kvm_hypercall": "nr == 5", "kvm_async_pf_ready": "", "kvm_vcpu_wakeup": "",
		"kvm_exit": "exit_reason == 120 || exit_reason == 166 || exit_reason == 12",
	})
	traceOn(t, "clokick", 64, map[string]string{"kvm_hypercall": "nr == 5"})
	traceOn(t, "cloapf", 64, map[string]string{"kvm_async_pf_ready": ""})

	hangs, cycles := 0, 0
	for time.Now().Before(deadline) {
		for end := time.Now().Add(45 * time.Second); time.Now().Before(end); time.Sleep(3 * time.Second) {
			if answers(e, key, 30*time.Second) {
				continue
			}
			frozen, report := vcpuPattern(t, e, key)
			if !frozen {
				t.Logf("the guest was slow to answer, not frozen: %s", report)
				continue
			}
			hangs++
			t.Logf("HANG %d in cycle %d: %s", hangs, cycles, report)
			dumpTrace(t, report)
			if err := newCHAPI(e.path(key, apiSocket)).call(t.Context(), http.MethodPut, "vm.nmi", nil, nil); err != nil {
				t.Fatal(err)
			}
			if !answers(e, key, 60*time.Second) {
				t.Fatalf("one NMI did not revive the guest%s", e.logTail(key))
			}
			t.Logf("one NMI revived the guest%s", e.logTail(key))
			traceRestart(t, "cloall")
		}
		cycles++
		setCgroup(t, key, "memory.high", "max")
		if err := e.save(t.Context(), key); err != nil {
			t.Fatal(err)
		}
		if f, err := os.Open(filepath.Join(e.path(key, snapshotDir), memoryFile)); err == nil {
			_ = unix.Fadvise(int(f.Fd()), 0, 0, unix.FADV_DONTNEED)
			_ = f.Close()
		}
		if err := e.restore(t.Context(), key); err != nil {
			t.Fatal(err)
		}
		setCgroup(t, key, "memory.swap.max", "max")
		current := readCgroup(t, key, "memory.current")
		setCgroup(t, key, "memory.high", strconv.FormatUint(max(current-512<<20, 768<<20), 10))
		t.Logf("cycle %d: %d hangs, %d kicks, %d async page-ready completions so far; memory.current %d MiB",
			cycles, hangs, traceCount(t, "clokick"), traceCount(t, "cloapf"), current>>20)
	}
	t.Logf("SUMMARY nopvspin=%s cycles=%d hangs=%d kicks=%d apf_ready=%d",
		os.Getenv("AETHER_VM_TEST_NOPVSPIN"), cycles, hangs, traceCount(t, "clokick"), traceCount(t, "cloapf"))
	if hangs > 0 {
		t.Errorf("reproduced: %d hangs in %d cycles", hangs, cycles)
	}
}

func hostKernel() string {
	var u unix.Utsname
	_ = unix.Uname(&u)
	return unix.ByteSliceToString(u.Release[:])
}

func answers(e *engine, key string, wait time.Duration) bool {
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	code, _, _, err := e.exec(ctx, key, []string{"/bin/true"}, "")
	return err == nil && code == 0
}

type vcpuSample struct {
	tid   int
	state string
	ticks uint64
}

func vcpuSamples(t *testing.T, pid int) map[int]vcpuSample {
	t.Helper()
	dir := fmt.Sprintf("/proc/%d/task", pid)
	tasks, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[int]vcpuSample{}
	for _, task := range tasks {
		comm, _ := os.ReadFile(filepath.Join(dir, task.Name(), "comm"))
		m := vcpuName.FindStringSubmatch(strings.TrimSpace(string(comm)))
		stat, err := os.ReadFile(filepath.Join(dir, task.Name(), "stat"))
		if m == nil || err != nil {
			continue
		}
		f := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))
		utime, _ := strconv.ParseUint(f[11], 10, 64)
		stime, _ := strconv.ParseUint(f[12], 10, 64)
		n, _ := strconv.Atoi(m[1])
		tid, _ := strconv.Atoi(task.Name())
		out[n] = vcpuSample{tid, f[0], utime + stime}
	}
	return out
}

// vcpuPattern is the CLO-204 state: over 5 s some vCPU threads sleep with no
// CPU time while others run.
func vcpuPattern(t *testing.T, e *engine, key string) (bool, string) {
	pid, err := e.hypervisor(t.Context(), key)
	if err != nil {
		return false, err.Error()
	}
	before := vcpuSamples(t, pid)
	time.Sleep(5 * time.Second)
	after := vcpuSamples(t, pid)
	var idle, busy []int
	var b strings.Builder
	ids := make([]int, 0, len(after))
	for n := range after {
		ids = append(ids, n)
	}
	sort.Ints(ids)
	for _, n := range ids {
		d := after[n].ticks - before[n].ticks
		fmt.Fprintf(&b, "vcpu%d=%s/%d ", n, after[n].state, d)
		switch {
		case d == 0 && after[n].state == "S":
			idle = append(idle, n)
			stack, _ := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/stack", pid, after[n].tid))
			fmt.Fprintf(&b, "\n  vcpu%d tid %d stack: %s\n", n, after[n].tid, strings.Join(strings.Fields(string(stack)), " "))
		case d > 100:
			busy = append(busy, n)
		}
	}
	return len(idle) > 0 && len(busy) > 0, fmt.Sprintf("idle %v busy %v: %s", idle, busy, b.String())
}

func traceOn(t *testing.T, name string, kb int, events map[string]string) {
	t.Helper()
	dir := filepath.Join(tracefs, name)
	if err := os.Mkdir(dir, 0o755); err != nil && !os.IsExist(err) {
		t.Fatal(err)
	}
	write := func(rel, v string) error { return os.WriteFile(filepath.Join(dir, rel), []byte(v), 0o644) }
	if err := write("buffer_size_kb", strconv.Itoa(kb)); err != nil {
		t.Fatal(err)
	}
	for ev, filter := range events {
		if filter != "" {
			if err := write("events/kvm/"+ev+"/filter", filter); err != nil {
				t.Logf("trace %s: filter %q: %v; tracing it unfiltered is too much, skipped", ev, filter, err)
				continue
			}
		}
		if err := write("events/kvm/"+ev+"/enable", "1"); err != nil {
			t.Fatal(err)
		}
	}
	if err := write("tracing_on", "1"); err != nil {
		t.Fatal(err)
	}
}

func traceRestart(t *testing.T, name string) {
	dir := filepath.Join(tracefs, name)
	_ = os.WriteFile(filepath.Join(dir, "trace"), nil, 0o644)
	_ = os.WriteFile(filepath.Join(dir, "tracing_on"), []byte("1"), 0o644)
}

// traceCount is every event the instance recorded: those in its buffer and
// those overwritten.
func traceCount(t *testing.T, name string) uint64 {
	files, _ := filepath.Glob(filepath.Join(tracefs, name, "per_cpu", "cpu*", "stats"))
	var n uint64
	for _, f := range files {
		data, _ := os.ReadFile(f)
		for line := range strings.SplitSeq(string(data), "\n") {
			for _, k := range []string{"entries: ", "overrun: "} {
				if v, ok := strings.CutPrefix(line, k); ok {
					c, _ := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
					n += c
				}
			}
		}
	}
	return n
}

// dumpTrace stops the trace and prints, for each idle vCPU, its last events
// and the last kicks sent to it.
func dumpTrace(t *testing.T, report string) {
	dir := filepath.Join(tracefs, "cloall")
	_ = os.WriteFile(filepath.Join(dir, "tracing_on"), []byte("0"), 0o644)
	data, err := os.ReadFile(filepath.Join(dir, "trace"))
	if err != nil {
		t.Logf("read the trace: %v", err)
		return
	}
	lines := strings.Split(string(data), "\n")
	idle, _, _ := strings.Cut(strings.TrimPrefix(report, "idle ["), "]")
	for field := range strings.FieldsSeq(idle) {
		var own, kicks []string
		for _, l := range lines {
			if strings.Contains(l, "vcpu"+field+"-") {
				own = append(own, l)
			}
			if strings.Contains(l, "kvm_hypercall") && strings.Contains(l, fmt.Sprintf("a1 0x%x ", mustAtoi(field))) {
				kicks = append(kicks, l)
			}
		}
		t.Logf("vcpu%s last own events:\n%s\nlast kicks to it:\n%s", field,
			strings.Join(own[max(0, len(own)-20):], "\n"), strings.Join(kicks[max(0, len(kicks)-5):], "\n"))
	}
}

func mustAtoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

func cgroupFile(key, name string) string {
	return filepath.Join("/sys/fs/cgroup", runtime.SessionSlice, unitName(key), name)
}

func setCgroup(t *testing.T, key, name, value string) {
	if err := os.WriteFile(cgroupFile(key, name), []byte(value), 0o644); err != nil {
		t.Logf("set %s=%s: %v", name, value, err)
	}
}

func readCgroup(t *testing.T, key, name string) uint64 {
	data, err := os.ReadFile(cgroupFile(key, name))
	if err != nil {
		t.Fatal(err)
	}
	v, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return v
}
