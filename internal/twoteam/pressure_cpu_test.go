package twoteam

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// The test line of G13: on a full worker team A burns every vCPU and
// starts 30 sandboxes; team B, with its share awake, gets 95% of its floor
// per slot over 60 s, with at most 50 ms added to the p95 echo.
const (
	stormWindow  = 60 * time.Second
	floorPercent = 95
	stormStarts  = 30
	echoAdded    = 50 * time.Millisecond
)

// p95 is the nearest-rank 95th percentile of a non-empty list.
func p95(d []time.Duration) time.Duration {
	sorted := slices.Sorted(slices.Values(d))
	return sorted[(len(sorted)*95+99)/100-1]
}

// judgeCPU reads r against G13's test line. slots are the units of team
// B's awake sessions, each under a load that wants more than its floor
// for the whole run: a slot that asks for less gets less, and reads here
// as one that was kept short. floorMilli is the slot floor in thousandths
// of a core. quiet and storm are the echo times read with and without the
// load.
func judgeCPU(r readings, floorMilli int64, slots []string, quiet, storm []time.Duration) verdict {
	var v verdict
	switch {
	case floorMilli <= 0 || len(slots) == 0:
		v.lackingf("the slot floor and the units of team B's awake slots")
		return v
	case len(r) < 2 || r[len(r)-1].at-r[0].at < stormWindow:
		v.lackingf("readings that span %s: no slot was read over one whole window", stormWindow)
		return v
	}
	first, last := r[0], r[len(r)-1]
	span := last.at - first.at

	for _, slot := range slots {
		// Every reading counts, also one that ends no window: a slot that
		// is not there once, or counts less than before, was not one unit
		// for the whole run.
		lacks := ""
		for i, s := range r {
			now, there := s.b.units[slot]
			if !there {
				lacks = "has no reading at " + s.at.String()
			} else if i > 0 && now.cpuUsec < r[i-1].b.units[slot].cpuUsec {
				lacks = "counts less CPU at " + s.at.String() + " than before: the unit was made anew"
			}
			if lacks != "" {
				break
			}
		}
		least, windows := int64(-1), 0
		for i, from := range r {
			j := slices.IndexFunc(r[i:], func(s sample) bool { return s.at-from.at >= stormWindow })
			if j < 0 || lacks != "" {
				break
			}
			to := r[i+j]
			owed := (to.at - from.at).Microseconds() * floorMilli / 1000
			share := int64(to.b.units[slot].cpuUsec-from.b.units[slot].cpuUsec) * 100 / owed
			if least < 0 || share < least {
				least = share
			}
			windows++
		}
		switch {
		case lacks != "":
			v.lackingf("slot %s %s", slot, lacks)
		default:
			v.readf("slot %s: at least %d%% of its floor of %d thousandths of a core in each of %d windows of %s", slot, least, floorMilli, windows, stormWindow)
			if least < floorPercent {
				v.againstf("slot %s got %d%% of its floor in one window of %s; the line is %d%%", slot, least, stormWindow, floorPercent)
			}
		}
	}

	started := map[string]bool{}
	for _, s := range r[1:] {
		for unit := range s.a.units {
			if _, before := first.a.units[unit]; !before {
				started[unit] = true
			}
		}
	}
	v.readf("team A: %d units started, %d thousandths of a core used; the machine: %d",
		len(started), milliCores(last.a.slice.cpuUsec-first.a.slice.cpuUsec, span), milliCores(last.machineUsec-first.machineUsec, span))
	if len(started) < stormStarts {
		v.lackingf("team A started %d sandboxes during the readings; the line asks for %d", len(started), stormStarts)
	}

	if len(quiet) == 0 || len(storm) == 0 {
		v.lackingf("echo times with the load (%d read) and without it (%d read)", len(storm), len(quiet))
		return v
	}
	added := p95(storm) - p95(quiet)
	v.readf("p95 echo: %s without the load over %d echoes, %s with it over %d", p95(quiet), len(quiet), p95(storm), len(storm))
	if added > echoAdded {
		v.againstf("the load added %s to the p95 echo; the line is %s", added, echoAdded)
	}
	return v
}

func TestP95(t *testing.T) {
	ms := func(n ...int) []time.Duration {
		var out []time.Duration
		for _, v := range n {
			out = append(out, time.Duration(v)*time.Millisecond)
		}
		return out
	}
	hundred := make([]int, 100)
	for i := range hundred {
		hundred[99-i] = i + 1
	}
	for name, c := range map[string]struct {
		in   []time.Duration
		want time.Duration
	}{
		"one":               {ms(7), 7 * time.Millisecond},
		"twenty":            {ms(1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20), 19 * time.Millisecond},
		"twenty-one":        {ms(1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21), 20 * time.Millisecond},
		"a hundred, sorted": {ms(hundred...), 95 * time.Millisecond},
	} {
		if got := p95(c.in); got != c.want {
			t.Errorf("%s: p95 %s, want %s", name, got, c.want)
		}
	}
}

