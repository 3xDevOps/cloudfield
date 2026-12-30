package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/resourcemap"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/sysstats"
)

type mapRuntime struct {
	cpuRuntime
	frozenVMs
	memory    map[runtime.ID]uint64
	memoryErr error
}

func (r *mapRuntime) MemoryUse(context.Context) (map[runtime.ID]uint64, error) {
	return r.memory, r.memoryErr
}

func mapByRun(vms []resourcemap.VM) map[domain.RunID]resourcemap.VM {
	out := make(map[domain.RunID]resourcemap.VM, len(vms))
	for _, vm := range vms {
		out[vm.Run] = vm
	}
	return out
}

func TestResourceMapReadsEachVMsHostFiguresByItsState(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	measured := diskMeasure{parts: runtime.DiskParts{Root: 100, Data: 200, Checkouts: 300, Memory: 50, Base: 9000}, at: start}
	rt := &mapRuntime{memory: map[runtime.ID]uint64{"vm-busy": 6 << 30, "vm-new": 1 << 30, "vm-paused": 4 << 30, "vm-frozen": 2 << 30}}
	rt.frozen = []runtime.ID{"vm-frozen"}
	s := &Scheduler{cfg: Config{Runtime: rt}, runs: map[domain.RunID]*supervised{
		"busy":    {runID: "busy", containerID: "vm-busy", disk: measured},
		"new":     {runID: "new", containerID: "vm-new"},
		"paused":  {runID: "paused", containerID: "vm-paused", asleepSince: start, asleepRunning: true, asleepHalted: true, disk: measured},
		"stopped": {runID: "stopped", containerID: "vm-stopped", asleepSince: start, asleepSaved: true, disk: measured},
		"frozen":  {runID: "frozen", containerID: "vm-frozen"},
		"spare":   {runID: "spare", containerID: "vm-spare", spare: &spare{}},
		"queued":  {runID: "queued"},
	}}
	for i := range 6 {
		rt.use = map[runtime.ID]sysstats.CgroupCPUStat{
			"vm-busy":  {UsageUsec: 5_000_000 + uint64(i)*25_000_000},
			"vm-spare": {UsageUsec: uint64(i) * 1_000_000},
		}
		s.readVMCPU(t.Context(), rt, func() time.Time { return start.Add(time.Duration(i) * vmCPUCheck) })
	}
	rt.use = map[runtime.ID]sysstats.CgroupCPUStat{
		"vm-busy":  {UsageUsec: 155_000_000},
		"vm-spare": {UsageUsec: 6_000_000},
		"vm-new":   {UsageUsec: 1},
	}
	now := start.Add(time.Minute)
	s.readVMCPU(t.Context(), rt, func() time.Time { return now })

	got := mapByRun(s.resourceMapAt(t.Context(), now))
	if len(got) != 6 {
		t.Fatalf("map = %+v, want every run with a sandbox and not the queued one", got)
	}
	busy := got["busy"]
	if busy.State != resourcemap.Awake || busy.CPU != resourcemap.Known(2.5) || busy.Memory != resourcemap.Known(6<<30) || busy.Disk != resourcemap.Known(650) {
		t.Errorf("busy = %+v, want 2.5 cores over the minute, its host memory and its own disk without the shared base", busy)
	}
	if !busy.CPUFrom.Equal(start) || !busy.CPUTo.Equal(now) {
		t.Errorf("busy CPU window = %s to %s", busy.CPUFrom, busy.CPUTo)
	}
	if fresh := got["new"]; fresh.CPU.OK() || fresh.CPU.Why != resourcemap.NotMeasured || fresh.Disk.Why != resourcemap.NotMeasured || fresh.Memory != resourcemap.Known(1<<30) {
		t.Errorf("new = %+v, want CPU and disk not measured after one reading, never zero", fresh)
	}
	if paused := got["paused"]; paused.State != resourcemap.Paused || paused.CPU != resourcemap.Known(0) || paused.Memory != resourcemap.Known(4<<30) {
		t.Errorf("paused = %+v, want its memory held and no CPU", paused)
	}
	if stopped := got["stopped"]; stopped.State != resourcemap.Stopped || stopped.CPU != resourcemap.Known(0) || stopped.Memory != resourcemap.Known(0) || stopped.Disk != resourcemap.Known(650) {
		t.Errorf("stopped = %+v, want its disk alone", stopped)
	}
	if frozen := got["frozen"]; !frozen.Frozen || frozen.Held || frozen.CPU != resourcemap.Known(0) || frozen.Memory != resourcemap.Known(2<<30) {
		t.Errorf("frozen = %+v", frozen)
	}
	if spare := got["spare"]; !spare.Spare || spare.CPU != resourcemap.Known(0.1) || spare.Memory.Why != resourcemap.NotMeasured {
		t.Errorf("spare = %+v, want an awake VM the host read no memory for as not measured", spare)
	}
}

