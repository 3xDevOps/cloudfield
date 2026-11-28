//go:build linux

// Command lazygate is a scratch measurement, not a product: it compares
// today's eager-copy restore of a session VM with a copy-on-write restore,
// driving Cloud Hypervisor's API directly with this repository's guest
// kernel, helper and image. Every result is a line that starts with GATE.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/sysstats"
	"github.com/3xDevOps/cloudfield/internal/vmimage"
)

const (
	cmdlineBase = "root=/dev/vda ro rootfstype=ext4 init=/init console=ttyS0 quiet panic=-1 page_reporting.page_reporting_order=0"
	cowMode     = ",memory_restore_mode=copyonwrite"
	chunk       = 4 << 20
	page        = 4096
)

var (
	dir       = flag.String("dir", "", "work directory, on the filesystem under test")
	kernel    = flag.String("kernel", "", "guest kernel")
	chBin     = flag.String("ch", "", "cloud-hypervisor binary")
	helperBin = flag.String("helper", "", "static aether-server binary, the guest's helper")
	image     = flag.String("image", "ghcr.io/3xdevops/aether-standard:latest", "session image")
	limitMiB  = flag.Int64("limit", 2048, "session memory limit in MiB")
	cpus      = flag.Int("cpus", 1, "vCPUs")
	rounds    = flag.Int("n", 10, "timed rounds per kind")
	idleN     = flag.Int("idle", 3, "60 s idle rounds per arm")
	savesN    = flag.Int("saves", 5, "fresh idle VMs for the save sizes")
	armsFlag  = flag.String("arms", "copy,cow", "arms to run")
	kindsFlag = flag.String("kinds", "cold,warm,hot", "timed kinds")
	minAvail  = flag.Int64("min-available", 6144, "stop when MemAvailable is under this many MiB before a VM start")
	lift      = flag.Bool("lift", true, "lift the scope's MemoryMax while the snapshot is written")

	started = time.Now()
	store   *vmimage.Store
	base    vmimage.Base
	devStat string
	live    *vm
	trouble = regexp.MustCompile(`(?i)memory headroom|short of memory|stalled on memory`)
)

func out(format string, args ...any) {
	fmt.Printf("GATE "+format+"\n", args...)
}

func fatal(format string, args ...any) {
	out("fatal "+format, args...)
	if live != nil {
		live.kill()
	}
	os.Exit(1)
}

func guestMiB() int64 { return *limitMiB + *limitMiB/32 + 432 }
func unitMiB() int64  { return guestMiB() + 512 }

func ms(d time.Duration) string {
	return strconv.FormatFloat(float64(d.Microseconds())/1000, 'f', 1, 64)
}

func mib(n uint64) string { return strconv.FormatFloat(float64(n)/(1<<20), 'f', 1, 64) }

func fields(data []byte) map[string]uint64 {
	m := map[string]uint64{}
	for line := range strings.SplitSeq(string(data), "\n") {
		if k, val, ok := strings.Cut(line, " "); ok {
			m[strings.TrimSuffix(k, ":")], _ = strconv.ParseUint(strings.Fields(val + " 0")[0], 10, 64)
		}
	}
	return m
}

func availableMiB() int64 {
	data, _ := os.ReadFile("/proc/meminfo")
	return int64(fields(data)["MemAvailable"] >> 10)
}

// guard stops the whole run before a VM start the production host has no
// room for, or once the server beside it reports memory trouble.
func guard() {
	if avail := availableMiB(); avail < *minAvail {
		fatal("MemAvailable is %d MiB, under %d MiB: stopping", avail, *minAvail)
	}
	logs, _ := exec.Command("journalctl", "-u", "aether-server", "--no-pager", "-q", "--since", "@"+strconv.FormatInt(started.Unix(), 10)).Output()
	if hit := trouble.Find(logs); hit != nil {
		i := bytes.Index(logs, hit)
		fatal("aether-server logged memory trouble since this run began: %q", logs[max(0, i-200):min(len(logs), i+300)])
	}
}

func written() uint64 {
	data, _ := os.ReadFile(devStat)
	if f := strings.Fields(string(data)); len(f) > 6 {
		n, _ := strconv.ParseUint(f[6], 10, 64)
		return n * 512
	}
	return 0
}

type chAPI struct{ socket string }

func (c chAPI) call(method, endpoint string, body, reply any) error {
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", c.socket)
	}}}
	var payload io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		payload = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, "http://localhost/api/v1/"+endpoint, payload)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("cloud-hypervisor %s: %w", endpoint, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("cloud-hypervisor %s: %s: %s", endpoint, resp.Status, strings.TrimSpace(string(data)))
	}
	if reply != nil && len(data) > 0 {
		return json.Unmarshal(data, reply)
	}
	return nil
}

