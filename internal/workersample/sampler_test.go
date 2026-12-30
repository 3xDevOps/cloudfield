package workersample

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

const (
	testWorker             = "waaaaaaaaaaaa"
	teamA      teamkey.Key = "taaaaaaaaaaaa"
	teamB      teamkey.Key = "tbbbbbbbbbbbb"
)

func u64(v uint64) *uint64 { return &v }

// fakeVM is one session VM of a synthetic inventory. usecPerStep is the
// CPU time it uses in each Interval.
type fakeVM struct {
	team        teamkey.Key
	id          string
	generation  int64
	state       State
	usage       Usage
	usecPerStep uint64
	err         error
	noReader    bool
}

// fakeWorker is a synthetic machine: a clock, an inventory and every
// source, with a count of the reads each has had.
type fakeWorker struct {
	now          time.Time
	vms          []*fakeVM
	assigned     []teamkey.Key
	inventoryErr error
	slices       map[teamkey.Key]*SliceReading
	sliceUsec    map[teamkey.Key]uint64
	disks        map[teamkey.Key]uint64
	diskErr      error
	machine      MachineReading
	machineErr   error
	reads        int
}

func (w *fakeWorker) Sessions(context.Context) ([]Session, error) {
	w.reads++
	if w.inventoryErr != nil {
		return nil, w.inventoryErr
	}
	var sessions []Session
	for _, vm := range w.vms {
		session := Session{Team: vm.team, ID: vm.id, Generation: vm.generation, State: vm.state}
		if !vm.noReader {
			session.ReadUsage = func(context.Context) (Usage, error) {
				w.reads++
				return vm.usage, vm.err
			}
		}
		sessions = append(sessions, session)
	}
	return sessions, nil
}

