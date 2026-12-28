//go:build kvm

package vm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

const (
	sleepWakeCycles = 12
	memcheckCall    = "/usr/local/bin/memcheck -test.run '^TestKVMMemcheckNow$'"
	// sleepWakeScript prints what a wake must leave as it was: the
	// session's processes, the file in /dev/shm, a kernel log free of
	// trouble, and the checker's answer.
	sleepWakeScript = "set -e; log=$(dmesg); echo MAIN $(pgrep -x sleep | sort); echo SHM $(sha256sum </dev/shm/fill); " +
		"echo TROUBLE $(echo \"$log\" | grep -cE 'Kernel panic|BUG|Oops|Bad page|bad pte|general protection|Call Trace|rcu.*stall|soft lockup|segfault|Out of memory|oom-kill'); " +
		"CLOUDFIELD_VM_TEST_MEMCHECK=verify " + memcheckCall
	// maxExtents is the most extents a memory file may reach: past it the
	// design of the lazy wake goes back for a defragmenter.
	maxExtents = 100000
)

var errGeneration = errors.New("a chunk of the pattern holds another generation")

type sleepWake struct {
	t   *testing.T
	e   *engine
	key string
	// gens is the generation each MiB chunk of the pattern was last
	// written with.
	gens []uint64
	// id names the checker's process and the guest's boot; alive adds the
	// session's processes.
	id, shm, alive string
	// high is whether most of the pattern must lie past 4 GiB of guest
	// memory, which Cloud Hypervisor maps apart from the first 3 GiB.
	high bool
}

// envInt is the number in the environment variable name, or otherwise.
func envInt(name string, otherwise int) int {
	if n, err := strconv.Atoi(os.Getenv(name)); err == nil {
		return n
	}
	return otherwise
}