func (c chAPI) state() (string, error) {
	var info struct {
		State string `json:"state"`
	}
	err := c.call("GET", "vm.info", nil, &info)
	return info.State, err
}

type vm struct {
	name, arm, dir string
	seq, procs     int
	loaded         bool
	// woken says the VM runs on private memory mapped from snapshot.
	woken  bool
	unit   string
	cgroup string
	cmd    *exec.Cmd
	exited chan struct{}
	api    chAPI
	client *guest.Client
	logOff int64

	gen                             int
	sum, bootID, pids, status, hits string
}

func (v *vm) path(name string) string { return filepath.Join(v.dir, name) }

func (v *vm) launch(args ...string) error {
	guard()
	for _, s := range []string{"api.sock", "vsock.sock"} {
		_ = os.Remove(v.path(s))
	}
	v.seq++
	v.unit = fmt.Sprintf("lazygate-%s-%d.scope", v.name, v.seq)
	logFile, err := os.OpenFile(v.path("ch.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = logFile.Close() }()
	cmd := exec.Command("systemd-run", append([]string{
		"--scope", "--quiet", "--collect", "--unit=" + v.unit, "--slice=lazygate.slice",
		"-p", fmt.Sprintf("MemoryMax=%dM", unitMiB()), "-p", "MemorySwapMax=0", "--", *chBin,
	}, args...)...)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	if err = cmd.Start(); err != nil {
		return err
	}
	v.cmd, v.exited, v.api = cmd, make(chan struct{}), chAPI{v.path("api.sock")}
	go func(done chan struct{}) { _ = cmd.Wait(); close(done) }(v.exited)
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		data, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", cmd.Process.Pid))
		if line := strings.TrimSpace(string(data)); strings.HasSuffix(line, v.unit) {
			v.cgroup = "/sys/fs/cgroup" + strings.TrimPrefix(line, "0::")
			return nil
		}
		select {
		case <-v.exited:
			return fmt.Errorf("the monitor exited at once: %s", v.newLog())
		default:
		}
	}
	return errors.New("the monitor never entered its scope")
}

func (v *vm) kill() {
	if v.cmd == nil {
		return
	}
	_ = v.cmd.Process.Kill()
	select {
	case <-v.exited:
	case <-time.After(15 * time.Second):
	}
}

func (v *vm) destroy() {
	if v.client != nil {
		_ = v.client.Close()
	}
	v.kill()
	_ = os.RemoveAll(v.dir)
	live = nil
}

// newLog is what the monitor wrote since the last call.
func (v *vm) newLog() string {
	data, _ := os.ReadFile(v.path("ch.log"))
	if int64(len(data)) <= v.logOff {
		return ""
	}
	s := strings.TrimSpace(string(data[v.logOff:]))
	v.logOff = int64(len(data))
	return s
}

func (v *vm) waitState(want string, timeout time.Duration) error {
	var state string
	var err error
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if state, err = v.api.state(); err == nil && state == want {
			return nil
		}
		select {
		case <-v.exited:
			return fmt.Errorf("the monitor exited while the VM was to become %s: %s", want, v.newLog())
		default:
		}
	}
	return fmt.Errorf("the VM is not %s (last %q, %v)", want, state, err)
}

// dial waits for the helper as the engine does, ending the client's
// reconnect backoff every 10 ms.
func (v *vm) dial() error {
	if v.client != nil {
		_ = v.client.Close()
	}
	client, err := guest.Dial(v.path("vsock.sock"))
	if err != nil {
		return err
	}
	v.client = client
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	answered := make(chan error, 1)
	go func() {
		info, pingErr := client.Ping(ctx)
		if pingErr == nil && info.BootError != "" {
			pingErr = errors.New(info.BootError)
		}
		answered <- pingErr
	}()
	redial := time.NewTicker(10 * time.Millisecond)
	defer redial.Stop()
	for {
		select {
		case <-redial.C:
			client.Redial()
		case err = <-answered:
			return err
		case <-v.exited:
			return fmt.Errorf("the monitor exited before the helper answered: %s", v.newLog())
		}
	}
}

var guestEnv = []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/root"}

func (v *vm) sh(script string, args ...string) (string, time.Duration, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	v.procs++
	start := time.Now()
	p, err := v.client.Spawn(ctx, guest.ProcessSpec{
		ID: fmt.Sprintf("g%d-%d", v.seq, v.procs), Argv: append([]string{"/bin/sh", "-c", script, "sh"}, args...), Env: guestEnv, Dir: "/workspace",
	})
	if err != nil {
		return "", time.Since(start), err
	}
	a := p.Attach(true)
	data, _ := io.ReadAll(io.MultiReader(a.Stdout(), a.Stderr()))
	_ = a.Close()
	code, err := p.Wait(ctx)
	took := time.Since(start)
	if err == nil && code != 0 {
		err = fmt.Errorf("exit %d: %s", code, data)
	}
	return strings.TrimSpace(string(data)), took, err
}

