package scheduler

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/resourcemap"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// Concurrent readers share only the measurements. Each RPC resolves
// its own access to the sessions and their titles.
type mapReadings struct {
	mu     sync.Mutex
	at     time.Time
	vms    []resourcemap.VM
	groups map[guest.HelperRef][]resourcemap.HelperSample
}

// ResourceMap reports VM CPU over the CPU watch's last minute, current
// host memory and the disk each sandbox holds.
func (s *Scheduler) ResourceMap(ctx context.Context) []resourcemap.VM {
	return s.resourceMapAt(ctx, time.Now())
}

func (s *Scheduler) resourceMapAt(ctx context.Context, now time.Time) []resourcemap.VM {
	cache := &s.mapReadings
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if !cache.at.IsZero() && now.Sub(cache.at) < vmCPUCheck/2 {
		return cache.vms
	}
	var memory map[runtime.ID]uint64
	memoryWhy := resourcemap.NoReading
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

	disks, _ := s.cfg.Runtime.(interface {
		SessionDiskReading(runtime.ID) (runtime.DiskParts, bool)
	})
	type entry struct {
		vm      resourcemap.VM
		id      runtime.ID
		stilled bool
		refs    []guest.HelperRef
	}
	s.mu.Lock()
	entries := make([]entry, 0, len(s.runs))
	out := make([]resourcemap.VM, 0, len(s.runs))
	hosts := 0
	for _, e := range s.runs {
		if e.containerID == "" || e.helper != nil {
			continue
		}
		vm := resourcemap.VM{Run: e.runID, Spare: e.spare != nil, State: resourcemap.Awake, Disk: resourcemap.Missing(resourcemap.NotMeasured)}
		switch {
		case !e.asleepSince.IsZero() && !e.asleepRunning:
			vm.State = resourcemap.Stopped
		case !e.asleepSince.IsZero() || e.paused:
			vm.State = resourcemap.Paused
		}
		if e.onMachine || e.workerLayout != "" || e.asleepOnWorker {
			missing := resourcemap.Missing(resourcemap.NoReading)
			vm.CPU, vm.Memory, vm.Disk = missing, missing, missing
			out = append(out, vm)
			continue
		}
		if disks == nil && !e.disk.at.IsZero() && !e.disk.parts.Uncounted {
			vm.Disk = resourcemap.Known(float64(e.disk.parts.Own() + e.disk.parts.Memory))
		}
		stilled := vm.State == resourcemap.Stopped || e.paused || e.asleepHalted || isFrozen[e.containerID]
		var refs []guest.HelperRef
		if len(e.helpers) > 0 && vm.State == resourcemap.Awake && !stilled && s.cfg.Helpers != nil {
			for _, id := range slices.Sorted(maps.Keys(e.helpers)) {
				h := s.runs[id]
				if h != nil && h.helper != nil && h.helper.host == e.runID && h.helper.ref.Run == string(id) && h.helper.ref.Incarnation != "" {
					refs = append(refs, h.helper.ref)
				}
			}
			if len(refs) > 0 {
				hosts++
			}
		}
		entries = append(entries, entry{vm: vm, id: e.containerID, stilled: stilled, refs: refs})
	}
	s.mu.Unlock()

	deadline := time.Now().Add(time.Second)
	groups := make(map[guest.HelperRef][]resourcemap.HelperSample)
	for _, e := range entries {
		vm := e.vm
		if disks != nil {
			p, whole := disks.SessionDiskReading(e.id)
			if n := p.Own() + p.Memory; whole && !p.Uncounted && n >= 0 {
				vm.Disk = resourcemap.Known(float64(n))
			} else {
				vm.Disk = resourcemap.Missing(resourcemap.ReadFailed)
			}
		}
		vm.Frozen = isFrozen[e.id]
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
			vm.Held = vm.State == resourcemap.Awake && !vm.Frozen && len(heldOver(first, last).Lines) > 0
		case e.stilled && cpuWhy != resourcemap.NoReading:
			vm.CPU = resourcemap.Known(0)
		default:
			vm.CPU = resourcemap.Missing(cpuWhy)
		}
		if len(e.refs) > 0 {
			// A stalled guest gets only its share of the read budget.
			probe, cancel := context.WithTimeout(ctx, time.Until(deadline)/time.Duration(hosts))
			s.mapHelperGroups(probe, &vm, e.refs, groups, now)
			cancel()
			hosts--
		}
		out = append(out, vm)
	}
	if ctx.Err() == nil {
		cache.at, cache.vms, cache.groups = now, out, groups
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
	return first, last, last.at.Sub(first.at).Microseconds() > 0
}

// mapHelperGroups trusts only the slots and incarnations the scheduler
// placed in this VM. The guest has no separate slot for the parent.
func (s *Scheduler) mapHelperGroups(ctx context.Context, vm *resourcemap.VM, refs []guest.HelperRef, groups map[guest.HelperRef][]resourcemap.HelperSample, now time.Time) {
	var samples []guest.HelperSample
	g, err := s.cfg.Helpers.HelperGuest(ctx, vm.Run)
	if err == nil {
		samples, err = g.HelperStats(ctx)
	}
	byRun := make(map[string]guest.HelperSample, len(samples))
	if err == nil {
		for _, sample := range samples {
			byRun[sample.Run] = sample
		}
	}
	for _, ref := range refs {
		h := resourcemap.HelperSample{Run: domain.RunID(ref.Run), Incarnation: ref.Incarnation, At: now}
		if sample := byRun[ref.Run]; sample.Incarnation == ref.Incarnation {
			// The guest uses zero for unreadable cgroup counters.
			if sample.CPU > 0 {
				h.CPUUsec = new(uint64(sample.CPU.Microseconds()))
			}
			if sample.Memory > 0 {
				h.MemoryBytes = new(sample.Memory)
			}
			h.TreeBytes, h.TreeAt = int64(sample.TreeBytes), sample.TreeAt
		}
		ring := s.mapReadings.groups[ref]
		if h.CPUUsec == nil || len(ring) > 0 && now.Sub(ring[len(ring)-1].At) > vmCPUStale {
			ring = nil
		}
		ring = append(ring, h)
		// Viewers can refresh half a CPU tick apart. Retain the full window.
		groups[ref] = ring[max(0, len(ring)-2*vmCPUReadings):]
		vm.Helpers = append(vm.Helpers, groups[ref]...)
	}
}