// startSleepWake boots a session VM with limitMiB of memory and 2 vCPUs,
// or CLOUDFIELD_VM_TEST_CHAIN_CPUS, and starts the checker in it over
// patternMiB of pattern. The checker runs from the VM's own disk, so no
// page of it comes through the file service.
func startSleepWake(t *testing.T, e *engine, key string, limitMiB, patternMiB int) *sleepWake {
	t.Helper()
	t.Cleanup(func() { _ = e.destroy(context.Background(), key) })
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	spec := runtime.Spec{
		Image: "docker.io/library/ubuntu:24.04", CreationKey: key, Command: []string{"/bin/sh", "-c", "exec sleep infinity"},
		Env: map[string]string{"CLOUDFIELD_RUN_ID": key}, CPULimit: float64(envInt("CLOUDFIELD_VM_TEST_CHAIN_CPUS", 2)), MemoryLimitBytes: int64(limitMiB) << 20,
		Mounts: []runtime.Mount{{HostPath: self, ContainerPath: "/opt/cloudfield-vmtest", ReadOnly: true}},
	}
	if _, err = e.create(t.Context(), key, spec, options{Kind: vmkind.Session}); err != nil {
		t.Fatal(err)
	}
	if err = e.start(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	s := &sleepWake{t: t, e: e, key: key, gens: make([]uint64, patternMiB), high: limitMiB > 4096}
	for c := range s.gens {
		s.gens[c] = 1
	}
	if _, err = s.guest(fmt.Sprintf("set -e; cp /opt/cloudfield-vmtest /usr/local/bin/memcheck; head -c %dM /dev/urandom >/dev/shm/fill; "+
		"CLOUDFIELD_VM_TEST_MEMCHECK=%d setsid %s -test.timeout 0 </dev/null >/var/tmp/memcheck.log 2>&1 &", limitMiB/16, len(s.gens), memcheckCall)); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(time.Second) {
		if err = s.check(); err == nil {
			return s
		}
		if time.Now().After(deadline) {
			log, _ := s.guest("cat /var/tmp/memcheck.log")
			t.Fatalf("the checker did not start: %v: %v", err, log)
		}
	}
}

// TestKVMSleepWakeChain saves and wakes one session VM of 5 GiB, or of
// CLOUDFIELD_VM_TEST_CHAIN_MIB, twelve times
// and checks after every wake that the guest is the one that went to
// sleep: the same boot and processes, a 1024 MiB pattern in which every
// page names its index and the generation that last wrote it, the sha256
// of a file in /dev/shm, two loops that take, check and free memory
// through every save and wake, and a kernel
// log with no trouble in it. The host keeps the generation each MiB of the
// pattern must hold and has a third rewritten after every wake, so a page
// from an older save cannot pass. Most of the pattern must lie past 4 GiB
// of guest memory.
//
// Every wake maps the saved memory file instead of loading it, while
// another process reads the new monitor's guest memory as early as it can;
// every other wake finds none of the file in the page cache. After each
// wake the guest's memory is a private mapping of that file, and each save
// of a woken guest writes far less than the guest's memory: a clone of the
// file plus the pages that changed. The file stays under half the guest's
// memory and maxExtents extents, which the punch of the guest's free
// frames is for.
//
// The second, a middle and the last save check the punch against all of
// the guest's memory (saveChecked).
//
// Three controls prove the checks can fail. A wake from the save before
// the last must fail the generation check. A wake from a memory file cut
// to half its length must fail. A punch from a range table shifted by 256
// MiB must be reported by the check of the guest's memory, and the guest
// woken from that save must fail its checks.
func TestKVMSleepWakeChain(t *testing.T) {
	const key, patternMiB = "run-sleepwake", 1024
	limitMiB := envInt("CLOUDFIELD_VM_TEST_CHAIN_MIB", 5120)
	e := kvmEngine(t)
	s := startSleepWake(t, e, key, limitMiB, patternMiB)
	dir, older, again := e.path(key, snapshotDir), e.path(key, "snapshot.older"), e.path(key, "snapshot.again")
	memory := filepath.Join(dir, memoryFile)
	guestRAM := uint64(guestMiB(int64(limitMiB))) << 20
	// before is what the pattern held at the last save of the chain.
	var before []uint64
	for cycle := 1; cycle <= sleepWakeCycles; cycle++ {
		wrote, start := s.written(), time.Now()
		if cycle == 2 || cycle == sleepWakeCycles/2+1 || cycle == sleepWakeCycles {
			if differ, wrong := s.saveChecked(0); len(wrong) > 0 {
				t.Fatalf("cycle %d: the punch changed %d pages of the guest's memory that it did not list as free or that do not read as zero, the first at %#x; %d pages differ in all", cycle, len(wrong), wrong[:min(len(wrong), 16)], differ)
			}
		} else {
			s.save()
		}
		saveTook := time.Since(start)
		wrote = s.written() - wrote
		allocated, extents := allocatedBytes(t, memory), extentCount(t, memory)
		// The first save writes all the guest holds. Every later one starts
		// from a clone: if Cloud Hypervisor wrote all of the guest's memory
		// instead, as it does when its range tables differ, this catches it.
		if cycle > 1 && wrote > guestRAM/4 {
			t.Fatalf("cycle %d: the save wrote %d MiB to the disk, want far less than the guest's %d MiB", cycle, wrote>>20, guestRAM>>20)
		}
		if allocated > guestRAM/2 || extents > maxExtents {
			t.Fatalf("cycle %d: the memory file holds %d MiB in %d extents, want under half the guest's %d MiB and %d extents", cycle, allocated>>20, extents, guestRAM>>20, maxExtents)
		}
		if cycle == sleepWakeCycles {
			s.keep(dir, older)
			before = slices.Clone(s.gens)
		}
		wakeTook := s.wake(cycle%2 == 1)
		t.Logf("cycle %d: the save took %s and wrote %d MiB, the memory file holds %d MiB in %d extents, the wake took %s", cycle, saveTook.Round(time.Millisecond), wrote>>20, allocated>>20, extents, wakeTook.Round(time.Millisecond))
		if err := s.check(); err != nil {
			t.Fatalf("after wake %d: %v%s", cycle, err, e.logTail(key))
		}
		// The first write of a page after a wake reads it from the memory
		// file and copies it; the second finds the copy.
		first := s.rewrite(uint64(cycle) + 1)
		t.Logf("cycle %d: stamping %d MiB of the pattern took %s as the first write after the wake and %s again", cycle, patternMiB/3, first.Round(time.Millisecond), s.rewrite(uint64(cycle)+1).Round(time.Millisecond))
	}

	// The wake from the save before the last: the guest it leaves holds
	// what the pattern was before the last rewrite.
	s.save()
	if err := errors.Join(os.RemoveAll(dir), os.Rename(older, dir)); err != nil {
		t.Fatal(err)
	}
	if err := e.restore(t.Context(), key); err != nil {
		t.Fatalf("wake from the save before the last: %v", err)
	}
	err := s.check()
	if !errors.Is(err, errGeneration) {
		t.Fatalf("after a wake from the save before the last the check said %v, want %v", err, errGeneration)
	}
	t.Logf("after the wake from the save before the last: %v", err)

	// The wake from a memory file cut to half, which Cloud Hypervisor
	// refuses before it maps it. The whole file is put back afterwards.
	s.gens = before
	s.save()
	s.keep(dir, again)
	info, err := os.Stat(memory)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Truncate(memory, info.Size()/2); err != nil {
		t.Fatal(err)
	}
	if err = e.restore(t.Context(), key); err == nil {
		t.Fatalf("a wake from a memory file cut from %d bytes to half succeeded", info.Size())
	}
	t.Logf("the wake from a memory file cut to half: %v", err)
	if err = errors.Join(os.RemoveAll(dir), os.Rename(again, dir)); err != nil {
		t.Fatal(err)
	}
	s.wake(true)
	if err = s.check(); err != nil {
		t.Fatalf("after the wake from the whole file again: %v%s", err, e.logTail(key))
	}

	// The punch from a shifted range table: frames the guest uses go.
	differ, wrong := s.saveChecked(256 << 20)
	if len(wrong) == 0 {
		t.Fatalf("a punch from a range table shifted by 256 MiB passed the check of the guest's memory; %d pages differ", differ)
	}
	t.Logf("the punch from a shifted range table: %d pages changed that were not listed as free or do not read as zero", len(wrong))
	if err = e.restore(t.Context(), key); err == nil {
		err = s.check()
	}
	if err == nil {
		t.Fatal("the guest woken from a save punched from a shifted range table passes its checks")
	}
	t.Logf("the guest woken from a save punched from a shifted range table: %.300v", err)
}

// guest runs script in the session and returns its output lines by their
// first word.
func (s *sleepWake) guest(script string) (map[string]string, error) {
	code, out, errOut, err := s.e.exec(s.t.Context(), s.key, []string{"/bin/sh", "-c", script}, "")
	if err != nil || code != 0 {
		return nil, fmt.Errorf("%q exited %d, %v: %s%s", script, code, err, out, errOut)
	}
	lines := map[string]string{}
	for line := range strings.SplitSeq(out, "\n") {
		name, rest, _ := strings.Cut(line, " ")
		lines[name] = rest
	}
	return lines, nil
}

func (s *sleepWake) save() {
	s.t.Helper()
	if err := s.e.save(s.t.Context(), s.key); err != nil {
		s.t.Fatal(err)
	}
}

// wake restores the VM while the early reader runs, cold when none of the
// saved memory file may be in the page cache: the save synced the file, so
// the cache can let go of all of it. Afterwards the guest's memory must be
// a private mapping of that file, and Cloud Hypervisor must not have
// logged that it copied the memory or will write all of it.
func (s *sleepWake) wake(cold bool) time.Duration {
	t, e := s.t, s.e
	t.Helper()
	if cold {
		dropCache(t, filepath.Join(e.path(s.key, snapshotDir), memoryFile))
	}
	reader := readEarly(e, s.key)
	start := time.Now()
	err := e.restore(t.Context(), s.key)
	took := time.Since(start)
	reads := reader.end()
	if err != nil {
		t.Fatalf("wake: %v", err)
	}
	if reads == 0 {
		t.Fatalf("the early reader read no page of the new monitor's guest memory")
	}
	if err = e.mapsSaved(t.Context(), s.key); err != nil {
		t.Fatalf("after the wake: %v", err)
	}
	log, err := os.ReadFile(e.path(s.key, monitorLog))
	if err != nil {
		t.Fatal(err)
	}
	// Each launch starts the monitor's log again.
	for _, phrase := range []string{"falling back to copy", "restore source not cloned", "snapshots will write all guest memory"} {
		if bytes.Contains(log, []byte(phrase)) {
			t.Fatalf("the monitor logged %q:\n%s", phrase, log)
		}
	}
	return took
}

// check compares the guest with what the first check recorded and the
// rewrites since left.
func (s *sleepWake) check() error {
	lines, err := s.guest(sleepWakeScript)
	if err != nil {
		return err
	}
	var id, gens string
	var rounds, torn uint64
	var bad, high int
	if _, err = fmt.Sscanf(lines["MEMCHECK"], "id=%s rounds=%d torn=%d bad=%d high=%d gens=%s", &id, &rounds, &torn, &bad, &high, &gens); err != nil {
		return fmt.Errorf("the checker answered %q: %w", lines["MEMCHECK"], err)
	}
	alive := id + " " + lines["MAIN"]
	if s.alive == "" {
		s.id, s.alive, s.shm = id, alive, lines["SHM"]
		s.t.Logf("the guest holds %d MiB of the pattern past 4 GiB", high>>8)
	}
	if s.high && high>>8 < len(s.gens)/2 {
		return fmt.Errorf("the guest holds %d MiB of the pattern's %d past 4 GiB, want most of it", high>>8, len(s.gens))
	}
	if alive != s.alive {
		return fmt.Errorf("the guest's checker, boot and processes are %q, want %q", alive, s.alive)
	}
	if bad != 0 {
		return fmt.Errorf("%d pages of the pattern are not whole pages of their chunk's generation", bad)
	}
	chunk := 0
	for run := range strings.SplitSeq(gens, ",") {
		var gen uint64
		var n int
		if _, err = fmt.Sscanf(run, "%d*%d", &gen, &n); err != nil || chunk+n > len(s.gens) {
			return fmt.Errorf("the checker's generations %q: %v", gens, err)
		}
		for ; n > 0; n, chunk = n-1, chunk+1 {
			if gen != s.gens[chunk] {
				return fmt.Errorf("%w: chunk %d holds generation %d, want %d", errGeneration, chunk, gen, s.gens[chunk])
			}
		}
	}
	if chunk != len(s.gens) {
		return fmt.Errorf("the checker read %d chunks, want %d", chunk, len(s.gens))
	}
	if lines["SHM"] != s.shm {
		return fmt.Errorf("the file in /dev/shm has sha256 %q, want %q", lines["SHM"], s.shm)
	}
	if lines["TROUBLE"] != "0" {
		return fmt.Errorf("the guest's kernel log has %s lines of trouble", lines["TROUBLE"])
	}
	// The loops have to turn after this answer: the count in it may be
	// from before the save.
	for first, deadline := rounds, time.Now().Add(30*time.Second); rounds <= first; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			return fmt.Errorf("the checker's loops stay at round %d", rounds)
		}
		if lines, err = s.guest("CLOUDFIELD_VM_TEST_MEMCHECK=rounds " + memcheckCall); err != nil {
			return err
		}
		if _, err = fmt.Sscanf(lines["MEMCHECK"], "id=%s rounds=%d torn=%d", &id, &rounds, &torn); err != nil {
			return fmt.Errorf("the checker answered %q: %w", lines["MEMCHECK"], err)
		}
	}
	if torn != 0 {
		return fmt.Errorf("the checker's loops read back %d pages changed", torn)
	}
	return nil
}

