package scheduler

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/sysstats"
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

// frozenCPURuntime reads CPU as the VM runtime does: a frozen VM has no
// counters, though its unit keeps them.
type frozenCPURuntime struct {
	cpuRuntime
	frozenVMs
}

// A start or a wake counts only the CPU its VM used meanwhile: from zero
// in the new unit of a VM that was not running, and not at all for a VM
// frozen as it began, whose unit runs on with the counters of its boot.
func TestCPUFiguresCountOnlyTheStartOrWake(t *testing.T) {
	t.Parallel()
	usec := func(v float64) *float64 { return &v }
	after := sysstats.CgroupCPUStat{UsageUsec: 5_400_000_000, PressureSomeUsec: usec(900_000_000)}
	for _, c := range []struct {
		name   string
		before map[runtime.ID]sysstats.CgroupCPUStat
		frozen []runtime.ID
		want   []any
	}{
		{"running", map[runtime.ID]sysstats.CgroupCPUStat{"vm-a": {UsageUsec: 5_000_000_000, PressureSomeUsec: usec(800_000_000)}}, nil,
			[]any{"vm_cpu_ms", uint64(400_000), "vm_cpu_wait_ms", int64(100_000)}},
		{"not running", nil, nil, []any{"vm_cpu_ms", uint64(5_400_000), "vm_cpu_wait_ms", int64(900_000)}},
		{"frozen for memory", nil, []runtime.ID{"vm-a"}, nil},
	} {
		rt := &frozenCPURuntime{cpuRuntime: cpuRuntime{use: c.before}, frozenVMs: frozenVMs{frozen: c.frozen}}
		s := &Scheduler{cfg: Config{Runtime: rt}}
		mark := s.markCPU(t.Context(), "vm-a")
		rt.use, rt.frozen = map[runtime.ID]sysstats.CgroupCPUStat{"vm-a": after}, nil
		attrs := cpuAttrs(t.Context(), mark)
		var got []any
		if i := slices.Index(attrs, any("vm_cpu_ms")); i >= 0 {
			got = attrs[i:]
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: VM figures = %v, want %v", c.name, got, c.want)
		}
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
