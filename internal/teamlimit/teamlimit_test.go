package teamlimit

import (
	"math"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/sysstats"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
)

const (
	teamA = teamkey.Key("taaaaaaaaaaaa")
	teamB = teamkey.Key("tbbbbbbbbbbbb")
	gib   = int64(1) << 30
)

var t0 = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func TestShapeSetsNoQuotaOrCapUntilSwitchedOn(t *testing.T) {
	limits := Limits{CPUMilliCores: 4000, MemoryBytes: 8 * gib}
	for _, tc := range []struct {
		name     string
		settings Settings
		want     teamslice.Shape
	}{
		{"zero settings", Settings{}, teamslice.Shape{ReservedMilliCores: 2500}},
		{"quota only", Settings{CPUQuota: true}, teamslice.Shape{ReservedMilliCores: 2500, CPUQuotaMilliCores: 4000}},
		{"cap only", Settings{MemoryCap: true, GuardPercent: 90}, teamslice.Shape{ReservedMilliCores: 2500, MemoryMaxBytes: 8 * gib}},
	} {
		got, err := tc.settings.Shape(2500, limits)
		if err != nil || got != tc.want {
			t.Errorf("%s: Shape = %+v, %v; want %+v", tc.name, got, err, tc.want)
		}
	}
	on := Settings{CPUQuota: true, MemoryCap: true, GuardPercent: 90}
	if got, err := on.Shape(500, Limits{}); err != nil || got != (teamslice.Shape{ReservedMilliCores: 500}) {
		t.Errorf("no limits: Shape = %+v, %v; want no quota and no cap", got, err)
	}
}

func TestAQuotaIsNeverAboveTheLimitItCameFrom(t *testing.T) {
	s := Settings{CPUQuota: true}
	// A limit of 10 vCPUs split over three machines.
	var sum int64
	for _, part := range []int64{3334, 3333, 3333} {
		shape, err := s.Shape(0, Limits{CPUMilliCores: part})
		if err != nil || shape.CPUQuotaMilliCores != 3330 {
			t.Fatalf("a part of %d: quota %d, %v; want 3330", part, shape.CPUQuotaMilliCores, err)
		}
		sum += shape.CPUQuotaMilliCores
	}
	if sum > 10000 {
		t.Errorf("the parts sum to %d, above the limit of 10000", sum)
	}
	if _, err := s.Shape(0, Limits{CPUMilliCores: 9}); err == nil {
		t.Error("a part of 9 thousandths, which would set no quota at all: no error")
	}
	if got, err := (Settings{}).Shape(0, Limits{CPUMilliCores: 9}); err != nil || got.CPUQuotaMilliCores != 0 {
		t.Errorf("the same part with the quota off: %+v, %v; want no quota and no error", got, err)
	}

	if got, err := MilliCores(4); err != nil || got != 4000 {
		t.Errorf("MilliCores(4) = %d, %v; want 4000", got, err)
	}
	for _, vcpus := range []int64{-1, math.MaxInt64/1000 + 1, math.MaxInt64} {
		if got, err := MilliCores(vcpus); err == nil {
			t.Errorf("MilliCores(%d) = %d; want an error", vcpus, got)
		}
	}
}

func TestSettingsRefuseWhatCannotGuard(t *testing.T) {
	for _, percent := range []int{0, 100, -1} {
		s := Settings{MemoryCap: true, GuardPercent: percent}
		if _, err := s.Shape(0, Limits{MemoryBytes: gib}); err == nil {
			t.Errorf("Shape with a guard at %d%%: no error", percent)
		}
		if _, err := s.Guard(teamA, Limits{MemoryBytes: gib}, 0, nil); err == nil {
			t.Errorf("Guard at %d%%: no error", percent)
		}
	}
	s := Settings{MemoryCap: true, GuardPercent: 90}
	if _, err := s.Shape(0, Limits{CPUMilliCores: -1}); err == nil {
		t.Error("Shape with a negative CPU limit: no error")
	}
	if _, err := s.Guard("team", Limits{MemoryBytes: gib}, 0, nil); err == nil {
		t.Error("Guard for an invalid key: no error")
	}
}

