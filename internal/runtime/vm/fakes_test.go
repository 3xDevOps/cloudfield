package vm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/devexec"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

// harness wires an engine to fakes: systemd units that serve a fake Cloud
// Hypervisor API on the VM's real API socket, one fake helper per VM, and a
// fake image store.
type harness struct {
	t      *testing.T
	engine *engine
	units  *fakeUnits
	images *fakeImages
	mu     sync.Mutex
	guests map[string]*fakeHelper
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	dir, err := os.MkdirTemp("", "vmt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	h := &harness{t: t, images: &fakeImages{}, guests: map[string]*fakeHelper{}}
	h.units = &fakeUnits{t: t, active: map[string]*fakeVMM{}, cgroups: t.TempDir(), proc: t.TempDir()}
	h.engine = h.newEngine(dir)
	t.Cleanup(h.units.stopAll)
	return h
}

// newEngine is a second engine process over the same data directory.
func (h *harness) newEngine(dir string) *engine {
	cfg := Config{DataDir: dir, Images: h.images, Monitor: []string{"/srv/cloudfield-server", MonitorCommand}, Helper: "/srv/cloudfield-server", ProgramUnit: localBinProgram, HostCheck: func() error { return nil }}
	e := newEngine(cfg, h.units, func(vsock string) (helper, error) {
		return h.guest(filepath.Base(filepath.Dir(vsock))), nil
	})
	e.run = func(context.Context, string, ...string) error { return nil }
	e.hostHasID = func(context.Context, int) (bool, error) { return false, nil }
	e.cgroupRoot, e.procRoot, e.reportPoll, e.hostCPUs = h.units.cgroups, h.units.proc, time.Millisecond, 4
	e.listenDNS = func() (*dnsRelay, error) {
		r, err := listenDNS(netip.MustParseAddr("127.0.0.1"), netip.MustParsePrefix("127.0.0.0/8"), func() []netip.AddrPort { return nil })
		if err == nil {
			h.t.Cleanup(r.close)
		}
		return r, err
	}
	return e
}

func (h *harness) guest(key string) *fakeHelper {
	h.mu.Lock()
	defer h.mu.Unlock()
	g := h.guests[key]
	if g == nil {
		g = &fakeHelper{key: key, units: h.units, procs: map[string]*fakeProc{}}
		h.guests[key] = g
	}
	return g
}

// localBinProgram stands in for memberhome.ProgramUnit, which has tests of
// its own: a program is its plain file in ~/.local/bin.
func localBinProgram(home, executable string) (string, error) {
	unit := path.Join(".local/bin", executable)
	if _, err := os.Stat(filepath.Join(home, unit)); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	return unit, nil
}

func sessionSpec(key string) runtime.Spec {
	return runtime.Spec{
		Image: "cloudfield/standard:1", Command: []string{"/bin/sh", "-c", "agent"}, TTY: true,
		Env: map[string]string{"CLOUDFIELD_RUN_ID": key, "HOME": "/root", "TOKEN": "s3cret"}, CreationKey: key,
		Fingerprint: "fp-1", CPULimit: 1.5, MemoryLimitBytes: 2 << 30, PidsLimit: 4096,
	}
}

type fakeImages struct {
	mu         sync.Mutex
	rootDisks  int
	dataDisks  []fakeDataDisk
	cacheDisks int
	cachePools []string
	promoted   chan string
	tags       map[string]vmimage.Base
	saves      []fakeSave
	saveErr    error
	programs   map[string]bool
	kernelErr  error
}

type fakeDataDisk struct {
	path        string
	size        int64
	rootPercent int
}

type fakeSave struct {
	disk   vmimage.Disk
	base   vmimage.Base
	ref    string
	labels map[string]string
	// copied is what the disk held when SaveBase read it.
	copied string
}

func (f *fakeImages) Kernel() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return "/k/vmlinux", f.kernelErr
}

func (f *fakeImages) HelperDisk(_ context.Context, _, path string) (vmimage.Disk, error) {
	return vmimage.Disk{Path: path, Format: "raw"}, os.WriteFile(path, nil, 0o600)
}

func (f *fakeImages) BaseDisk(_ context.Context, ref string) (vmimage.Base, error) {
	if ref == "missing:1" {
		return vmimage.Base{}, errors.New("manifest unknown")
	}
	return vmimage.Base{ID: "sha256:b", Path: "/images/b.raw", Config: vmimage.ImageConfig{
		Env: []string{"PATH=/usr/bin:/bin", "HOME=/image-home"}, WorkingDir: "/srv",
	}}, nil
}

func (f *fakeImages) LookupBase(ref string) (vmimage.Base, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if b, ok := f.tags[ref]; ok {
		return b, nil
	}
	return vmimage.Base{}, fmt.Errorf("image %s: %w", ref, runtime.ErrNotFound)
}

func (f *fakeImages) BookSave(vmimage.Disk, vmimage.Base) (func(), error) { return func() {}, nil }

