//go:build kvm

package vm

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/guest"
)

// oldHelper answers Sync as the helper of a release before the list of
// free frames does: with none.
type oldHelper struct{ helper }

func (h oldHelper) Sync(ctx context.Context, _ bool) (guest.FreeFrames, error) {
	return h.helper.Sync(ctx, false)
}

// A guest booted by an older release keeps its helper through every sleep
// and wake, and that helper lists no free frames. Nothing is punched, each
// save says so once in the server's log, and the guest stays the one that
// went to sleep.
func TestKVMAGuestWithAnOlderHelperSleepsAndWakesUnpunched(t *testing.T) {
	const key = "run-sleepwake-old"
	e := kvmEngine(t)
	e.dial = func(vsock string) (helper, error) {
		h, err := dialHelper(vsock)
		return oldHelper{h}, err
	}
	s := startSleepWake(t, e, key, 2048, 256)
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.MultiWriter(&logs, os.Stderr), nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	memory := filepath.Join(e.path(key, snapshotDir), memoryFile)
	for cycle := 1; cycle <= 3; cycle++ {
		var before uint64
		if cycle > 1 {
			before = allocatedBytes(t, memory)
		}
		logs.Reset()
		s.save()
		warned := strings.Contains(logs.String(), "nothing punched out of the memory file")
		// The first save is of a guest that maps no file.
		if warned != (cycle > 1) {
			t.Fatalf("save %d logged %q; want the warning that nothing was punched for a woken guest only", cycle, logs.String())
		}
		if after := allocatedBytes(t, memory); after < before {
			t.Fatalf("save %d left a memory file of %d bytes after one of %d: something was punched", cycle, after, before)
		}
		s.wake(cycle%2 == 1)
		if err := s.check(); err != nil {
			t.Fatalf("after wake %d: %v%s", cycle, err, e.logTail(key))
		}
		s.rewrite(uint64(cycle) + 1)
	}
}

// A VM saved under Cloud Hypervisor v54.1, the release before the pinned
// one, wakes as every saved VM does: its configuration is rewritten to
// private memory and its memory file is mapped. The test swaps the
// hypervisor on the monitor's PATH, so it runs only where
// AETHER_VM_TEST_OLD_HYPERVISOR names a v54.1 binary, on a host it may do
// that to.
func TestKVMAVMSavedByTheOlderHypervisorWakesLazily(t *testing.T) {
	old := os.Getenv("AETHER_VM_TEST_OLD_HYPERVISOR")
	if old == "" {
		t.Skip("set AETHER_VM_TEST_OLD_HYPERVISOR to a Cloud Hypervisor v54.1 binary")
	}
	e := kvmEngine(t)
	pinned, err := exec.LookPath(cloudHypervisor)
	if err != nil {
		t.Fatal(err)
	}
	kept := pinned + ".pinned"
	version := func() string {
		out, versionErr := exec.Command(pinned, "--version").Output()
		if versionErr != nil {
			t.Fatal(versionErr)
		}
		return strings.TrimSpace(string(out))
	}
	want := version()
	if err = os.Rename(pinned, kept); err != nil {
		t.Fatal(err)
	}
	putBack := func() {
		if _, statErr := os.Stat(kept); statErr != nil {
			return
		}
		if renameErr := os.Rename(kept, pinned); renameErr != nil {
			t.Fatal(renameErr)
		}
	}
	t.Cleanup(putBack)
	data, err := os.ReadFile(old)
	if err == nil {
		err = os.WriteFile(pinned, data, 0o755)
	}
	if err != nil {
		t.Fatal(err)
	}
	booted := version()
	if !strings.Contains(booted, "v54.1") {
		t.Fatalf("%s is %q, want Cloud Hypervisor v54.1", old, booted)
	}
	const key = "run-sleepwake-v54"
	s := startSleepWake(t, e, key, 5120, 512)
	s.save()
	putBack()
	if got := version(); got != want {
		t.Fatalf("the hypervisor put back is %q, want %q", got, want)
	}
	t.Logf("booted and saved under %q, woken under %q", booted, want)
	for cycle := 1; cycle <= 2; cycle++ {
		s.wake(true)
		if err = s.check(); err != nil {
			t.Fatalf("after wake %d: %v%s", cycle, err, e.logTail(key))
		}
		s.rewrite(uint64(cycle) + 1)
		s.save()
	}
}

