package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	goruntime "runtime"
	"slices"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/sysstats"
)

// Capacity refusals only affect new provisioning, never evict existing work.
var (
	ErrDiskFull           = errors.New("scheduler: insufficient disk headroom")
	ErrMemoryPressure     = errors.New("scheduler: insufficient host memory headroom")
	ErrBrowserCPUCapacity = errors.New("scheduler: insufficient browser CPU capacity")
	ErrCapacityUnknown    = errors.New("scheduler: host capacity unavailable")
	// ErrLaunchesWaiting sends a launch that asked to wait behind the
	// launches already waiting for room, without an admission of its own.
	ErrLaunchesWaiting = errors.New("scheduler: launches asked for earlier are waiting for room, and this one waits behind them")
)

// CapacityRefused reports whether err is a refusal for want of disk,
// memory or an awake session, or a failed measurement of them: a later
// attempt can succeed.
func (s *Scheduler) CapacityRefused(err error) bool { return IsCapacityRefusal(err) }

// IsCapacityRefusal is CapacityRefused for a caller without the scheduler.
func IsCapacityRefusal(err error) bool {
	return errors.Is(err, ErrDiskFull) || errors.Is(err, ErrMemoryPressure) || errors.Is(err, ErrCapacityUnknown) || errors.Is(err, ErrLaunchesWaiting) || errors.Is(err, ErrAwakeLimit)
}

const (
	capacityProbeTimeout        = 5 * time.Second
	startupDiskBytes     uint64 = 1 << 30
	// startupMemoryBytes covers what a session VM holds of the host once it
	// has booted, which TestKVMABootedVMHoldsUnderAStartsMemory measures.
	startupMemoryBytes uint64 = 512 << 20
	// memoryLoadTime is how long what a woken VM holds stays flat before its
	// claim ends: Cloud Hypervisor loads the rest of the saved memory in the
	// background, as fast as the disk reads it.
	memoryLoadTime = time.Minute
	// maxMemoryPressure is the "some avg60" percentage of the server's own
	// cgroup memory.pressure at which new launches are refused.
	maxMemoryPressure = 10.0
)

// Variables so tests can point the pressure check at a fake procfs and cgroup tree.
var (
	procRoot   = "/proc"
	cgroupRoot = "/sys/fs/cgroup"
)

// ValidateRunBudgets is shared by server startup and the scheduler. Zero selects
// automatic limits; it does not disable protection for managed environments.
func ValidateRunBudgets(cpus float64, memory, pids int64) error {
	if math.IsNaN(cpus) || math.IsInf(cpus, 0) || cpus < 0 || (cpus > 0 && cpus < 0.5e-9) || cpus >= float64(math.MaxInt64)/1e9 {
		return errors.New("run-cpus must be finite, nonnegative, and representable as a CPU quota (0 = automatic)")
	}
	if memory < 0 {
		return errors.New("run-memory must be nonnegative bytes (0 = automatic)")
	}
	if pids < 0 {
		return errors.New("run-pids must be nonnegative (0 = automatic)")
	}
	return nil
}

// ResolveRunLimits fills the unset fields with the automatic limits.
func ResolveRunLimits(l domain.RunLimits) domain.RunLimits {
	return domain.RunLimits{
		CPUs:        cmp.Or(l.CPUs, float64(min(8, goruntime.NumCPU()))),
		MemoryBytes: cmp.Or(l.MemoryBytes, 8<<30),
		Pids:        cmp.Or(l.Pids, 4096),
	}
}

func resolveRunBudgets(cfg *Config) {
	resolved := ResolveRunLimits(domain.RunLimits{CPUs: cfg.RunCPULimit, MemoryBytes: cfg.RunMemoryBytes, Pids: cfg.RunPidsLimit})
	cfg.RunCPULimit, cfg.RunMemoryBytes, cfg.RunPidsLimit = resolved.CPUs, resolved.MemoryBytes, resolved.Pids
	cfg.RunDiskBytes = cmp.Or(cfg.RunDiskBytes, 32<<30)
}

// Member environments (nil run) keep the caps but not the VM defaults.
func (s *Scheduler) runLimits(ctx context.Context, run *domain.Run) (domain.RunLimits, error) {
	saved, err := s.cfg.Store.ServerRunLimits(ctx)
	if err != nil {
		return domain.RunLimits{}, fmt.Errorf("scheduler: read server session limits: %w", err)
	}
	var launch domain.RunLimits
	if run != nil {
		launch = run.Limits
	}
	boot := s.cfg.Operator.SessionBoot(run != nil && s.sessionVMs())
	defaults := domain.RunLimits{CPUs: s.cfg.RunCPULimit, MemoryBytes: s.cfg.RunMemoryBytes, Pids: s.cfg.RunPidsLimit}
	return boot.Resolve(defaults, saved, launch), nil
}

