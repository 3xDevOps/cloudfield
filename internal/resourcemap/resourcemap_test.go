package resourcemap

import (
	"math"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

const gib = float64(1 << 30)

var now = time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)

// group is a helper's samples every 10 s over the last minute, using
// cores of CPU and holding memory.
func group(run domain.RunID, cores, memory, tree float64) []HelperSample {
	var out []HelperSample
	for i := 6; i >= 0; i-- {
		at := now.Add(-time.Duration(i) * 10 * time.Second)
		out = append(out, HelperSample{
			Run: run, Incarnation: "1", At: at,
			CPUUsec:     counter(uint64(float64(6-i) * 10e6 * cores)),
			MemoryBytes: counter(uint64(memory)), TreeBytes: int64(tree), TreeAt: now.Add(-40 * time.Second),
		})
	}
	return out
}

func vm(run domain.RunID, cores, memory, disk float64, helpers ...[]HelperSample) VM {
	v := VM{Run: run, State: Awake, CPU: Known(cores), Memory: Known(memory), Disk: Known(disk), CPUFrom: now.Add(-time.Minute), CPUTo: now}
	for _, h := range helpers {
		v.Helpers = append(v.Helpers, h...)
	}
	return v
}

func near(t *testing.T, name string, got Amount, want float64) {
	t.Helper()
	if !got.OK() || math.Abs(got.Value-want) > 1e-6*math.Max(1, want) {
		t.Errorf("%s = %+v, want %v", name, got, want)
	}
}

func TestV1BuildSplitsThreeVMsBetweenTwoHelpersEachAndTheSharedRest(t *testing.T) {
	t.Parallel()
	var vms []VM
	for _, run := range []domain.RunID{"a", "b", "c"} {
		vms = append(vms, vm(run, 2.5, 6*gib, 20*gib,
			group(run+"-1", 1, 2*gib, 3*gib),
			group(run+"-2", 0.5, 1*gib, 1*gib),
			group(run, 0.75, 1.5*gib, 0)))
	}
	m := Build(vms, Limits{CPUCores: 10, MemoryBytes: 33 * gib, DiskBytes: 250 * gib}, now)

	near(t, "cpu free", m.CPU.Free, 2.5)
	near(t, "memory free", m.Memory.Free, 15*gib)
	near(t, "disk free", m.Disk.Free, 190*gib)
	if m.CPU.Used != 7.5 || m.CPU.Missing != 0 {
		t.Errorf("cpu total = %+v", m.CPU)
	}
	for _, b := range m.Blocks {
		if len(b.Parts) != 4 {
			t.Fatalf("%s parts = %+v, want two helpers, the parent and shared", b.Run, b.Parts)
		}
		first, second, parent, shared := b.Parts[0], b.Parts[1], b.Parts[2], b.Parts[3]
		if first.Kind != HelperPart || first.Run != b.Run+"-1" || second.Kind != HelperPart || parent.Kind != ParentPart || parent.Run != b.Run || shared.Kind != SharedPart || shared.Run != "" {
			t.Fatalf("%s part kinds = %+v", b.Run, b.Parts)
		}
		near(t, "helper 1 cpu", first.CPU, 1)
		near(t, "helper 2 cpu", second.CPU, 0.5)
		near(t, "parent cpu", parent.CPU, 0.75)
		near(t, "shared cpu", shared.CPU, 0.25)
		near(t, "helper 1 memory", first.Memory, 2*gib)
		near(t, "shared memory", shared.Memory, 1.5*gib)
		near(t, "helper 1 disk", first.Disk, 3*gib)
		near(t, "shared disk", shared.Disk, 16*gib)
		var cpu, memory float64
		for _, p := range b.Parts {
			cpu, memory = cpu+p.CPU.Value, memory+p.Memory.Value
		}
		if math.Abs(cpu-b.CPU.Value) > 1e-6 || memory != b.Memory.Value {
			t.Errorf("%s parts sum to %v cores and %v bytes, want the VM's %v and %v: the parent is counted once", b.Run, cpu, memory, b.CPU.Value, b.Memory.Value)
		}
	}
}

func TestGroupCPURejectsAWindowAcrossIncarnationsOrAFallenCounter(t *testing.T) {
	t.Parallel()
	at := func(seconds int) time.Time { return now.Add(time.Duration(seconds-60) * time.Second) }
	samples := []HelperSample{
		{Incarnation: "1", At: at(0), CPUUsec: counter(100e6)},
		{Incarnation: "1", At: at(10), CPUUsec: counter(110e6)},
		{Incarnation: "2", At: at(20), CPUUsec: counter(2e6)},
		{Incarnation: "2", At: at(30), CPUUsec: counter(12e6)},
		{Incarnation: "2", At: at(40), CPUUsec: counter(1e6)},
		{Incarnation: "2", At: at(50), CPUUsec: counter(11e6)},
	}
	near(t, "cores", groupCPU(samples, at(0), at(10)), 1)
	if got := groupCPU(samples, at(0), at(50)); got.OK() {
		t.Errorf("disjoint pairs = %+v, want no average for the full span", got)
	}
	if got := groupCPU(samples, at(20), at(50)); got.OK() {
		t.Errorf("a fallen counter = %+v, want not measured", got)
	}
	if got := groupCPU(samples[1:3], at(10), at(20)); got.OK() || got.Why != NotMeasured {
		t.Errorf("one pair across incarnations = %+v, want not measured", got)
	}
	if got := groupCPU(samples[:2], at(30), at(60)); got.OK() {
		t.Errorf("a pair older than the VM's readings = %+v, want not measured", got)
	}
	if got := groupCPU(samples[:1], at(0), at(60)); got.OK() {
		t.Errorf("one sample = %+v, want not measured", got)
	}
}

