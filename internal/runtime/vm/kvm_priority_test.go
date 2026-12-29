//go:build kvm

package vm

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// TestKVMSessionVMRunsAheadForCPUUntilItsStartIsDone reads the cpu.weight
// the kernel holds for a session VM's unit: the raised one from its start and
// from its wake, through systemd applying the unit's settings again, and
// the weight of every other unit once the start is reported done.
func TestKVMSessionVMRunsAheadForCPUUntilItsStartIsDone(t *testing.T) {
	e := kvmEngine(t)
	key := "run-vmtest-priority"
	kvmSession(t, e, key)
	weight := func() string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(e.cgroupRoot, runtime.SessionSlice, unitName(key), "cpu.weight"))
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(data))
	}
	lowered := func(when string) {
		t.Helper()
		for deadline := time.Now().Add(30 * time.Second); weight() != "100"; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s the unit's cpu.weight is %s, want 100", when, weight())
			}
		}
	}
	if got := weight(); got != "1000" {
		t.Fatalf("a started session VM's cpu.weight is %s, want 1000", got)
	}
	rec, err := e.load(key)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.units.SetProperty(t.Context(), unitName(key), "MemoryMax="+strconv.FormatInt(unitMemoryMiB(rec)<<20, 10)); err != nil {
		t.Fatal(err)
	}
	if got := weight(); got != "1000" {
		t.Fatalf("after systemd applied the unit's settings again its cpu.weight is %s, want 1000", got)
	}
	e.endStartPriority(key)
	lowered("after its start was done")

	if err = e.save(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if err = e.restore(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if got := weight(); got != "1000" {
		t.Fatalf("a woken session VM's cpu.weight is %s, want 1000", got)
	}
	e.endStartPriority(key)
	lowered("after its wake was done")
}
