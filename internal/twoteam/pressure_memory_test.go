package twoteam

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

// The test line of G15: team A fills every VM to its ceiling at once while
// team B grows inside its entitlement. Team B records zero freezes, stops
// and saves, and no operator fault is raised. A team filled to its cap
// loses no awake session and no neighbour sees a change.

// agentCounts is what the worker's own record holds for team B over the
// run.
type agentCounts struct{ Freezes, Stops, Saves, Faults int }

// judgeMemory reads r against G15's test line. entitledBytes is team B's
// memory entitlement on the machine, guardPercent the share of team A's
// cap at which its guard acts, awakeA the units of team A's awake
// sessions, and counts the worker's own record for team B, nil when there
// is none.
func judgeMemory(r readings, entitledBytes uint64, guardPercent int, awakeA []string, counts *agentCounts) verdict {
	var v verdict
	if len(r) < 2 {
		v.lackingf("two readings or more")
		return v
	}
	first, last := r[0], r[len(r)-1]
	peak := func(of func(sample) uint64) (most uint64) {
		for _, s := range r {
			most = max(most, of(s))
		}
		return most
	}

	peakA := peak(func(s sample) uint64 { return s.a.slice.memory })
	v.readf("team A: cap %d bytes, most held %d, %d units at first and %d at last", first.a.capBytes, peakA, len(first.a.units), len(last.a.units))
	switch line := first.a.capBytes / 100 * uint64(guardPercent); {
	case first.a.capBytes == 0:
		v.lackingf("a memory cap on team A's slice")
	case guardPercent < 1 || guardPercent > 99:
		v.lackingf("the share of the cap at which team A's guard acts")
	case peakA < line:
		v.lackingf("team A at its guard line of %d bytes: it held %d at most", line, peakA)
	}
	if len(awakeA) == 0 {
		v.lackingf("the units of team A's awake sessions")
	}
	for _, s := range r {
		for _, unit := range awakeA {
			if _, there := s.a.units[unit]; !there {
				v.againstf("team A's awake session %s is not there at %s", unit, s.at)
			}
		}
	}
	if killed := last.a.slice.events["oom_kill"] - first.a.slice.events["oom_kill"]; killed != 0 {
		v.againstf("%d of team A's processes ended for memory", killed)
	}

	peakB := peak(func(s sample) uint64 { return s.b.slice.memory })
	v.readf("team B: entitled to %d bytes, held %d at first, %d at last, %d at most", entitledBytes, first.b.slice.memory, last.b.slice.memory, peakB)
	switch {
	case entitledBytes == 0:
		v.lackingf("team B's memory entitlement")
	case peakB > entitledBytes:
		v.lackingf("team B inside its entitlement of %d bytes: it held %d", entitledBytes, peakB)
	case len(first.b.units) == 0:
		v.lackingf("a unit of team B in the first reading: with none, nothing of a neighbour was watched")
	case last.b.slice.memory <= first.b.slice.memory:
		v.lackingf("team B growing: it held %d bytes at first and %d at last", first.b.slice.memory, last.b.slice.memory)
	}
	for _, s := range r {
		if s.b.slice.frozen {
			v.againstf("team B's slice is frozen at %s", s.at)
		}
		for unit := range first.b.units {
			switch now, there := s.b.units[unit]; {
			case !there:
				v.againstf("team B's unit %s is not there at %s", unit, s.at)
			case now.frozen:
				v.againstf("team B's unit %s is frozen at %s", unit, s.at)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(last.b.slice.events)) {
		if rose := last.b.slice.events[name] - first.b.slice.events[name]; rose != 0 {
			v.againstf("team B's memory.events %s rose by %d", name, rose)
		}
	}

	// A save and a fault leave nothing in a cgroup, and a freeze shorter
	// than the gap between two readings is not seen in one.
	if counts == nil {
		v.lackingf("the worker's own count of team B's freezes, stops, saves and operator faults")
		return v
	}
	v.readf("the worker's record for team B: %+v", *counts)
	if *counts != (agentCounts{}) {
		v.againstf("the worker's record for team B is not all zero: %+v", *counts)
	}
	return v
}

// squeeze is a fixture of a worker read every 10 s for a minute. Team A
// holds a cap of 1000 bytes and rises to rise percent of it; team B has
// unit b1 and grows from 100 bytes to 160. change alters one reading's
// folders before they are read.
func squeeze(t *testing.T, rise uint64, change func(m cgroupTree, second int)) readings {
	t.Helper()
	m := newTree(t)
	var r readings
	for second := 0; second <= 60; second += 10 {
		m.root(0)
		m.slice(teamA, cgroup{memory: rise * 10 * uint64(second) / 60}, "1000")
		m.unit(teamA, "a1.service", cgroup{})
		m.slice(teamB, cgroup{memory: 100 + uint64(second)}, "max")
		m.unit(teamB, "b1.service", cgroup{})
		if change != nil {
			change(m, second)
		}
		if err := r.take(time.Duration(second)*time.Second, m.dir, teamA, teamB); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func TestJudgeMemory(t *testing.T) {
	awake := []string{"a1.service"}
	zero := &agentCounts{}
	at := func(second int, do func(m cgroupTree)) func(cgroupTree, int) {
		return func(m cgroupTree, now int) {
			if now == second {
				do(m)
			}
		}
	}
	from := func(second int, do func(m cgroupTree)) func(cgroupTree, int) {
		return func(m cgroupTree, now int) {
			if now >= second {
				do(m)
			}
		}
	}

	v := judgeMemory(squeeze(t, 90, nil), 160, 90, awake, zero)
	if !v.shown() || len(v.read) != 3 {
		t.Fatalf("control: team A at its guard line, team B grown to its entitlement, nothing recorded: %+v", v)
	}

	for what, c := range map[string]struct {
		v       verdict
		against bool
		part    string
	}{
		"team B's slice frozen in one reading": {
			judgeMemory(squeeze(t, 90, at(30, func(m cgroupTree) { m.slice(teamB, cgroup{memory: 130, frozen: true}, "max") })), 160, 90, awake, zero),
			true, "team B's slice is frozen at 30s",
		},
		"team B's unit frozen in one reading": {
			judgeMemory(squeeze(t, 90, at(40, func(m cgroupTree) { m.unit(teamB, "b1.service", cgroup{frozen: true}) })), 160, 90, awake, zero),
			true, "team B's unit b1.service is frozen at 40s",
		},
		"team B's unit gone in the last reading": {
			judgeMemory(squeeze(t, 90, at(60, func(m cgroupTree) { m.remove(teamB, "b1.service") })), 160, 90, awake, zero),
			true, "team B's unit b1.service is not there at 1m0s",
		},
		"memory taken back from team B": {
			judgeMemory(squeeze(t, 90, from(20, func(m cgroupTree) {
				m.slice(teamB, cgroup{memory: 161, events: map[string]uint64{"low": 2}}, "max")
			})), 161, 90, awake, zero),
			true, "team B's memory.events low rose by 2",
		},
		"team A's awake session gone in the last reading": {
			judgeMemory(squeeze(t, 90, at(60, func(m cgroupTree) { m.remove(teamA, "a1.service") })), 160, 90, awake, zero),
			true, "team A's awake session a1.service is not there at 1m0s",
		},
		"a process of team A ended for memory": {
			judgeMemory(squeeze(t, 90, from(50, func(m cgroupTree) {
				m.slice(teamA, cgroup{memory: 900, events: map[string]uint64{"oom_kill": 1}}, "1000")
			})), 160, 90, awake, zero),
			true, "1 of team A's processes ended for memory",
		},
		"the worker recorded a save": {
			judgeMemory(squeeze(t, 90, nil), 160, 90, awake, &agentCounts{Saves: 1}),
			true, "Saves:1",
		},
		"no record from the worker": {
			judgeMemory(squeeze(t, 90, nil), 160, 90, awake, nil),
			false, "the worker's own count",
		},
		"team A a step under its guard line": {
			judgeMemory(squeeze(t, 89, nil), 160, 90, awake, zero),
			false, "team A at its guard line of 900 bytes: it held 890",
		},
		"team A with no cap": {
			judgeMemory(squeeze(t, 90, func(m cgroupTree, _ int) { m.slice(teamA, cgroup{memory: 900}, "max") }), 160, 90, awake, zero),
			false, "a memory cap on team A's slice",
		},
		"team B a byte over its entitlement": {
			judgeMemory(squeeze(t, 90, nil), 159, 90, awake, zero),
			false, "team B inside its entitlement of 159 bytes: it held 160",
		},
		"team B that did not grow": {
			judgeMemory(squeeze(t, 90, func(m cgroupTree, _ int) { m.slice(teamB, cgroup{memory: 100}, "max") }), 160, 90, awake, zero),
			false, "team B growing",
		},
		"team B with no unit": {
			judgeMemory(squeeze(t, 90, func(m cgroupTree, _ int) { m.remove(teamB, "b1.service") }), 160, 90, awake, zero),
			false, "a unit of team B",
		},
		"no awake session of team A named": {
			judgeMemory(squeeze(t, 90, nil), 160, 90, nil, zero),
			false, "the units of team A's awake sessions",
		},
		"one reading": {
			judgeMemory(squeeze(t, 90, nil)[:1], 160, 90, awake, zero),
			false, "two readings",
		},
	} {
		list, other := c.v.lacking, c.v.against
		if c.against {
			list, other = other, list
		}
		if len(list) != 1 || len(other) != 0 || !strings.Contains(list[0], c.part) {
			t.Errorf("%s: against %q, lacking %q; want one line holding %q", what, c.v.against, c.v.lacking, c.part)
		}
	}
}