func TestResourceMapWithholdsIncomparableGroupCPU(t *testing.T) {
	t.Parallel()
	burst := group("h", 6, gib, gib)[5:]
	missing := vm("new", 1, 2*gib, 2*gib, group("h", 0.5, gib, gib))
	missing.CPU = Missing(NotMeasured)
	for _, v := range []VM{
		vm("burst", 1, 2*gib, 2*gib, burst),
		vm("short", 10, 2*gib, 2*gib, burst),
		vm("over", 1, 2*gib, 2*gib, group("h", 0.75, gib, gib), group("k", 0.5, gib, gib)),
		missing,
	} {
		b := Build([]VM{v}, Limits{}, now).Blocks[0]
		if len(b.Parts) < 2 || b.CPU != v.CPU {
			t.Fatalf("%s: lost the VM or its helper parts: %+v", v.Run, b)
		}
		for _, p := range b.Parts {
			if p.CPU.OK() || !p.Memory.OK() || !p.Disk.OK() {
				t.Errorf("%s: want only the CPU split missing: %+v", v.Run, p)
			}
		}
	}
}

func TestBuildNeverCountsAMissingReadingAsZero(t *testing.T) {
	t.Parallel()
	unread := VM{Run: "new", State: Awake, CPU: Missing(NotMeasured), Memory: Missing(ReadFailed), Disk: Missing(NotMeasured)}
	paused := VM{Run: "paused", State: Paused, CPU: Known(0), Memory: Known(4 * gib), Disk: Known(gib), Helpers: group("paused-1", 1, gib, gib)}
	stopped := VM{Run: "stopped", State: Stopped, CPU: Known(0), Memory: Known(0), Disk: Known(2 * gib)}
	stale := vm("stale", 1, 2*gib, gib, []HelperSample{{Run: "stale-1", Incarnation: "1", At: now.Add(-2 * time.Minute), CPUUsec: counter(5), MemoryBytes: counter(1)}})
	m := Build([]VM{unread, paused, stopped, stale}, Limits{MemoryBytes: 8 * gib}, now)

	if m.CPU.Missing != 1 || m.Memory.Missing != 1 || m.Disk.Missing != 1 {
		t.Errorf("missing = %d cpu, %d memory, %d disk, want the unread VM in each", m.CPU.Missing, m.Memory.Missing, m.Disk.Missing)
	}
	if m.Memory.Used != 6*gib {
		t.Errorf("memory used = %v, want the paused VM's and the awake one's, none for the stopped or the unread", m.Memory.Used)
	}
	if m.Memory.Free.OK() {
		t.Fatal("free memory known despite missing host reading")
	}
	if m.CPU.Free.OK() || m.CPU.Free.Why != NoLimit || m.Disk.Free.Why != NoLimit {
		t.Errorf("free with no limit = %+v cpu, %+v disk, want missing", m.CPU.Free, m.Disk.Free)
	}
	if got := m.Blocks[1].Parts; got != nil {
		t.Errorf("a paused VM's parts = %+v, want none: its guest reports nothing", got)
	}
	parts := m.Blocks[3].Parts
	if len(parts) != 2 {
		t.Fatalf("stale parts = %+v", parts)
	}
	for _, p := range parts {
		if p.CPU.OK() || p.Memory.OK() || p.Disk.OK() {
			t.Errorf("part %s of a helper with one old sample = %+v, want every amount missing, the shared rest too", p.Kind, p)
		}
	}
}

func TestBuildKeepsFreeAndSharedAtZeroWhenUseIsOver(t *testing.T) {
	t.Parallel()
	over := vm("a", 1, 2*gib, gib, group("a-1", 1, 3*gib, 2*gib))
	m := Build([]VM{over}, Limits{CPUCores: 0.5, MemoryBytes: gib, DiskBytes: gib}, now)
	near(t, "cpu free", m.CPU.Free, 0)
	near(t, "memory free", m.Memory.Free, 0)
	shared := m.Blocks[0].Parts[1]
	near(t, "shared cpu", shared.CPU, 0)
	near(t, "shared memory", shared.Memory, 0)
	near(t, "shared disk", shared.Disk, 0)
}

func TestV1RepeatedVM(t *testing.T) {
	v := vm("a", 1, gib, gib)
	m := Build([]VM{v, v, {Run: "b"}}, Limits{CPUCores: 4}, now)
	if len(m.Blocks) != 2 || m.CPU.Used != 1 || m.CPU.Missing != 1 || m.CPU.Free.OK() {
		t.Fatalf("%+v", m.CPU)
	}
}
func counter(n uint64) *uint64 { return &n }
func TestV1AbsentCounters(t *testing.T) {
	samples := group("h", 0, 0, 0)
	for i := range samples {
		samples[i].CPUUsec = nil
		samples[i].MemoryBytes = nil
	}
	for _, p := range parts(vm("v", 1, gib, gib, samples), now) {
		if p.CPU.OK() || p.Memory.OK() {
			t.Fatalf("missing counters yielded %+v", p)
		}
	}
}