// memoryFloor is the host memory admission keeps available.
func memoryFloor(total uint64) uint64 {
	return max(uint64(2<<30), total/10)
}

// memoryClaim is host memory an admission set aside that the host does not
// show as used yet.
type memoryClaim struct {
	bytes uint64
	// spare is a spare session's start, which fits only above the lines
	// below which spares are removed: the memory guard's calm line, twice
	// the floor, and disk reclaim's (disk.Lines.Reclaim).
	spare bool
	// op and run name the admission in the capacity counters.
	op  string
	run domain.RunID
	// reclaim, when set, lets a launch-retry free disk, and is called
	// when it goes to.
	reclaim func()
	// wake starts a container whose disks exist, so it is not held to the
	// disk reserve: refusing it would keep a saved VM's memory on disk.
	wake bool
	// vm is the saved VM a wake restores, which goes on loading its memory
	// once the wake returns. held is the most of bytes it has held, grew is
	// when that last rose, and released is set once the wake returned.
	vm       runtime.ID
	held     uint64
	grew     time.Time
	released bool
	// resizes is the session VM whose standing size claim this claim takes
	// the place of once it is admitted, for its restart at another size.
	// limit is what that VM may hold at the new size: the claim counts what
	// the VM does not hold of it now, all of it once the VM is stopped.
	resizes runtime.ID
	limit   uint64
	// wakes is the VM a wake starts. A wake of a VM whose restart holds a
	// claim starts on that claim.
	wakes runtime.ID
	// admitted marks the reservation of a start that already holds an
	// admission (admitStart): closing starts does not refuse it.
	admitted bool
}

// memoryShortage is a memory refusal that saving idle VMs can lift: the
// host has available bytes, short of the floor, this start's need and what
// admitted starts have yet to take.
type memoryShortage struct{ available, floor, need, claimed uint64 }

func (e *memoryShortage) Error() string {
	return fmt.Sprintf("%v: %d available bytes; reserve %d bytes plus %d bytes for this start and %d bytes for starts in flight",
		ErrMemoryPressure, e.available, e.floor, e.need, e.claimed)
}

func (e *memoryShortage) Unwrap() error { return ErrMemoryPressure }

// reserveCapacity admits a start that brings up a new container or VM and
// is not a session launch.
func (s *Scheduler) reserveCapacity(ctx context.Context) (func(), error) {
	return s.reserve(ctx, &memoryClaim{bytes: startupMemoryBytes, op: opStart})
}

// reserveSpare admits a spare session only into room nobody needs: it
// frees no memory or disk, and waits behind a session the memory guard
// saved while it worked and behind every launch that waits for room. It
// admits none while the memory guard works or the host stalls on memory,
// when the guard would remove it.
func (s *Scheduler) reserveSpare(ctx context.Context) (func(), error) {
	if s.savedWaits() {
		return nil, fmt.Errorf("%w: a saved session waits for memory to wake", ErrMemoryPressure)
	}
	s.vmMemoryMu.Lock()
	low := s.vmMemoryLow
	s.vmMemoryMu.Unlock()
	if stall, _ := sysstats.HostMemoryStall(procRoot); low || stall != nil && *stall >= memoryStallLimit {
		return nil, fmt.Errorf("%w: the host is short of memory or stalls on it", ErrMemoryPressure)
	}
	waiting, err := s.cfg.Store.OpenLaunchIntents(ctx)
	if err != nil {
		return nil, err
	}
	if waiting > 0 {
		return nil, ErrLaunchesWaiting
	}
	return s.tryReserveCapacity(ctx, &memoryClaim{bytes: spareMemoryBytes, spare: true})
}

// reserveLaunch admits the launch of a session, which has the ID run when
// one was reserved for it. With retry the server tries it again unasked
// after a capacity refusal: disk reclaim removes what closed and sleeping
// sessions keep, so only an attempt somebody asked for runs it.
func (s *Scheduler) reserveLaunch(ctx context.Context, run domain.RunID, retry bool, reclaim func()) (func(), error) {
	op := opLaunch
	if retry {
		op = opLaunchRetry
	}
	return s.reserve(ctx, &memoryClaim{bytes: startupMemoryBytes, op: op, run: run, reclaim: reclaim, admitted: true})
}