func (w *fakeWorker) sampler(t *testing.T) *Sampler {
	t.Helper()
	s, err := New(testWorker, Sources{
		Inventory:     w,
		AssignedTeams: func() []teamkey.Key { w.reads++; return w.assigned },
		Slice: func(key teamkey.Key) (SliceReading, error) {
			w.reads++
			slice := w.slices[key]
			if slice == nil {
				return SliceReading{}, errors.New("read /sys/fs/cgroup/secret-path: no such file")
			}
			return *slice, nil
		},
		Disk: func(_ context.Context, key teamkey.Key, _ *disk.FileSet) (uint64, error) {
			w.reads++
			return w.disks[key], w.diskErr
		},
		Machine: func() (MachineReading, error) {
			w.reads++
			return w.machine, w.machineErr
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return w.now }
	return s
}

// step moves the clock by d and every counter by one Interval's use.
func (w *fakeWorker) step(d time.Duration) {
	w.now = w.now.Add(d)
	for _, vm := range w.vms {
		if vm.usage.CPUUsec != nil {
			vm.usage.CPUUsec = u64(*vm.usage.CPUUsec + vm.usecPerStep)
		}
	}
	for key, slice := range w.slices {
		slice.CPUUsec += w.sliceUsec[key]
	}
	if w.machine.CPUTime != nil {
		w.machine.CPUTime = &CPUTime{Idle: w.machine.CPUTime.Idle + 875, Total: w.machine.CPUTime.Total + 2000}
	}
}

// twoTeams is a machine of 4 CPUs with two teams. Team A's slice uses 1.6
// CPUs: 1.5 in one awake VM, none in a paused one, the rest its own. Team
// B's uses 0.25 and holds one stopped VM. 875 of each 2000 ticks are idle.
func twoTeams() *fakeWorker {
	return &fakeWorker{
		assigned: []teamkey.Key{teamB, teamA},
		now:      time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		vms: []*fakeVM{
			{team: teamB, id: "b1", generation: 1, state: Stopped, usage: Usage{DiskBytes: u64(2 << 30)}},
			{team: teamA, id: "a2", generation: 1, state: Paused, usage: Usage{CPUUsec: u64(900), MemoryBytes: u64(1 << 30), DiskBytes: u64(1 << 30)}},
			{team: teamA, id: "a1", generation: 1, state: Awake, usecPerStep: 7_500_000, usage: Usage{CPUUsec: u64(40), MemoryBytes: u64(2 << 30), DiskBytes: u64(4 << 30), Helpers: u64(2)}},
		},
		slices: map[teamkey.Key]*SliceReading{
			teamA: {CPUUsec: 5000, MemoryBytes: 3 << 30},
			teamB: {CPUUsec: 70, MemoryBytes: 1 << 29},
		},
		sliceUsec: map[teamkey.Key]uint64{teamA: 8_000_000, teamB: 1_250_000},
		disks:     map[teamkey.Key]uint64{teamA: 7 << 30, teamB: 2 << 30},
		machine: MachineReading{
			CPUMillicores: u64(4000), CPUTime: &CPUTime{Idle: 100, Total: 300},
			MemoryBytes: u64(16 << 30), MemoryFreeBytes: u64(8 << 30),
			DiskBytes: u64(100 << 30), DiskFreeBytes: u64(50 << 30),
		},
	}
}

func observe(t *testing.T, s *Sampler) (Sample, []Gap) {
	t.Helper()
	sample, gaps, err := s.ObserveWithGaps(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return sample, gaps
}

func encode(t *testing.T, sample Sample) string {
	t.Helper()
	b, err := json.Marshal(sample)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// watch observes every Interval for d and returns the last sample.
func watch(t *testing.T, w *fakeWorker, s *Sampler, d time.Duration) Sample {
	t.Helper()
	var sample Sample
	for range int(d / Interval) {
		w.step(Interval)
		sample, _ = observe(t, s)
	}
	return sample
}

// cpuCount is how many CPU amounts a sample holds.
func cpuCount(t *testing.T, sample Sample) int {
	t.Helper()
	return strings.Count(encode(t, sample), `"cpu_millicores"`)
}

func TestObserveEncodesTwoTeams(t *testing.T) {
	w := twoTeams()
	s := w.sampler(t)

	first, _ := observe(t, s)
	const noCPU = `{"version":1,"worker_id":"waaaaaaaaaaaa","sampled_at":"2026-01-01T00:00:00Z","cpu_window_ms":60000,` +
		`"machine":{"cpu_millicores":4000,"memory_bytes":17179869184,"disk_bytes":107374182400},"reserve":{},` +
		`"free":{"memory_bytes":8589934592,"disk_bytes":53687091200},"teams":[` +
		`{"team_id":"taaaaaaaaaaaa","slice":{"memory_bytes":3221225472,"disk_bytes":7516192768},"vms":[` +
		`{"vm_id":"a1","state":"awake","helpers":2,"use":{"memory_bytes":2147483648,"disk_bytes":4294967296}},` +
		`{"vm_id":"a2","state":"paused","use":{"memory_bytes":1073741824,"disk_bytes":1073741824}}]},` +
		`{"team_id":"tbbbbbbbbbbbb","slice":{"memory_bytes":536870912,"disk_bytes":2147483648},"vms":[` +
		`{"vm_id":"b1","state":"stopped","use":{"disk_bytes":2147483648}}]}]}`
	if got := encode(t, first); got != noCPU {
		t.Errorf("first sample:\n got %s\nwant %s", got, noCPU)
	}

	if short := watch(t, w, s, Window-Interval); cpuCount(t, short) != 1 {
		t.Errorf("a sample %s after the first holds a CPU amount beside the machine's: %s", Window-Interval, encode(t, short))
	}

	w.step(Interval)
	full, gaps := observe(t, s)
	const withCPU = `{"version":1,"worker_id":"waaaaaaaaaaaa","sampled_at":"2026-01-01T00:01:00Z","cpu_window_ms":60000,` +
		`"machine":{"cpu_millicores":4000,"memory_bytes":17179869184,"disk_bytes":107374182400},"reserve":{},` +
		`"free":{"cpu_millicores":1750,"memory_bytes":8589934592,"disk_bytes":53687091200},"teams":[` +
		`{"team_id":"taaaaaaaaaaaa","slice":{"cpu_millicores":1600,"memory_bytes":3221225472,"disk_bytes":7516192768},"vms":[` +
		`{"vm_id":"a1","state":"awake","helpers":2,"use":{"cpu_millicores":1500,"memory_bytes":2147483648,"disk_bytes":4294967296}},` +
		`{"vm_id":"a2","state":"paused","use":{"cpu_millicores":0,"memory_bytes":1073741824,"disk_bytes":1073741824}}]},` +
		`{"team_id":"tbbbbbbbbbbbb","slice":{"cpu_millicores":250,"memory_bytes":536870912,"disk_bytes":2147483648},"vms":[` +
		`{"vm_id":"b1","state":"stopped","use":{"disk_bytes":2147483648}}]}]}`
	if got := encode(t, full); got != withCPU {
		t.Errorf("sample after a window:\n got %s\nwant %s", got, withCPU)
	}
	if len(gaps) != 1 || gaps[0] != (Gap{Source: SourceReserve}) {
		t.Errorf("gaps = %+v, want only the reserve", gaps)
	}
}

func TestObserveCarriesOnlyAssignedTeams(t *testing.T) {
	w := twoTeams()
	w.assigned = []teamkey.Key{teamA}
	w.vms = w.vms[:1] // Team B's stopped VM outlasts its assignment.
	s := w.sampler(t)
	first, _ := observe(t, s)
	if len(first.Teams) != 1 || first.Teams[0].TeamID != teamA.String() || first.Teams[0].VMs == nil || len(first.Teams[0].VMs) != 0 {
		t.Fatalf("sample = %s, want team A alone with an empty list of VMs", encode(t, first))
	}
	// The inventory, two assignment snapshots, the machine and team A's slice and disk.
	if w.reads != 6 {
		t.Errorf("%d reads, want 6: nothing of team B is read", w.reads)
	}
	slice := watch(t, w, s, Window).Teams[0].Slice
	if slice.CPUMillicores == nil || *slice.CPUMillicores != 1600 || slice.MemoryBytes == nil || *slice.MemoryBytes != 3<<30 || slice.DiskBytes == nil || *slice.DiskBytes != 7<<30 {
		t.Errorf("wrong slice without VMs: %+v", slice)
	}
	w.assigned = nil
	if got := encode(t, watch(t, w, s, Interval)); !strings.HasSuffix(got, `"teams":[]}`) {
		t.Errorf("sample with no assignment = %s, want an empty teams list", got)
	}
}

func TestObserveDropsWithdrawalDuringReserve(t *testing.T) {
	for _, name := range []string{"empty", "retained"} {
		t.Run(name, func(t *testing.T) {
			w := twoTeams()
			if name == "empty" {
				w.vms = w.vms[1:]
			}
			s := w.sampler(t)
			s.src.Reserve = func(context.Context, []teamkey.Key, *disk.FileSet) (ReserveReading, error) {
				w.assigned = []teamkey.Key{teamA}
				return ReserveReading{}, nil
			}
			if sample, err := s.Observe(t.Context()); err == nil || sample.Teams != nil {
				t.Fatalf("returned a sample across withdrawal: %s, %v", encode(t, sample), err)
			}
			if next, _ := observe(t, s); len(next.Teams) != 1 || next.Teams[0].TeamID != teamA.String() {
				t.Fatalf("after withdrawal = %s", encode(t, next))
			}
		})
	}
}

func TestObserveSharesDiskBudget(t *testing.T) {
	for _, slow := range []string{"reserve", "team"} {
		t.Run(slow, func(t *testing.T) {
			w := twoTeams()
			w.machine.DiskHeldBackBytes = u64(0)
			s := w.sampler(t)
			stall := false
			s.src.Reserve = func(ctx context.Context, _ []teamkey.Key, _ *disk.FileSet) (ReserveReading, error) {
				r := ReserveReading{CPUUsec: u64(10), MemoryBytes: u64(12)}
				if stall && slow == "reserve" {
					<-ctx.Done()
					return r, ctx.Err()
				}
				r.DiskBytes = u64(42)
				return r, nil
			}
			s.src.Disk = func(ctx context.Context, key teamkey.Key, _ *disk.FileSet) (uint64, error) {
				if stall && slow == "team" && key == teamA {
					<-ctx.Done()
				}
				return w.disks[key], ctx.Err()
			}
			observe(t, s)
			watch(t, w, s, Window-Interval)
			w.step(Interval)
			stall = true
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			sample, gaps, err := s.ObserveWithGaps(ctx)
			if err != nil || ctx.Err() != nil || len(sample.Teams) != 2 {
				t.Fatalf("slow %s lost the challenge: %v, %v", slow, err, ctx.Err())
			}
			if sample.Reserve.MemoryBytes == nil || sample.Reserve.CPUMillicores == nil || sample.Free.CPUMillicores == nil ||
				(sample.Reserve.DiskBytes == nil) != (slow == "reserve") || sample.Teams[0].VMs[0].Helpers == nil ||
				sample.Teams[0].Slice.DiskBytes != nil || sample.Teams[1].Slice.DiskBytes != nil ||
				sample.Teams[1].Slice.CPUMillicores == nil || len(gaps) < 2 {
				t.Fatalf("after slow %s = %s, gaps %+v", slow, encode(t, sample), gaps)
			}
		})
	}
}

func TestCPUStartsOverForATeamAssignedAgain(t *testing.T) {
	w := twoTeams()
	s := w.sampler(t)
	observe(t, s)
	if got := cpuCount(t, watch(t, w, s, Window)); got != 6 {
		t.Fatalf("%d CPU amounts after a window, want 6", got)
	}
	w.assigned = []teamkey.Key{teamA}
	if sample := watch(t, w, s, Interval); len(sample.Teams) != 1 || cpuCount(t, sample) != 5 {
		t.Fatalf("sample without team B's assignment = %s, want team A alone", encode(t, sample))
	}
	w.assigned = []teamkey.Key{teamA, teamB}
	if sample := watch(t, w, s, Interval); len(sample.Teams) != 2 || cpuCount(t, sample) != 5 {
		t.Errorf("sample with team B assigned again = %s, want its slice with no CPU amount", encode(t, sample))
	}
	if got := cpuCount(t, watch(t, w, s, Window-Interval)); got != 5 {
		t.Errorf("%d CPU amounts %s after, want 5", got, Window-Interval)
	}
	if got := cpuCount(t, watch(t, w, s, Interval)); got != 6 {
		t.Errorf("%d CPU amounts a window after, want 6", got)
	}
}

func TestObserveWithNoTeamsEncodesAnEmptyList(t *testing.T) {
	w := twoTeams()
	w.assigned = nil
	w.vms = nil
	sample, _ := observe(t, w.sampler(t))
	if got := encode(t, sample); !strings.HasSuffix(got, `"teams":[]}`) {
		t.Errorf("sample = %s, want an empty teams list", got)
	}
}

func TestSamplerReadsOnlyInsideObserve(t *testing.T) {
	w := twoTeams()
	s := w.sampler(t)
	w.step(time.Hour)
	if w.reads != 0 {
		t.Fatalf("%d reads before the first Observe", w.reads)
	}
	// The inventory, two assignment snapshots, the machine, a slice and a disk for each of two
	// teams, and three VMs.
	const perObserve = 1 + 2 + 1 + 2*2 + 3
	observe(t, s)
	if w.reads != perObserve {
		t.Errorf("%d reads in one Observe, want %d", w.reads, perObserve)
	}
	s.Reset()
	if len(s.series) != 0 {
		t.Errorf("%d counters kept after Reset", len(s.series))
	}
	w.step(time.Hour)
	if w.reads != perObserve {
		t.Errorf("%d reads after an hour with no Observe, want %d", w.reads, perObserve)
	}
}

func TestCPUStartsOver(t *testing.T) {
	for name, tc := range map[string]struct {
		disturb func(w *fakeWorker, s *Sampler)
		// lost is how many CPU amounts are absent just after, of the
		// six a full sample holds.
		lost int
	}{
		"nobody watched for longer than two intervals": {
			disturb: func(w *fakeWorker, _ *Sampler) { w.step(maxGap + time.Second - Interval) },
			lost:    5,
		},
		"the clock went back": {
			disturb: func(w *fakeWorker, _ *Sampler) { w.now = w.now.Add(-time.Minute) },
			lost:    5,
		},
		"the watch ended": {
			disturb: func(_ *fakeWorker, s *Sampler) { s.Reset() },
			lost:    5,
		},
		"a VM's counter went back": {
			disturb: func(w *fakeWorker, _ *Sampler) { w.vms[2].usage.CPUUsec = u64(1) },
			lost:    1,
		},
		"a VM was replaced under its id": {
			disturb: func(w *fakeWorker, _ *Sampler) { w.vms[2].generation++ },
			lost:    1,
		},
		"a VM restarted with a higher CPU counter": {
			disturb: func(w *fakeWorker, _ *Sampler) { w.vms[2].usage.UnitInode++ },
			lost:    1,
		},
		"a slice's counter went back": {
			disturb: func(w *fakeWorker, _ *Sampler) { w.slices[teamA].CPUUsec = 0 },
			lost:    1,
		},
		"the machine's idle time went back": {
			disturb: func(w *fakeWorker, _ *Sampler) { w.machine.CPUTime.Idle = 0 },
			lost:    1,
		},
		"the machine's time in all went back": {
			disturb: func(w *fakeWorker, _ *Sampler) { w.machine.CPUTime.Total = w.machine.CPUTime.Idle },
			lost:    1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := twoTeams()
			s := w.sampler(t)
			observe(t, s)
			if got := cpuCount(t, watch(t, w, s, Window)); got != 6 {
				t.Fatalf("%d CPU amounts after a window, want 6", got)
			}
			tc.disturb(w, s)
			w.step(Interval)
			after, _ := observe(t, s)
			if got := cpuCount(t, after); got != 6-tc.lost {
				t.Errorf("%d CPU amounts just after, want %d: %s", got, 6-tc.lost, encode(t, after))
			}
			if got := cpuCount(t, watch(t, w, s, Window-Interval)); got != 6-tc.lost {
				t.Errorf("%d CPU amounts %s after, want %d", got, Window-Interval, 6-tc.lost)
			}
			if got := cpuCount(t, watch(t, w, s, Interval)); got != 6 {
				t.Errorf("%d CPU amounts a window after, want 6", got)
			}
		})
	}
}

func TestCPUWindowHoldsThroughOneMissedInterval(t *testing.T) {
	w := twoTeams()
	s := w.sampler(t)
	observe(t, s)
	watch(t, w, s, Window)
	w.step(Interval)
	w.step(Interval)
	sample, _ := observe(t, s)
	if got := *sample.Teams[0].VMs[0].Use.CPUMillicores; got != 1500 {
		t.Errorf("CPU of a1 over a window with one interval missed = %d, want 1500", got)
	}
}

func TestStaleVMLeavesTheSampleAndItsCPUStartsOver(t *testing.T) {
	w := twoTeams()
	s := w.sampler(t)
	observe(t, s)
	watch(t, w, s, Window)

	w.vms[0].err, w.vms[2].err = ErrStale, ErrStale
	w.step(Interval)
	sample, gaps := observe(t, s)
	got := encode(t, sample)
	if strings.Contains(got, `"a1"`) || !strings.Contains(got, `"a2"`) {
		t.Errorf("sample with a1 stale = %s, want a2 without a1", got)
	}
	if !strings.Contains(got, `"team_id":"tbbbbbbbbbbbb","slice":{"cpu_millicores":250,"memory_bytes":536870912,"disk_bytes":2147483648},"vms":[]}`) {
		t.Errorf("sample with team B's one VM stale = %s, want its slice with an empty list", got)
	}
	want := Gap{Source: SourceVM, Team: teamA, VM: "a1", Err: ErrStale}
	if !slices.Contains(gaps, want) {
		t.Errorf("gaps = %+v, want %+v among them", gaps, want)
	}

	w.vms[2].err = nil
	w.step(Interval)
	sample, _ = observe(t, s)
	if vm := sample.Teams[0].VMs[0]; vm.VMID != "a1" || vm.Use.CPUMillicores != nil {
		t.Errorf("a1 back after a stale read = %+v, want it with no CPU amount", vm)
	}
}

func TestUnreadSourcesAreAbsentAndNamed(t *testing.T) {
	w := twoTeams()
	s := w.sampler(t)
	observe(t, s)
	watch(t, w, s, Window)

	vmErr := errors.New("open /var/lib/secret-path/cpu.stat: permission denied")
	w.vms[2].err = vmErr
	w.vms[2].usage.CPUUsec = nil
	delete(w.slices, teamB)
	w.diskErr = errors.New("walk /var/lib/secret-path: too deep")
	w.machineErr = errors.New("read /proc/secret-path: input/output error")
	w.machine = MachineReading{MemoryBytes: u64(16 << 30)}
	w.step(Interval)
	sample, gaps := observe(t, s)

	const want = `{"version":1,"worker_id":"waaaaaaaaaaaa","sampled_at":"2026-01-01T00:01:05Z","cpu_window_ms":60000,` +
		`"machine":{"memory_bytes":17179869184},"reserve":{},"free":{},"teams":[` +
		`{"team_id":"taaaaaaaaaaaa","slice":{"cpu_millicores":1600,"memory_bytes":3221225472},"vms":[` +
		`{"vm_id":"a1","state":"awake","helpers":2,"use":{"memory_bytes":2147483648,"disk_bytes":4294967296}},` +
		`{"vm_id":"a2","state":"paused","use":{"cpu_millicores":0,"memory_bytes":1073741824,"disk_bytes":1073741824}}]},` +
		`{"team_id":"tbbbbbbbbbbbb","slice":{},"vms":[{"vm_id":"b1","state":"stopped","use":{"disk_bytes":2147483648}}]}]}`
	if got := encode(t, sample); got != want {
		t.Errorf("sample:\n got %s\nwant %s", got, want)
	}

	var named []string
	for _, gap := range gaps {
		named = append(named, strings.TrimSpace(string(gap.Source)+" "+gap.Team.String()+" "+gap.VM))
		if gap.Source != SourceReserve && gap.Err == nil {
			t.Errorf("gap %+v has no error", gap)
		}
	}
	wantNamed := []string{
		"reserve", "machine cpu", "machine memory", "machine disk",
		"team disk taaaaaaaaaaaa", "team slice tbbbbbbbbbbbb",
		"team disk tbbbbbbbbbbbb", "session vm taaaaaaaaaaaa a1",
	}
	if !slices.Equal(named, wantNamed) {
		t.Errorf("gaps = %q, want %q", named, wantNamed)
	}
}

func TestObserveRefusesAnInventoryItMayNotCarry(t *testing.T) {
	for name, change := range map[string]func(w *fakeWorker){
		"a repeated assignment":           func(w *fakeWorker) { w.assigned = []teamkey.Key{teamB, teamB} },
		"an invalid assignment":           func(w *fakeWorker) { w.assigned = []teamkey.Key{"tfoo"} },
		"a local assignment":              func(w *fakeWorker) { w.assigned = []teamkey.Key{teamkey.Local} },
		"the inventory failed":            func(w *fakeWorker) { w.inventoryErr = errors.New("inventory is not complete") },
		"the self-hosted team":            func(w *fakeWorker) { w.vms[0].team = teamkey.Local },
		"a team key that was not made":    func(w *fakeWorker) { w.vms[0].team = "tAAAAAAAAAAAA" },
		"a VM id with a path in it":       func(w *fakeWorker) { w.vms[0].id = "../a1" },
		"a VM id longer than 32":          func(w *fakeWorker) { w.vms[0].id = strings.Repeat("a", 33) },
		"a missing generation":            func(w *fakeWorker) { w.vms[0].generation = 0 },
		"a state outside the three":       func(w *fakeWorker) { w.vms[0].state = "working" },
		"one id twice in a team":          func(w *fakeWorker) { w.vms[1].id = "a1" },
		"a session with no usage reading": func(w *fakeWorker) { w.vms[0].noReader = true },
	} {
		t.Run(name, func(t *testing.T) {
			w := twoTeams()
			change(w)
			s := w.sampler(t)
			sample, gaps, err := s.ObserveWithGaps(context.Background())
			if err == nil {
				t.Fatalf("Observe returned %s", encode(t, sample))
			}
			if sample.WorkerID != "" || sample.Teams != nil || gaps != nil {
				t.Errorf("Observe failed with a sample %+v and gaps %+v", sample, gaps)
			}
		})
	}
}

func TestOneIDInTwoTeamsIsTwoVMs(t *testing.T) {
	w := twoTeams()
	w.vms[0].id = "a1"
	sample, _ := observe(t, w.sampler(t))
	if len(sample.Teams) != 2 || sample.Teams[0].VMs[0].VMID != "a1" || sample.Teams[1].VMs[0].VMID != "a1" {
		t.Errorf("sample = %s, want a1 in both teams", encode(t, sample))
	}
}

func TestObserveStopsWhenItsContextEnds(t *testing.T) {
	w := twoTeams()
	s := w.sampler(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := s.ObserveWithGaps(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Observe = %v, want the context's end", err)
	}
	if w.reads != 0 {
		t.Errorf("read %d sources after cancellation", w.reads)
	}
	w.vms = nil
	if _, _, err := s.ObserveWithGaps(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("empty inventory returned %v after cancellation", err)
	}
}

func TestObserveStopsBetweenSources(t *testing.T) {
	w := twoTeams()
	s := w.sampler(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s.src.Machine = func() (MachineReading, error) { cancel(); return w.machine, nil }
	if _, _, err := s.ObserveWithGaps(ctx); !errors.Is(err, context.Canceled) || w.reads != 2 {
		t.Fatalf("after machine read: err = %v, reads = %d, want canceled after inventory and assignments", err, w.reads)
	}
}

func TestFailedInventoryRestartsCPUWindow(t *testing.T) {
	w := twoTeams()
	s := w.sampler(t)
	observe(t, s)
	watch(t, w, s, Window)
	w.step(Interval)
	w.inventoryErr = errors.New("inventory unavailable")
	if _, _, err := s.ObserveWithGaps(t.Context()); err == nil {
		t.Fatal("accepted missing inventory")
	}
	w.inventoryErr = nil
	if got := cpuCount(t, watch(t, w, s, Interval)); got != 1 {
		t.Errorf("got %d CPU amounts after failed inventory, want only machine capacity", got)
	}
}

func TestCPUWindowStartsBetweenReadings(t *testing.T) {
	w := twoTeams()
	s := w.sampler(t)
	observe(t, s)
	watch(t, w, s, Interval)
	w.vms[2].usecPerStep = 0
	watch(t, w, s, Window-Interval)
	w.step(Interval / 2)
	sample, _ := observe(t, s)
	// Only the second half of the initial 7.5 CPU seconds falls inside the last minute.
	if got := sample.Teams[0].VMs[0].Use.CPUMillicores; got == nil || *got != 63 {
		t.Errorf("want 63 millicores, got %s", encode(t, sample))
	}
}

func TestNewRefusesAWorkerIDItMayNotCarry(t *testing.T) {
	w := twoTeams()
	src := w.sampler(t).src
	for _, id := range []string{"w", "worker-test-1", strings.Repeat("a", 63)} {
		if _, err := New(id, src); err != nil {
			t.Errorf("New(%q): %v", id, err)
		}
	}
	for _, id := range []string{"", "-worker", "Worker", "worker\n", "worker/name", strings.Repeat("a", 64)} {
		if _, err := New(id, src); err == nil {
			t.Errorf("New(%q) succeeded", id)
		}
	}
	if _, err := New(testWorker, Sources{Inventory: w}); err == nil {
		t.Error("New with three sources missing succeeded")
	}
}

func TestMulDiv(t *testing.T) {
	for _, tc := range []struct {
		a, b, c uint64
		want    *uint64
	}{
		{7_500_000, 1000, 5_000_000, u64(1500)},
		{1, 1000, 2000, u64(1)},
		{1, 1000, 2001, u64(0)},
		{0, 1000, 60_000_000, u64(0)},
		{1 << 63, 1000, 1000, u64(1 << 63)},
		{1 << 63, 1000, 1, nil},
		{5, 1000, 0, nil},
	} {
		got := mulDiv(tc.a, tc.b, tc.c)
		if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
			t.Errorf("mulDiv(%d, %d, %d) = %v, want %v", tc.a, tc.b, tc.c, got, tc.want)
		}
	}
}