func (f *fakeImages) SaveBase(_ context.Context, disk vmimage.Disk, base vmimage.Base, ref string, labels map[string]string) (vmimage.Base, error) {
	data, err := os.ReadFile(disk.Path)
	if err != nil {
		return vmimage.Base{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saves = append(f.saves, fakeSave{disk: disk, base: base, ref: ref, labels: labels, copied: string(data)})
	if f.saveErr != nil {
		return vmimage.Base{}, f.saveErr
	}
	b := vmimage.Base{ID: "local:1", Path: "/images/saved.raw", Config: vmimage.ImageConfig{Labels: labels}}
	f.tagLocked(ref, b)
	return b, nil
}

func (f *fakeImages) tagLocked(ref string, b vmimage.Base) {
	if f.tags == nil {
		f.tags = map[string]vmimage.Base{}
	}
	f.tags[ref] = b
}

func (f *fakeImages) Tag(source, target string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.tags[source]
	if !ok {
		return runtime.ErrNotFound
	}
	f.tagLocked(target, b)
	return nil
}

func (f *fakeImages) Untag(ref string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.tags, ref)
	return nil
}

func (f *fakeImages) Tags(repo string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for ref := range f.tags {
		if strings.HasPrefix(ref, repo+":") {
			out = append(out, ref)
		}
	}
	return out, nil
}

func (f *fakeImages) NewRootDisk(_ context.Context, _ vmimage.Base, path string) (vmimage.Disk, error) {
	f.mu.Lock()
	f.rootDisks++
	f.mu.Unlock()
	return vmimage.Disk{Path: path, Format: "qcow2"}, os.WriteFile(path, nil, 0o600)
}

func (f *fakeImages) NewDataDisk(_ context.Context, path string, size int64, rootPercent int) (vmimage.Disk, error) {
	f.mu.Lock()
	f.dataDisks = append(f.dataDisks, fakeDataDisk{path, size, rootPercent})
	f.mu.Unlock()
	return vmimage.Disk{Path: path, Format: "raw"}, os.WriteFile(path, nil, 0o600)
}

func (f *fakeImages) NewCacheDisk(_ context.Context, pool, path string) (vmimage.Disk, error) {
	f.mu.Lock()
	f.cacheDisks++
	f.cachePools = append(f.cachePools, pool)
	f.mu.Unlock()
	disk := vmimage.Disk{Path: path, Format: "qcow2", Backing: path + ".base"}
	return disk, errors.Join(os.WriteFile(path, nil, 0o600), os.WriteFile(disk.Backing, nil, 0o600))
}

// lastCachePool is the pool the most recent cache disk was built over.
func (f *fakeImages) lastCachePool() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.cachePools) == 0 {
		return ""
	}
	return f.cachePools[len(f.cachePools)-1]
}

func (f *fakeImages) SnapshotCache(disk vmimage.Disk) (string, error) {
	return disk.Path + ".snapshot", nil
}

func (f *fakeImages) UnshareCache(context.Context, vmimage.Disk) error { return nil }

func (f *fakeImages) PromoteCache(pool, snapshot string) error {
	f.mu.Lock()
	promoted := f.promoted
	f.mu.Unlock()
	if promoted != nil {
		got := pool + " " + filepath.Base(snapshot)
		// The store counts a disk still there as one reading through its cache.
		if _, err := os.Stat(strings.TrimSuffix(snapshot, ".snapshot")); err == nil {
			got += " before the VM's disk was dropped"
		}
		promoted <- got
	}
	return nil
}

func (f *fakeImages) ProgramDisk(_, _, unit, path string) (vmimage.Disk, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.programs[unit] {
		return vmimage.Disk{}, false, nil
	}
	return vmimage.Disk{Path: path, Format: vmimage.FormatRaw}, true, os.WriteFile(path, nil, 0o444)
}

func (f *fakeImages) BuildProgram(_, _, unit string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.programs == nil {
		f.programs = map[string]bool{}
	}
	f.programs[unit] = true
	return nil
}

func (f *fakeImages) Sweep() error { return nil }

func (f *fakeImages) DropKeptCheckoutDisks() error { return nil }

func (f *fakeImages) roots() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rootDisks
}

// fakeUnits starts a fake VMM per unit: it reads the launch the engine
// wrote and serves Cloud Hypervisor's API on the API socket it names.
type fakeUnits struct {
	t          *testing.T
	mu         sync.Mutex
	active     map[string]*fakeVMM
	started    []startCall
	failNext   bool
	stateErr   error
	failResume bool
	// Each VMM started refuses its first refuseResumes resumes, staying
	// paused; as it resumes, with rebootOnResume it reports a guest reboot
	// and with resumeWrites it writes that disk.
	refuseResumes  int
	rebootOnResume bool
	resumeWrites   string
	// resumeHold, when set, holds each resume until it is closed, and
	// stopHangs a Stop with a context until that context ends.
	resumeHold chan struct{}
	stopHangs  bool
	// cgroups is the cgroup root, which holds a memory.current, a
	// memory.stat, a cgroup.freeze, a memory.max, a cpu.weight and a
	// cgroup.procs for each running unit. proc is /proc, with the stat and maps of each
	// unit's Cloud Hypervisor: a booted one maps shared memory, a restored
	// one the memory file of the state it restored, privately, unless
	// restoreCopies has it copy the memory as a restore that fell back does.
	cgroups, proc string
	restoreCopies bool
	// lingers leaves a stopped unit's cgroup, as a process that outlived
	// the stop would.
	lingers bool
	pids    int
	// versionTakes is how long ManagerVersion takes.
	versionTakes time.Duration
	// sliceOf is the slice of each unit started with a Slice property.
	sliceOf sync.Map
}

