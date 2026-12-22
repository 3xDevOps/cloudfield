package workersample

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/sysstats"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/teamslice"
	workerv1 "github.com/3xDevOps/cloudfield/wire/worker/v1"
)

const (
	proofTeamA teamkey.Key = "tproofsynthaa"
	proofTeamB teamkey.Key = "tproofsynthbb"
	// proofLimit is how far, in percent of the machine, its reserve, free
	// amount and team slices together may be from the machine.
	proofLimit = 5.0
	proofLoad  = "WORKERSAMPLE_PROOF_LOAD"
)

// proofVM is one synthetic session VM: load processes in a cgroup of its
// own inside its team's slice, the first its session and the rest its
// helpers, and one file as its disk. A stopped one has only the disk.
type proofVM struct {
	team       teamkey.Key
	id         string
	state      State
	processes  int
	memory     int
	permille   int
	disk       int
	generation int64
	cgroup     string
	folder     string
}

// proofInventory is the machine-wide list of the synthetic VMs. A read
// names the generation it was listed at and is refused once the VM has
// another.
type proofInventory struct{ vms []*proofVM }

func (v proofInventory) Sessions(context.Context) ([]Session, error) {
	var sessions []Session
	for _, vm := range v.vms {
		listed := vm.generation
		sessions = append(sessions, Session{
			Team: vm.team, ID: vm.id, Generation: listed, State: vm.state,
			ReadUsage: func(context.Context) (Usage, error) {
				if vm.generation != listed {
					return Usage{}, ErrStale
				}
				return vm.usage()
			},
		})
	}
	return sessions, nil
}

func (vm *proofVM) usage() (Usage, error) {
	var use Usage
	info, err := os.Stat(filepath.Join(vm.folder, "disk"))
	if err != nil {
		return use, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return use, errors.New("the disk has no block count")
	}
	disk := min(uint64(info.Size()), uint64(st.Blocks)*512)
	use.DiskBytes = &disk
	if vm.state == Stopped {
		return use, nil
	}
	cpu, err := sysstats.CgroupCPU(vm.cgroup)
	if err != nil {
		return use, err
	}
	use.CPUUsec = &cpu.UsageUsec
	memory, err := sysstats.CgroupWorkingSet(vm.cgroup)
	if err != nil {
		return use, err
	}
	use.MemoryBytes = &memory
	procs, err := os.ReadFile(filepath.Join(vm.cgroup, "cgroup.procs"))
	if err != nil {
		return use, err
	}
	if n := uint64(len(strings.Fields(string(procs)))); n > 0 {
		helpers := n - 1
		use.Helpers = &helpers
	}
	return use, nil
}

// TestProofLoad is one load process of TestSyntheticProof: it holds the
// memory and uses the share of one CPU that its environment names, until
// its standard input ends.
func TestProofLoad(t *testing.T) {
	spec := os.Getenv(proofLoad)
	if spec == "" {
		t.Skip("runs only as a child of TestSyntheticProof")
	}
	var size, permille int
	if _, err := fmt.Sscanf(spec, "%d:%d", &size, &permille); err != nil {
		t.Fatal(err)
	}
	held, err := unix.Mmap(-1, 0, size, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_ANON|unix.MAP_PRIVATE)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(held); i += 4096 {
		held[i] = 1
	}
	fmt.Println("ready")
	ended := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		close(ended)
	}()
	const period = 100 * time.Millisecond
	busy := period * time.Duration(permille) / 1000
	spins := 0
	for {
		select {
		case <-ended:
			t.Logf("held %d bytes through %d spins", len(held), spins)
			return
		default:
		}
		for start := time.Now(); time.Since(start) < busy; {
			spins++
		}
		time.Sleep(period - busy)
	}
}