func TestResourceMapSaysWhyAReadingIsMissing(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	runs := func() map[domain.RunID]*supervised {
		return map[domain.RunID]*supervised{
			"run":     {runID: "run", containerID: "vm-run", disk: diskMeasure{parts: runtime.DiskParts{Root: 1, Uncounted: true}, at: now}},
			"stopped": {runID: "stopped", containerID: "vm-stopped", asleepSince: now},
		}
	}
	failing := &mapRuntime{memory: map[runtime.ID]uint64{"vm-run": 8 << 30}, memoryErr: errors.New("vm runtime: memory of VM run: permission denied")}
	got := mapByRun((&Scheduler{cfg: Config{Runtime: failing}, runs: runs()}).resourceMapAt(t.Context(), now))
	if run := got["run"]; run.Memory.Why != resourcemap.ReadFailed || run.CPU.Why != resourcemap.NotMeasured || run.Disk.Why != resourcemap.NotMeasured {
		t.Errorf("failed read = %+v, want no memory figure in place of the cap a failed read stands for, and a partial disk count not shown", run)
	}
	if stopped := got["stopped"]; stopped.Memory.Why != resourcemap.ReadFailed {
		t.Errorf("stopped VM after a failed read = %+v, want memory missing", stopped)
	}

	docker := &Scheduler{cfg: Config{Runtime: &fakeRuntime{}}, runs: runs()}
	if run := mapByRun(docker.resourceMapAt(t.Context(), now))["run"]; run.Memory.Why != resourcemap.NoReading || run.CPU.Why != resourcemap.NoReading {
		t.Errorf("a runtime with no host readings = %+v", run)
	}
}

type mapDiskRuntime struct {
	mapRuntime
	read func(runtime.ID) (runtime.DiskParts, bool)
}

func (r *mapDiskRuntime) SessionDiskReading(id runtime.ID) (runtime.DiskParts, bool) {
	return r.read(id)
}

func TestResourceMapCountsSpareDisksAndRejectsPartialReadings(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	rt := &mapDiskRuntime{read: func(id runtime.ID) (runtime.DiskParts, bool) {
		switch id {
		case "vm-spare":
			return runtime.DiskParts{Root: 10, Memory: 4, Base: 50}, true
		case "vm-partial":
			return runtime.DiskParts{Root: 1}, false
		case "vm-skipped":
			return runtime.DiskParts{Data: 2, Uncounted: true}, true
		case "vm-empty":
			return runtime.DiskParts{}, true
		default:
			t.Fatalf("unexpected disk reading for %s", id)
			return runtime.DiskParts{}, false
		}
	}}
	cached := diskMeasure{parts: runtime.DiskParts{Root: 1}, at: now}
	s := &Scheduler{cfg: Config{Runtime: rt}, runs: map[domain.RunID]*supervised{
		"spare":   {runID: "spare", containerID: "vm-spare", spare: &spare{}},
		"partial": {runID: "partial", containerID: "vm-partial", disk: cached},
		"skipped": {runID: "skipped", containerID: "vm-skipped"},
		"empty":   {runID: "empty", containerID: "vm-empty"},
	}}
	vms := s.resourceMapAt(t.Context(), now)
	got := mapByRun(vms)
	if got["spare"].Disk != resourcemap.Known(14) || got["empty"].Disk != resourcemap.Known(0) {
		t.Errorf("spare or empty VM measured incorrectly: %+v", got)
	}
	for _, id := range []domain.RunID{"partial", "skipped"} {
		if got[id].Disk != resourcemap.Missing(resourcemap.ReadFailed) {
			t.Errorf("%s: partial disk count reported as %+v", id, got[id].Disk)
		}
	}
	if d := resourcemap.Build(vms, resourcemap.Limits{DiskBytes: 100}, now).Disk; d.Used != 14 || d.Missing != 2 || d.Free.Why != resourcemap.NoReading {
		t.Errorf("partial disk readings: %+v", d)
	}
}

func TestResourceMapWithholdsLocalReadingsForRemoteSessions(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	rt := &mapDiskRuntime{read: func(id runtime.ID) (runtime.DiskParts, bool) {
		t.Fatalf("remote VM %s measured on the controller", id)
		return runtime.DiskParts{}, false
	}}
	rt.memory = map[runtime.ID]uint64{"vm-away": 500}
	s := &Scheduler{cfg: Config{Runtime: rt}, runs: map[domain.RunID]*supervised{
		"away":    {runID: "away", containerID: "vm-away", onMachine: true},
		"worker":  {runID: "worker", containerID: "vm-worker", workerLayout: "placed"},
		"stopped": {runID: "stopped", containerID: "vm-stopped", asleepOnWorker: true, asleepSince: now},
	}}
	vms := s.resourceMapAt(t.Context(), now)
	if len(vms) != 3 {
		t.Fatalf("remote VM count = %d", len(vms))
	}
	missing := resourcemap.Missing(resourcemap.NoReading)
	for _, vm := range vms {
		if vm.CPU != missing || vm.Memory != missing || vm.Disk != missing {
			t.Errorf("remote VM without remote measurements: %+v", vm)
		}
	}
}