// fakeRAM is the guest memory every fake snapshot saves: one range that
// starts at guest address 0.
const fakeRAM = 16 * frameSize

func (u *fakeUnits) cgroup(name string) string {
	slice := runtime.SessionSlice
	if s, ok := u.sliceOf.Load(name); ok {
		slice = s.(string)
	}
	return filepath.Join(u.cgroups, slicePath(slice), name)
}

// slicePath is where systemd puts a slice's control group: a-b.slice is
// inside a.slice.
func slicePath(slice string) string {
	path := ""
	for i, c := range slice {
		if c == '-' {
			path = filepath.Join(path, slice[:i]+".slice")
		}
	}
	return filepath.Join(path, slice)
}

type startCall struct {
	name       string
	argv       []string
	properties []string
	launch     launch
	// at is when the call came in.
	at time.Time
}

func (u *fakeUnits) Start(_ context.Context, name string, argv, properties []string) error {
	at := time.Now()
	u.sliceOf.Delete(name)
	for _, p := range properties {
		if slice, ok := strings.CutPrefix(p, "Slice="); ok {
			u.sliceOf.Store(name, slice)
		}
	}
	data, err := os.ReadFile(filepath.Join(argv[len(argv)-1], launchFile))
	if err != nil {
		return err
	}
	var l launch
	if err = json.Unmarshal(data, &l); err != nil {
		return err
	}
	if err = os.MkdirAll(u.cgroup(name), 0o755); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(u.cgroup(name), "memory.current"), []byte("1\n"), 0o644); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(u.cgroup(name), "memory.stat"), []byte("anon 1\ninactive_file 0\n"), 0o644); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(u.cgroup(name), "cgroup.freeze"), []byte("0\n"), 0o644); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(u.cgroup(name), "memory.max"), nil, 0o644); err != nil {
		return err
	}
	weight := "100"
	for _, p := range properties {
		if w, ok := strings.CutPrefix(p, "CPUWeight="); ok {
			weight = w
		}
	}
	if err = os.WriteFile(filepath.Join(u.cgroup(name), "cpu.weight"), []byte(weight+"\n"), 0o644); err != nil {
		return err
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.started = append(u.started, startCall{name, argv, properties, l, at})
	if u.failNext {
		u.failNext = false
		for _, p := range properties {
			if log, ok := strings.CutPrefix(p, "StandardOutput=append:"); ok {
				f, openErr := os.OpenFile(log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
				if openErr != nil {
					return openErr
				}
				_, err = f.WriteString("cloud-hypervisor: Error booting VM: KvmNotAvailable\n")
				return errors.Join(err, f.Close())
			}
		}
		return nil
	}
	socket := ""
	for i, arg := range l.Args {
		if arg == "--api-socket" {
			socket = strings.TrimPrefix(l.Args[i+1], "path=")
		}
	}
	vmm, err := startVMM(socket, l.Args, func() { go func() { _ = u.Stop(context.Background(), name) }() })
	if err == nil {
		u.pids++
		err = u.writeProc(name, fakeMonitorPID+u.pids, l.Args)
	}
	if vmm != nil {
		vmm.failResume, vmm.refuseResumes, vmm.rebootOnResume, vmm.resumeWrites = u.failResume, u.refuseResumes, u.rebootOnResume, u.resumeWrites
		vmm.resumeHold = u.resumeHold
	}
	if err != nil {
		return err
	}
	u.active[name] = vmm
	return nil
}

// fakeMonitorPID is the main process of every fake unit.
const fakeMonitorPID = 4242

// writeProc writes what the kernel shows of the Cloud Hypervisor, pid, that
// a unit's monitor started.
func (u *fakeUnits) writeProc(name string, pid int, args []string) error {
	child := strconv.Itoa(pid)
	guestRAM := "7f0000000000-7f0000010000 rw-s 00000000 00:01 49 /memfd:ch_ram (deleted)\n"
	for i, arg := range args {
		if arg != "--restore" || u.restoreCopies {
			continue
		}
		dir, _, _ := strings.Cut(strings.TrimPrefix(args[i+1], "source_url=file://"), ",")
		var st unix.Stat_t
		if err := unix.Stat(filepath.Join(dir, memoryFile), &st); err != nil {
			return err
		}
		guestRAM = fmt.Sprintf("7f0000000000-%x rw-p 00000000 %02x:%02x %d %s\n", 0x7f0000000000+st.Size, unix.Major(st.Dev), unix.Minor(st.Dev), st.Ino, filepath.Join(dir, memoryFile))
	}
	if err := os.MkdirAll(filepath.Join(u.proc, child), 0o755); err != nil {
		return err
	}
	return errors.Join(
		os.WriteFile(filepath.Join(u.cgroup(name), "cgroup.procs"), fmt.Appendf(nil, "%d\n%s\n", fakeMonitorPID, child), 0o644),
		os.WriteFile(filepath.Join(u.proc, child, "stat"), fmt.Appendf(nil, "%s (%s) S %d %d\n", child, hypervisorComm, fakeMonitorPID, fakeMonitorPID), 0o644),
		os.WriteFile(filepath.Join(u.proc, child, "maps"), []byte("5d0000000000-5d0000001000 r-xp 00000000 fd:01 7 /usr/local/bin/cloud-hypervisor\n"+guestRAM), 0o644),
	)
}

func (u *fakeUnits) Stop(ctx context.Context, name string) error {
	u.mu.Lock()
	hangs := u.stopHangs && ctx.Done() != nil
	u.mu.Unlock()
	if hangs {
		<-ctx.Done()
		return ctx.Err()
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if vmm := u.active[name]; vmm != nil {
		vmm.close()
	}
	delete(u.active, name)
	if u.lingers {
		return nil
	}
	return os.RemoveAll(u.cgroup(name))
}

func (u *fakeUnits) ManagerVersion(context.Context) (int, error) {
	time.Sleep(u.versionTakes)
	return 255, nil
}

// Property reads the CPUWeight SetProperty wrote, "[not set]" where none.
func (u *fakeUnits) Property(_ context.Context, name, property string) (string, error) {
	if property != "CPUWeight" {
		return "", fmt.Errorf("fake units: show %s", property)
	}
	data, err := os.ReadFile(filepath.Join(u.cgroup(name), "cpu.weight"))
	if errors.Is(err, os.ErrNotExist) {
		return "[not set]", nil
	}
	return strings.TrimSpace(string(data)), err
}

// SetProperty writes a MemoryMax to the unit's memory.max and a CPUWeight
// to its cpu.weight, as systemd does.
func (u *fakeUnits) SetProperty(_ context.Context, name, property string) error {
	if weight, ok := strings.CutPrefix(property, "CPUWeight="); ok {
		return os.WriteFile(filepath.Join(u.cgroup(name), "cpu.weight"), []byte(weight+"\n"), 0o644)
	}
	value, ok := strings.CutPrefix(property, "MemoryMax=")
	if !ok {
		return fmt.Errorf("fake units: set-property %s", property)
	}
	if value == "infinity" {
		value = "max"
	}
	return os.WriteFile(filepath.Join(u.cgroup(name), "memory.max"), []byte(value), 0o644)
}

func (e *engine) memoryMaxFile(key string) string {
	return filepath.Join(e.cgroupRoot, runtime.SessionSlice, unitName(key), "memory.max")
}

func (u *fakeUnits) State(_ context.Context, name string) (unitState, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.stateErr != nil {
		return unitState{}, u.stateErr
	}
	if u.active[name] != nil {
		return unitState{Active: true, MainPID: fakeMonitorPID}, nil
	}
	return unitState{}, nil
}

func (u *fakeUnits) stopAll() {
	u.mu.Lock()
	names := make([]string, 0, len(u.active))
	for name := range u.active {
		names = append(names, name)
	}
	u.mu.Unlock()
	for _, name := range names {
		_ = u.Stop(context.Background(), name)
	}
}

func (u *fakeUnits) vmm(key string) *fakeVMM {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.active[unitName(key)]
}

func (u *fakeUnits) last() startCall {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.started[len(u.started)-1]
}

// fakeVMM is Cloud Hypervisor's REST API with the state transitions the
// engine relies on.
type fakeVMM struct {
	memory     *fakeMemory
	mu         sync.Mutex
	failResume bool
	state      string
	calls      []string
	restored   bool
	srv        *http.Server
	listener   net.Listener
	// snapshotFails refuses every snapshot. A snapshot with snapshotHold
	// set writes a partial memory file, sends on snapshotHold, and finishes
	// once it receives from it, unless the monitor was stopped meanwhile.
	snapshotFails  bool
	snapshotHold   chan struct{}
	refuseResumes  int
	rebootOnResume bool
	resumeWrites   string
	resumeHold     chan struct{}
	infoHold       chan struct{}
	events         string
	killed         atomic.Bool
}

func startVMM(socket string, args []string, exit func()) (*fakeVMM, error) {
	_ = os.Remove(socket)
	l, err := net.Listen("unix", socket)
	if err != nil {
		return nil, err
	}
	v := &fakeVMM{state: "Running", listener: l}
	for i, arg := range args {
		switch arg {
		case "--restore":
			v.state, v.restored = "Paused", true
		case "--event-monitor":
			v.events = strings.TrimPrefix(args[i+1], "path=")
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/", func(w http.ResponseWriter, r *http.Request) {
		endpoint := strings.TrimPrefix(r.URL.Path, "/api/v1/")
		body, _ := io.ReadAll(r.Body)
		v.mu.Lock()
		hold := v.resumeHold
		if endpoint == "vm.info" {
			hold = v.infoHold
		}
		v.mu.Unlock()
		if (endpoint == "vm.resume" || endpoint == "vm.info") && hold != nil {
			select {
			case <-hold:
			case <-r.Context().Done():
				return
			}
		}
		v.mu.Lock()
		defer v.mu.Unlock()
		v.calls = append(v.calls, endpoint)
		if v.memory != nil && v.memory.reply(v.state, endpoint, body, w, r) {
			return
		}
		switch endpoint {
		case "vm.info":
			_ = json.NewEncoder(w).Encode(map[string]string{"state": v.state})
		case "vm.pause":
			if v.state == "Paused" {
				http.Error(w, "InvalidStateTransition(Paused, Paused)", http.StatusInternalServerError)
				return
			}
			v.state = "Paused"
		case "vm.resume":
			if v.refuseResumes > 0 {
				v.refuseResumes--
				http.Error(w, "resume refused", http.StatusInternalServerError)
				return
			}
			if v.state == "Running" {
				http.Error(w, "InvalidStateTransition(Running, Running)", http.StatusInternalServerError)
				return
			}
			v.state = "Running"
			if v.resumeWrites != "" {
				later := time.Now().Add(time.Minute)
				_ = os.Chtimes(v.resumeWrites, later, later)
			}
			if v.rebootOnResume {
				_ = os.WriteFile(v.events, []byte(`{"source": "vm", "event": "rebooting"}`), 0o600)
			}
			if v.failResume {
				http.Error(w, "reply lost", http.StatusGatewayTimeout)
			}
		case "vm.snapshot":
			if v.snapshotFails {
				http.Error(w, "no space left on device", http.StatusInternalServerError)
				return
			}
			var req struct {
				Destination string `json:"destination_url"`
			}
			_ = json.Unmarshal(body, &req)
			dir := strings.TrimPrefix(req.Destination, "file://")
			if v.snapshotHold != nil {
				_ = os.WriteFile(filepath.Join(dir, memoryFile), []byte("half"), 0o600)
				v.snapshotHold <- struct{}{}
				<-v.snapshotHold
				if v.killed.Load() {
					return
				}
			}
			ranges := fmt.Sprintf(`{"memory_ranges":{"data":[{"gpa":0,"length":%d}]},"boot_ram":%d}`, fakeRAM, fakeRAM)
			_ = os.WriteFile(filepath.Join(dir, "state.json"), fmt.Appendf(nil, `{"snapshots":{"memory-manager":{"snapshots":{},"snapshot_data":{"state":%q}}}}`, ranges), 0o600)
			_ = os.WriteFile(filepath.Join(dir, memoryFile), bytes.Repeat([]byte{0xa5}, fakeRAM), 0o600)
			disk := filepath.Join(filepath.Dir(dir), "fake-root.img")
			_ = os.WriteFile(disk, nil, 0o600)
			// As Cloud Hypervisor does, a restored VM saves the memory
			// setting it was restored with.
			_ = os.WriteFile(filepath.Join(dir, "config.json"), fmt.Appendf(nil, `{"disks":[{"path":%q}],"memory":{"size":%d,"shared":%t,"thp":true}}`, disk, fakeRAM, !v.restored), 0o600)
		case "vm.counters":
			_ = json.NewEncoder(w).Encode(map[string]map[string]any{
				"net0": {"device_type": "net", "rx_bytes": 10, "tx_bytes": 20},
				"root": {"device_type": "block", "read_bytes": 1, "write_bytes": 2},
				"data": {"device_type": "block", "read_bytes": 3, "write_bytes": 4},
			})
		case "vmm.shutdown":
			exit()
		default:
			http.Error(w, "unknown endpoint", http.StatusNotFound)
		}
	})
	v.srv = &http.Server{Handler: mux, ReadHeaderTimeout: time.Second}
	go func() { _ = v.srv.Serve(l) }()
	return v, nil
}

// Close alone leaves the listener to Serve when Serve has not tracked it yet,
// and Serve's late close would unlink the socket of the unit's next monitor.
func (v *fakeVMM) close() {
	v.killed.Store(true)
	_ = v.srv.Close()
	_ = v.listener.Close()
}

func (v *fakeVMM) called() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return append([]string(nil), v.calls...)
}

// fakeHelper is the in-VM helper. Main exits when it is signalled or told to.
type fakeHelper struct {
	key   string
	units *fakeUnits
	mu    sync.Mutex
	boots []guest.BootSpec
	procs map[string]*fakeProc
	// actions lists the control actions the supervisors were asked.
	actions []string
	// bootErr and output program the next Boot and Spawn.
	bootErr error
	pingErr error
	// pingHold, when set, holds Ping until it is closed.
	pingHold chan struct{}
	pingHeld bool
	redials  atomic.Int32
	output   map[string]string
	ignoreTE bool
	clock    time.Time
	clockErr error
	// bootHangs makes Boot wait for its context, as a dead guest does.
	bootHangs      bool
	syncErr        error
	stateFreezeErr error
	syncs          int
	flushes        int
	// onSync, when set, runs during each Sync.
	onSync func()
	// free is what a Sync asked for the free frames returns, and asked the
	// size of the list the last Sync allowed for.
	free  guest.FreeFrames
	asked int
	// cacheUse and cacheUseErr are what CacheUse answers.
	cacheUse    guest.CacheUse
	cacheUseErr error
	// trims are the targets of each TrimCache, which answers trimErr.
	trims   []uint64
	trimErr error
	// budgets are the limit and use of each DiskBudget, which answers
	// budgetErr.
	budgets   [][2]int64
	budgetErr error
	// unresponsive makes calls fail as a guest that stopped answering does.
	unresponsive bool
	stats        guest.Stats
	memory       func(context.Context, uint64, uint64) (guest.SessionMemory, error)
	// sockets makes Connect reach the control sockets of running
	// supervisors, as a helper that has the call does.
	sockets bool
	// finals are dev-exec's own exit records, which outlive the helper's.
	finals map[string]int
	// freezes records Freeze and Thaw calls in order.
	freezes       []string
	freezeErr     error
	thawed        bool
	sessionFrozen bool
	sessionErr    error
	bootError     string
	// browser is the companion's process ID.
	browser      string
	browserSpec  guest.BrowserSpec
	browserCalls []string
	// slowStarts is how many of the next Spawns the helper gives up on, as
	// in a guest too slow to start a program within the helper's limit.
	slowStarts int
	// spawnWaits makes Spawn wait for its context and answer with its
	// error, after it listed the ID in unanswered.
	spawnWaits bool
	unanswered []string
	// stops are the IDs StopHelperProcess was asked to end, which answers
	// stopErr.
	stops   []string
	stopErr error
	// slowConnects is how many of the next Connects get no answer before
	// their context ends, and connects counts every Connect.
	slowConnects, connects int
	// helperSockets has the guest reach a helper's sockets, and
	// helperConnects are the helpers it was asked to.
	helperSockets  bool
	helperConnects []guest.HelperRef
}

func (g *fakeHelper) Ping(ctx context.Context) (guest.Info, error) {
	g.mu.Lock()
	pingErr, hold := g.pingErr, g.pingHold
	if hold != nil && pingErr == nil && ctx.Err() == nil {
		g.pingHeld = true
	}
	g.mu.Unlock()
	if pingErr != nil {
		<-ctx.Done()
		return guest.Info{}, pingErr
	}
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return guest.Info{}, ctx.Err()
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return guest.Info{BootID: "b1", Protocol: guest.Protocol, BootError: g.bootError}, nil
}

func (g *fakeHelper) Boot(ctx context.Context, spec guest.BootSpec) ([]guest.Step, error) {
	if g.bootHangs {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.boots = append(g.boots, spec)
	if g.bootErr != nil {
		return nil, g.bootErr
	}
	if main := g.procs[guest.MainID]; main == nil || main.exited() {
		main = newFakeProc(spec.Main, "", 0, g.ignoreTE)
		g.procs[guest.MainID] = main
		if code, ok := strings.CutPrefix(strings.Join(spec.Main.Argv, " "), "/bin/sh -c exit "); ok {
			n, _ := strconv.Atoi(code)
			main.exit(n)
		}
	}
	return nil, nil
}

func (g *fakeHelper) StopHelperProcess(_ context.Context, _ guest.HelperRef, id string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.stops = append(g.stops, id)
	return g.stopErr
}

func (g *fakeHelper) Spawn(ctx context.Context, spec guest.ProcessSpec) (process, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.spawnWaits {
		g.unanswered = append(g.unanswered, spec.ID)
		g.mu.Unlock()
		<-ctx.Done()
		g.mu.Lock()
		return nil, ctx.Err()
	}
	if _, ok := g.procs[spec.ID]; ok {
		return nil, errors.New("already exists")
	}
	if g.slowStarts > 0 {
		g.slowStarts--
		time.Sleep(5 * time.Millisecond)
		return nil, &guest.StartError{Code: 126, TimedOut: true, Err: fmt.Errorf("guest: spawn %s: start %s: the program did not start within 10s", spec.ID, spec.Argv[0])}
	}
	out := g.output[spec.Argv[0]]
	if len(spec.Argv) >= 8 && spec.Argv[1] == devexec.Command && spec.Argv[2] == "control" {
		out = g.control(spec.Argv[3], spec.Argv[4], spec.Argv[5], spec.Argv[6])
	}
	if strings.HasPrefix(out, "start-error:") {
		return nil, &guest.StartError{Code: 127, Err: errors.New("exec: no such file")}
	}
	p := newFakeProc(spec, out, 0, false)
	g.procs[spec.ID] = p
	if supervisor := len(spec.Argv) > 2 && spec.Argv[1] == devexec.Command && (spec.Argv[2] == "run" || spec.Argv[2] == "run-pipe"); !supervisor {
		p.exit(0)
	}
	return p, nil
}

// control answers like dev-exec's control command; it holds g.mu.
func (g *fakeHelper) control(key, execID, claim, action string) string {
	g.actions = append(g.actions, action)
	state := devexec.State{CreationKey: key, ExecID: execID, ClaimToken: claim}
	supervisor := g.procs[execID]
	if code, ok := g.finals[execID]; ok && supervisor == nil {
		state.Exited, state.ExitCode = true, &code
	} else if supervisor == nil {
		state.Error = "no such execution"
	} else {
		if action == "stop" {
			supervisor.exit(143)
		}
		if st, _ := supervisor.Status(context.Background()); st.Exited {
			code := st.ExitCode
			state.Exited, state.ExitCode = true, &code
			if g.finals == nil {
				g.finals = map[string]int{}
			}
			g.finals[execID] = code
		} else {
			state.Running = true
		}
	}
	data, _ := json.Marshal(state)
	return string(data)
}

// ConnectHelper is Connect for a guest that reaches a helper's sockets,
// and is counted as one too.
func (g *fakeHelper) ConnectHelper(ctx context.Context, ref guest.HelperRef, id, path string) (process, error) {
	g.mu.Lock()
	if !g.helperSockets {
		g.mu.Unlock()
		return nil, errors.ErrUnsupported
	}
	g.helperConnects = append(g.helperConnects, ref)
	g.mu.Unlock()
	return g.Connect(ctx, id, path)
}

// Connect reaches a running supervisor's control socket once sockets is
// set; without it the helper predates the call.
func (g *fakeHelper) Connect(ctx context.Context, _, path string) (process, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.sockets {
		return nil, errors.ErrUnsupported
	}
	g.connects++
	if g.slowConnects > 0 {
		g.slowConnects--
		g.mu.Unlock()
		<-ctx.Done()
		g.mu.Lock()
		return nil, fmt.Errorf("guest: connect to %s: %w", path, ctx.Err())
	}
	for id, p := range g.procs {
		if argv := p.spec.Argv; len(argv) > 4 && argv[1] == devexec.Command && devexec.ControlSocket(argv[3]) == path && !p.exited() {
			return &fakeControlSocket{g: g, key: argv[3], execID: id}, nil
		}
	}
	return nil, guest.ErrNoSocket
}

// fakeControlSocket is a connection to a supervisor's control socket: it
// answers the request written to it as the supervisor does.
type fakeControlSocket struct {
	missingProc
	g           *fakeHelper
	key, execID string
}

func (s *fakeControlSocket) Attach(bool) runtime.Attachment {
	reply, held := io.Pipe()
	asked, request := io.Pipe()
	go func() {
		var r devexec.Request
		if json.NewDecoder(asked).Decode(&r) != nil {
			return
		}
		s.g.mu.Lock()
		answer := s.g.control(s.key, s.execID, r.ClaimToken, r.Action)
		s.g.mu.Unlock()
		_, _ = io.WriteString(held, answer+"\n")
		_ = held.Close()
	}()
	return &fakeAttachment{stdout: reply, stderr: strings.NewReader(""), stdin: request, closed: func() {
		_ = held.CloseWithError(io.ErrClosedPipe)
		_ = asked.CloseWithError(io.ErrClosedPipe)
	}}
}

func (s *fakeControlSocket) CloseStdin(context.Context) error { return nil }

func (g *fakeHelper) Process(id string) process {
	g.mu.Lock()
	defer g.mu.Unlock()
	if p := g.procs[id]; p != nil {
		return p
	}
	return missingProc{}
}

func (g *fakeHelper) spawned() []guest.ProcessSpec {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []guest.ProcessSpec
	for _, p := range g.procs {
		out = append(out, p.spec)
	}
	return out
}

func (g *fakeHelper) Stats(context.Context) (guest.Stats, error) { return g.stats, nil }

func (g *fakeHelper) SyncClock(_ context.Context, t time.Time) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.clock = t
	return g.clockErr
}

// PowerOff ends the VM the way a guest poweroff ends Cloud Hypervisor.
func (g *fakeHelper) PowerOff(ctx context.Context) error {
	if g.unresponsive {
		return context.DeadlineExceeded
	}
	if g.units.vmm(g.key) == nil {
		return errors.New("fake: the guest is off")
	}
	return g.units.Stop(ctx, unitName(g.key))
}

func (g *fakeHelper) PowerOffWithState(ctx context.Context) error {
	if g.stateFreezeErr != nil {
		return g.stateFreezeErr
	}
	return g.PowerOff(ctx)
}

// Sync returns the free frames the test set, when asked for them.
func (g *fakeHelper) Sync(_ context.Context, frameBytes int) (guest.FreeFrames, error) {
	if g.unresponsive {
		return guest.FreeFrames{}, context.DeadlineExceeded
	}
	g.mu.Lock()
	g.syncs++
	g.asked = frameBytes
	onSync, free := g.onSync, g.free
	g.mu.Unlock()
	if onSync != nil {
		onSync()
	}
	if frameBytes == 0 {
		free = guest.FreeFrames{}
	}
	return free, g.syncErr
}

func (g *fakeHelper) Flush(context.Context) error {
	if g.unresponsive {
		return context.DeadlineExceeded
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.flushes++
	return g.syncErr
}

func (g *fakeHelper) CacheUse(context.Context) (guest.CacheUse, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cacheUse, g.cacheUseErr
}

func (g *fakeHelper) TrimCache(_ context.Context, keepBytes uint64) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.trims = append(g.trims, keepBytes)
	return g.trimErr
}

func (g *fakeHelper) DiskBudget(_ context.Context, limit, used int64) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.budgets = append(g.budgets, [2]int64{limit, used})
	return g.budgetErr
}

