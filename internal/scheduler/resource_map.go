package scheduler

import (
	"context"
	"time"

	"github.com/3xDevOps/cloudfield/internal/resourcemap"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// ResourceMap is what each session with a sandbox holds of this machine
// now: the CPU its VM's unit used over the CPU watch's readings, about the
// last minute, the host memory the unit holds and the disk guard's last
// measure of its sandbox.
func (s *Scheduler) ResourceMap(ctx context.Context) []resourcemap.VM {
	return s.resourceMapAt(ctx, time.Now())
}

func (s *Scheduler) resourceMapAt(ctx context.Context, now time.Time) []resourcemap.VM {
	memory, memoryWhy := map[runtime.ID]uint64(nil), resourcemap.NoReading
	if source, ok := s.cfg.Runtime.(runtime.MemoryUseRuntime); ok {
		var err error
		// A failed read stands for a VM as its cap, which is no reading.
		if memory, err = source.MemoryUse(ctx); err != nil {
			memory, memoryWhy = nil, resourcemap.ReadFailed
		} else {
			memoryWhy = resourcemap.NotMeasured
		}
	}
	cpuWhy := resourcemap.NoReading
	if _, ok := s.cfg.Runtime.(cpuUseRuntime); ok {
		cpuWhy = resourcemap.NotMeasured
	}
	var frozen []runtime.ID
	if vms, ok := s.cfg.Runtime.(runtime.FreezeRuntime); ok {
		frozen = vms.Frozen()
	}
	isFrozen := make(map[runtime.ID]bool, len(frozen))
	for _, id := range frozen {
		isFrozen[id] = true
	}

	type entry struct {
		vm      resourcemap.VM
		id      runtime.ID
		stilled bool
	}
	s.mu.Lock()
	entries := make([]entry, 0, len(s.runs))
	for _, e := range s.runs {
		if e.containerID == "" {
			continue
		}
		vm := resourcemap.VM{Run: e.runID, Spare: e.spare != nil, State: resourcemap.Awake, Disk: resourcemap.Missing(resourcemap.NotMeasured)}
		switch {
		case !e.asleepSince.IsZero() && !e.asleepRunning:
			vm.State = resourcemap.Stopped
		case !e.asleepSince.IsZero() || e.paused:
			vm.State = resourcemap.Paused
		}
		if !e.disk.at.IsZero() && !e.disk.parts.Uncounted {
			vm.Disk = resourcemap.Known(float64(e.disk.parts.Own()))
		}
		stilled := vm.State == resourcemap.Stopped || e.paused || e.asleepHalted || isFrozen[e.containerID]
		entries = append(entries, entry{vm: vm, id: e.containerID, stilled: stilled})
	}
	s.mu.Unlock()

	out := make([]resourcemap.VM, 0, len(entries))
	for _, e := range entries {
		vm := e.vm
		vm.Frozen = isFrozen[e.id]
		if vm.State == resourcemap.Awake && !vm.Frozen {
			vm.Held = len(s.heldCPU(e.id, now).Lines) > 0
		}
		switch held, ok := memory[e.id]; {
		case ok:
			vm.Memory = resourcemap.Known(float64(held))
		case vm.State == resourcemap.Stopped && memoryWhy == resourcemap.NotMeasured:
			vm.Memory = resourcemap.Known(0)
		default:
			vm.Memory = resourcemap.Missing(memoryWhy)
		}
		switch first, last, ok := s.cpuWindow(e.id, now); {
		case ok:
			vm.CPU = resourcemap.Known(float64(counterDelta(first.use.UsageUsec, last.use.UsageUsec)) / float64(last.at.Sub(first.at).Microseconds()))
			vm.CPUFrom, vm.CPUTo = first.at, last.at
		case e.stilled:
			vm.CPU = resourcemap.Known(0)
		default:
			vm.CPU = resourcemap.Missing(cpuWhy)
		}
		out = append(out, vm)
	}
	return out
}

// cpuWindow is the first and last of the CPU watch's readings of VM id,
// false when it holds fewer than two or stopped reading it.
func (s *Scheduler) cpuWindow(id runtime.ID, now time.Time) (first, last cpuReading, ok bool) {
	s.vmCPU.mu.Lock()
	defer s.vmCPU.mu.Unlock()
	ring := s.vmCPU.rings[id]
	if len(ring) < 2 || now.Sub(ring[len(ring)-1].at) > vmCPUStale {
		return first, last, false
	}
	first, last = ring[0], ring[len(ring)-1]
	return first, last, last.at.After(first.at)
}
