package vm

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A VM's CPU counters are its unit's; a frozen VM and a stopped one have
// none, and the stats carry the unit's periods.
func TestCPUUseIsWhatTheUnitWaited(t *testing.T) {
	h := newHarness(t)
	for _, key := range []string{"run-a", "run-b", "run-c"} {
		h.createStarted(key, sessionSpec(key))
	}
	cgroup := func(key, name string) string { return filepath.Join(h.units.cgroup(unitName(key)), name) }
	stat := []byte("usage_usec 900\nnr_periods 60\nnr_throttled 12\nthrottled_usec 3400\n")
	if err := errors.Join(
		os.WriteFile(cgroup("run-a", "cpu.stat"), stat, 0o644),
		os.WriteFile(cgroup("run-a", "cpu.pressure"), []byte("some avg10=0 avg60=0 avg300=0 total=7000\nfull avg10=0 avg60=0 avg300=0 total=0\n"), 0o644),
		os.WriteFile(cgroup("run-a", "cpu.max"), []byte("150000 100000\n"), 0o644),
		os.WriteFile(cgroup("run-b", "cpu.stat"), stat, 0o644),
		os.WriteFile(cgroup("run-b", "cgroup.freeze"), []byte("1\n"), 0o644),
		os.WriteFile(cgroup("run-c", "cpu.stat"), stat, 0o644),
	); err != nil {
		t.Fatal(err)
	}
	if err := h.engine.stop(t.Context(), "run-c", time.Second); err != nil {
		t.Fatal(err)
	}
	use, err := h.engine.cpuUse()
	a := use["vm-run-a"]
	if err != nil || len(use) != 1 || a.Periods != 60 || a.Throttled != 12 || a.QuotaCores != 1.5 || a.PressureSomeUsec == nil || *a.PressureSomeUsec != 7000 {
		t.Fatalf("CPU use = %+v, %v; want only run-a's counters", use, err)
	}
	stats, err := h.engine.stats(t.Context())
	if err != nil || len(stats) == 0 || stats[0].CPUPeriods != 60 || stats[0].CPUThrottledPeriods != 12 {
		t.Errorf("stats = %+v, %v; want run-a's periods", stats, err)
	}
}
