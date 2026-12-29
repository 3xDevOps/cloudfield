//go:build kvm

package vm

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/sysstats"
	"github.com/cloudfield-ai/cloudfield/internal/teamlimit"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

const growthProgram = "/usr/local/bin/check-growth"

// The guest writes at a steady rate regardless of its limit. Each page
// must keep its contents through the pause, including pages in added RAM.
func TestKVMGrowthWriter(t *testing.T) {
	if os.Args[0] != growthProgram {
		t.Skip("runs inside the growth VM only")
	}
	pid := os.Getpid()
	if err := os.WriteFile("/tmp/growth.pid", []byte(strconv.Itoa(pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	const chunk = 64 << 20
	var pages [][]byte
	for written := 0; written < growthTarget; written += chunk {
		mem, err := memcheckMap(chunk)
		if err != nil {
			t.Fatal(err)
		}
		memcheckFill(mem, uint64(written/memcheckPage), uint64(pid))
		pages = append(pages, mem)
		time.Sleep(time.Second)
	}
	for _, stage := range []string{"filled", "resumed"} {
		for i, mem := range pages {
			if gen, bad := memcheckRead(mem, uint64(i*chunk/memcheckPage)); gen != uint64(pid) || bad != 0 {
				t.Fatalf("%s: chunk %d generation %d, %d pages damaged", stage, i, gen, bad)
			}
		}
		if err := os.WriteFile("/tmp/growth."+stage, []byte(strconv.Itoa(pid)), 0o600); err != nil {
			t.Fatal(err)
		}
		if stage == "filled" {
			for !exists(t, "/tmp/growth.verify") {
				time.Sleep(100 * time.Millisecond)
			}
		}
	}
}

// On a dedicated host, the 20 GiB writer shares the session with Main
// and test probes. Leave one more step free on the host beyond the VM.
func TestKVMMemoryGrowth(t *testing.T) {
	if os.Getenv("CLOUDFIELD_VM_TEST_MEMORY_GROWTH") != "1" {
		t.Skip("memory growth requires a dedicated host")
	}
	const key, ceiling = "run-memory-growth", 24 << 30
	e := kvmEngine(t)
	e.units = growthBoot{units: e.units, ceiling: ceiling}
	var r *Runtime
	maxUnit := uint64(r.HostMemory(ceiling))
	if available, err := sysstats.MemoryAvailable(); err != nil || available < maxUnit+4<<30 {
		t.Fatalf("growth test needs %d bytes of host memory, available %d: %v", maxUnit+4<<30, available, err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	spec := runtime.Spec{
		Image: "docker.io/library/ubuntu:24.04", CreationKey: key, Command: []string{"/bin/sleep", "infinity"},
		Env: map[string]string{"CLOUDFIELD_RUN_ID": key}, CPULimit: 2, MemoryLimitBytes: growthFrom,
		Mounts: []runtime.Mount{{HostPath: self, ContainerPath: "/opt/cloudfield-vmtest", ReadOnly: true}},
	}
	ctx := t.Context()
	if _, err = e.create(ctx, key, spec, options{Kind: vmkind.Session, Offline: true, NoSwap: true}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.destroy(context.Background(), key) })
	if err = e.start(ctx, key); err != nil {
		t.Fatal(err)
	}
	guestFields(t, e, key, "set -e; cp /opt/cloudfield-vmtest "+growthProgram+"; setsid "+growthProgram+
		" -test.run '^TestKVMGrowthWriter$' -test.timeout 0 </dev/null >/tmp/growth.log 2>&1 & "+
		"timeout 30 sh -c 'until test -s /tmp/growth.pid; do sleep 0.1; done'", 0)

	var identity string
	var online uint64
	check := func(limit int64) {
		t.Helper()
		fields := guestFields(t, e, key, `set -e; p=$(cat /tmp/growth.pid); echo "$p"; cat /proc/sys/kernel/random/boot_id;
			awk '{print $22}' /proc/$p/stat; cd /sys/fs/cgroup/session; cat memory.max memory.swap.peak;
			awk '$1=="oom_kill" {print $2}' memory.events; awk '/^MemTotal:/ {print $2}' /proc/meminfo`, 7)
		id := strings.Join(fields[:3], " ")
		if identity != "" && identity != id {
			t.Fatalf("writer or boot changed from %q to %q", identity, id)
		}
		identity = id
		now := parseUint(t, fields[6]) << 10
		if parseUint(t, fields[3]) != uint64(limit) || fields[4] != "0" || fields[5] != "0" || now < uint64(limit) || now < online {
			t.Fatalf("at %d bytes: guest limit, peak swap, OOM kills and MemTotal KiB = %v", limit, fields[3:])
		}
		online = now
		if got := strings.TrimSpace(string(mustRead(t, e.memoryMaxFile(key)))); got != fmt.Sprint(r.HostMemory(limit)) {
			t.Fatalf("at %d bytes: host memory.max %s, want %d", limit, got, r.HostMemory(limit))
		}
		ram := guestMiB(limit>>20) << 20
		requested, actual, readErr := newCHAPI(e.path(key, apiSocket)).memory(ctx, guestMiB(growthFrom>>20)<<20, ram)
		if readErr != nil || requested != ram || actual != ram {
			t.Fatalf("monitor requested %d bytes, plugged %d, want %d: %v", requested, actual, ram, readErr)
		}
		rec := mustLoad(t, e, key)
		if rec.MemoryMiB != limit>>20 || rec.Growth != nil || rec.Boots != 1 {
			t.Fatalf("record at %d bytes: %d MiB, pending %v, boots %d", limit, rec.MemoryMiB, rec.Growth, rec.Boots)
		}
	}
	check(growthFrom)
	h, err := e.helper(key)
	if err != nil {
		t.Fatal(err)
	}
	// This VM is the only member of the test team and the only claimant
	// on the dedicated host. Keep 4 GiB outside its unit.
	var growth teamlimit.Growth
	settings := teamlimit.Settings{MemoryCap: true, GuardPercent: 90}
	for limit := int64(growthFrom); limit < ceiling; {
		current := uint64(r.HostMemory(limit))
		delta := uint64(r.HostMemory(limit+4<<30)) - current
		deadline := time.Now().Add(6 * time.Minute)
		var next int64
		for {
			read, cancel := context.WithTimeout(ctx, statsTimeout)
			st, statsErr := h.Stats(read)
			cancel()
			if statsErr != nil || st.MemoryLimitBytes != uint64(limit) || st.OOMKills != 0 || time.Now().After(deadline) {
				t.Fatalf("waiting for pressure at %d bytes: %+v, %v", limit, st, statsErr)
			}
			held, readErr := e.unitMemory(key)
			if readErr != nil || held == 0 {
				t.Fatalf("read host memory held before growth: %d, %v", held, readErr)
			}
			available, readErr := sysstats.MemoryAvailable()
			if readErr != nil {
				t.Fatal(readErr)
			}
			guard, guardErr := settings.Guard("taaaaaaaaaaaa", teamlimit.Limits{MemoryBytes: int64(maxUnit)}, held, nil)
			if guardErr != nil {
				t.Fatal(guardErr)
			}
			reserved := current - min(current, held) + 4<<30
			step := growth.Observe(time.Now(), teamlimit.GrowthSample{
				Used: st.MemoryBytes, Limit: st.MemoryLimitBytes, Ceiling: ceiling,
				TeamRoom: maxUnit - current, WorkerRoom: available - min(available, reserved),
				HostDelta: delta, GuardClear: !guard.Over,
			})
			if step.Blocked != "" {
				t.Fatalf("measured limit %d bytes, growth blocked by %s", step.Measured, step.Blocked)
			}
			if step.Target != 0 {
				next = int64(step.Target)
				break
			}
			time.Sleep(time.Second)
		}
		check(limit)
		before := online
		if next != limit+4<<30 {
			t.Fatalf("unexpected growth from %d to %d bytes", limit, next)
		}
		if keep, growErr := e.growMemory(ctx, key, limit, next); growErr != nil || !keep {
			t.Fatalf("grow %d to %d bytes: retain %t, %v", limit, next, keep, growErr)
		}
		check(next)
		if online < before+4<<30 {
			t.Fatalf("online memory went from %d to %d, less than the 4 GiB increase", before, online)
		}
		t.Logf("verified session limit %d bytes with %d bytes online", next, online)
		limit = next
	}
	verify := func(stage string) {
		t.Helper()
		script := "timeout 180 sh -c 'until test -s /tmp/growth." + stage + "; do sleep 0.1; done' || { cat /tmp/growth.log; exit 1; }; cat /tmp/growth." + stage
		if pid := guestFields(t, e, key, script, 1)[0]; pid != strings.Fields(identity)[0] {
			t.Fatalf("%s: writer %s did not verify the pages", stage, pid)
		}
	}
	verify("filled")
	check(ceiling)
	if err = e.save(ctx, key); err == nil || !strings.Contains(err.Error(), "virtio-mem") {
		t.Fatalf("file-backed save = %v, want virtio-mem refused", err)
	}
	if err = e.pause(ctx, key); err != nil || !e.halted(ctx, key) {
		t.Fatalf("pause = %v", err)
	}
	if err = e.resume(ctx, key); err != nil {
		t.Fatal(err)
	}
	check(ceiling)
	guestFields(t, e, key, "touch /tmp/growth.verify", 0)
	verify("resumed")
}