func boot(arm, name string, loaded bool) (*vm, error) {
	v := &vm{name: name, arm: arm, dir: filepath.Join(*dir, "vm", name), loaded: loaded}
	live = v
	if err := v.boot(); err != nil {
		v.destroy()
		return nil, err
	}
	return v, nil
}

func (v *vm) boot() error {
	ctx := context.Background()
	name, arm, loaded := v.name, v.arm, v.loaded
	if err := os.MkdirAll(v.dir, 0o700); err != nil {
		return err
	}
	helperDisk, err := store.HelperDisk(ctx, *helperBin, v.path("helper.img"))
	if err != nil {
		return err
	}
	root, err := store.NewRootDisk(ctx, base, v.path("root.qcow2"))
	if err != nil {
		return err
	}
	data, err := store.NewDataDisk(ctx, v.path("data.raw"), 8<<30)
	if err != nil {
		return err
	}
	cfg := guest.Config{
		Hostname: name, MemoryLimit: uint64(*limitMiB) << 20, Swap: uint64(*limitMiB) << 20 / 4,
		Mounts: []guest.Mount{{Volume: guest.VolumeData, Source: "workspace", Target: "/workspace"}},
	}
	cmdline, err := cfg.KernelArgs(cmdlineBase)
	if err != nil {
		return err
	}
	disk := func(d vmimage.Disk, serial, backing string, ro bool) string {
		s := fmt.Sprintf("path=%s,image_type=%s,backing_files=%s,id=%s,serial=%s", d.Path, d.Format, backing, serial, serial)
		if ro {
			s += ",readonly=on"
		}
		return s
	}
	start := time.Now()
	if err = v.launch(
		"--api-socket", "path="+v.path("api.sock"), "--vsock", "cid=3,socket="+v.path("vsock.sock"),
		"--serial", "file="+v.path("console.log"), "--console", "off",
		"--kernel", *kernel, "--cmdline", cmdline,
		"--disk", disk(helperDisk, "helper", "off", true), disk(root, "root", "on", false), disk(data, "data", "off", false),
		"--cpus", fmt.Sprintf("boot=%d,nested=off", *cpus),
		"--memory", fmt.Sprintf("size=%dM,shared=on", guestMiB()),
		"--balloon", "size=0,free_page_reporting=on",
	); err != nil {
		return err
	}
	if err = v.dial(); err != nil {
		console, _ := os.ReadFile(v.path("console.log"))
		return fmt.Errorf("%w; console: %s", err, console[max(0, len(console)-2000):])
	}
	main := "exec sleep infinity"
	if loaded {
		main = "while [ ! -s /tmp/tree.py ]; do sleep 0.2; done; exec python3 /tmp/tree.py"
	}
	if err = v.client.Boot(ctx, guest.BootSpec{Main: guest.ProcessSpec{Argv: []string{"/bin/sh", "-c", main}, Env: guestEnv, Dir: "/workspace"}}); err != nil {
		return err
	}
	booted := time.Since(start)
	v.bootID, _, err = v.sh("cat /proc/sys/kernel/random/boot_id")
	if err != nil {
		return err
	}
	if loaded {
		if err = v.load(); err != nil {
			return err
		}
	}
	v.hits, _, _ = v.sh(guestDmesg)
	out("boot arm=%s vm=%s loaded=%t boot_ms=%s cpus=%d guest_mib=%d unit_max_mib=%d boot_id=%s pids=%q git_status_lines=%s dmesg_hits=%s %s",
		arm, name, loaded, ms(booted), *cpus, guestMiB(), unitMiB(), v.bootID, v.pids, v.status, v.hits, v.sample())
	return nil
}

// load gives the session 600 MiB in /dev/shm, the stamped process tree and
// a git checkout of 2000 files.
func (v *vm) load() error {
	steps := []struct{ script, arg string }{
		{`printf '%s' "$1" >/tmp/tree.py.tmp && mv /tmp/tree.py.tmp /tmp/tree.py`, guestTree},
		{"git init -q . && for i in $(seq 2000); do echo $i >f$i; done && git add -A && git -c user.name=gate -c user.email=gate@example.invalid commit -qm init && echo changed >f7", ""},
		{"for i in $(seq 600); do [ -s /dev/shm/ctl/pids ] && [ -s /dev/shm/ctl/done.2 ] && exit 0; sleep 0.1; done; exit 1", ""},
	}
	for _, s := range steps {
		if _, _, err := v.sh(s.script, s.arg); err != nil {
			return err
		}
	}
	var err error
	if v.sum, _, err = v.sh("head -c 629145600 /dev/urandom >/dev/shm/fill && sha256sum </dev/shm/fill"); err != nil {
		return err
	}
	if _, err = v.bump(""); err != nil {
		return err
	}
	v.pids, _, _ = v.sh("cat /dev/shm/ctl/pids")
	v.status, _, err = v.sh("git status --porcelain | wc -l")
	return err
}

