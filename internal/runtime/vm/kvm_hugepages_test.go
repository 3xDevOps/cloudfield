//go:build kvm

package vm

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/serversetup"
)

// TestKVMGuestMemoryUsesHugePages boots an 8 GiB VM under the host policy
// never and under the one serversetup.AllowGuestHugePages sets: with it the
// host backs the guest's memory with 2 MiB pages, holds at most an eighth
// more of it, and the boot costs less CPU. The log has both boots' times and
// how long each guest took to write 600 MiB of /dev/shm, new and again.
func TestKVMGuestMemoryUsesHugePages(t *testing.T) {
	e := kvmEngine(t)
	unitStat := func(key, file, name string) uint64 {
		t.Helper()
		data, err := os.ReadFile(filepath.Join("/sys/fs/cgroup", runtime.SessionSlice, unitName(key), file))
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.SplitSeq(string(data), "\n") {
			if v, ok := strings.CutPrefix(line, name+" "); ok {
				return parseUint(t, v)
			}
		}
		t.Fatalf("%s of %s has no %s", file, key, name)
		return 0
	}
	boot := func(key string) time.Duration {
		t.Helper()
		t.Cleanup(func() { _ = e.destroy(context.Background(), key) })
		spec := runtime.Spec{
			Image: "docker.io/library/ubuntu:24.04", CreationKey: key, Command: []string{"/bin/sh", "-c", "exec sleep infinity"},
			Env: map[string]string{"AETHER_RUN_ID": key}, CPULimit: 1, MemoryLimitBytes: 8 << 30,
		}
		if _, err := e.create(t.Context(), key, spec, options{Offline: true}); err != nil {
			t.Fatal(err)
		}
		began := time.Now()
		if err := e.start(t.Context(), key); err != nil {
			t.Fatal(err)
		}
		return time.Since(began)
	}
	// The medians of three boots: how long the start took, the CPU the unit
	// used, the guest memory the host held, in all and in huge pages, and
	// then how long the guest took to write 600 MiB of /dev/shm, twice.
	type medians struct {
		start, write, rewrite time.Duration
		cpu, held, huge       uint64
	}
	measure := func(policy string) medians {
		t.Helper()
		var starts, writes, rewrites []time.Duration
		var cpu, held, huge []uint64
		for i := range 3 {
			key := fmt.Sprintf("run-hugepages-%s-%d", policy, i)
			starts = append(starts, boot(key))
			cpu = append(cpu, unitStat(key, "cpu.stat", "usage_usec"))
			held = append(held, unitStat(key, "memory.stat", "shmem"))
			huge = append(huge, unitStat(key, "memory.stat", "shmem_thp"))
			for _, took := range []*[]time.Duration{&writes, &rewrites} {
				began := time.Now()
				guestFields(t, e, key, "dd if=/dev/zero of=/dev/shm/fill bs=1M count=600 conv=notrunc 2>/dev/null", 0)
				*took = append(*took, time.Since(began))
			}
			if err := e.destroy(t.Context(), key); err != nil {
				t.Fatal(err)
			}
		}
		return medians{median(starts), median(writes), median(rewrites), median(cpu), median(held), median(huge)}
	}

	policy := hugePagePolicy(t)
	t.Cleanup(func() { _, _ = serversetup.AllowGuestHugePages(serversetup.HugePagesDir) })
	if err := os.WriteFile(policy, []byte("never"), 0o644); err != nil {
		t.Fatal(err)
	}
	plain := measure("never")
	if changed, err := serversetup.AllowGuestHugePages(serversetup.HugePagesDir); err != nil || len(changed) != 1 {
		t.Fatalf("AllowGuestHugePages changed %q: %v", changed, err)
	}
	fast := measure("advise")
	ms := func(d time.Duration) int64 { return d.Milliseconds() }
	t.Logf("an 8 GiB VM on 4 KiB pages and on huge pages (medians of 3): booted in %d and %d ms, the unit used %d and %d ms of CPU, the host held %d and %d MiB of the guest, %d and %d MiB of that in huge pages, the guest wrote 600 MiB of /dev/shm in %d and %d ms and again in %d and %d ms",
		ms(plain.start), ms(fast.start), plain.cpu/1000, fast.cpu/1000, plain.held>>20, fast.held>>20, plain.huge>>20, fast.huge>>20, ms(plain.write), ms(fast.write), ms(plain.rewrite), ms(fast.rewrite))
	if plain.huge != 0 {
		t.Errorf("under never the host backed %d bytes of the guest with huge pages", plain.huge)
	}
	if fast.huge < fast.held/2 {
		t.Errorf("under advise the host backed %d of the guest's %d bytes with huge pages, want most", fast.huge, fast.held)
	}
	if fast.held > plain.held+plain.held/8 {
		t.Errorf("a booted VM holds %d bytes of the host on huge pages, over an eighth more than the %d it holds on 4 KiB pages", fast.held, plain.held)
	}
	if fast.cpu > plain.cpu*3/4 {
		t.Errorf("the boot used %d us of CPU on huge pages, want under three quarters of the %d on 4 KiB pages", fast.cpu, plain.cpu)
	}
}

