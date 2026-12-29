//go:build kvm

package vm

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

// oldHelper answers Sync as the helper of a release before the list of
// free frames does: with none.
type oldHelper struct{ helper }

func (h oldHelper) Sync(ctx context.Context, _ int) (guest.FreeFrames, error) {
	return h.helper.Sync(ctx, 0)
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
	for cycle := 1; cycle <= 3; cycle++ {
		logs.Reset()
		s.save()
		warned := strings.Contains(logs.String(), "nothing punched out of the memory file") && strings.Contains(logs.String(), "punched_bytes=0")
		// The first save is of a guest that maps no file.
		if warned != (cycle > 1) {
			t.Fatalf("save %d logged %q; want the warning that nothing was punched for a woken guest only", cycle, logs.String())
		}
		s.wake(cycle%2 == 1)
		if err := s.check(); err != nil {
			t.Fatalf("after wake %d: %v%s", cycle, err, e.logTail(key))
		}
		s.rewrite(uint64(cycle) + 1)
	}
}

// TestKVMSleepWakeLongChain is the chain run for as many cycles as
// CLOUDFIELD_VM_TEST_LONG_CHAIN says, on a VM of CLOUDFIELD_VM_TEST_LONG_CHAIN_MIB,
// to see what a memory file does over hundreds of sleeps: the median save
// and wake of the last 50 cycles must stay within 1.25 times that of
// cycles 11 to 60, the file's size after the last cycle within 1.25 times
// its size after cycle 50, and its extents under maxExtents. With
// CLOUDFIELD_VM_TEST_LONG_CHAIN_VMS it runs that many such VMs at once.
func TestKVMSleepWakeLongChain(t *testing.T) {
	cycles, limitMiB := envInt("CLOUDFIELD_VM_TEST_LONG_CHAIN", 0), envInt("CLOUDFIELD_VM_TEST_LONG_CHAIN_MIB", 0)
	if cycles < 110 || limitMiB == 0 {
		t.Skip("set CLOUDFIELD_VM_TEST_LONG_CHAIN to 110 cycles or more and CLOUDFIELD_VM_TEST_LONG_CHAIN_MIB to the VM's memory")
	}
	e := kvmEngine(t)
	for n := range envInt("CLOUDFIELD_VM_TEST_LONG_CHAIN_VMS", 1) {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			t.Parallel()
			longChain(t, e, "run-sleepwake-long-"+strconv.Itoa(n), cycles, limitMiB)
		})
	}
}

func longChain(t *testing.T, e *engine, key string, cycles, limitMiB int) {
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