func (g *fakeHelper) Close() error { return nil }

func (g *fakeHelper) Redial() { g.redials.Add(1) }

func (g *fakeHelper) Freeze(_ context.Context, _ string, timeout time.Duration) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.freezes = append(g.freezes, "freeze "+timeout.String())
	return g.freezeErr
}

// Thaw reports the freeze held, unless thawed set its deadline as passed.
func (g *fakeHelper) Thaw(context.Context, string) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.freezes = append(g.freezes, "thaw")
	frozen := !g.thawed && len(g.freezes) > 1 && strings.HasPrefix(g.freezes[len(g.freezes)-2], "freeze")
	return frozen, nil
}

// FreezeSession fails a freeze with sessionErr after it took hold, as a
// slow one does; errors.ErrUnsupported fails every call, as a helper from
// before the call does, and so does guest.ErrNotFrozen, as a guest that
// lost its session cgroup does.
func (g *fakeHelper) FreezeSession(_ context.Context, frozen bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if errors.Is(g.sessionErr, errors.ErrUnsupported) || errors.Is(g.sessionErr, guest.ErrNotFrozen) {
		return g.sessionErr
	}
	g.sessionFrozen = frozen
	if frozen {
		return g.sessionErr
	}
	return nil
}

func (g *fakeHelper) isSessionFrozen() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.sessionFrozen
}