// proofIDs is the comma-separated ids in the environment variable name,
// as many as defaults, or defaults where it is not set.
func proofIDs(t *testing.T, name string, defaults ...string) []string {
	t.Helper()
	value := os.Getenv(name)
	if value == "" {
		return defaults
	}
	ids := strings.Split(value, ",")
	if len(ids) != len(defaults) {
		t.Fatalf("%s names %d ids, want %d", name, len(ids), len(defaults))
	}
	return ids
}

// proofCgroups makes cgroups and takes them away again, deepest first.
type proofCgroups struct {
	t       *testing.T
	made    []string
	enabled []string
}

// folder makes the cgroup at dir where there is none.
func (c *proofCgroups) folder(dir string) {
	c.t.Helper()
	err := os.Mkdir(dir, 0o755)
	if err == nil {
		c.made = append(c.made, dir)
	} else if !errors.Is(err, fs.ErrExist) {
		c.t.Fatal(err)
	}
}

// memory has the cgroups inside dir account for their memory.
func (c *proofCgroups) memory(dir string) {
	c.t.Helper()
	control := filepath.Join(dir, "cgroup.subtree_control")
	now, err := os.ReadFile(control)
	if err != nil {
		c.t.Fatal(err)
	}
	if slices.Contains(strings.Fields(string(now)), "memory") {
		return
	}
	if err = os.WriteFile(control, []byte("+memory"), 0o644); err != nil {
		c.t.Fatalf("have the cgroups in %s account for memory: %v", dir, err)
	}
	c.enabled = append(c.enabled, control)
}

