package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/resourcemap"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/sysstats"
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