// StartBrowser runs the companion as a process under its own ID.
func (g *fakeHelper) StartBrowser(_ context.Context, spec guest.BrowserSpec) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if p := g.procs[g.browser]; p != nil && !p.exited() {
		return errors.New("the browser still runs")
	}
	g.browser, g.browserSpec = spec.Process.ID, spec
	g.procs[spec.Process.ID] = newFakeProc(spec.Process, "", 0, false)
	g.browserCalls = append(g.browserCalls, "start")
	return nil
}

func (g *fakeHelper) PauseBrowser(_ context.Context, paused bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.browserCalls = append(g.browserCalls, fmt.Sprintf("pause %v", paused))
	return nil
}

func (g *fakeHelper) StopBrowser(context.Context) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if p := g.procs[g.browser]; p != nil {
		p.exit(137)
	}
	g.browserCalls = append(g.browserCalls, "stop")
	return nil
}

func (g *fakeHelper) frozen() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.freezes...)
}

type fakeProc struct {
	unresponsive bool
	spec         guest.ProcessSpec
	out          string
	ignoreTE     bool
	mu           sync.Mutex
	signals      []syscall.Signal
	done         chan struct{}
	code         int
	stdin        bool
}

func newFakeProc(spec guest.ProcessSpec, out string, code int, ignoreTerm bool) *fakeProc {
	return &fakeProc{spec: spec, out: out, code: code, ignoreTE: ignoreTerm, done: make(chan struct{})}
}