func TestResourceMapCountsThreeVMsWithTwoHelpersEach(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	rt := &mapRuntime{memory: map[runtime.ID]uint64{}}
	g := &fakeHelperGuest{}
	helpers := &fakeHelperVMs{guest: g}
	s := &Scheduler{cfg: Config{Runtime: rt, Helpers: helpers}, runs: map[domain.RunID]*supervised{}}
	for _, id := range []domain.RunID{"a", "b", "c"} {
		parent := &supervised{runID: id, containerID: runtime.ID(id), disk: diskMeasure{parts: runtime.DiskParts{Data: 1000}, at: start}}
		s.runs[id] = parent
		rt.memory[parent.containerID] = 500
		for _, child := range []domain.RunID{id + "1", id + "2"} {
			parent.holdHelperLocked(child)
			ref := guest.HelperRef{Run: string(child), Incarnation: "active"}
			s.runs[child] = &supervised{runID: child, containerID: runtime.ID(child), helper: &helperSandbox{host: id, ref: ref}}
			g.stats = append(g.stats, guest.HelperSample{Run: ref.Run, Incarnation: ref.Incarnation, CPU: time.Second, Memory: 150, TreeBytes: 200, TreeAt: start})
		}
	}
	// No VM owns this slot, regardless of what the guest reports.
	g.stats = append(g.stats, guest.HelperSample{Run: "unknown", Incarnation: "active", CPU: time.Second, Memory: 500})
	read := func(n int) resourcemap.Map {
		now := start.Add(time.Duration(n) * vmCPUCheck)
		rt.use = map[runtime.ID]sysstats.CgroupCPUStat{}
		for id := range rt.memory {
			rt.use[id] = sysstats.CgroupCPUStat{UsageUsec: uint64(n) * 20_000_000}
		}
		s.readVMCPU(t.Context(), rt, func() time.Time { return now })
		return resourcemap.Build(s.resourceMapAt(t.Context(), now), resourcemap.Limits{CPUCores: 8, MemoryBytes: 2000, DiskBytes: 4000}, now)
	}
	if first := read(0); first.CPU.Missing != 3 || first.CPU.Free.OK() {
		t.Fatalf("first reading: %+v", first.CPU)
	}
	_ = s.resourceMapAt(t.Context(), start.Add(time.Second))
	if helpers.lookups.Load() != 3 || helpers.unbounded.Load() != 0 {
		t.Fatal("expected one bounded read per guest across concurrent viewers")
	}
	for i := range g.stats {
		g.stats[i].CPU += 5 * time.Second
	}
	m := read(1)
	if len(m.Blocks) != 3 || m.CPU.Free != resourcemap.Known(2) || m.Memory.Free != resourcemap.Known(500) || m.Disk.Free != resourcemap.Known(1000) {
		t.Fatalf("VM totals: %+v", m)
	}
	for _, b := range m.Blocks {
		if len(b.Parts) != 3 || b.Parts[0].Run != b.Run+"1" || b.Parts[1].Run != b.Run+"2" || b.Parts[2].Kind != resourcemap.SharedPart {
			t.Fatalf("%s: unexpected parts %+v", b.Run, b.Parts)
		}
		if shared := b.Parts[2]; shared.CPU != resourcemap.Known(1) || shared.Memory != resourcemap.Known(200) || shared.Disk != resourcemap.Known(600) {
			t.Errorf("%s: unexpected shared remainder %+v", b.Run, shared)
		}
	}
	// Two viewers refresh halfway between each other's CPU ticks.
	for tick := 2; tick <= vmCPUReadings; tick++ {
		for i := range g.stats {
			g.stats[i].CPU += vmCPUCheck / 4
		}
		s.resourceMapAt(t.Context(), start.Add(time.Duration(tick)*vmCPUCheck-vmCPUCheck/2))
		for i := range g.stats {
			g.stats[i].CPU += vmCPUCheck / 4
		}
		m = read(tick)
	}
	for _, b := range m.Blocks {
		if b.Parts[2].CPU != resourcemap.Known(1) {
			t.Errorf("%s: split lost after interleaved refreshes: %+v", b.Run, b.Parts)
		}
	}
	g.stats[0].CPU, g.stats[0].Memory = 0, 0
	g.stats[1].Incarnation = "previous"
	helpers.down = func(run domain.RunID) bool { return run == "b" }
	for _, b := range read(vmCPUReadings + 1).Blocks {
		if b.Run == "c" {
			continue
		}
		for _, p := range b.Parts {
			if p.CPU.OK() || p.Memory.OK() || p.Run != "a1" && p.Disk.OK() {
				t.Errorf("%s: missing or stale helper reading shown as known: %+v", b.Run, p)
			}
		}
	}
}