// rewrite has every third chunk of the pattern stamped with gen, and
// returns how long the guest took.
func (s *sleepWake) rewrite(gen uint64) time.Duration {
	s.t.Helper()
	rem := int(gen % 3)
	start := time.Now()
	if _, err := s.guest(fmt.Sprintf("CLOUDFIELD_VM_TEST_MEMCHECK='rewrite %d %d' %s", gen, rem, memcheckCall)); err != nil {
		s.t.Fatal(err)
	}
	for c := rem; c < len(s.gens); c += 3 {
		s.gens[c] = gen
	}
	return time.Since(start)
}

// keep copies the saved state into to, the memory file as a clone: a link
// would share the punches of the next save.
func (s *sleepWake) keep(dir, to string) {
	s.t.Helper()
	entries, err := os.ReadDir(dir)
	if err == nil {
		err = os.Mkdir(to, 0o700)
	}
	for _, entry := range entries {
		if err != nil {
			break
		}
		var from, copied *os.File
		if from, err = os.Open(filepath.Join(dir, entry.Name())); err != nil {
			break
		}
		if copied, err = os.OpenFile(filepath.Join(to, entry.Name()), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); err == nil {
			err = errors.Join(unix.IoctlFileClone(int(copied.Fd()), int(from.Fd())), copied.Close())
		}
		_ = from.Close()
	}
	if err != nil {
		s.t.Fatal(err)
	}
}
