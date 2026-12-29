package workersample

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/bits"
	"slices"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	fleet "github.com/cloudfield-ai/cloudfield/wire/fleet/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
	workerv1 "github.com/cloudfield-ai/cloudfield/wire/worker/v1"
)

// maxGap is the longest time between two observations that keeps a CPU
// window. Past it the machine was not watched, and CPU starts over.
const maxGap = 2 * Interval

// Sources is where a Sampler reads. Each is called only inside Observe.
type Sources struct {
	Inventory SessionInventory
	// AssignedTeams must snapshot only the verified current assignments
	// whose limits this worker holds, including teams with no session VM
	// here. It is the allowlist of a sample: no other team is read.
	AssignedTeams func() []teamkey.Key
	// Slice reads one team's slice, everything in it counted once.
	Slice func(teamkey.Key) (SliceReading, error)
	// Disk is what one team holds on the machine's disk. It fails when it
	// could not count all of it.
	Disk func(context.Context, teamkey.Key, *disk.FileSet) (uint64, error)
	// Machine reads the machine. A reading with nil fields comes with the
	// error that explains them.
	Machine func() (MachineReading, error)
	// Reserve measures what the machine's own work uses outside the
	// slices and folders of teams, the teams of the sample being built.
	// It never reads what the other amounts leave over. A reading with
	// nil fields comes with the error that explains them. A nil Reserve
	// leaves the reserve out of every sample.
	Reserve func(ctx context.Context, teams []teamkey.Key, files *disk.FileSet) (ReserveReading, error)
}

// ReserveReading is what the machine's own work has used outside every
// team of a sample. A nil field was not measured.
type ReserveReading struct {
	// CPUUsec is its CPU time since boot.
	CPUUsec *uint64
	// CPUReadAt is when CPUUsec was read, if earlier than the return.
	CPUReadAt time.Time
	// MemoryBytes is the memory it holds less its file cache, which the
	// machine reads as unused.
	MemoryBytes *uint64
	// DiskBytes is what it has written on the file system the machine's
	// disk reading is of.
	DiskBytes *uint64
}

// SliceReading is a team slice's CPU time since it was made and the
// memory it holds less its inactive file cache.
type SliceReading struct {
	CPUUsec     uint64
	MemoryBytes uint64
}

// MachineReading is the machine's capacity and what it reads as unused. A
// nil field was not measured.
type MachineReading struct {
	CPUMillicores   *uint64
	CPUTime         *CPUTime
	MemoryBytes     *uint64
	MemoryFreeBytes *uint64
	DiskBytes       *uint64
	// DiskFreeBytes is what a team's write can still take.
	DiskFreeBytes *uint64
	// DiskHeldBackBytes is free on the disk and kept from every write
	// but a privileged one. It is no part of DiskFreeBytes.
	DiskHeldBackBytes *uint64
}

// CPUTime is the time all CPUs of the machine spent idle, and their time
// in all, since boot and in one unit.
type CPUTime struct{ Idle, Total uint64 }

// Source names one thing a Sampler reads.
type Source string

const (
	// SourceReserve is a gap with no error where Sources has no Reserve.
	// A sample never fills the reserve in from what the other amounts
	// leave.
	SourceReserve       Source = "reserve"
	SourceMachineCPU    Source = "machine cpu"
	SourceMachineMemory Source = "machine memory"
	SourceMachineDisk   Source = "machine disk"
	SourceSlice         Source = "team slice"
	SourceSliceDisk     Source = "team disk"
	SourceVM            Source = "session vm"
)

// Gap is one source an observation could not read. It is for the machine's
// own log: Err may hold a path, so a gap never goes into a sample or to
// whoever receives one.
type Gap struct {
	Source Source
	// Team and VM are set for a gap in one team or one VM.
	Team teamkey.Key
	VM   string
	Err  error
}

type seriesKind uint8

const (
	machineSeries seriesKind = iota
	sliceSeries
	vmSeries
	reserveSeries
)

type seriesKey struct {
	kind       seriesKind
	team       teamkey.Key
	id         string
	generation int64
	unit       uint64
}

// point is one reading of a counter. total is set for the machine only.
type point struct {
	at           time.Time
	value, total uint64
}

type series struct {
	points []point
	round  uint64
}

// Sampler turns readings into samples. It keeps the CPU counters of the
// last Window between observations and nothing else.
type Sampler struct {
	workerID string
	src      Sources
	now      func() time.Time

	mu     sync.Mutex
	last   time.Time
	round  uint64
	series map[seriesKey]*series
}