// storm is a fixture of a worker read every 5 s for seconds seconds:
// team B's slots b1 and b2 each use use thousandths of a core, and team A
// starts starts units in the first seconds and uses eight cores.
func storm(t *testing.T, seconds int, use map[string]int64, starts int) readings {
	t.Helper()
	m := newTree(t)
	var r readings
	usec := func(milli int64, second int) uint64 { return uint64(milli) * uint64(second) * 1000 }
	made := 0
	for second := 0; second <= seconds; second += 5 {
		m.root(usec(9000, second))
		m.slice(teamA, cgroup{cpuUsec: usec(8000, second)}, "max")
		for ; made < min(second, starts); made++ {
			m.unit(teamA, fmt.Sprintf("a%d.service", made), cgroup{})
		}
		var all int64
		for slot, milli := range use {
			m.unit(teamB, slot, cgroup{cpuUsec: usec(milli, second)})
			all += milli
		}
		m.slice(teamB, cgroup{cpuUsec: usec(all, second)}, "max")
		if err := r.take(time.Duration(second)*time.Second, m.dir, teamA, teamB); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func TestJudgeCPU(t *testing.T) {
	const floor = 500
	slots := []string{"b1.service", "b2.service"}
	quiet := []time.Duration{10 * time.Millisecond, 12 * time.Millisecond}
	held := map[string]int64{"b1.service": 500, "b2.service": 475}

	v := judgeCPU(storm(t, 90, held, 30), floor, slots, quiet, []time.Duration{20 * time.Millisecond, 62 * time.Millisecond})
	if !v.shown() || len(v.read) != 4 {
		t.Fatalf("control: both slots at 95%% or more, 30 starts, 50 ms added: %+v", v)
	}
	if want := "team A: 30 units started, 8000 thousandths of a core used; the machine: 9000"; v.read[2] != want {
		t.Errorf("read %q, want %q", v.read[2], want)
	}

	one := func(what string, v verdict, list []string, part string) {
		t.Helper()
		if len(list) != 1 || !strings.Contains(list[0], part) || len(v.against)+len(v.lacking) != 1 {
			t.Errorf("%s: against %q, lacking %q; want one line holding %q", what, v.against, v.lacking, part)
		}
	}
	v = judgeCPU(storm(t, 90, map[string]int64{"b1.service": 500, "b2.service": 470}, 30), floor, slots, quiet, quiet)
	one("a slot at 94% of its floor", v, v.against, "slot b2.service got 94%")
	v = judgeCPU(storm(t, 90, held, 30), floor, slots, quiet, []time.Duration{63 * time.Millisecond})
	one("51 ms added to the echo", v, v.against, "added 51ms")
	v = judgeCPU(storm(t, 90, held, 29), floor, slots, quiet, quiet)
	one("29 starts", v, v.lacking, "started 29 sandboxes")
	v = judgeCPU(storm(t, 90, held, 30), floor, slots, nil, quiet)
	one("no echo read without the load", v, v.lacking, "echo times")
	v = judgeCPU(storm(t, 55, held, 30), floor, slots, quiet, quiet)
	one("readings one short of a window", v, v.lacking, "span 1m0s")
	v = judgeCPU(storm(t, 90, held, 30), floor, append(slots, "b3.service"), quiet, quiet)
	one("a slot that was never read", v, v.lacking, "slot b3.service has no reading at 0s")
	v = judgeCPU(storm(t, 90, held, 30), 0, slots, quiet, quiet)
	one("no floor given", v, v.lacking, "the slot floor")

	// A slot is judged in every window, not over the whole run: one that
	// stood still for the first 40 s and ran at twice its floor after has
	// more than its floor over the 90 s and two thirds of it in the first
	// window.
	r := storm(t, 90, held, 30)
	for i := range r {
		c := r[i].b.units["b1.service"]
		c.cpuUsec = uint64(max(r[i].at-40*time.Second, 0).Microseconds())
		r[i].b.units["b1.service"] = c
	}
	v = judgeCPU(r, floor, slots, quiet, quiet)
	one("a slot short in one window only", v, v.against, "slot b1.service got 66%")

	// A slot is read in every reading, also one that ends no window: with
	// readings every 5 s, the one at 45 s neither starts nor ends one.
	alone := map[string]int64{"b1.service": 500}
	r = storm(t, 90, alone, 30)
	delete(r[9].b.units, "b1.service")
	v = judgeCPU(r, floor, slots[:1], quiet, quiet)
	one("a slot not there in one reading between windows", v, v.lacking, "slot b1.service has no reading at 45s")
	r = storm(t, 90, alone, 30)
	r[9].b.units["b1.service"] = cgroup{}
	v = judgeCPU(r, floor, slots[:1], quiet, quiet)
	one("a slot made anew between windows", v, v.lacking, "slot b1.service counts less CPU at 45s")

	r = storm(t, 90, held, 30)
	c := r[14].b.units["b2.service"]
	c.cpuUsec = 0
	r[14].b.units["b2.service"] = c
	v = judgeCPU(r, floor, slots, quiet, quiet)
	one("a unit made anew during the readings", v, v.lacking, "slot b2.service counts less CPU at 1m10s")
}
