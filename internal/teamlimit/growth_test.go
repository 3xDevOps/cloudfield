package teamlimit

import (
	"math"
	"testing"
	"time"
)

func growthSample() GrowthSample {
	const host = 4<<30 + 128<<20
	return GrowthSample{
		Used: 9 << 30, Limit: 10 << 30, Ceiling: 18 << 30,
		TeamRoom: host, WorkerRoom: host, HostDelta: host, GuardClear: true,
	}
}

func TestGrowthNeedsTenSecondsAtNinetyPercentPerMeasuredLimit(t *testing.T) {
	var g Growth
	s := growthSample()
	check := func(seconds int, target uint64) {
		t.Helper()
		got := g.Observe(t0.Add(time.Duration(seconds)*time.Second), s)
		if want := (GrowthDecision{Measured: s.Limit, Target: target}); got != want {
			t.Fatalf("after %ds: got %+v, want %+v", seconds, got, want)
		}
	}
	check(0, 0)
	check(5, 0)
	s.Used--
	check(9, 0)
	s.Used++
	check(10, 0)
	check(15, 0)
	check(19, 0)
	check(20, 14<<30)
	check(25, 0)
	check(30, 0)
	s.Limit, s.Used = 14<<30, 14<<30
	check(31, 0)
	check(36, 0)
	check(41, 18<<30)
}

func TestGrowthNeedsANewKillAtThisLimit(t *testing.T) {
	var g Growth
	s := growthSample()
	s.Used = 0
	for seconds, tc := range []struct{ limit, kills, target uint64 }{
		{10 << 30, 2, 0},
		{10 << 30, 2, 0},
		{10 << 30, 5, 14 << 30},
		{14 << 30, 6, 0},
		{14 << 30, 6, 0},
		{14 << 30, 7, 18 << 30},
	} {
		s.Limit, s.Kills = tc.limit, tc.kills
		got := g.Observe(t0.Add(time.Duration(seconds)*time.Second), s)
		if want := (GrowthDecision{Measured: tc.limit, Target: tc.target}); got != want {
			t.Fatalf("after %ds: got %+v, want %+v", seconds, got, want)
		}
	}
}

func TestGrowthDoesNotReplayABlockedKill(t *testing.T) {
	var g Growth
	s := growthSample()
	g.Observe(t0, s)
	s.Kills++
	s.GuardClear = false
	if got := g.Observe(t0.Add(5*time.Second), s); got.Target != 0 || got.Blocked != "memory guard" {
		t.Fatalf("kill during guard: %+v", got)
	}
	s.GuardClear = true
	if got := g.Observe(t0.Add(10*time.Second), s); got.Target != 0 {
		t.Fatalf("replayed kill or kept earlier pressure: %+v", got)
	}
	if got := g.Observe(t0.Add(15*time.Second), s); got.Target != 14<<30 {
		t.Fatalf("ten seconds of pressure since kill: %+v", got)
	}
}

func TestGrowthBreaksPressureAcrossGapsAndStaleSamples(t *testing.T) {
	for _, tc := range []struct {
		name string
		at   time.Duration
		edit func(*GrowthSample)
	}{
		{"duplicate", 5 * time.Second, nil},
		{"backwards", 4 * time.Second, nil},
		{"gap", 10*time.Second + 1, nil},
		{"missing", 6 * time.Second, func(s *GrowthSample) { s.Limit = 0 }},
		{"counter went back", 6 * time.Second, func(s *GrowthSample) { s.Kills-- }},
	} {
		var g Growth
		s := growthSample()
		s.Kills = 3
		g.Observe(t0, s)
		g.Observe(t0.Add(5*time.Second), s)
		changed := s
		if tc.edit != nil {
			tc.edit(&changed)
		}
		if got := g.Observe(t0.Add(tc.at), changed); got.Target != 0 {
			t.Errorf("%s: proposed %+v on interrupted sample", tc.name, got)
		}
		next := max(10*time.Second, tc.at+time.Second)
		if got := g.Observe(t0.Add(next), s); got.Target != 0 {
			t.Errorf("%s: kept pressure across interruption: %+v", tc.name, got)
		}
	}
}

func TestGrowthRequiresRoomForTheWholeStep(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*GrowthSample)
		want string
	}{
		{"ceiling", func(s *GrowthSample) { s.Ceiling = 14<<30 - 1 }, "session memory ceiling"},
		{"team", func(s *GrowthSample) { s.TeamRoom-- }, "team memory limit"},
		{"worker", func(s *GrowthSample) { s.WorkerRoom-- }, "worker memory"},
		{"guard", func(s *GrowthSample) { s.GuardClear = false }, "memory guard"},
		{"delta", func(s *GrowthSample) { s.HostDelta = 4<<30 - 1 }, "missing measurement"},
		{"usage", func(s *GrowthSample) { s.Used = s.Limit + 1 }, "missing measurement"},
		{"overflow", func(s *GrowthSample) { s.Limit, s.Ceiling = math.MaxUint64-1, math.MaxUint64 }, "session memory ceiling"},
	} {
		var g Growth
		s := growthSample()
		tc.edit(&s)
		g.Observe(t0, s)
		s.Kills++
		if got := g.Observe(t0.Add(time.Second), s); got != (GrowthDecision{Measured: s.Limit, Blocked: tc.want}) {
			t.Errorf("%s: got %+v, want blocked by %s", tc.name, got, tc.want)
		}
	}
}