func (p *fakeProc) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (p *fakeProc) exit(code int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.done:
	default:
		p.code = code
		close(p.done)
	}
}

// Attach serves the programmed output. "hang" never ends stdout, and
// "errflood:" sends stderr past the exec output limit first; both end only
// when the attachment closes.
func (p *fakeProc) Attach(bool) runtime.Attachment {
	stdout, held := io.Pipe()
	a := &fakeAttachment{stdout: stdout, stderr: strings.NewReader(""), closed: func() { _ = held.CloseWithError(io.ErrClosedPipe) }}
	switch p.out {
	case "hang":
	case "errflood:":
		a.stderr = strings.NewReader(strings.Repeat("e", runtime.ExecOutputLimit+1))
	default:
		go func() {
			_, _ = io.WriteString(held, p.out)
			_ = held.Close()
		}()
	}
	return a
}

func (p *fakeProc) CloseStdin(context.Context) error {
	p.mu.Lock()
	p.stdin = true
	p.mu.Unlock()
	return nil
}

func (p *fakeProc) Resize(context.Context, guest.Size) error { return nil }

func (p *fakeProc) Signal(_ context.Context, sig syscall.Signal) error {
	if p.unresponsive {
		return context.DeadlineExceeded
	}
	p.mu.Lock()
	p.signals = append(p.signals, sig)
	ignore := p.ignoreTE && sig == syscall.SIGTERM
	p.mu.Unlock()
	if !ignore {
		p.exit(128 + int(sig))
	}
	return nil
}