// TestKVMSleepWakeLongChain is the chain run for as many cycles as
// AETHER_VM_TEST_LONG_CHAIN says, on a VM of AETHER_VM_TEST_LONG_CHAIN_MIB,
// to see what a memory file does over hundreds of sleeps: the median save
// and wake of the last 50 cycles must stay within 1.25 times that of
// cycles 11 to 60, the file's size after the last cycle within 1.25 times
// its size after cycle 50, and its extents under maxExtents.
func TestKVMSleepWakeLongChain(t *testing.T) {
	cycles, _ := strconv.Atoi(os.Getenv("AETHER_VM_TEST_LONG_CHAIN"))
	limitMiB, _ := strconv.Atoi(os.Getenv("AETHER_VM_TEST_LONG_CHAIN_MIB"))
	if cycles < 110 || limitMiB == 0 {
		t.Skip("set AETHER_VM_TEST_LONG_CHAIN to 110 cycles or more and AETHER_VM_TEST_LONG_CHAIN_MIB to the VM's memory")
	}
	const key = "run-sleepwake-long"
	e := kvmEngine(t)
	s := startSleepWake(t, e, key, limitMiB, limitMiB/5)
	memory := filepath.Join(e.path(key, snapshotDir), memoryFile)
	saves, wakes, sizes := make([]time.Duration, cycles+1), make([]time.Duration, cycles+1), make([]uint64, cycles+1)
	extents := 0
	for cycle := 1; cycle <= cycles; cycle++ {
		start := time.Now()
		s.save()
		saves[cycle] = time.Since(start)
		sizes[cycle], extents = allocatedBytes(t, memory), extentCount(t, memory)
		wakes[cycle] = s.wake(cycle%2 == 1)
		t.Logf("cycle %d: save %s, wake %s, memory file %d MiB in %d extents", cycle, saves[cycle].Round(time.Millisecond), wakes[cycle].Round(time.Millisecond), sizes[cycle]>>20, extents)
		if extents > maxExtents {
			t.Fatalf("cycle %d: the memory file has %d extents, want at most %d", cycle, extents, maxExtents)
		}
		if err := s.check(); err != nil {
			t.Fatalf("after wake %d: %v%s", cycle, err, e.logTail(key))
		}
		s.rewrite(uint64(cycle) + 1)
	}
	median := func(d []time.Duration) time.Duration {
		d = slices.Sorted(slices.Values(d))
		return d[len(d)/2]
	}
	for name, took := range map[string][]time.Duration{"save": saves, "wake": wakes} {
		early, late := median(took[11:61]), median(took[cycles-49:])
		t.Logf("median %s of cycles 11 to 60: %s; of the last 50: %s", name, early, late)
		if late > early*5/4 {
			t.Errorf("the median %s went from %s to %s, want at most 1.25 times", name, early, late)
		}
	}
	t.Logf("the memory file held %d MiB after cycle 50 and %d MiB after cycle %d, in %d extents", sizes[50]>>20, sizes[cycles]>>20, cycles, extents)
	if sizes[cycles] > sizes[50]*5/4 {
		t.Errorf("the memory file grew from %d MiB after cycle 50 to %d MiB, want at most 1.25 times", sizes[50]>>20, sizes[cycles]>>20)
	}
}

// The release before this one reads the same snapshot directory, so after
// a rollback it wakes what this release saved. AETHER_VM_TEST_OLDER_TREE
// names a checkout of that release; the test saves two woken VMs, the way
// only this release does, then builds the older server and has the older
// engine wake both, check their guests, save them and wake them again
// (testdata/older_release_wake_test.go.txt). The second VM has the state its
// save replaced still beside the new one, as a server killed between
// writing the record and removing that state leaves it.
func TestKVMAnOlderReleaseWakesWhatThisOneSaved(t *testing.T) {
	tree := os.Getenv("AETHER_VM_TEST_OLDER_TREE")
	if tree == "" {
		t.Skip("set AETHER_VM_TEST_OLDER_TREE to a checkout of the release before this one")
	}
	e := kvmEngine(t)
	var saved []string
	for _, key := range []string{"run-rollback", "run-rollback-killed"} {
		s := startSleepWake(t, e, key, 2048, 256)
		s.save()
		s.wake(true)
		if err := s.check(); err != nil {
			t.Fatalf("%s after its wake: %v%s", key, err, e.logTail(key))
		}
		s.rewrite(2)
		s.save()
		if key == "run-rollback-killed" {
			s.keep(e.path(key, snapshotDir), e.path(key, nextSnapshotDir))
		}
		var gens []string
		for c := 0; c < len(s.gens); {
			n := 1
			for c+n < len(s.gens) && s.gens[c+n] == s.gens[c] {
				n++
			}
			gens = append(gens, strconv.FormatUint(s.gens[c], 10)+"*"+strconv.Itoa(n))
			c += n
		}
		saved = append(saved, key+"|"+s.id+"|"+strings.Join(gens, ","))
	}
	test, err := os.ReadFile("testdata/older_release_wake_test.go.txt")
	if err == nil {
		err = os.WriteFile(filepath.Join(tree, "internal/runtime/vm/older_release_wake_test.go"), test, 0o644)
	}
	if err != nil {
		t.Fatal(err)
	}
	server := filepath.Join(t.TempDir(), "aether-server")
	for _, args := range [][]string{
		{"build", "-buildvcs=false", "-o", server, "./cmd/aether-server"},
		{"test", "-count=1", "-tags", "kvm", "-v", "-run", "^TestKVMOlderReleaseWakes$", "./internal/runtime/vm"},
	} {
		cmd := exec.Command("go", args...)
		cmd.Dir = tree
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "AETHER_VM_TEST_SERVER="+server, "AETHER_VM_TEST_NEWER_SAVED="+strings.Join(saved, " "))
		out, err := cmd.CombinedOutput()
		t.Logf("go %s in %s:\n%s", strings.Join(args, " "), tree, out)
		if err != nil {
			t.Fatal(err)
		}
	}
}
