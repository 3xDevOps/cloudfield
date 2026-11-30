package scheduler

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/sysstats"
)

type cpuRuntime struct {
	runtime.Runtime
	use map[runtime.ID]sysstats.CgroupCPUStat
}

func (r *cpuRuntime) CPUUse(context.Context) (map[runtime.ID]sysstats.CgroupCPUStat, error) {
	return r.use, nil
}

// heldAfter reads VM vm-a every 10 s for span, each reading adding to its
// counters the periods, throttled periods and microseconds waited of one
// step, and returns the lines its session then shows.
func heldAfter(t *testing.T, span time.Duration, periods, throttled uint64, waited float64) []string {
	t.Helper()
	rt := &cpuRuntime{}
	s := &Scheduler{cfg: Config{Runtime: rt}, runs: map[domain.RunID]*supervised{"run": {runID: "run", containerID: "vm-a"}}}
	start := time.Now()
	use := sysstats.CgroupCPUStat{Periods: 1000, Throttled: 50, PressureSomeUsec: new(float64), QuotaCores: 2}
	for at := time.Duration(0); at <= span; at += vmCPUCheck {
		pressure := *use.PressureSomeUsec
		use.PressureSomeUsec = &pressure
		rt.use = map[runtime.ID]sysstats.CgroupCPUStat{"vm-a": use}
		s.readVMCPU(t.Context(), rt, func() time.Time { return start.Add(at) })
		use.Periods += periods
		use.Throttled += throttled
		*use.PressureSomeUsec += waited
	}
	return s.Held("run").Lines
}

func TestHeldSaysOnlyWhatTheVMsOwnCountersShow(t *testing.T) {
	t.Parallel()
	const limit = "This session's VM reached its limit of 2 CPUs in 120 of its last 600 periods. An admin sets the limit in Settings → Server → Session limits."
	for _, c := range []struct {
		name               string
		span               time.Duration
		periods, throttled uint64
		waited             float64
		want               []string
	}{
		{"idle, waiting on the model or on disk", time.Minute, 0, 0, 0, nil},
		{"a burst below the share", time.Minute, 100, 9, 500_000, nil},
		{"held by its quota only", time.Minute, 100, 20, 500_000, []string{limit}},
		{"held by a busy machine only", time.Minute, 0, 0, 3_800_000,
			[]string{"This session's VM waited for CPU in 38% of the last minute: the machine is busy."}},
		{"held by both", time.Minute, 100, 20, 3_800_000,
			[]string{limit, "This session's VM waited for CPU in 38% of the last minute."}},
		{"a shorter window", 40 * time.Second, 0, 0, 3_800_000,
			[]string{"This session's VM waited for CPU in 38% of the last 40 seconds: the machine is busy."}},
		{"sampled under 30 s", 20 * time.Second, 100, 100, 10_000_000, nil},
	} {
		if got := heldAfter(t, c.span, c.periods, c.throttled, c.waited); !slices.Equal(got, c.want) {
			t.Errorf("%s: lines = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestHeldForgetsAVMNoLongerRead(t *testing.T) {
	t.Parallel()
	rt := &cpuRuntime{}
	s := &Scheduler{cfg: Config{Runtime: rt}, runs: map[domain.RunID]*supervised{"run": {runID: "run", containerID: "vm-a"}}}
	start := time.Now()
	for i := range 7 {
		w := float64(i) * 10_000_000
		rt.use = map[runtime.ID]sysstats.CgroupCPUStat{"vm-a": {PressureSomeUsec: &w}}
		s.readVMCPU(t.Context(), rt, func() time.Time { return start.Add(time.Duration(i) * vmCPUCheck) })
	}
	if len(s.Held("run").Lines) != 1 {
		t.Fatalf("lines = %q, want the waiting line", s.Held("run").Lines)
	}
	s.runs["run"].asleepSince = start
	if lines := s.Held("run").Lines; len(lines) != 0 {
		t.Fatalf("an asleep VM: lines = %q", lines)
	}
	s.runs["run"].asleepSince = time.Time{}
	s.runs["run"].paused = true
	if lines := s.Held("run").Lines; len(lines) != 0 {
		t.Fatalf("a paused VM: lines = %q", lines)
	}
	s.runs["run"].paused = false
	rt.use = nil
	s.readVMCPU(t.Context(), rt, func() time.Time { return start.Add(2 * time.Minute) })
	if held := s.Held("run"); len(held.Lines) != 0 || len(s.vmCPU.rings) != 0 {
		t.Fatalf("a VM gone, frozen or stopped: held = %+v, rings = %v", held, s.vmCPU.rings)
	}
}

// A unit started again under the same name counts from zero: its readings
// are not subtracted from the unit before it.
func TestHeldStartsOverWhenTheVMsCountersFell(t *testing.T) {
	t.Parallel()
	rt := &cpuRuntime{}
	s := &Scheduler{cfg: Config{Runtime: rt}, runs: map[domain.RunID]*supervised{"run": {runID: "run", containerID: "vm-a"}}}
	start := time.Now()
	read := func(at time.Duration, use sysstats.CgroupCPUStat) {
		rt.use = map[runtime.ID]sysstats.CgroupCPUStat{"vm-a": use}
		s.readVMCPU(t.Context(), rt, func() time.Time { return start.Add(at) })
	}
	read(0, sysstats.CgroupCPUStat{UsageUsec: 9_000_000, Periods: 6000, Throttled: 20, QuotaCores: 2})
	read(10*time.Second, sysstats.CgroupCPUStat{UsageUsec: 500_000, Periods: 500, Throttled: 60, QuotaCores: 2})
	if held := s.Held("run"); len(held.Lines) != 0 {
		t.Fatalf("right after the unit started again: lines = %q, want none", held.Lines)
	}
	for i := uint64(1); i <= 4; i++ {
		read(time.Duration(1+i)*10*time.Second, sysstats.CgroupCPUStat{UsageUsec: 500_000 + i*100_000, Periods: 500 + i*100, Throttled: 60 + i*25, QuotaCores: 2})
	}
	want := "This session's VM reached its limit of 2 CPUs in 100 of its last 400 periods. An admin sets the limit in Settings → Server → Session limits."
	if lines := s.Held("run").Lines; !slices.Equal(lines, []string{want}) {
		t.Fatalf("lines = %q, want %q", lines, want)
	}
}

// A watch that stalled says nothing from what it kept, and its next
// reading begins a new window.
func TestHeldDropsReadingsOfAStalledWatch(t *testing.T) {
	t.Parallel()
	rt := &cpuRuntime{}
	s := &Scheduler{cfg: Config{Runtime: rt}, runs: map[domain.RunID]*supervised{"run": {runID: "run", containerID: "vm-a"}}}
	start := time.Now().Add(-10 * time.Minute)
	read := func(at time.Duration, waited float64) {
		rt.use = map[runtime.ID]sysstats.CgroupCPUStat{"vm-a": {PressureSomeUsec: &waited}}
		s.readVMCPU(t.Context(), rt, func() time.Time { return start.Add(at) })
	}
	read(0, 0)
	read(time.Minute/2, 30_000_000)
	if lines := s.Held("run").Lines; len(lines) != 0 {
		t.Fatalf("readings ten minutes old: lines = %q, want none", lines)
	}
	read(10*time.Minute, 30_000_000)
	if n := len(s.vmCPU.rings["vm-a"]); n != 1 {
		t.Fatalf("after a gap of minutes the VM keeps %d readings, want only the new one", n)
	}
}