// bump moves the tree to the next generation: each child compares every
// 4 KiB page of its 100 MiB with the generation that was saved and stamps
// the next. Blind stamps without reading first.
func (v *vm) bump(mode string) (time.Duration, error) {
	v.gen++
	got, took, err := v.sh(guestBump, strconv.Itoa(v.gen), mode)
	if err != nil {
		return took, err
	}
	if want := strings.TrimSpace(strings.Repeat(fmt.Sprintf("%d 0\n", v.gen), 3)); got != want {
		return took, fmt.Errorf("the tree's memory is wrong at generation %d: %q", v.gen, got)
	}
	return took, nil
}

type cg struct {
	current, peak, limit uint64
	stat, events         map[string]uint64
}

func (v *vm) sample() cg {
	num := func(name string) uint64 {
		data, _ := os.ReadFile(filepath.Join(v.cgroup, name))
		n, _ := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
		return n
	}
	c := cg{current: num("memory.current"), peak: num("memory.peak"), limit: num("memory.max")}
	data, _ := os.ReadFile(filepath.Join(v.cgroup, "memory.stat"))
	c.stat = fields(data)
	data, _ = os.ReadFile(filepath.Join(v.cgroup, "memory.events"))
	c.events = fields(data)
	return c
}

func (c cg) held() uint64 { return c.stat["anon"] + c.stat["shmem"] }

func (c cg) String() string {
	s := c.stat
	return fmt.Sprintf("anon_shmem=%s anon=%s shmem=%s file=%s active_file=%s inactive_file=%s file_mapped=%s current=%s peak=%s ev_max=%d ev_oom_kill=%d pgmajfault=%d",
		mib(c.held()), mib(s["anon"]), mib(s["shmem"]), mib(s["file"]), mib(s["active_file"]), mib(s["inactive_file"]), mib(s["file_mapped"]),
		mib(c.current), mib(c.peak), c.events["max"], c.events["oom_kill"], s["pgmajfault"])
}

type saved struct {
	report, snapshot, fsync time.Duration
	devWrote, chWrote       uint64
	alloc, size             uint64
	heldBefore              uint64
	cmp                     compared
}

func (s saved) String() string {
	return fmt.Sprintf("report_wait_ms=%s snapshot_ms=%s fsync_ms=%s dev_wrote_mib=%s ch_wrote_mib=%s file_alloc_mib=%s file_len_mib=%s held_before_mib=%s save_%s",
		ms(s.report), ms(s.snapshot), ms(s.fsync), mib(s.devWrote), mib(s.chWrote), mib(s.alloc), mib(s.size), mib(s.heldBefore), s.cmp)
}

func chWchar(pid int) uint64 {
	data, _ := os.ReadFile(fmt.Sprintf("/proc/%d/io", pid))
	return fields(data)["wchar"]
}