func (c *proofCgroups) remove() {
	for _, dir := range slices.Backward(c.made) {
		var err error
		// A cgroup is busy until the kernel has let go of its last process.
		for range 50 {
			if err = os.Remove(dir); err == nil || errors.Is(err, fs.ErrNotExist) {
				err = nil
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if err != nil {
			c.t.Errorf("a cgroup of this test is left behind: %v", err)
		}
	}
	for _, control := range slices.Backward(c.enabled) {
		if _, err := os.Stat(control); err == nil {
			if err = os.WriteFile(control, []byte("-memory"), 0o644); err != nil {
				c.t.Errorf("memory accounting is left on: %v", err)
			}
		}
	}
}

// startLoad runs one load process inside the cgroup at dir and returns once
// it holds its memory.
func startLoad(t *testing.T, dir string, memory, permille int) {
	t.Helper()
	cgroup, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cgroup.Close() }()
	cmd := exec.Command(os.Args[0], "-test.run=^TestProofLoad$", "-test.timeout=0")
	cmd.Env = append(os.Environ(), fmt.Sprintf("%s=%d:%d", proofLoad, memory, permille))
	cmd.SysProcAttr = &syscall.SysProcAttr{UseCgroupFD: true, CgroupFD: int(cgroup.Fd())}
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatalf("start a process in the cgroup %s: %v", dir, err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	ready := make(chan bool, 1)
	go func() {
		lines := bufio.NewScanner(stdout)
		said := false
		for lines.Scan() {
			if !said && lines.Text() == "ready" {
				said = true
				ready <- true
			}
		}
		if !said {
			ready <- false
		}
	}()
	select {
	case ok := <-ready:
		if !ok {
			t.Fatal("a load process ended before it held its memory")
		}
	case <-time.After(time.Minute):
		t.Fatal("a load process did not hold its memory within a minute")
	}
}

// proofLine is one of CPU, memory and disk: the machine as this test read
// it apart from the sample, the sample's own parts, and how far their sum
// is from the machine. A part the sample does not have is named in Absent
// and has no figure.
type proofLine struct {
	Resource           string            `json:"resource"`
	Unit               string            `json:"unit"`
	MachineIndependent uint64            `json:"machine_independent"`
	MachineSample      *uint64           `json:"machine_sample,omitempty"`
	Reserve            *uint64           `json:"reserve,omitempty"`
	Free               *uint64           `json:"free,omitempty"`
	TeamSlices         map[string]uint64 `json:"team_slices"`
	Sum                *uint64           `json:"reserve_free_team_slices,omitempty"`
	DeltaPercent       *float64          `json:"delta_percent,omitempty"`
	Absent             []string          `json:"absent,omitempty"`
	Within             bool              `json:"within_limit"`
}

func proofLineOf(resource, unit string, independent uint64, sample Sample, of func(Amount) *uint64) proofLine {
	line := proofLine{
		Resource: resource, Unit: unit, MachineIndependent: independent,
		MachineSample: of(sample.Machine), Reserve: of(sample.Reserve), Free: of(sample.Free),
		TeamSlices: map[string]uint64{},
	}
	var sum uint64
	for name, part := range map[string]*uint64{"machine": line.MachineSample, "reserve": line.Reserve, "free": line.Free} {
		if part == nil {
			line.Absent = append(line.Absent, name)
		} else if name != "machine" {
			sum += *part
		}
	}
	// A slice holds its VMs, so no VM's use is added.
	for _, team := range sample.Teams {
		if part := of(team.Slice); part == nil {
			line.Absent = append(line.Absent, "slice "+team.TeamID)
		} else {
			line.TeamSlices[team.TeamID] = *part
			sum += *part
		}
	}
	slices.Sort(line.Absent)
	if len(line.Absent) == 0 && independent > 0 {
		delta := (float64(sum) - float64(independent)) * 100 / float64(independent)
		line.Sum, line.DeltaPercent = &sum, &delta
		line.Within = math.Abs(delta) <= proofLimit
	}
	return line
}

// proofResult is what the proof found: no name, no path and no text but
// the ids of the synthetic worker, teams and VMs.
type proofResult struct {
	SampledAt time.Time `json:"sampled_at"`
	// IndependentAt is when this test read the machine apart from the
	// sample, just after that sample.
	IndependentAt time.Time `json:"independent_at"`
	// Independent holds this test's own readings: the kernel's counts of
	// the disk, the memory of sysinfo, and the CPU the root cgroup used
	// over IndependentCPUWindowMS.
	Independent            map[string]uint64 `json:"independent"`
	IndependentCPUWindowMS int64             `json:"independent_cpu_window_ms"`
	// ReserveDisk holds the two parts of the sample's reserve of disk as
	// each was read: the blocks of every file outside the teams, and the
	// free room held back for privileged writes.
	ReserveDisk      map[string]uint64 `json:"reserve_disk"`
	Lines            []proofLine       `json:"lines"`
	Observations     int               `json:"observations"`
	LongestObserveMS int64             `json:"longest_observe_ms"`
	Gaps             []string          `json:"gaps"`
	Sample           Sample            `json:"sample"`
}

// onlineCPUs counts the CPUs in /sys/devices/system/cpu/online, a list
// such as "0-3,8".
func onlineCPUs() (uint64, error) {
	b, err := os.ReadFile("/sys/devices/system/cpu/online")
	if err != nil {
		return 0, err
	}
	var n uint64
	for part := range strings.SplitSeq(strings.TrimSpace(string(b)), ",") {
		first, last, ranged := strings.Cut(part, "-")
		if !ranged {
			last = first
		}
		lo, loErr := strconv.ParseUint(first, 10, 64)
		hi, hiErr := strconv.ParseUint(last, 10, 64)
		if loErr != nil || hiErr != nil || hi < lo {
			return 0, fmt.Errorf("parse the online CPUs %q", strings.TrimSpace(string(b)))
		}
		n += hi - lo + 1
	}
	return n, nil
}

// TestSyntheticProof runs only where WORKERSAMPLE_PROOF=1 and as root. It
// makes two teams of this test's own: real cgroups where the team slices
// of a worker are, real processes in them that hold memory and use CPU,
// and real files in the teams' folders. It signs nobody in and starts no
// VM. It then samples the machine through the sources a worker would use
// and holds each of CPU, memory and disk to proofLimit.
//
//	WORKERSAMPLE_PROOF_DIR     a folder on the file system to measure (default: the temporary folder)
//	WORKERSAMPLE_PROOF_CGROUP  the cgroup root (default /sys/fs/cgroup)
//	WORKERSAMPLE_PROOF_OUT     a file to write the result to as JSON
//	WORKERSAMPLE_PROOF_WORKER  the worker id of the sample
//	WORKERSAMPLE_PROOF_TEAMS   the keys of the two teams, as "k1,k2"
//	WORKERSAMPLE_PROOF_VMS     the ids of the first team's awake and stopped VM and the second team's VM, as "v1,v2,v3"
//	WORKERSAMPLE_PROOF_EMPTY_TEAM  the key of a third team, assigned and with no VM
//	WORKERSAMPLE_PROOF_GAPS=1  log the error of each gap, which may name paths
func TestSyntheticProof(t *testing.T) {
	if os.Getenv("WORKERSAMPLE_PROOF") != "1" {
		t.Skip("set WORKERSAMPLE_PROOF=1 and run as root to sample this machine with two synthetic teams")
	}
	if os.Geteuid() != 0 {
		t.Fatal("the proof makes cgroups and reads every folder of a file system: run it as root")
	}
	cgroupRoot := os.Getenv("WORKERSAMPLE_PROOF_CGROUP")
	if cgroupRoot == "" {
		cgroupRoot = "/sys/fs/cgroup"
	}
	parent := os.Getenv("WORKERSAMPLE_PROOF_DIR")
	if parent == "" {
		parent = os.TempDir()
	}
	worker := proofIDs(t, "WORKERSAMPLE_PROOF_WORKER", testWorker)[0]
	vmIDs := proofIDs(t, "WORKERSAMPLE_PROOF_VMS", "a1", "a2", "b1")
	var teams []teamkey.Key
	for _, id := range proofIDs(t, "WORKERSAMPLE_PROOF_TEAMS", proofTeamA.String(), proofTeamB.String()) {
		teams = append(teams, teamkey.Key(id))
	}
	if empty := os.Getenv("WORKERSAMPLE_PROOF_EMPTY_TEAM"); empty != "" {
		teams = append(teams, teamkey.Key(empty))
	}
	// A key and an id become names of cgroups and folders below.
	named := map[teamkey.Key]bool{}
	for _, key := range teams {
		if !key.Valid() || key == teamkey.Local || named[key] {
			t.Fatalf("team key %q is no assigned key or is named twice", key)
		}
		named[key] = true
	}
	for _, id := range vmIDs {
		if idErr := workerv1.CheckID(id); idErr != nil {
			t.Fatal(idErr)
		}
	}
	dataDir, err := os.MkdirTemp(parent, "workersample-proof-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if removeErr := os.RemoveAll(dataDir); removeErr != nil {
			t.Errorf("the proof's folder is left behind: %v", removeErr)
		}
	})

	vms := []*proofVM{
		{team: teams[0], id: vmIDs[0], state: Awake, processes: 1, memory: 192 << 20, permille: 400, disk: 96 << 20},
		{team: teams[0], id: vmIDs[1], state: Stopped, disk: 48 << 20},
		{team: teams[1], id: vmIDs[2], state: Awake, processes: 3, memory: 64 << 20, permille: 100, disk: 64 << 20},
	}

	controllers, err := os.ReadFile(filepath.Join(cgroupRoot, "cgroup.subtree_control"))
	if err != nil {
		t.Fatalf("%s is no cgroup v2 root: %v", cgroupRoot, err)
	}
	if !slices.Contains(strings.Fields(string(controllers)), "memory") {
		t.Fatalf("%s accounts for no memory in its cgroups (it has %q)", cgroupRoot, strings.TrimSpace(string(controllers)))
	}
	cgroups := &proofCgroups{t: t}
	t.Cleanup(cgroups.remove)
	above := filepath.Join(cgroupRoot, runtime.SessionSlice)
	cgroups.folder(above)
	cgroups.memory(above)
	cgroups.folder(filepath.Join(above, teamslice.Parent))
	cgroups.memory(filepath.Join(above, teamslice.Parent))
	for _, key := range teams {
		slice, pathErr := teamslice.Path(cgroupRoot, key)
		if pathErr != nil {
			t.Fatal(pathErr)
		}
		if _, statErr := os.Stat(slice); statErr == nil {
			t.Fatalf("the slice of the synthetic team %s is here already: remove what an earlier run left", key)
		}
		cgroups.folder(slice)
		cgroups.memory(slice)
	}
	for _, vm := range vms {
		vm.generation = 1
		folder, dirErr := teamslice.Dir(dataDir, vm.team)
		if dirErr != nil {
			t.Fatal(dirErr)
		}
		vm.folder = filepath.Join(folder, "vm", vm.id)
		storeFile(t, filepath.Join(vm.folder, "disk"), vm.disk)
		if vm.state == Stopped {
			continue
		}
		slice, pathErr := teamslice.Path(cgroupRoot, vm.team)
		if pathErr != nil {
			t.Fatal(pathErr)
		}
		vm.cgroup = filepath.Join(slice, "aether-vm-"+vm.team.String()+"-"+vm.id+".service")
		cgroups.folder(vm.cgroup)
		for range vm.processes {
			startLoad(t, vm.cgroup, vm.memory, vm.permille)
		}
	}

	var machineRead MachineReading
	var reserveRead ReserveReading
	machine, reserve := Machine("/proc", dataDir), ReserveOf(cgroupRoot, dataDir)
	sampler, err := New(worker, Sources{
		Inventory:     proofInventory{vms},
		AssignedTeams: func() []teamkey.Key { return teams },
		Slice:         SliceOf(teamslice.NewAt(nil, cgroupRoot)),
		Disk:          DiskOf(dataDir),
		Machine: func() (MachineReading, error) {
			var readErr error
			machineRead, readErr = machine()
			return machineRead, readErr
		},
		Reserve: func(ctx context.Context, outside []teamkey.Key) (ReserveReading, error) {
			var readErr error
			reserveRead, readErr = reserve(ctx, outside)
			return reserveRead, readErr
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// rootCPU is this test's own reading of the CPU every process of the
	// machine has used, from the root cgroup, which the sampler never reads.
	type rootCPU struct {
		at   time.Time
		usec uint64
	}
	var readings []rootCPU
	var result proofResult
	var gaps []Gap
	complete := func(s Sample) bool {
		ok := s.Free.CPUMillicores != nil && s.Reserve.CPUMillicores != nil
		for _, team := range s.Teams {
			ok = ok && team.Slice.CPUMillicores != nil
		}
		return ok
	}
	deadline := time.Now().Add(Window + 12*Interval)
	for next := time.Now(); ; next = next.Add(Interval) {
		time.Sleep(time.Until(next))
		started := time.Now()
		result.Sample, gaps, err = sampler.ObserveWithGaps(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		result.IndependentAt = time.Now().UTC()
		result.Observations++
		result.LongestObserveMS = max(result.LongestObserveMS, time.Since(started).Milliseconds())
		cpu, cpuErr := sysstats.CgroupCPU(cgroupRoot)
		if cpuErr != nil {
			t.Fatal(cpuErr)
		}
		readings = append(readings, rootCPU{result.IndependentAt, cpu.UsageUsec})
		if complete(result.Sample) || time.Now().After(deadline) {
			break
		}
	}
	result.SampledAt = result.Sample.SampledAt.Time

	var st unix.Statfs_t
	if err = unix.Statfs(dataDir, &st); err != nil {
		t.Fatal(err)
	}
	var info unix.Sysinfo_t
	if err = unix.Sysinfo(&info); err != nil {
		t.Fatal(err)
	}
	cpus, err := onlineCPUs()
	if err != nil {
		t.Fatal(err)
	}
	unit := uint64(st.Frsize)
	result.Independent = map[string]uint64{
		"cpu_millicores":             cpus * 1000,
		"memory_bytes":               info.Totalram * uint64(info.Unit),
		"disk_bytes":                 st.Blocks * unit,
		"disk_used_bytes":            (st.Blocks - st.Bfree) * unit,
		"disk_free_privileged_bytes": st.Bfree * unit,
		"disk_free_bytes":            st.Bavail * unit,
		"disk_held_back_bytes":       (st.Bfree - st.Bavail) * unit,
	}
	// The reading nearest one Window before the last starts this test's own
	// CPU window.
	last := readings[len(readings)-1]
	base := readings[0]
	for _, r := range readings {
		if last.at.Sub(r.at) >= Window {
			base = r
		}
	}
	if span := last.at.Sub(base.at); span > 0 {
		result.IndependentCPUWindowMS = span.Milliseconds()
		result.Independent["cpu_used_millicores"] = (last.usec - base.usec) * 1000 / uint64(span.Microseconds())
	}

	result.ReserveDisk = map[string]uint64{}
	if reserveRead.DiskBytes != nil {
		result.ReserveDisk["non_team_direct_bytes"] = *reserveRead.DiskBytes
	}
	if machineRead.DiskHeldBackBytes != nil {
		result.ReserveDisk["held_back_bytes"] = *machineRead.DiskHeldBackBytes
	}

	result.Lines = []proofLine{
		proofLineOf("cpu", "millicores", result.Independent["cpu_millicores"], result.Sample, func(a Amount) *uint64 { return a.CPUMillicores }),
		proofLineOf("memory", "bytes", result.Independent["memory_bytes"], result.Sample, func(a Amount) *uint64 { return a.MemoryBytes }),
		proofLineOf("disk", "bytes", result.Independent["disk_bytes"], result.Sample, func(a Amount) *uint64 { return a.DiskBytes }),
	}
	result.Gaps = []string{}
	for _, gap := range gaps {
		result.Gaps = append(result.Gaps, strings.TrimSpace(string(gap.Source)+" "+gap.Team.String()+" "+gap.VM))
		if os.Getenv("WORKERSAMPLE_PROOF_GAPS") == "1" {
			t.Logf("gap %s %s %s: %v", gap.Source, gap.Team, gap.VM, gap.Err)
		}
	}

	out, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("proof result:\n%s", out)
	if path := os.Getenv("WORKERSAMPLE_PROOF_OUT"); path != "" {
		if err = os.WriteFile(path, append(out, '\n'), 0o644); err != nil {
			t.Error(err)
		}
	}

	for _, line := range result.Lines {
		switch {
		case len(line.Absent) != 0:
			t.Errorf("%s: the sample has no %s", line.Resource, strings.Join(line.Absent, ", "))
		case !line.Within:
			t.Errorf("%s: reserve, free and team slices are %d %s, %+.2f%% from the machine's %d: over %.0f%%",
				line.Resource, *line.Sum, line.Unit, *line.DeltaPercent, line.MachineIndependent, proofLimit)
		default:
			t.Logf("%s: reserve, free and team slices are %d %s, %+.2f%% from the machine's %d",
				line.Resource, *line.Sum, line.Unit, *line.DeltaPercent, line.MachineIndependent)
		}
	}
	for _, team := range result.Sample.Teams {
		for _, vm := range team.VMs {
			want := uint64(0)
			for _, made := range vms {
				if made.team.String() == team.TeamID && made.id == vm.VMID && made.processes > 0 {
					want = uint64(made.processes - 1)
				}
			}
			if vm.State != string(Stopped) && (vm.Helpers == nil || *vm.Helpers != want) {
				t.Errorf("VM %s of %s: helpers = %v, want %d", vm.VMID, team.TeamID, vm.Helpers, want)
			}
		}
	}

	// A VM that was replaced after it was listed is read as stale.
	listed, err := proofInventory{vms}.Sessions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	vms[0].generation++
	if _, err = listed[0].ReadUsage(t.Context()); !errors.Is(err, ErrStale) {
		t.Errorf("a read of a replaced VM = %v, want ErrStale", err)
	}
}