// reserveRestart keeps a start admitted through the rebuild. Only a
// sandbox on this server needs a reservation of its memory and disk.
func (s *Scheduler) reserveRestart(ctx context.Context, run domain.RunID) (func(), error) {
	admitted, err := s.admitStart(ctx)
	if err != nil {
		return nil, err
	}
	if s.cfg.Machines != nil {
		machine, readErr := s.cfg.Store.PlacedMachine(ctx, run)
		if readErr != nil {
			admitted()
			return nil, readErr
		}
		if machine != "" {
			return admitted, nil
		}
	}
	defer admitted()
	return s.reserveLaunch(ctx, run, false, nil)
}

// reserveWake admits the wake of a sleeping container: a saved VM must fit
// the memory its restore loads back, and the disk needs startupDiskBytes
// free that no write under way has booked, but not the reserve.
func (s *Scheduler) reserveWake(ctx context.Context, run domain.RunID, cid runtime.ID, admitted bool) (func(), error) {
	claim := s.wakeClaim(ctx, cid)
	claim.op, claim.run, claim.admitted, claim.wakes = opWake, run, admitted, cid
	if ctx.Value(autoWake{}) != nil {
		claim.op = opWakeAuto
	}
	return s.reserve(ctx, claim)
}

// reserveBoot admits the boot of a stopped VM to commit its work on memory
// alone, as a wake: disk reclaim runs that boot to free checkouts, so it
// neither waits on disk nor saves idle VMs.
func (s *Scheduler) reserveBoot(ctx context.Context, run domain.RunID, cid runtime.ID) (func(), error) {
	if s.cfg.Machines != nil {
		machine, err := s.cfg.Store.PlacedMachine(ctx, run)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", errBootHeld, err)
		}
		if machine != "" {
			// The machine checks its running VM. Only the update and
			// compute holds apply here, not a local VM's memory claim.
			release, err := s.admitStart(ctx)
			if err != nil && !errors.Is(err, ErrServerUpdating) {
				return nil, fmt.Errorf("%w: %w", errBootHeld, err)
			}
			return release, err
		}
	}
	claim := s.wakeClaim(ctx, cid)
	claim.op, claim.run, claim.wakes = opBoot, run, cid
	return s.reserveCaptureBoot(ctx, claim)
}

func (s *Scheduler) reserveCaptureBoot(ctx context.Context, claim *memoryClaim) (release func(), err error) {
	defer func() { s.countRefusal(ctx, claim, err) }()
	probeCtx, cancel := context.WithTimeout(ctx, capacityProbeTimeout)
	defer cancel()
	select {
	case s.capacityGate <- struct{}{}:
	case <-probeCtx.Done():
		return nil, fmt.Errorf("%w: waiting for capacity probe: %w", ErrCapacityUnknown, probeCtx.Err())
	}
	defer func() { <-s.capacityGate }()
	if err = s.checkCompute(); err != nil {
		return nil, fmt.Errorf("%w: %w", errBootHeld, err)
	}
	if s.startsClosed > 0 {
		return nil, ErrServerUpdating
	}
	available, floor, err := s.hostMemory()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCapacityUnknown, err)
	}
	if err = s.fitMemory(probeCtx, available, floor, claim); err != nil {
		return nil, err
	}
	s.memoryClaims = append(s.memoryClaims, claim)
	return func() {
		s.capacityGate <- struct{}{}
		s.releaseClaim(claim)
		<-s.capacityGate
	}, nil
}

// wakeClaim is the memory waking cid takes: what its saved state holds on
// disk, or the most it may when that cannot be read, and no less than a
// start.
func (s *Scheduler) wakeClaim(ctx context.Context, cid runtime.ID) *memoryClaim {
	claim := &memoryClaim{bytes: startupMemoryBytes, wake: true}
	saver, ok := s.saver(cid)
	if !ok {
		return claim
	}
	saved, err := saver.SavedMemory(ctx, cid)
	if err != nil {
		slog.Warn("scheduler: measure the saved memory of a session VM; counting the most it may load", "container", cid, "bytes", saved, "error", err)
	}
	if saved > claim.bytes {
		claim.bytes, claim.vm = saved, cid
	}
	return claim
}