// save is the engine's save: sync, wait for free page reporting, sync,
// pause, snapshot, fsync, end the monitor. A VM woken copy-on-write keeps
// the file it runs from until the monitor is gone. Before the monitor ends
// the new memory file is compared with the paused guest's memory.
func (v *vm) save() (saved, error) {
	var s saved
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	start := time.Now()
	if err := v.client.Sync(ctx); err != nil {
		return s, err
	}
	held, _ := sysstats.CgroupWorkingSet(v.cgroup)
	for deadline := time.Now().Add(40 * time.Second); time.Now().Before(deadline); {
		time.Sleep(4 * time.Second)
		now, _ := sysstats.CgroupWorkingSet(v.cgroup)
		if held < now+16<<20 {
			break
		}
		held = now
	}
	if err := v.client.Sync(ctx); err != nil {
		return s, err
	}
	s.report = time.Since(start)
	s.heldBefore = v.sample().held()
	if err := v.api.call("PUT", "vm.pause", nil, nil); err != nil {
		return s, err
	}
	next := v.path("snapshot.next")
	_ = os.RemoveAll(next)
	if err := os.Mkdir(next, 0o700); err != nil {
		return s, err
	}
	pid := v.cmd.Process.Pid
	dev, wchar := written(), chWchar(pid)
	if *lift {
		_ = os.WriteFile(filepath.Join(v.cgroup, "memory.max"), []byte(strconv.FormatInt((unitMiB()+guestMiB())<<20, 10)), 0o644)
	}
	start = time.Now()
	err := v.api.call("PUT", "vm.snapshot", map[string]string{"destination_url": "file://" + next}, nil)
	s.snapshot = time.Since(start)
	_ = os.WriteFile(filepath.Join(v.cgroup, "memory.max"), []byte(strconv.FormatInt(unitMiB()<<20, 10)), 0o644)
	if err != nil {
		events, _ := os.ReadFile(filepath.Join(v.cgroup, "memory.events"))
		return s, fmt.Errorf("%w; memory.events=%q; monitor log: %s", err, strings.Join(strings.Fields(string(events)), " "), v.newLog())
	}
	start = time.Now()
	entries, _ := os.ReadDir(next)
	for _, name := range append([]string{""}, func() (names []string) {
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return names
	}()...) {
		f, openErr := os.Open(filepath.Join(next, name))
		if openErr != nil {
			return s, openErr
		}
		if err = errors.Join(f.Sync(), f.Close()); err != nil {
			return s, err
		}
	}
	s.fsync = time.Since(start)
	s.devWrote, s.chWrote = written()-dev, chWchar(pid)-wchar
	var st unix.Stat_t
	_ = unix.Stat(filepath.Join(next, "memory-ranges"), &st)
	s.alloc, s.size = uint64(st.Blocks)*512, uint64(st.Size)
	from := ""
	if v.woken {
		from = v.path("snapshot/memory-ranges")
	}
	s.cmp = compare(pid, from, filepath.Join(next, "memory-ranges"), 0)
	_ = v.client.Close()
	v.client = nil
	if err = v.api.call("PUT", "vmm.shutdown", nil, nil); err != nil {
		v.kill()
	}
	select {
	case <-v.exited:
	case <-time.After(20 * time.Second):
		v.kill()
	}
	if err = os.RemoveAll(v.path("snapshot")); err != nil {
		return s, err
	}
	return s, os.Rename(next, v.path("snapshot"))
}

type woke struct {
	resident                              float64
	paused, resumed, helper, first, total time.Duration
	privateMap, fellBack                  bool
	cmp                                   compared
	availMiB                              int64
}

func (w woke) String() string {
	return fmt.Sprintf("file_cached_pct=%.1f exec_to_paused_ms=%s paused_to_resumed_ms=%s resume_to_helper_ms=%s restore_ms=%s first_cmd_ms=%s private_map=%t fell_back=%t host_available_mib=%d",
		w.resident, ms(w.paused), ms(w.resumed-w.paused), ms(w.helper-w.resumed), ms(w.total), ms(w.first), w.privateMap, w.fellBack, w.availMiB)
}

// cached is the share of the file's pages the host's page cache holds.
func cached(path string) float64 {
	f, err := os.Open(path)
	if err != nil {
		return -1
	}
	defer func() { _ = f.Close() }()
	info, _ := f.Stat()
	mem, err := unix.Mmap(int(f.Fd()), 0, int(info.Size()), unix.PROT_READ, unix.MAP_SHARED)
	if err != nil {
		return -1
	}
	defer func() { _ = unix.Munmap(mem) }()
	vec := make([]byte, (len(mem)+page-1)/page)
	if _, _, errno := unix.Syscall(unix.SYS_MINCORE, uintptr(unsafe.Pointer(&mem[0])), uintptr(len(mem)), uintptr(unsafe.Pointer(&vec[0]))); errno != 0 {
		return -1
	}
	n := 0
	for _, b := range vec {
		n += int(b & 1)
	}
	return 100 * float64(n) / float64(len(vec))
}

func setShared(path string, shared bool) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var cfg map[string]any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err = dec.Decode(&cfg); err != nil {
		return err
	}
	cfg["memory"].(map[string]any)["shared"] = shared
	if data, err = json.Marshal(cfg); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// wake restores the saved VM and runs its first command. kind cold evicts
