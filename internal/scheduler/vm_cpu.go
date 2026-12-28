package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/sysstats"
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
	// heldEarlier is how long a freeze or a save for memory is told once
	// it ended.
	heldEarlier = time.Hour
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

// Held is what held run's VM back for CPU over about the last minute, and
// for memory. It says nothing of the CPU of a VM that is asleep or paused,
// or that the watch has stopped reading.
func (s *Scheduler) Held(run domain.RunID) domain.RunHeld {
	return s.heldAt(run, time.Now())
}

func (s *Scheduler) heldAt(run domain.RunID, now time.Time) domain.RunHeld {
	s.mu.Lock()
	e := s.runs[run]
	if e == nil {
		s.mu.Unlock()
		return domain.RunHeld{}
	}
	id, awake := e.containerID, e.asleepSince.IsZero() && !e.paused
	var savedAt time.Time
	if !e.asleepSince.IsZero() && e.asleepSaved && !e.asleepSince.After(e.memorySavedAt) {
		savedAt = e.memorySavedAt
	}
	wakes, lastSave := e.memorySaved > 0, e.lastMemorySave
	s.mu.Unlock()
	var held domain.RunHeld
	if awake {
		held = s.heldCPU(id, now)
	}
	s.vmFreezes.mu.Lock()
	since, frozen := s.vmFreezes.since[id]
	lastFreeze, froze := s.vmFreezes.last[id]
	s.vmFreezes.mu.Unlock()
	if frozen {
		vms, ok := s.cfg.Runtime.(runtime.FreezeRuntime)
		frozen = ok && slices.Contains(vms.Frozen(), id)
	}
	switch {
	case frozen:
		held.Frozen, held.FrozenSince = true, since
		span := "since before the server restarted"
		if !since.IsZero() {
			span = "for " + heldFor(now.Sub(since))
		}
		held.Lines = append(held.Lines, "This session's VM has been frozen "+span+": the server was running out of memory. It carries on by itself once memory is free again.")
	case froze && now.Sub(lastFreeze.To) < heldEarlier:
		held.LastFrozen = &lastFreeze
		held.Lines = append(held.Lines, fmt.Sprintf("This session's VM was frozen for %s, until %s ago: the server was running out of memory.",
			heldFor(lastFreeze.To.Sub(lastFreeze.From)), heldFor(now.Sub(lastFreeze.To))))
	}
	switch {
	case !savedAt.IsZero():
		held.MemorySavedAt = savedAt
		wake := "It wakes on its next use."
		if wakes {
			wake = "It wakes on its own once memory is free again."
		}
		held.Lines = append(held.Lines, fmt.Sprintf("This session's VM was saved to disk %s ago: the server was running out of memory. %s", heldFor(now.Sub(savedAt)), wake))
	case !lastSave.To.IsZero() && now.Sub(lastSave.To) < heldEarlier:
		held.LastMemorySave = &lastSave
		held.Lines = append(held.Lines, fmt.Sprintf("This session's VM was saved to disk for memory for %s, until %s ago.",
			heldFor(lastSave.To.Sub(lastSave.From)), heldFor(now.Sub(lastSave.To))))
	}
	return held
}

func (s *Scheduler) heldCPU(id runtime.ID, now time.Time) domain.RunHeld {
	s.vmCPU.mu.Lock()
	ring := s.vmCPU.rings[id]
	if len(ring) < 2 || now.Sub(ring[len(ring)-1].at) > vmCPUStale {
		s.vmCPU.mu.Unlock()
		return domain.RunHeld{}
	}
	first, last := ring[0], ring[len(ring)-1]
	s.vmCPU.mu.Unlock()
	return heldOver(first, last)
}

// heldFor is d in plain words: 45 s, 12 min, 2 h 5 min.
func heldFor(d time.Duration) string {
	d = max(0, d)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case int(d.Minutes())%60 == 0:
		return fmt.Sprintf("%d h", int(d.Hours()))
	}
	return fmt.Sprintf("%d h %d min", int(d.Hours()), int(d.Minutes())%60)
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

// cpuMark is a VM's CPU counters when an agent start or a wake began, zero
// for a VM that was not running, whose next unit counts from zero, and nil
// when they could not be read. A frozen VM has none to read, and its unit
// runs on with the counters of its boot.
type cpuMark struct {
	source cpuUseRuntime
	id     runtime.ID
	from   *sysstats.CgroupCPUStat
}

// markCPU reads the VM id's counters for cpuAttrs; nil on a runtime that
// runs no VMs.
func (s *Scheduler) markCPU(ctx context.Context, id runtime.ID) *cpuMark {
	source, ok := s.cfg.Runtime.(cpuUseRuntime)
	if !ok {
		return nil
	}
	m := &cpuMark{source: source, id: id}
	if use, err := source.CPUUse(ctx); err == nil {
		if from, ok := use[id]; ok || !s.vmFrozen(id) {
			m.from = &from
		}
	}
	return m
}

// cpuAttrs are the log attributes that tell a slow step's work from its
// wait: the host's CPU pressure, the VMs running, and the CPU time the VM
// used and waited for since m. One that cannot be read is left out.
func cpuAttrs(ctx context.Context, m *cpuMark) []any {
	var attrs []any
	if wait, err := sysstats.HostCPUWait(procRoot); err == nil && wait != nil {
		attrs = append(attrs, "host_cpu_some_avg10", *wait)
	}
	if m == nil {
		return attrs
	}
	use, err := m.source.CPUUse(ctx)
	if err == nil {
		attrs = append(attrs, "running_vms", len(use))
	}
	to, ok := use[m.id]
	if !ok || m.from == nil || cpuFell(*m.from, to) {
		return attrs
	}
	attrs = append(attrs, "vm_cpu_ms", (to.UsageUsec-m.from.UsageUsec)/1000)
	if to.PressureSomeUsec != nil {
		var from float64
		if m.from.PressureSomeUsec != nil {
			from = *m.from.PressureSomeUsec
		}
		attrs = append(attrs, "vm_cpu_wait_ms", int64(*to.PressureSomeUsec-from)/1000)
	}
	return attrs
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

// startOutputWait is how long a launch watches a terminal for its first
// output; the runtime ends the start priority of a slower one by itself.
const (
	startOutputPoll = 50 * time.Millisecond
	startOutputWait = time.Minute
)

// endStartPriority is called once cid's session has its agent, after a
// launch, a wake or a relaunch.
func (s *Scheduler) endStartPriority(cid runtime.ID) {
	if vms, ok := s.cfg.Runtime.(runtime.StartPriorityRuntime); ok {
		vms.EndStartPriority(cid)
	}
}

// endStartPriorityAtOutput ends it once run's terminal has printed, the
// only sign an agent that runs in the terminal gives of having started.
func (s *Scheduler) endStartPriorityAtOutput(run domain.RunID, cid runtime.ID) {
	if _, ok := s.cfg.Runtime.(runtime.StartPriorityRuntime); !ok {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ctx, cancel := context.WithTimeout(s.superCtx, startOutputWait)
		defer cancel()
		tick := time.NewTicker(startOutputPoll)
		defer tick.Stop()
		for {
			if out, ok := s.cfg.PTY.LastOutput(ptyhost.RunSession(run)); !ok || !out.IsZero() {
				s.endStartPriority(cid)
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
}