// reserve serializes the bounded probe and accounting independently of
// Scheduler.mu. Every admission sees the memory outstanding admissions have
// yet to take, not the sum of container memory ceilings. A completed
// reservation is released under the same gate so the next probe cannot reuse
// a pre-completion snapshot.
func (s *Scheduler) reserve(ctx context.Context, claim *memoryClaim) (release func(), err error) {
	defer func() { s.countRefusal(ctx, claim, err) }()
	defer func() {
		var short *disk.Shortage
		switch {
		case errors.As(err, &short) && short.Lacking() == 0:
			err = fmt.Errorf("%w; no disk space has to be freed for it now: writes under way have booked the room, and what they write may still leave too little free once they end", err)
		case errors.Is(err, ErrDiskFull):
			err = fmt.Errorf("%w; %s", err, s.reclaimState())
		}
	}()
	release, err = s.tryReserveCapacity(ctx, claim)
	// One reclaim or save pass, then fresh measurements. Never loop or
	// reinterpret unavailable capacity.
	var short *memoryShortage
	switch {
	case ctx.Err() != nil:
	case errors.Is(err, ErrDiskFull) && (claim.op != opLaunchRetry || claim.reclaim != nil):
		if claim.reclaim != nil {
			claim.reclaim()
		}
		s.reclaimDisk(ctx, "")
		return s.tryReserveCapacity(ctx, claim)
	case errors.As(err, &short) && s.dropSpares(ctx, true, nil):
		if release, err = s.tryReserveCapacity(ctx, claim); errors.As(err, &short) {
			return s.reserveWithSaves(ctx, claim, err)
		}
	case errors.As(err, &short):
		return s.reserveWithSaves(ctx, claim, err)
	}
	return release, err
}

// bookStart books the disk claim's start takes first in the ledger, on the
// data filesystem and on the runtime's.
func (s *Scheduler) bookStart(claim *memoryClaim, runtimes []runtime.FilesystemCapacity) (func(), error) {
	if s.cfg.MinFreeBytes < 0 {
		return func() {}, nil
	}
	class, what := disk.Growth, "a start"
	switch {
	case claim.wake:
		class, what = disk.Wake, "a wake"
	case claim.spare:
		// Disk reclaim removes the spares below this line.
		class, what = disk.Optional, "a spare session"
	case claim.op == opLaunch || claim.op == opLaunchRetry:
		what = "a launch"
	}
	var also []disk.Measured
	for _, fs := range runtimes {
		also = append(also, disk.Measured{Name: fs.Name, Usage: disk.Usage{TotalBytes: fs.TotalBytes, FreeBytes: fs.FreeBytes}})
	}
	release, err := s.cfg.Ledger.Book(class, startupDiskBytes, what, also...)
	switch {
	case errors.As(err, new(*disk.Shortage)):
		return nil, fmt.Errorf("%w: %w", ErrDiskFull, err)
	case err != nil:
		return nil, fmt.Errorf("%w: %w", ErrCapacityUnknown, err)
	}
	return release, nil
}

// A rescue uses this room even when no session could start. Leave the
// guard's freeze threshold alone when the rescue itself uses the memory.
func (s *Scheduler) rescueMemory() uint64 {
	if s.checkoutRescuer() != nil {
		return 1 << 30
	}
	return 0
}

// fitMemory refuses claim unless available memory covers the floor, claim
// and what admitted claims have yet to take. Caller holds capacityGate.
func (s *Scheduler) fitMemory(ctx context.Context, available, floor uint64, claim *memoryClaim) error {
	if s.cfg.ControllerOnly {
		return nil
	}
	if claim.spare {
		floor *= 2
	}
	floor += s.rescueMemory()
	standing, has := s.sizeClaims[claim.resizes]
	delete(s.sizeClaims, claim.resizes)
	claimed := s.claimedForWake(ctx, claim.wakes)
	if has {
		s.sizeClaims[claim.resizes] = standing
	}
	if saving := s.savingFor.Load(); saving != nil && saving != claim {
		claimed += saving.bytes
	}
	need := claim.bytes
	if claim.wakes != "" && (s.sizeClaims[claim.wakes] > 0 || slices.ContainsFunc(s.memoryClaims, func(c *memoryClaim) bool { return c.resizes == claim.wakes })) {
		need = 0
	}
	if available < floor+need+claimed {
		return &memoryShortage{available: available, floor: floor, need: need, claimed: claimed}
	}
	return nil
}