// the memory file from the host's page cache first, hot reads all of it in,
// warm leaves it as the save left it. inspect compares the restored, still
// paused guest with the file.
func (v *vm) wake(kind string, inspect bool) (woke, error) {
	var w woke
	snap := v.path("snapshot")
	file := filepath.Join(snap, "memory-ranges")
	f, err := os.Open(file)
	if err != nil {
		return w, err
	}
	switch kind {
	case "cold":
		err = unix.Fadvise(int(f.Fd()), 0, 0, unix.FADV_DONTNEED)
	case "hot":
		_, err = io.Copy(io.Discard, f)
	}
	_ = f.Close()
	if err != nil {
		return w, err
	}
	w.resident, w.availMiB = cached(file), availableMiB()
	cow := v.arm == "cow"
	t0 := time.Now()
	mode := ""
	if cow {
		if err = setShared(filepath.Join(snap, "config.json"), false); err != nil {
			return w, err
		}
		mode = cowMode
	}
	if err = v.launch("--api-socket", "path="+v.path("api.sock"), "--restore", "source_url=file://"+snap+mode); err != nil {
		return w, err
	}
	if err = v.waitState("Paused", 3*time.Minute); err != nil {
		return w, err
	}
	w.paused = time.Since(t0)
	maps, _ := os.ReadFile(fmt.Sprintf("/proc/%d/maps", v.cmd.Process.Pid))
	for line := range strings.SplitSeq(string(maps), "\n") {
		if f := strings.Fields(line); len(f) > 5 && strings.HasSuffix(f[5], "memory-ranges") && strings.HasSuffix(f[1], "p") {
			w.privateMap = true
		}
	}
	log := v.newLog()
	w.fellBack = strings.Contains(log, "falling back")
	if log != "" {
		out("chlog vm=%s at=restore %q", v.name, log)
	}
	if cow && (!w.privateMap || w.fellBack) {
		return w, errors.New("the restore was not copy-on-write")
	}
	v.woken = cow
	if inspect {
		from := ""
		if cow {
			from = file
		}
		// The hypervisor rewrites the guest's clock page on every restore.
		w.cmp = compare(v.cmd.Process.Pid, from, file, 1)
	}
	// The clock that times the wake skips the inspection.
	t0 = t0.Add(time.Since(t0) - w.paused)
	if err = v.api.call("PUT", "vm.resume", nil, nil); err != nil {
		return w, err
	}
	w.resumed = time.Since(t0)
	if err = v.dial(); err != nil {
		return w, err
	}
	w.helper = time.Since(t0)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err = v.client.SyncClock(ctx, time.Now()); err != nil {
		return w, err
	}
	w.total = time.Since(t0)
	if !cow {
		used := v.path("snapshot.used")
		if err = os.Rename(snap, used); err != nil {
			return w, err
		}
		go func() { _ = os.RemoveAll(used) }()
	}
	_, _, err = v.sh("true")
	w.first = time.Since(t0)
	return w, err
}

// state is what must survive a save and a wake unchanged.
func (v *vm) state() []string {
	var wrong []string
	if !v.loaded {
		if id, _, err := v.sh("cat /proc/sys/kernel/random/boot_id; pgrep -x sleep >/dev/null"); err != nil || id != v.bootID {
			wrong = append(wrong, fmt.Sprintf("boot id %q (%v), want %q", id, err, v.bootID))
		}
	} else {
		got, _, _ := v.sh("cat /proc/sys/kernel/random/boot_id /dev/shm/ctl/pids; a=$(cat /dev/shm/ctl/hb); sleep 1; b=$(cat /dev/shm/ctl/hb); [ $b -gt $a ] && echo beating || echo stopped; " +
			"for p in $(cat /dev/shm/ctl/pids); do cut -d' ' -f22 /proc/${p%:*}/stat; done | tr '\\n' ' '")
		var starts []string
		for p := range strings.FieldsSeq(v.pids) {
			_, s, _ := strings.Cut(p, ":")
			starts = append(starts, s)
		}
		if want := v.bootID + "\n" + v.pids + "\nbeating\n" + strings.Join(starts, " "); got != want {
			wrong = append(wrong, fmt.Sprintf("boot id, pids, heartbeat, start times %q, want %q", got, want))
		}
	}
	if hits, _, err := v.sh(guestDmesg); err != nil || hits != v.hits {
		lines, _, _ := v.sh("dmesg | grep -iE " + guestDmesgPattern + " | tail -6")
		wrong = append(wrong, fmt.Sprintf("dmesg hits %q (%v), want %q: %s", hits, err, v.hits, lines))
	}
	return wrong
}

type round struct {
	kind    string
	i       int
	idle    bool
	inspect bool
	blind   bool
	// light skips the working-set command and the write tail; before runs
	// in the guest ahead of the save.
	light  bool
	before func() error
}

func (r round) cache() string {
	for _, k := range []string{"cold", "hot"} {
		if strings.Contains(r.kind, k) {
			return k
		}
	}
	return "warm"
}