// New returns a Sampler for the worker workerID.
func New(workerID string, src Sources) (*Sampler, error) {
	if !fleet.ValidWorkerID(workerID) {
		return nil, fmt.Errorf("workersample: invalid worker id %q", workerID)
	}
	if src.Inventory == nil || src.AssignedTeams == nil || src.Slice == nil || src.Disk == nil || src.Machine == nil {
		return nil, errors.New("workersample: a source is missing")
	}
	return &Sampler{workerID: workerID, src: src, now: time.Now, series: map[seriesKey]*series{}}, nil
}

// Reset forgets every CPU counter, as when nobody watches the machine any
// longer. The next CPU amount comes a full Window after the next Observe.
func (s *Sampler) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.series)
	s.last = time.Time{}
}

// Observe returns the reading for a demand. Diagnostics stay on this machine.
func (s *Sampler) Observe(ctx context.Context) (Sample, error) {
	sample, _, err := s.ObserveWithGaps(ctx)
	return sample, err
}

// ObserveWithGaps returns a sample and its gaps. It fails without a sample
// if the inventory fails, contains invalid entries or assignments change.
//
// A CPU amount is present once Observe has read its counter for a whole
// Window with no more than two Intervals between calls, and starts over
// when a counter goes back, a VM is replaced or a read fails.
func (s *Sampler) ObserveWithGaps(ctx context.Context) (Sample, []Gap, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	sample, gaps, err := s.observe(ctx)
	if err != nil {
		clear(s.series)
	}
	return sample, gaps, err
}

func (s *Sampler) observe(ctx context.Context) (Sample, []Gap, error) {
	if err := ctx.Err(); err != nil {
		return Sample{}, nil, err
	}
	start := s.now()
	if start.Sub(s.last) > maxGap {
		clear(s.series)
	}
	s.last = start
	s.round++

	sessions, err := s.src.Inventory.Sessions(ctx)
	if err != nil {
		return Sample{}, nil, fmt.Errorf("workersample: session inventory: %w", err)
	}
	if err = checkSessions(sessions); err != nil {
		return Sample{}, nil, err
	}

	if err = ctx.Err(); err != nil {
		return Sample{}, nil, err
	}
	groups, err := byTeam(s.src.AssignedTeams(), sessions)
	if err != nil {
		return Sample{}, nil, err
	}
	if err = ctx.Err(); err != nil {
		return Sample{}, nil, err
	}
	sample := Sample{
		Version:     Version,
		WorkerID:    s.workerID,
		SampledAt:   signed.At(start),
		CPUWindowMS: int(Window / time.Millisecond),
		Teams:       []Team{},
	}
	keys := slices.Sorted(maps.Keys(groups))
	m, machineErr := s.src.Machine()
	machineGaps := s.machine(&sample, m, machineErr)
	// Reserve and team walks share one budget. Leave time for guests
	// and the reply even when the challenge arrived late.
	budget := time.Second
	if end, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(end)/2)
	}
	walk, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	// The store owns images pinned by teams. Of files linked only
	// between teams, the first team in key order counts each one.
	var files disk.FileSet
	gaps := s.reserve(walk, &sample, keys, m.DiskHeldBackBytes, &files)
	gaps = append(gaps, machineGaps...)
	// Only reported totals can own shared blocks. Reserve walks first,
	// so its claims can be discarded without losing another owner's.
	if sample.Reserve.DiskBytes == nil {
		files = disk.FileSet{}
	}
	var priorWalkErr error

	for _, key := range keys {
		if err = ctx.Err(); err != nil {
			return Sample{}, nil, err
		}
		team := Team{TeamID: key.String(), VMs: []VM{}}
		if slice, sliceErr := s.src.Slice(key); sliceErr != nil {
			gaps = append(gaps, Gap{Source: SourceSlice, Team: key, Err: sliceErr})
		} else {
			team.Slice.MemoryBytes = &slice.MemoryBytes
			team.Slice.CPUMillicores = s.usecRate(seriesKey{kind: sliceSeries, team: key}, slice.CPUUsec, s.now())
		}
		if err = ctx.Err(); err != nil {
			return Sample{}, nil, err
		}
		var bytes uint64
		diskErr := cmp.Or(walk.Err(), priorWalkErr)
		if diskErr == nil {
			bytes, diskErr = s.src.Disk(walk, key, &files)
		}
		if diskErr != nil {
			gaps = append(gaps, Gap{Source: SourceSliceDisk, Team: key, Err: diskErr})
			// Team claims cannot be separated from earlier totals.
			priorWalkErr = errors.New("workersample: an earlier disk walk was incomplete")
		} else {
			team.Slice.DiskBytes = &bytes
		}
		sample.Teams = append(sample.Teams, team)
	}
	for i, key := range keys {
		team := &sample.Teams[i]
		for _, session := range groups[key] {
			if err = ctx.Err(); err != nil {
				return Sample{}, nil, err
			}
			use, readErr := session.ReadUsage(ctx)
			if readErr != nil {
				gaps = append(gaps, Gap{Source: SourceVM, Team: key, VM: session.ID, Err: readErr})
			}
			if errors.Is(readErr, ErrStale) {
				continue
			}
			vm := VM{VMID: session.ID, State: string(session.State)}
			if readErr == nil {
				vm.Helpers = use.Helpers
				vm.Use.MemoryBytes, vm.Use.DiskBytes = use.MemoryBytes, use.DiskBytes
				if use.CPUUsec != nil {
					vm.Use.CPUMillicores = s.usecRate(seriesKey{vmSeries, key, session.ID, session.Generation, use.UnitInode}, *use.CPUUsec, s.now())
				}
			}
			team.VMs = append(team.VMs, vm)
		}
	}

	if err = ctx.Err(); err != nil {
		return Sample{}, nil, err
	}
	for key, sr := range s.series {
		if sr.round != s.round {
			delete(s.series, key)
		}
	}
	// Both the reserve and the team readings depend on this exact set.
	if !slices.Equal(keys, slices.Sorted(slices.Values(s.src.AssignedTeams()))) {
		return Sample{}, nil, errors.New("workersample: assignments changed during observation")
	}
	if err = ctx.Err(); err != nil {
		return Sample{}, nil, err
	}
	return sample, gaps, nil
}