// claimedMemory is what admitted claims have yet to take from the host: all
// of a launch or wake still running, and after the wake of a saved VM what
// it has not loaded back. That claim ends once a measurement shows the VM
// stopped or holding all of it, or memoryLoadTime after what it held last
// grew; a frozen VM loads nothing, so its time does not run. A failed
// measurement changes nothing else. The memory guard calls it every check,
// so growth is seen however rarely admission runs. Caller holds
// capacityGate.
func (s *Scheduler) claimedMemory(ctx context.Context) uint64 {
	return s.claimedForWake(ctx, "")
}

// A saved VM gives up its standing claim until its next wake. Include
// that claim in the wake's admission, even before the VM holds memory.
func (s *Scheduler) claimedForWake(ctx context.Context, waking runtime.ID) uint64 {
	var use map[runtime.ID]uint64
	var frozen []runtime.ID
	measured := false
	source, ok := s.cfg.Runtime.(runtime.MemoryUseRuntime)
	if ok && (len(s.sizeClaims) > 0 || slices.ContainsFunc(s.memoryClaims, func(c *memoryClaim) bool { return c.vm != "" || c.resizes != "" })) {
		var err error
		use, err = source.MemoryUse(ctx)
		if err != nil {
			slog.Warn("scheduler: measure the memory of woken session VMs; their claims stand", "error", err)
		}
		measured = err == nil
		if vms, ok := s.cfg.Runtime.(runtime.FreezeRuntime); ok {
			frozen = vms.Frozen()
		}
	}
	resizing := map[runtime.ID]bool{}
	starting := map[runtime.ID]bool{}
	for _, c := range s.memoryClaims {
		if c.resizes != "" {
			resizing[c.resizes] = true
		}
		if c.wakes != "" && s.sizeClaims[c.wakes] != 0 {
			starting[c.wakes] = true
		}
	}
	now := time.Now()
	var total uint64
	s.memoryClaims = slices.DeleteFunc(s.memoryClaims, func(c *memoryClaim) bool {
		if c.resizes != "" {
			// A VM that could not be measured counts as holding nothing.
			total += c.limit - min(c.limit, use[c.resizes])
			return false
		}
		if c.wakes != "" && (resizing[c.wakes] || starting[c.wakes]) {
			return c.released
		}
		held, running := use[c.vm]
		if measured && held > c.held || slices.Contains(frozen, c.vm) {
			c.held, c.grew = max(c.held, held), now
		}
		if c.released && (measured && (!running || c.held >= c.bytes) || now.Sub(c.grew) >= memoryLoadTime) {
			return true
		}
		total += c.bytes - min(c.bytes, c.held)
		return false
	})
	// A size counts at its limit while its VM holds memory, used or not.
	for vm, limit := range s.sizeClaims {
		if resizing[vm] {
			continue
		}
		if held, running := use[vm]; running || !measured || starting[vm] || vm == waking {
			total += limit - min(limit, held)
		}
	}
	return total
}

// releaseClaim ends claim's admission: a launch's claim goes, a wake's
// stays while its VM loads. Caller holds capacityGate.
func (s *Scheduler) releaseClaim(claim *memoryClaim) {
	if claim.vm == "" {
		s.memoryClaims = slices.DeleteFunc(s.memoryClaims, func(c *memoryClaim) bool { return c == claim })
		return
	}
	claim.released, claim.grew = true, time.Now()
}

// measureCapacity returns the filesystems a start must fit on: the Cloudfield
// data filesystem (unless the free-disk guard is disabled) and, when the
// runtime reports them, the runtime's.
func (s *Scheduler) measureCapacity(ctx context.Context) ([]runtime.FilesystemCapacity, error) {
	var filesystems []runtime.FilesystemCapacity
	if s.cfg.MinFreeBytes >= 0 {
		data, err := s.dataFilesystem()
		if err != nil {
			return nil, fmt.Errorf("%w: Cloudfield data filesystem: %w", ErrCapacityUnknown, err)
		}
		filesystems = append(filesystems, runtime.FilesystemCapacity{Name: disk.DataFilesystem, TotalBytes: data.TotalBytes, FreeBytes: data.FreeBytes})
	}
	runtimes, _, err := s.runtimeCapacity(ctx)
	if err != nil {
		return nil, err
	}
	return append(filesystems, runtimes...), nil
}