// run saves the VM, wakes it and checks it; false means the VM is lost.
func (v *vm) run(r round, tally *tally) bool {
	tag := fmt.Sprintf("arm=%s vm=%s kind=%s i=%d", v.arm, v.name, r.kind, r.i)
	fail := func(step string, err error) bool {
		tally.bad++
		out("round %s ok=false step=%q err=%q", tag, step, err)
		return false
	}
	if r.before != nil {
		if err := r.before(); err != nil {
			return fail("before", err)
		}
	}
	s, err := v.save()
	if log := v.newLog(); log != "" {
		out("chlog vm=%s at=save %q", v.name, log)
	}
	if err != nil {
		kernel, _ := exec.Command("sh", "-c", "dmesg | grep -E 'oom-kill|Out of memory|out of memory' | tail -4").CombinedOutput()
		out("savefail %s %s host_dmesg=%q", tag, s, kernel)
		return fail("save", err)
	}
	w, err := v.wake(r.cache(), r.inspect)
	if err != nil {
		out("wakefail %s %s %s", tag, s, w)
		return fail("wake", err)
	}
	atWake := v.sample()
	if r.idle {
		woken := time.Now()
		for _, at := range []time.Duration{5 * time.Second, 60 * time.Second} {
			time.Sleep(time.Until(woken.Add(at)))
			out("idle %s at_s=%d held_before_save_mib=%s %s", tag, int(at.Seconds()), mib(s.heldBefore), v.sample())
		}
	}
	var wrong []string
	var ws, tail time.Duration
	atWS, atTail := atWake, atWake
	if v.loaded && !r.light {
		var got string
		got, ws, err = v.sh("git status --porcelain | wc -l && sha256sum </dev/shm/fill")
		if err != nil {
			wrong = append(wrong, "working set: "+err.Error())
		} else if got != v.status+"\n"+v.sum {
			wrong = append(wrong, fmt.Sprintf("git status lines and sha256 %q, want %q", got, v.status+"\n"+v.sum))
		}
		atWS = v.sample()
		mode := ""
		if r.blind {
			mode = "blind"
		}
		if tail, err = v.bump(mode); err != nil {
			wrong = append(wrong, err.Error())
		}
		atTail = v.sample()
	}
	wrong = append(wrong, v.state()...)
	for _, c := range []compared{s.cmp, w.cmp} {
		if c.err != nil || c.differ > c.allowed {
			wrong = append(wrong, "page compare: "+c.String())
		}
	}
	ok := len(wrong) == 0
	if ok {
		tally.ok++
	} else {
		tally.bad++
	}
	out("round %s ok=%t %s %s working_set_cmd_ms=%s to_working_set_ms=%s tail_cmd_ms=%s wake_%s wrong=%q",
		tag, ok, s, w, ms(ws), ms(w.first+ws), ms(tail), w.cmp, strings.Join(wrong, "; "))
	out("mem %s at=wake %s", tag, atWake)
	if v.loaded && !r.light {
		out("mem %s at=working_set %s", tag, atWS)
		out("mem %s at=tail %s", tag, atTail)
	}
	return true
}

type tally struct{ ok, bad int }

// timed runs one arm on a loaded VM, replacing a VM that is lost.
func timed(arm string) {
	var t tally
	var v *vm
	boots := 0
	up := func() bool {
		if v != nil {
			v.destroy()
		}
		for boots < 4 {
			boots++
			var err error
			if v, err = boot(arm, fmt.Sprintf("%s%d", arm, boots), true); err != nil {
				out("bootfail arm=%s err=%q", arm, err)
			} else if v.run(round{kind: "first-cold"}, &t) {
				return true
			}
			if v != nil {
				v.destroy()
			}
		}
		v = nil
		return false
	}
	if !up() {
		out("total arm=%s gave up booting", arm)
		return
	}
	var plan []round
	for _, kind := range strings.Split(*kindsFlag, ",") {
		for i := range *rounds {
			plan = append(plan, round{kind: kind, i: i})
		}
	}
	for i := range *idleN {
		plan = append(plan, round{kind: "idle-cold", i: i, idle: true})
	}
	for i := range 3 {
		plan = append(plan, round{kind: "blind-cold", i: i, blind: true})
	}
	for i := range 2 {
		plan = append(plan, round{kind: "inspect-cold", i: i, inspect: true})
	}
	if arm == "cow" {
		for i := range *rounds {
			plan = append(plan, round{kind: "untouched-warm", i: i, light: true})
		}
		for i := range *rounds {
			plan = append(plan, round{kind: "change64-warm", i: i, light: true, before: func() error {
				var err error
				v.sum, _, err = v.sh("dd if=/dev/urandom of=/dev/shm/fill bs=1M count=64 seek=$1 conv=notrunc status=none && sha256sum </dev/shm/fill", strconv.Itoa(37*(i+1)%530))
				return err
			}})
		}
		plan = append(plan, round{kind: "final-cold"})
	}
	for _, r := range plan {
		if !v.run(r, &t) && !up() {
			break
		}
	}
	out("total arm=%s ok=%d bad=%d boots=%d", arm, t.ok, t.bad, boots)
	if v != nil {
		v.destroy()
	}
}