// hugePagePolicy is the path of the host's shmem_enabled. It skips the test
// where that reads deny: the host then gives no guest huge pages and runs no
// khugepaged, and the administrator's refusal is not the test's to replace.
func hugePagePolicy(t *testing.T) string {
	t.Helper()
	policy := filepath.Join(serversetup.HugePagesDir, "shmem_enabled")
	if was, err := os.ReadFile(policy); err != nil {
		t.Fatal(err)
	} else if strings.Contains(string(was), "[deny]") {
		t.Skipf("%s is deny", policy)
	}
	return policy
}

func median[T cmp.Ordered](v []T) T {
	slices.Sort(v)
	return v[len(v)/2]
}

// TestKVMReturnedGuestMemoryStaysWithTheHost frees all but one page in each
// 2 MiB of 1 GiB a guest filled, then has khugepaged, sped up, walk the
// guest's memory twice: under the settings serversetup.AllowGuestHugePages
// leaves the host keeps what the guest returned. The log has what the host
// holds after two more walks at the kernel's max_ptes_none.
func TestKVMReturnedGuestMemoryStaysWithTheHost(t *testing.T) {
	e := kvmEngine(t)
	hugePagePolicy(t)
	khugepaged := filepath.Join(serversetup.HugePagesDir, "khugepaged")
	set := func(name, value string) {
		t.Helper()
		path := filepath.Join(khugepaged, name)
		was, err := os.ReadFile(path)
		if err == nil {
			err = os.WriteFile(path, []byte(value), 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.WriteFile(path, was, 0o644) })
	}
	set("scan_sleep_millisecs", "10")
	set("alloc_sleep_millisecs", "10")
	set("pages_to_scan", "1048576")
	walks := func() uint64 {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(khugepaged, "full_scans"))
		if err != nil {
			t.Fatal(err)
		}
		return parseUint(t, strings.TrimSpace(string(data)))
	}
	walkTwice := func() {
		t.Helper()
		for began, deadline := walks(), time.Now().Add(2*time.Minute); walks() < began+3; time.Sleep(time.Second) {
			if time.Now().After(deadline) {
				t.Fatalf("khugepaged finished %d walks in 2 minutes", walks()-began)
			}
		}
	}

	const key, fill = "run-hugepages-returned", 1 << 30
	t.Cleanup(func() { _ = e.destroy(context.Background(), key) })
	spec := runtime.Spec{
		Image: "docker.io/library/ubuntu:24.04", CreationKey: key, Command: []string{"/bin/sh", "-c", "exec sleep infinity"},
		Env: map[string]string{"AETHER_RUN_ID": key}, CPULimit: 1, MemoryLimitBytes: 4 << 30,
	}
	if _, err := e.create(t.Context(), key, spec, options{Offline: true}); err != nil {
		t.Fatal(err)
	}
	if err := e.start(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	guestFields(t, e, key, "head -c 1G /dev/urandom >/dev/shm/fill", 0)
	filled := guestRAMOnHost(t, key)
	guestFields(t, e, key, "i=0; while [ $i -lt 512 ]; do fallocate -p -o $((i*2097152+4096)) -l 2093056 /dev/shm/fill || exit; i=$((i+1)); done", 0)
	for deadline := time.Now().Add(2 * time.Minute); guestRAMOnHost(t, key) > filled-fill*3/4; time.Sleep(time.Second) {
		if time.Now().After(deadline) {
			t.Fatalf("2 minutes after the guest freed %d bytes the host holds %d of the %d it held", fill, guestRAMOnHost(t, key), filled)
		}
	}
	returned := guestRAMOnHost(t, key)
	walkTwice()
	kept := guestRAMOnHost(t, key)
	if kept > returned+fill/16 {
		t.Errorf("the host held %d bytes of the guest once it had returned its memory and %d after khugepaged walked it", returned, kept)
	}
	set("max_ptes_none", "511")
	walkTwice()
	t.Logf("the host held %d MiB of the guest filled, %d MiB once the guest had freed its memory, %d MiB after khugepaged walked it twice with max_ptes_none 0 and %d MiB after two more walks with 511",
		filled>>20, returned>>20, kept>>20, guestRAMOnHost(t, key)>>20)
}