func (p *fakeProc) Status(context.Context) (guest.State, error) {
	select {
	case <-p.done:
		return guest.State{Exited: true, ExitCode: p.code}, nil
	default:
		return guest.State{}, nil
	}
}

func (p *fakeProc) Wait(ctx context.Context) (int, error) {
	select {
	case <-p.done:
		return p.code, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

type missingProc struct{}

func (missingProc) Attach(bool) runtime.Attachment               { return &fakeAttachment{} }
func (missingProc) CloseStdin(context.Context) error             { return guest.ErrNotFound }
func (missingProc) Resize(context.Context, guest.Size) error     { return guest.ErrNotFound }
func (missingProc) Signal(context.Context, syscall.Signal) error { return guest.ErrNotFound }
func (missingProc) Status(context.Context) (guest.State, error) {
	return guest.State{}, guest.ErrNotFound
}
func (missingProc) Wait(context.Context) (int, error) { return 0, guest.ErrNotFound }

type fakeAttachment struct {
	stdout, stderr io.Reader
	// stdin takes the input; nil drops it.
	stdin  io.WriteCloser
	closed func()
}

func (a *fakeAttachment) Stdin() io.WriteCloser {
	if a.stdin != nil {
		return a.stdin
	}
	return nopWriteCloser{}
}
func (a *fakeAttachment) Stdout() io.Reader                        { return a.stdout }
func (a *fakeAttachment) Stderr() io.Reader                        { return a.stderr }
func (a *fakeAttachment) Resize(context.Context, uint, uint) error { return nil }
func (a *fakeAttachment) Close() error {
	if a.closed != nil {
		a.closed()
	}
	return nil
}

type nopWriteCloser struct{}

func (nopWriteCloser) Write(p []byte) (int, error) { return len(p), nil }
func (nopWriteCloser) Close() error                { return nil }