// saves measures the adopted shape's saves on fresh idle VMs: the first
// save, a save after an untouched wake, and saves after 64 MiB changed.
func saves() {
	var t tally
	for i := range *savesN {
		v, err := boot("cow", fmt.Sprintf("idle%d", i), false)
		if err != nil {
			out("bootfail arm=cow idle vm %d err=%q", i, err)
			if v != nil {
				v.destroy()
			}
			continue
		}
		change := func() error {
			_, _, shErr := v.sh("dd if=/dev/urandom of=/dev/shm/c64 bs=1M count=64 conv=notrunc status=none")
			return shErr
		}
		for _, r := range []round{
			{kind: "idle-first-cold", i: i}, {kind: "idle-untouched-cold", i: i},
			{kind: "idle-new64-cold", i: i, before: change}, {kind: "idle-rewrite64-cold", i: i, before: change},
			{kind: "idle-untouched2-warm", i: i, inspect: true},
		} {
			if !v.run(r, &t) {
				break
			}
		}
		v.destroy()
	}
	out("total phase=saves ok=%d bad=%d", t.ok, t.bad)
}

// hostCow times, in this process with no VM, how a page of a private file
// mapping becomes the process's own.
func hostCow() {
	const size = 300 << 20
	path := filepath.Join(*dir, "hostcow")
	defer func() { _ = os.Remove(path) }()
	if data, err := exec.Command("sh", "-c", "head -c 314572800 /dev/urandom >"+path+" && sync").CombinedOutput(); err != nil {
		out("hostcow err=%q %s", err, data)
		return
	}
	for _, mode := range []string{"read_then_write", "write_first"} {
		f, err := os.Open(path)
		if err != nil {
			return
		}
		mem, err := unix.Mmap(int(f.Fd()), 0, size, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_PRIVATE)
		_ = f.Close()
		if err != nil {
			return
		}
		var sum byte
		start := time.Now()
		for off := 0; off < size; off += page {
			if mode == "read_then_write" {
				sum += mem[off]
			}
			mem[off] = sum
		}
		took := time.Since(start)
		_ = unix.Munmap(mem)
		out("hostcow mode=%s pages=%d total_ms=%s us_per_page=%.2f", mode, size/page, ms(took), float64(took.Microseconds())/(size/page))
	}
}

func main() {
	flag.Parse()
	if os.Geteuid() != 0 || *dir == "" || *kernel == "" || *chBin == "" || *helperBin == "" {
		fmt.Fprintln(os.Stderr, "lazygate: run as root with -dir, -kernel, -ch and -helper")
		os.Exit(2)
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	go func() { s := <-sig; fatal("signal %v", s) }()
	for _, script := range []string{
		"hostname; grep -m1 'model name' /proc/cpuinfo; nproc; grep -E 'MemTotal|MemAvailable' /proc/meminfo; uname -r",
		*chBin + " --version; sha256sum " + *chBin + " " + *kernel,
		"findmnt -no SOURCE,FSTYPE,OPTIONS -T " + *dir + "; xfs_info " + *dir + " 2>/dev/null | grep -o 'reflink=[01]'",
		"cat /sys/kernel/mm/transparent_hugepage/enabled /sys/kernel/mm/transparent_hugepage/shmem_enabled",
	} {
		data, _ := exec.Command("sh", "-c", script).CombinedOutput()
		for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
			out("info %s", line)
		}
	}
	src, _ := exec.Command("findmnt", "-no", "SOURCE", "-T", *dir).Output()
	devStat = "/sys/class/block/" + filepath.Base(strings.TrimSpace(string(src))) + "/stat"
	guard()
	var err error
	if store, err = vmimage.Open(filepath.Join(*dir, "images"), *kernel, nil, -1); err != nil {
		fatal("%v", err)
	}
	if base, err = store.BaseDisk(context.Background(), *image); err != nil {
		fatal("%v", err)
	}
	out("info image=%s base=%s limit_mib=%d cpus=%d n=%d lift=%t", *image, base.ID, *limitMiB, *cpus, *rounds, *lift)
	arms := strings.Split(*armsFlag, ",")
	if slices.Contains(arms, "hostcow") {
		hostCow()
	}
	for _, arm := range []string{"copy", "cow"} {
		if slices.Contains(arms, arm) {
			timed(arm)
		}
	}
	if slices.Contains(arms, "saves") {
		saves()
	}
	out("done")
}
