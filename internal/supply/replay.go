// Package supply replays observations offline. Its estimates have no authority
// over admission, scheduling or accounting.
package supply

import (
	"sort"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/workersample"
)

type Key struct{ Team, VM string }

// Frame binds supplemental measurements to one worker observation. CPU is in
// millicores. IOFree is measured throughput remaining after reserves.
type Frame struct {
	Version               int
	Sample                workersample.Sample
	EvidenceAt            time.Time
	CPUFloor, MemoryFloor uint64
	IOFree                uint64
	PressureClear         bool
	Work                  map[Key]Demand
}

// Standard is total runnable demand. Extra is parallel work beyond both
// Standard and measured use.
// Helpers sharing a VM contribute to that VM's demand only once.
type Demand struct {
	Standard, Extra            uint32
	Runnable, Waiting, Benefit bool
}

type Reason uint8

const (
	Accepted Reason = iota
	Missing
	Stale
	Pressure
	Wait
	Idle
	NoBenefit
	Saturated
	Sustaining
	Cooling
	Eligible
	reasonCount
)

type Estimate struct {
	Used, Standard, Unserved, Requested, Projected uint64
	Reason                                         Reason
}

type history struct {
	streak, cooldown int
	active           bool
}

func (h history) interrupt() history {
	if h.active {
		return history{cooldown: 2}
	}
	return history{cooldown: h.cooldown}
}

// Replay is confined to one worker stream. Only the latest VM set survives.
type Replay struct {
	worker string
	last   time.Time
	prior  map[Key]history
	Counts [reasonCount]uint64
}

func (r *Replay) count(reason Reason) {
	if r.Counts[reason] != ^uint64(0) {
		r.Counts[reason]++
	}
}

// Observe returns a frame refusal or per-VM estimates. Projected never
// represents delivered acceleration. Used is the original CPU reading.
func (r *Replay) Observe(now time.Time, f Frame) (map[Key]Estimate, Reason) {
	s := f.Sample
	at := s.SampledAt.Time
	refuse := func(reason Reason) (map[Key]Estimate, Reason) {
		for k, h := range r.prior {
			r.prior[k] = h.interrupt()
		}
		r.count(reason)
		return nil, reason
	}
	if f.Version != 1 || s.Version != workersample.Version || s.WorkerID == "" || s.CPUWindowMS != int(workersample.Window/time.Millisecond) ||
		s.Machine.CPUMillicores == nil || s.Free.CPUMillicores == nil || s.Free.MemoryBytes == nil || f.CPUFloor == 0 || f.MemoryFloor == 0 {
		return refuse(Missing)
	}
	// Sample timestamps are truncated to whole seconds.
	gap := at.Sub(r.last)
	if at.IsZero() || !at.Equal(f.EvidenceAt) || now.Before(at) || now.Sub(at) > workersample.Interval || gap < workersample.Interval-time.Second {
		return refuse(Stale)
	}
	capacity, free := *s.Machine.CPUMillicores, *s.Free.CPUMillicores
	if free > capacity || capacity > 1<<32-1 {
		return refuse(Missing)
	}
	out := make(map[Key]Estimate)
	standard := make(map[Key]uint64)
	var used, budget uint64
	for _, team := range s.Teams {
		for _, vm := range team.VMs {
			if vm.State == string(workersample.Paused) || vm.State == string(workersample.Stopped) {
				continue
			}
			k := Key{team.TeamID, vm.VMID}
			d, ok := f.Work[k]
			_, duplicate := out[k]
			if !ok || duplicate || k.Team == "" || k.VM == "" || vm.State != string(workersample.Awake) || vm.Use.CPUMillicores == nil || *vm.Use.CPUMillicores > capacity {
				return refuse(Missing)
			}
			e := Estimate{Used: *vm.Use.CPUMillicores}
			used += e.Used
			if d.Runnable && !d.Waiting {
				if d.Standard == 0 {
					return refuse(Missing)
				}
				standard[k] = uint64(d.Standard)
				budget += e.Used
				e.Requested = uint64(d.Extra)
			}
			out[k] = e
		}
	}
	// Each VM's CPU reading can round up by half a millicore.
	if len(out) != len(f.Work) || used > capacity+uint64(len(out))/2 {
		return refuse(Missing)
	}
	// Machine and VM CPU windows can differ. Never count a millicore
	// as both free and in use, even by an idle or waiting VM.
	free = min(free, capacity-min(used, capacity))
	budget = min(capacity, budget+free)
	spare := free - min(free, f.CPUFloor)
	fair := split(standard, budget-min(budget, f.CPUFloor))
	next := make(map[Key]history)
	extra := make(map[Key]uint64)
	for k, e := range out {
		e.Standard = fair[k]
		e.Unserved = standard[k] - e.Standard
		if e.Unserved != 0 {
			spare = 0
		}
		if e.Standard > e.Used {
			spare -= min(spare, e.Standard-e.Used)
		}
		out[k] = e
	}
	for k, e := range out {
		d := f.Work[k]
		h := r.prior[k]
		if r.worker != s.WorkerID {
			h = history{}
		} else if gap > 2*workersample.Interval {
			h = history{cooldown: h.cooldown}
		}
		switch {
		case d.Waiting:
			e.Reason = Wait
		case !d.Runnable:
			e.Reason = Idle
		case !d.Benefit || d.Extra == 0:
			e.Reason = NoBenefit
		case !f.PressureClear || f.IOFree == 0 || *s.Free.MemoryBytes <= f.MemoryFloor:
			e.Reason = Pressure
		case spare == 0 || e.Unserved != 0:
			e.Reason = Saturated
		case h.cooldown > 0:
			e.Reason = Cooling
			h.cooldown--
		default:
			h.streak = min(3, h.streak+1)
			e.Reason = Sustaining
			if h.streak == 3 {
				extra[k] = e.Requested
				e.Reason = Eligible
			}
		}
		if e.Reason != Eligible && e.Reason != Sustaining {
			h = h.interrupt()
		}
		next[k] = h
		out[k] = e
	}
	for k, n := range split(extra, spare) {
		e := out[k]
		e.Projected = n
		if n == 0 {
			e.Reason = Saturated
			next[k] = history{cooldown: 2}
		} else {
			next[k] = history{active: true, streak: 3}
		}
		out[k] = e
	}
	r.worker, r.last, r.prior = s.WorkerID, at, next
	for _, e := range out {
		r.count(e.Reason)
	}
	return out, Accepted
}

// Max-min share first among teams, then among each team's VMs. Leave
// indivisible remainders unused so map order cannot favor a participant.
func split(want map[Key]uint64, budget uint64) map[Key]uint64 {
	teams := map[string]uint64{}
	groups := map[string][]uint64{}
	for k, n := range want {
		teams[k.Team] += n
		groups[k.Team] = append(groups[k.Team], n)
	}
	totals := make([]uint64, 0, len(teams))
	for _, n := range teams {
		totals = append(totals, n)
	}
	ceiling := share(totals, budget)
	for team, ns := range groups {
		teams[team] = share(ns, min(ceiling, teams[team]))
	}
	got := map[Key]uint64{}
	for k, n := range want {
		got[k] = min(n, teams[k.Team])
	}
	return got
}

func share(ns []uint64, budget uint64) uint64 {
	sort.Slice(ns, func(i, j int) bool { return ns[i] < ns[j] })
	var part uint64
	for i, n := range ns {
		part = budget / uint64(len(ns)-i)
		if n > part {
			break
		}
		budget -= n
	}
	return part
}