// runtimeCapacity returns the runtime's capacity and filesystems, when the
// runtime reports them. A controller's sandboxes take none of its own.
func (s *Scheduler) runtimeCapacity(ctx context.Context) ([]runtime.FilesystemCapacity, *runtime.HostCapacity, error) {
	provider, ok := s.cfg.Runtime.(runtime.CapacityRuntime)
	if !ok || s.cfg.ControllerOnly {
		return nil, nil, nil
	}
	capacity, err := provider.Capacity(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: runtime filesystems and host memory: %w\nthe server's operator can check Docker with: sudo systemctl status docker", ErrCapacityUnknown, err)
	}
	if s.cfg.MinFreeBytes >= 0 && len(capacity.Filesystems) == 0 {
		return nil, nil, fmt.Errorf("%w: runtime filesystems were not measured", ErrCapacityUnknown)
	}
	return capacity.Filesystems, &capacity, nil
}

func (s *Scheduler) dataFilesystem() (disk.Usage, error) {
	measure := s.cfg.filesystemCapacity
	if measure == nil {
		measure = disk.Filesystem
	}
	path := s.cfg.DataDir
	if path == "" {
		path = s.cfg.StateDir
	}
	return measure(path)
}

func (s *Scheduler) tryReserveCapacity(ctx context.Context, claim *memoryClaim) (func(), error) {
	probeCtx, cancel := context.WithTimeout(ctx, capacityProbeTimeout)
	defer cancel()
	select {
	case s.capacityGate <- struct{}{}:
	case <-probeCtx.Done():
		return nil, fmt.Errorf("%w: waiting for capacity probe: %w", ErrCapacityUnknown, probeCtx.Err())
	}
	defer func() { <-s.capacityGate }()
	if err := s.checkCompute(); err != nil {
		return nil, err
	}
	if s.startsClosed > 0 && !claim.admitted {
		return nil, ErrServerUpdating
	}
	if err := probeCtx.Err(); err != nil {
		return nil, fmt.Errorf("%w: capacity probe: %w", ErrCapacityUnknown, err)
	}
	runtimes, capacity, err := s.runtimeCapacity(probeCtx)
	if err != nil {
		return nil, err
	}
	unbook, err := s.bookStart(claim, runtimes)
	if err != nil {
		return nil, err
	}
	admitted := false
	defer func() {
		if !admitted {
			unbook()
		}
	}()
	if capacity != nil {
		if capacity.MemoryTotalBytes == 0 || capacity.MemoryAvailableBytes > capacity.MemoryTotalBytes {
			return nil, fmt.Errorf("%w: host memory measurement is invalid", ErrCapacityUnknown)
		}
		if err := s.fitMemory(probeCtx, capacity.MemoryAvailableBytes, memoryFloor(capacity.MemoryTotalBytes), claim); err != nil {
			return nil, err
		}
		// MemAvailable does not show a server that is stalling on memory. Only
		// the server's own cgroup counts: a session stalled inside its own
		// memory limit reclaims in its own cgroup and does not slow the server.
		// A host without cgroup v2 pressure accounting is not refused, nor is
		// a server in the root cgroup, whose file would be host-wide.
		pressure, err := serverMemoryPressure(os.Getpid())
		if err != nil {
			return nil, fmt.Errorf("%w: server memory pressure: %w", ErrCapacityUnknown, err)
		}
		if pressure == nil {
			s.pressureSkipLog.Do(func() {
				slog.Info("scheduler: skipping the memory pressure check; the server has no cgroup of its own with memory.pressure", "cgroup_root", cgroupRoot)
			})
		} else if *pressure >= maxMemoryPressure {
			return nil, fmt.Errorf("%w: the server stalled on memory for %.1f%% of the last 60s (its cgroup's memory.pressure, some avg60); launches are refused at %.0f%%",
				ErrMemoryPressure, *pressure, maxMemoryPressure)
		}
	}
	if err := probeCtx.Err(); err != nil {
		return nil, fmt.Errorf("%w: capacity probe: %w", ErrCapacityUnknown, err)
	}
	admitted = true
	// Transfer the claim under capacityGate so no probe counts it twice.
	s.savingFor.CompareAndSwap(claim, nil)
	s.memoryClaims = append(s.memoryClaims, claim)
	delete(s.sizeClaims, claim.resizes)
	var once sync.Once
	return func() {
		once.Do(func() {
			s.capacityGate <- struct{}{}
			unbook()
			s.releaseClaim(claim)
			<-s.capacityGate
		})
	}, nil
}
