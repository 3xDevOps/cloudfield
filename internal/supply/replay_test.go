package supply

import (
	"testing"
	"time"

	w "github.com/cloudfield-ai/cloudfield/internal/workersample"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

func value(n uint64) *uint64 { return &n }

func fixtureV1() Frame {
	f := Frame{Version: 1, CPUFloor: 100, MemoryFloor: 100, IOFree: 1, PressureClear: true, Work: map[Key]Demand{}}
	f.Sample = w.Sample{WorkerID: "worker", Version: w.Version, CPUWindowMS: int(w.Window / time.Millisecond), Machine: w.Amount{CPUMillicores: value(4000)}, Free: w.Amount{CPUMillicores: value(2500), MemoryBytes: value(200)}}
	for _, k := range []Key{{"a", "lead"}, {"a", "helper"}, {"b", "lead"}} {
		if len(f.Sample.Teams) == 0 || f.Sample.Teams[len(f.Sample.Teams)-1].TeamID != k.Team {
			f.Sample.Teams = append(f.Sample.Teams, w.Team{TeamID: k.Team})
		}
		team := &f.Sample.Teams[len(f.Sample.Teams)-1]
		team.VMs = append(team.VMs, w.VM{VMID: k.VM, State: string(w.Awake), Use: w.Amount{CPUMillicores: value(500)}, Helpers: value(4)})
		f.Work[k] = Demand{Standard: 600, Extra: 2000, Runnable: true, Benefit: true}
	}
	return f
}

func tick(t *testing.T, r *Replay, f Frame, i int) map[Key]Estimate {
	t.Helper()
	now := time.Unix(100, 0).Add(time.Duration(i) * w.Interval)
	f.Sample.SampledAt.Time = now
	f.EvidenceAt = now
	got, reason := r.Observe(now, f)
	if reason != Accepted {
		t.Fatal(reason)
	}
	return got
}

func TestFairSupply(t *testing.T) {
	var r Replay
	f := fixtureV1()
	for k, d := range f.Work {
		d.Standard = 2000
		f.Work[k] = d
	}
	f.Sample.Free.CPUMillicores = value(0)
	got := tick(t, &r, f, 0)
	for k, e := range got {
		want := uint64(350)
		if k.Team == "b" {
			want = 700
		}
		if e.Standard != want || e.Unserved != 2000-want || e.Reason != Saturated || e.Projected != 0 {
			t.Fatal(k, e)
		}
	}
	f = fixtureV1()
	for i := 1; i <= 3; i++ {
		for k, e := range tick(t, &r, f, i) {
			want := uint64(525)
			if k.Team == "b" {
				want = 1050
			}
			if i < 3 {
				if e.Reason != Sustaining || e.Projected != 0 {
					t.Fatal(i, e)
				}
			} else if e.Reason != Eligible || e.Projected != want || e.Used != 500 || e.Requested != 2000 {
				t.Fatal(k, e)
			}
		}
	}
	if r.Counts[Eligible] != 3 || r.Counts[Saturated] != 3 {
		t.Fatal(r.Counts)
	}
}

func TestUnevenShares(t *testing.T) {
	var r Replay
	f := fixtureV1()
	lead, helper := Key{"a", "lead"}, Key{"a", "helper"}
	f.Work[lead] = Demand{Standard: 601, Extra: 2000, Runnable: true, Benefit: true}
	f.Work[helper] = Demand{Standard: 600, Extra: 600, Runnable: true, Benefit: true}
	f.Work[Key{"b", "lead"}] = Demand{Standard: 600, Runnable: true}
	f.Sample.Free.CPUMillicores = value(401)
	if got := tick(t, &r, f, 0); got[lead].Standard != 601 || got[lead].Unserved != 0 {
		t.Fatal(got)
	}
	f.Sample.Free.CPUMillicores = value(1602)
	tick(t, &r, f, 1)
	tick(t, &r, f, 2)
	if got := tick(t, &r, f, 3); got[lead].Projected != 601 || got[helper].Projected != 600 {
		t.Fatal(got)
	}
	f.Work[helper] = Demand{Standard: 600, Extra: 2000, Runnable: true, Benefit: true}
	if got := tick(t, &r, f, 4); got[lead].Projected != 600 || got[helper].Projected != 600 {
		t.Fatal(got)
	}
}

func TestSkewedCPUWindows(t *testing.T) {
	for _, allRunnable := range []bool{true, false} {
		var r Replay
		f := fixtureV1()
		f.Sample.Free.CPUMillicores = value(2520)
		if !allRunnable {
			f.Work[Key{"a", "lead"}] = Demand{Waiting: true, Runnable: true}
			f.Work[Key{"a", "helper"}] = Demand{}
			f.Work[Key{"b", "lead"}] = Demand{Standard: 400, Extra: 3000, Runnable: true, Benefit: true}
		}
		tick(t, &r, f, 0)
		tick(t, &r, f, 1)
		got := tick(t, &r, f, 2)
		total := f.CPUFloor
		for _, e := range got {
			total += max(e.Used, e.Standard) + e.Projected
		}
		if total != *f.Sample.Machine.CPUMillicores {
			t.Fatal(total, got)
		}
	}
}

func TestRoundedVMUsageAtCapacity(t *testing.T) {
	var r Replay
	f := fixtureV1()
	for i := range 3 {
		tick(t, &r, f, i)
	}
	f.Sample.Free.CPUMillicores = value(0)
	f.Sample.Teams[0].VMs[0].Use.CPUMillicores = value(1334)
	f.Sample.Teams[0].VMs[1].Use.CPUMillicores = value(1334)
	f.Sample.Teams[1].VMs[0].Use.CPUMillicores = value(1333)
	for k, e := range tick(t, &r, f, 3) {
		if e.Reason != Saturated || e.Projected != 0 {
			t.Fatal(k, e)
		}
	}
	if r.Counts[Saturated] != 3 || r.Counts[Missing] != 0 {
		t.Fatal(r.Counts)
	}
}

func TestRefusal(t *testing.T) {
	k := Key{"a", "lead"}
	for _, tc := range []struct {
		why    Reason
		change func(*Frame, *Demand)
	}{
		{Wait, func(_ *Frame, d *Demand) { d.Waiting = true }},
		{Idle, func(_ *Frame, d *Demand) { d.Runnable = false }},
		{NoBenefit, func(_ *Frame, d *Demand) { d.Benefit = false }},
		{Pressure, func(f *Frame, _ *Demand) { f.IOFree = 0 }},
		{Pressure, func(f *Frame, _ *Demand) { f.PressureClear = false }},
		{Pressure, func(f *Frame, _ *Demand) { f.Sample.Free.MemoryBytes = value(100) }},
		{Saturated, func(f *Frame, _ *Demand) { f.Sample.Free.CPUMillicores = value(400) }},
	} {
		var r Replay
		f := fixtureV1()
		for i := 0; i < 3; i++ {
			tick(t, &r, f, i)
		}
		d := f.Work[k]
		tc.change(&f, &d)
		f.Work[k] = d
		if e := tick(t, &r, f, 3)[k]; e.Reason != tc.why || e.Projected != 0 {
			t.Fatal(tc.why, e)
		}
		for i, want := range []Reason{Cooling, Cooling, Sustaining, Sustaining, Eligible} {
			if e := tick(t, &r, fixtureV1(), 4+i)[k]; e.Reason != want {
				t.Fatal(i, e)
			}
		}
	}
}

func TestRefusalPreservesCooldown(t *testing.T) {
	k := Key{"a", "lead"}
	for _, tc := range []struct {
		pressure bool
		badTick  int
		why      Reason
	}{
		{true, 3, Stale},
		{true, 5, Missing},
		{false, 3, Missing},
	} {
		var r Replay
		f := fixtureV1()
		for i := 0; i < 3; i++ {
			tick(t, &r, f, i)
		}
		if tc.pressure {
			f.PressureClear = false
			tick(t, &r, f, 3)
		}
		now := time.Unix(100, 0).Add(time.Duration(tc.badTick) * w.Interval)
		f.Sample.SampledAt = signed.At(now)
		f.EvidenceAt = now
		if tc.why == Missing {
			f.Sample.Free.MemoryBytes = nil
		}
		if _, reason := r.Observe(now, f); reason != tc.why {
			t.Fatal(tc, reason)
		}
		for i, want := range []Reason{Cooling, Cooling, Sustaining, Sustaining, Eligible} {
			if e := tick(t, &r, fixtureV1(), tc.badTick+1+i)[k]; e.Reason != want {
				t.Fatal(tc, i, e)
			}
		}
	}
}

func TestEvidence(t *testing.T) {
	var r Replay
	f := fixtureV1()
	tick(t, &r, f, 0)
	tick(t, &r, f, 1)
	now := time.Unix(110, 0)
	f.Sample.SampledAt.Time = now
	f.EvidenceAt = now
	if _, why := r.Observe(now.Add(w.Interval+1), f); why != Stale {
		t.Fatal(why)
	}
	if e := tick(t, &r, f, 3)[Key{"b", "lead"}]; e.Reason != Sustaining {
		t.Fatal(e)
	}
	if _, why := r.Observe(now, f); why != Stale {
		t.Fatal(why)
	}
	now = now.Add(w.Window)
	f.Sample.SampledAt.Time = now
	f.EvidenceAt = now
	r.Counts[Missing] = ^uint64(0)
	delete(f.Work, Key{"a", "helper"})
	if out, why := r.Observe(now, f); why != Missing || out != nil || r.Counts[Missing] != ^uint64(0) {
		t.Fatal(why, out, r.Counts)
	}
}

func TestRedistributeUnusedShares(t *testing.T) {
	f := fixtureV1()
	small := Key{"a", "helper"}
	other := Key{"b", "lead"}
	for k, n := range map[Key]uint32{small: 100, other: 500} {
		d := f.Work[k]
		d.Extra = n
		f.Work[k] = d
	}
	var r Replay
	tick(t, &r, f, 0)
	tick(t, &r, f, 1)
	got := tick(t, &r, f, 2)
	if got[small].Projected != 100 || got[other].Projected != 500 || got[Key{"a", "lead"}].Projected != 1500 {
		t.Fatal(got)
	}
	if e := tick(t, &r, f, 6)[small]; e.Reason != Sustaining {
		t.Fatal(e)
	}
}

func TestIncompleteFrame(t *testing.T) {
	for _, change := range []func(*Frame){
		func(f *Frame) { f.Version++ },
		func(f *Frame) { f.Sample.Free.MemoryBytes = nil },
		func(f *Frame) { f.Sample.Free.CPUMillicores = nil },
		func(f *Frame) { f.Sample.Teams[0].VMs[0].Use.CPUMillicores = nil },
		func(f *Frame) { f.Sample.Teams[0].VMs[0].Use.CPUMillicores = value(3500) },
		func(f *Frame) { f.Sample.Teams[0].VMs[1].VMID = "lead" },
	} {
		f := fixtureV1()
		now := time.Unix(100, 0)
		f.Sample.SampledAt.Time = now
		f.EvidenceAt = now
		change(&f)
		var r Replay
		if out, why := r.Observe(now, f); why != Missing || out != nil {
			t.Fatal(why, out)
		}
	}
}

func TestRapidSamplesCannotEstablishBacklog(t *testing.T) {
	var r Replay
	f := fixtureV1()
	tick(t, &r, f, 0)
	now := time.Unix(100, 1)
	f.Sample.SampledAt.Time = now
	f.EvidenceAt = now
	if _, why := r.Observe(now, f); why != Stale {
		t.Fatal(why)
	}
}

func TestSampleTimestampResolution(t *testing.T) {
	var r Replay
	f := fixtureV1()
	jitter := 10 * time.Millisecond
	for i, want := range []Reason{Sustaining, Sustaining, Eligible, Eligible} {
		now := time.Unix(100, 0).Add(time.Duration(i)*w.Interval + jitter)
		f.Sample.SampledAt = signed.At(now)
		f.EvidenceAt = f.Sample.SampledAt.Time
		got, reason := r.Observe(now, f)
		if reason != Accepted || got[Key{"a", "lead"}].Reason != want {
			t.Fatal(i, reason, got)
		}
		jitter = -jitter
	}
}