// reserve fills in the reserve of sample from its own reading. The disk's
// held-back room is the machine's own and no team's, so it counts here.
func (s *Sampler) reserve(ctx context.Context, sample *Sample, teams []teamkey.Key, heldBack *uint64, files *disk.FileSet) []Gap {
	if s.src.Reserve == nil {
		return []Gap{{Source: SourceReserve}}
	}
	r, err := s.src.Reserve(ctx, teams, files)
	sample.Reserve.MemoryBytes = r.MemoryBytes
	if r.CPUUsec != nil {
		// A withdrawn team's entire counter enters the sum. Only compare
		// readings that excluded the same sorted list of team keys.
		key := seriesKey{kind: reserveSeries, id: fmt.Sprint(teams)}
		sample.Reserve.CPUMillicores = s.usecRate(key, *r.CPUUsec, cmp.Or(r.CPUReadAt, s.now()))
	}
	if r.DiskBytes != nil && heldBack != nil && *r.DiskBytes <= math.MaxUint64-*heldBack {
		disk := *r.DiskBytes + *heldBack
		sample.Reserve.DiskBytes = &disk
	}
	if r.CPUUsec == nil || r.MemoryBytes == nil || sample.Reserve.DiskBytes == nil {
		return []Gap{{Source: SourceReserve, Err: err}}
	}
	return nil
}

func (s *Sampler) machine(sample *Sample, m MachineReading, err error) []Gap {
	var gaps []Gap
	sample.Machine = Amount{CPUMillicores: m.CPUMillicores, MemoryBytes: m.MemoryBytes, DiskBytes: m.DiskBytes}
	sample.Free.MemoryBytes, sample.Free.DiskBytes = m.MemoryFreeBytes, m.DiskFreeBytes
	if m.CPUMillicores == nil || m.CPUTime == nil {
		gaps = append(gaps, Gap{Source: SourceMachineCPU, Err: err})
	} else {
		p := point{at: s.now(), value: m.CPUTime.Idle, total: m.CPUTime.Total}
		if base, ok := s.window(seriesKey{kind: machineSeries}, p); ok {
			sample.Free.CPUMillicores = mulDiv(p.value-base.value, *m.CPUMillicores, p.total-base.total)
		}
	}
	if m.MemoryBytes == nil || m.MemoryFreeBytes == nil {
		gaps = append(gaps, Gap{Source: SourceMachineMemory, Err: err})
	}
	if m.DiskBytes == nil || m.DiskFreeBytes == nil {
		gaps = append(gaps, Gap{Source: SourceMachineDisk, Err: err})
	}
	return gaps
}

