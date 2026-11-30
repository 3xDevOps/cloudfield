package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/sysstats"
)

const (
	vmCPUCheck = 10 * time.Second
	// vmCPUReadings spans about a minute of vmCPUCheck.
	vmCPUReadings = 7
	// vmCPUStale is how old a VM's last reading may be: past it the watch
	// has stalled, and what it kept is no longer the last minute.
	vmCPUStale    = 3 * vmCPUCheck
	heldMinWindow = 30 * time.Second
	// heldShare is 6 s of a minute, or 60 of 600 periods: an idle agent's
	// minute and one-off bursts, such as a wake or a model reply, stay
	// below it.
	heldShare        = 0.10
	heldMinThrottled = 10
)

// cpuUseRuntime optionally reports each running VM's CPU counters on the
// host; a frozen VM has none.
type cpuUseRuntime interface {
	CPUUse(context.Context) (map[runtime.ID]sysstats.CgroupCPUStat, error)
}

type cpuReading struct {
	at  time.Time
	use sysstats.CgroupCPUStat
}

// vmCPURings is the CPU watch's readings of each VM, oldest first. Its own
// lock is the only one the watch takes, so the memory brake and guard never
// wait on it.
type vmCPURings struct {
	mu    sync.Mutex
	rings map[runtime.ID][]cpuReading
}

func (s *Scheduler) watchVMCPU(ctx context.Context) {
	source, ok := s.cfg.Runtime.(cpuUseRuntime)
	if !ok {
		return
	}
	tick := time.NewTicker(vmCPUCheck)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.readVMCPU(ctx, source, time.Now)
		}
	}
}

// readVMCPU forgets each VM it no longer reads, stopped, frozen or
// unreadable, and each whose counters fell, a unit started again under its
// name, or whose last reading is stale, so the VM speaks again only after a
// new window. A reading is timed
// after it was taken: the tick that asked for it may be seconds old.
func (s *Scheduler) readVMCPU(ctx context.Context, source cpuUseRuntime, clock func() time.Time) {
	use, err := source.CPUUse(ctx)
	now := clock()
	if err != nil {
		slog.Warn("scheduler: CPU watch: read VM CPU", "error", err)
	}
	s.vmCPU.mu.Lock()
	defer s.vmCPU.mu.Unlock()
	for id := range s.vmCPU.rings {
		if _, ok := use[id]; !ok {
			delete(s.vmCPU.rings, id)
		}
	}
	if s.vmCPU.rings == nil {
		s.vmCPU.rings = make(map[runtime.ID][]cpuReading, len(use))
	}
	for id, u := range use {
		ring := s.vmCPU.rings[id]
		if n := len(ring); n > 0 && (cpuFell(ring[n-1].use, u) || now.Sub(ring[n-1].at) > vmCPUStale) {
			ring = nil
		}
		ring = append(ring, cpuReading{at: now, use: u})
		s.vmCPU.rings[id] = ring[max(0, len(ring)-vmCPUReadings):]
	}
}

// Held is what held run's VM back for CPU over about the last minute. It
// says nothing of a VM that is asleep or paused, or that the watch has
// stopped reading.
func (s *Scheduler) Held(run domain.RunID) domain.RunHeld {
	s.mu.Lock()
	var id runtime.ID
	if e := s.runs[run]; e != nil && e.asleepSince.IsZero() && !e.paused {
		id = e.containerID
	}
	s.mu.Unlock()
	s.vmCPU.mu.Lock()
	ring := s.vmCPU.rings[id]
	if len(ring) < 2 || time.Since(ring[len(ring)-1].at) > vmCPUStale {
		s.vmCPU.mu.Unlock()
		return domain.RunHeld{}
	}
	first, last := ring[0], ring[len(ring)-1]
	s.vmCPU.mu.Unlock()
	return heldOver(first, last)
}

// heldOver reads only the unit's own counters, so it never speaks of
// another session, and says nothing of a VM none of whose threads was
// runnable, as one waiting on the model or on disk.
func heldOver(first, last cpuReading) domain.RunHeld {
	window := last.at.Sub(first.at)
	if window < heldMinWindow {
		return domain.RunHeld{}
	}
	held := domain.RunHeld{
		Window:           window,
		Periods:          counterDelta(first.use.Periods, last.use.Periods),
		ThrottledPeriods: counterDelta(first.use.Throttled, last.use.Throttled),
		LimitCPUs:        last.use.QuotaCores,
	}
	limited := held.LimitCPUs > 0 && first.use.QuotaCores == held.LimitCPUs && held.Periods > 0 && held.ThrottledPeriods >= heldMinThrottled && float64(held.ThrottledPeriods) >= heldShare*float64(held.Periods)
	if limited {
		cpus := "CPUs"
		if held.LimitCPUs == 1 {
			cpus = "CPU"
		}
		held.Lines = append(held.Lines, fmt.Sprintf("This session's VM reached its limit of %s %s in %d of its last %d periods. An admin sets the limit in Settings → Server → Session limits.",
			strconv.FormatFloat(held.LimitCPUs, 'f', -1, 64), cpus, held.ThrottledPeriods, held.Periods))
	}
	if a, b := first.use.PressureSomeUsec, last.use.PressureSomeUsec; a != nil && b != nil {
		waited := min(100, max(0, *b-*a)/float64(window.Microseconds())*100)
		held.WaitedPercent = &waited
		if waited >= heldShare*100 {
			span := "the last minute"
			if secs := window.Round(time.Second) / time.Second; secs != 60 {
				span = fmt.Sprintf("the last %d seconds", secs)
			}
			line := fmt.Sprintf("This session's VM waited for CPU in %.0f%% of %s", waited, span)
			if !limited {
				line += ": the machine is busy"
			}
			held.Lines = append(held.Lines, line+".")
		}
	}
	return held
}

func cpuFell(from, to sysstats.CgroupCPUStat) bool {
	return to.UsageUsec < from.UsageUsec || to.Periods < from.Periods || to.Throttled < from.Throttled ||
		from.PressureSomeUsec != nil && to.PressureSomeUsec != nil && *to.PressureSomeUsec < *from.PressureSomeUsec
}

func counterDelta(from, to uint64) uint64 {
	if to < from {
		return 0
	}
	return to - from
}