func TestGuardStopsTheTeamsLongestPausedThenFreezesWhatGrew(t *testing.T) {
	s := Settings{MemoryCap: true, GuardPercent: 90}
	limits := Limits{MemoryBytes: 10_000_000_000}
	line := uint64(9_000_000_000)
	vms := []teamslice.VM{
		{Team: teamA, ID: "awake-grew", State: teamslice.AwakeWorking, Grew: true},
		{Team: teamA, ID: "awake-flat", State: teamslice.AwakeQuiet},
		{Team: teamA, ID: "paused-new", State: teamslice.Paused, PausedSince: t0.Add(time.Hour)},
		{Team: teamA, ID: "paused-old", State: teamslice.Paused, PausedSince: t0},
		{Team: teamA, ID: "paused-kept", State: teamslice.Paused, PausedSince: t0.Add(-time.Hour), KeepPaused: true},
		{Team: teamB, ID: "other-paused", State: teamslice.Paused, PausedSince: t0.Add(-2 * time.Hour)},
		{Team: teamB, ID: "other-grew", State: teamslice.AwakeWorking, Grew: true},
		{ID: "spare", State: teamslice.Own, Grew: true},
	}

	under, err := s.Guard(teamA, limits, line-1, vms)
	if err != nil || under.Over || under.Stop != nil || under.Freeze != nil || under.LineBytes != line {
		t.Fatalf("one byte under the line: %+v, %v; want nothing to do and a line of %d", under, err, line)
	}

	at, err := s.Guard(teamA, limits, line, vms)
	if err != nil {
		t.Fatal(err)
	}
	if !at.Over || ids(at.Stop) != "paused-old paused-new" || at.Freeze != nil {
		t.Fatalf("at the line: over=%v stop=%q freeze=%q; want paused-old then paused-new and no freeze", at.Over, ids(at.Stop), ids(at.Freeze))
	}

	awake := vms[:2:2]
	awake = append(awake, vms[4:]...)
	none, err := s.Guard(teamA, limits, line, awake)
	if err != nil {
		t.Fatal(err)
	}
	if !none.Over || none.Stop != nil || ids(none.Freeze) != "awake-grew" {
		t.Fatalf("no paused VM left: over=%v stop=%q freeze=%q; want only awake-grew frozen", none.Over, ids(none.Stop), ids(none.Freeze))
	}
}

func TestGuardIsOffWithoutTheCapOrALimit(t *testing.T) {
	vms := []teamslice.VM{{Team: teamA, ID: "paused", State: teamslice.Paused}}
	for name, tc := range map[string]struct {
		s Settings
		l Limits
	}{
		"cap off":  {Settings{CPUQuota: true}, Limits{MemoryBytes: gib}},
		"no limit": {Settings{MemoryCap: true, GuardPercent: 90}, Limits{}},
	} {
		d, err := tc.s.Guard(teamA, tc.l, 1<<40, vms)
		if err != nil || d.Over || d.Stop != nil || d.Freeze != nil {
			t.Errorf("%s: %+v, %v; want nothing to do", name, d, err)
		}
	}
}

func TestHeldTellsOnceAStretch(t *testing.T) {
	s := Settings{HeldAfter: 10 * time.Minute, HeldGap: time.Minute}
	var h Held
	var cpu sysstats.CgroupCPUStat
	now := t0
	// step is one reading 10 s later, in which the quota stopped the
	// slice in throttled of 1000 periods.
	step := func(throttled uint64) HeldState {
		now = now.Add(10 * time.Second)
		cpu.Periods += 1000
		cpu.Throttled += throttled
		return h.Observe(now, cpu, s)
	}

	if st := h.Observe(now, cpu, s); st.Held || st.Tell {
		t.Fatalf("first reading: %+v; want not held", st)
	}
	if st := step(499); st.Held || !st.Since.IsZero() {
		t.Fatalf("under half the periods: %+v; want not held", st)
	}
	start := now.Add(10 * time.Second)
	tells := 0
	for range 59 {
		if st := step(500); !st.Held || !st.Since.Equal(start) || st.Tell {
			t.Fatalf("at %v: %+v; want held since %v and nothing told yet", now.Sub(start), st, start)
		}
	}
	// A dip shorter than the gap does not end the stretch.
	if st := step(0); st.Held || !st.Since.Equal(start) {
		t.Fatalf("short dip: %+v; want the stretch kept", st)
	}
	for range 30 {
		if st := step(1000); st.Tell {
			tells++
			if now.Sub(start) != 10*time.Minute {
				t.Errorf("told %v into the stretch; want 10m", now.Sub(start))
			}
		}
	}
	if tells != 1 {
		t.Fatalf("told %d times in one stretch; want 1", tells)
	}

	for range 6 {
		step(0)
	}
	if st := step(0); !st.Since.IsZero() {
		t.Fatalf("a minute under the limit: %+v; want the stretch ended", st)
	}
	for range 61 {
		if st := step(1000); st.Tell {
			tells++
		}
	}
	if tells != 2 {
		t.Fatalf("told %d times over two stretches; want 2", tells)
	}

	// A slice made again under the same name starts its counters at 0.
	cpu = sysstats.CgroupCPUStat{Periods: 10, Throttled: 10}
	if st := h.Observe(now.Add(10*time.Second), cpu, s); st.Held {
		t.Fatalf("counters went back: %+v; want not held", st)
	}
}

func ids(vms []teamslice.VM) string {
	out := ""
	for i, v := range vms {
		if i > 0 {
			out += " "
		}
		out += v.ID
	}
	return out
}