// usecRate is the thousandths of a CPU that the counter of key, in
// microseconds of CPU time, has used over the last Window, or nil.
func (s *Sampler) usecRate(key seriesKey, usec uint64, at time.Time) *uint64 {
	p := point{at: at, value: usec}
	base, ok := s.window(key, p)
	if !ok {
		return nil
	}
	return mulDiv(p.value-base.value, 1000, uint64(p.at.Sub(base.at).Microseconds()))
}

// window interpolates cumulative counters at the start of the last
// minute when the sampling cadence drifts. A counter or clock going
// backwards starts a new window.
func (s *Sampler) window(key seriesKey, p point) (point, bool) {
	sr := s.series[key]
	if sr == nil {
		sr = &series{}
		s.series[key] = sr
	}
	sr.round = s.round
	if n := len(sr.points); n > 0 {
		if last := sr.points[n-1]; p.value < last.value || p.total < last.total || !p.at.After(last.at) {
			sr.points = sr.points[:0]
		}
	}
	sr.points = append(sr.points, p)
	base := -1
	for i, q := range sr.points {
		if p.at.Sub(q.at) < Window {
			break
		}
		base = i
	}
	if base < 0 {
		return point{}, false
	}
	sr.points = slices.Delete(sr.points, 0, base)
	left := sr.points[0]
	start := p.at.Add(-Window)
	if start.Equal(left.at) {
		return left, true
	}
	right := sr.points[1]
	// The fraction is strictly between zero and one, so both scaled
	// deltas fit even for counters near the uint64 limit.
	offset, span := uint64(start.Sub(left.at)), uint64(right.at.Sub(left.at))
	return point{
		at:    start,
		value: left.value + *mulDiv(right.value-left.value, offset, span),
		total: left.total + *mulDiv(right.total-left.total, offset, span),
	}, true
}

// mulDiv is a*b/c to the nearest whole, or nil when c is 0 or the result
// does not fit.
func mulDiv(a, b, c uint64) *uint64 {
	if c == 0 {
		return nil
	}
	hi, lo := bits.Mul64(a, b)
	lo, carry := bits.Add64(lo, c/2, 0)
	hi += carry
	if hi >= c {
		return nil
	}
	q, _ := bits.Div64(hi, lo, c)
	return &q
}

// checkSessions holds an inventory to what a sample may carry. A sample is
// for a machine that teams share, so the one team of a self-hosted server
// is refused with any other key that was not assigned.
func checkSessions(sessions []Session) error {
	type id struct {
		team teamkey.Key
		vm   string
	}
	seen := map[id]bool{}
	for _, session := range sessions {
		if !session.Team.Valid() || session.Team == teamkey.Local {
			return fmt.Errorf("workersample: session inventory: team key %q is not an assigned key", session.Team)
		}
		if err := workerv1.CheckID(session.ID); err != nil {
			return fmt.Errorf("workersample: session inventory: %w", err)
		}
		if session.Generation < 1 {
			return fmt.Errorf("workersample: session inventory: VM %s has no valid generation", session.ID)
		}
		switch session.State {
		case Awake, Paused, Stopped:
		default:
			return fmt.Errorf("workersample: session inventory: VM %s has state %q", session.ID, session.State)
		}
		if session.ReadUsage == nil {
			return fmt.Errorf("workersample: session inventory: VM %s has no usage reader", session.ID)
		}
		if seen[id{session.Team, session.ID}] {
			return fmt.Errorf("workersample: session inventory: VM %s is listed twice in team %s", session.ID, session.Team)
		}
		seen[id{session.Team, session.ID}] = true
	}
	return nil
}

// A verified assignment can precede the first VM, so every assigned team
// has a group. A retained VM can outlast its team's assignment, and is
// left out.
func byTeam(assigned []teamkey.Key, sessions []Session) (map[teamkey.Key][]Session, error) {
	groups := make(map[teamkey.Key][]Session, len(assigned))
	for _, key := range assigned {
		if !key.Valid() || key == teamkey.Local {
			return nil, fmt.Errorf("workersample: invalid assigned team %q", key)
		}
		if _, ok := groups[key]; ok {
			return nil, fmt.Errorf("workersample: duplicate assigned team %q", key)
		}
		groups[key] = nil
	}
	for _, session := range sessions {
		if _, ok := groups[session.Team]; ok {
			groups[session.Team] = append(groups[session.Team], session)
		}
	}
	for _, group := range groups {
		slices.SortFunc(group, func(a, b Session) int { return cmp.Compare(a.ID, b.ID) })
	}
	return groups, nil
}
