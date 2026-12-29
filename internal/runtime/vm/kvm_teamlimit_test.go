//go:build kvm

package vm

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/sysstats"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/teamlimit"
	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// teamLimitEnv turns the team limit measurements on. They need a machine of
// their own with at least 8 CPUs and 8 GiB free, and take about 6 minutes.
const teamLimitEnv = "CLOUDFIELD_VM_TEST_TEAM_LIMIT"

// teamUnits starts each VM's unit in one team's slice.
type teamUnits struct {
	SystemdUnits
	slice string
}

func (u teamUnits) Start(ctx context.Context, name string, argv, properties []string) error {
	args := []string{"--unit=" + name, "--slice=" + u.slice, "--collect", "--quiet"}
	for _, p := range properties {
		args = append(args, "--property="+p)
	}
	return systemctl(ctx, "systemd-run", append(append(args, "--"), argv...)...)
}

type teamBench struct {
	e     *engine
	slice *teamslice.Manager
	key   teamkey.Key
	// dir is the team slice's control group.
	dir string
}

// teamLimitBench is kvmEngine with every VM in the slice of a made-up
// team. Once teamLimitEnv is set, anything it lacks fails the test: a
// measurement that did not run is not a pass.
func teamLimitBench(t *testing.T) *teamBench {
	t.Helper()
	if os.Getenv(teamLimitEnv) == "" {
		t.Skipf("set %s=1 on a machine of its own to measure team limits", teamLimitEnv)
	}
	dir, kernel, server := os.Getenv("CLOUDFIELD_VM_TEST_DIR"), os.Getenv("CLOUDFIELD_VM_TEST_KERNEL"), os.Getenv("CLOUDFIELD_VM_TEST_SERVER")
	if dir == "" || kernel == "" || server == "" {
		t.Fatal("CLOUDFIELD_VM_TEST_DIR, CLOUDFIELD_VM_TEST_KERNEL and CLOUDFIELD_VM_TEST_SERVER are not all set")
	}
	if _, err := os.Stat("/dev/kvm"); err != nil || os.Geteuid() != 0 {
		t.Fatalf("needs root and /dev/kvm: uid %d, %v", os.Geteuid(), err)
	}
	if _, err := AllowGuestHugePages(HugePagesDir); err != nil {
		t.Fatal(err)
	}
	images, err := vmimage.Open(filepath.Join(dir, "vm", "images"), kernel, nil, disk.NewLedger(nil, -1, 0))
	if err != nil {
		t.Fatal(err)
	}
	key, err := teamkey.Parse("tproofproof22")
	if err != nil {
		t.Fatal(err)
	}
	b := &teamBench{slice: teamslice.New(teamslice.Systemd{}), key: key}
	name, err := teamslice.Name(key)
	if err != nil {
		t.Fatal(err)
	}
	if b.dir, err = teamslice.Path("/sys/fs/cgroup", key); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if removeErr := b.slice.Remove(context.Background(), key); removeErr != nil {
			t.Errorf("remove the team slice: %v", removeErr)
		}
	})
	b.apply(t, teamlimit.Settings{}, teamlimit.Limits{})
	if _, err = os.Stat(filepath.Join(b.dir, "cpu.stat")); err != nil {
		t.Fatalf("the team slice has no control group with the cpu controller: %v", err)
	}
	b.e = newEngine(Config{DataDir: dir, Images: images, Monitor: []string{server, MonitorCommand}, Helper: server, ProgramUnit: localBinProgram, MinFreeDisk: -1}, teamUnits{slice: name}, dialHelper)
	// The engine looks for each unit right under the sessions' slice.
	b.e.cgroupRoot = t.TempDir()
	if err = os.Symlink(b.dir, filepath.Join(b.e.cgroupRoot, runtime.SessionSlice)); err != nil {
		t.Fatal(err)
	}
	return b
}

func (b *teamBench) apply(t *testing.T, s teamlimit.Settings, l teamlimit.Limits) {
	t.Helper()
	// Three sessions at half a core each.
	shape, err := s.Shape(1500, l)
	if err != nil {
		t.Fatal(err)
	}
	if err = b.slice.Apply(t.Context(), b.key, shape); err != nil {
		t.Fatalf("apply %+v to the team slice: %v", shape, err)
	}
}

// vm boots a session VM in the team's slice with the test binary in it.
func (b *teamBench) vm(t *testing.T, key string, cpus float64, memory int64) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.e.destroy(context.Background(), key) })
	spec := runtime.Spec{
		Image: "docker.io/library/ubuntu:24.04", CreationKey: key, Command: []string{"/bin/sh", "-c", "exec sleep infinity"},
		Env: map[string]string{"CLOUDFIELD_RUN_ID": key}, CPULimit: cpus, MemoryLimitBytes: memory,
		Mounts: []runtime.Mount{{HostPath: self, ContainerPath: "/opt/cloudfield-vmtest", ReadOnly: true}},
	}
	if _, err = b.e.create(t.Context(), key, spec, options{Kind: vmkind.Session}); err != nil {
		t.Fatal(err)
	}
	if err = b.e.start(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(b.unitDir(key)); err != nil {
		t.Fatalf("VM %s did not start in the team slice: %v", key, err)
	}
}

func (b *teamBench) unitDir(key string) string { return filepath.Join(b.dir, unitName(key)) }

func (b *teamBench) usage(t *testing.T) teamslice.Usage {
	t.Helper()
	u, err := b.slice.Usage(b.key)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// background runs script in key's guest until the test ends.
func (b *teamBench) background(t *testing.T, key, script string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.Cleanup(func() {
		cancel()
		<-done
	})
	go func() {
		defer close(done)
		_, _, _, _ = b.e.exec(ctx, key, []string{"/bin/sh", "-c", script}, "")
	}()
}

const checkTeamLoad = `check_load() {
	for pid do
		read -r _ _ state parent rest <"/proc/$pid/stat" || return 1
		[ "$state" = R ] && [ "$parent" = "$$" ] || return 1
	done
}`

func TestTeamLoadRejectsAStoppedWorker(t *testing.T) {
	script := checkTeamLoad + `
set -e
while :; do :; done &
first=$!
while :; do :; done &
second=$!
trap 'kill -KILL "$first" "$second"' EXIT
check_load "$first" "$second"
kill -STOP "$second"
while read -r _ _ state rest <"/proc/$second/stat"; do
	[ "$state" = T ] && break
done
[ "$state" = T ]
if check_load "$first" "$second"; then
	echo "accepted a stopped worker"
	exit 1
fi`
	out, err := exec.CommandContext(t.Context(), "timeout", "5", "sh", "-c", script).CombinedOutput()
	if err != nil {
		t.Fatalf("check guest load: %v: %s", err, out)
	}
}

// busy starts one spin loop per guest CPU and returns a check that the
// same processes are still running after the measurement.
func (b *teamBench) busy(t *testing.T, key string, vcpus int) func() {
	t.Helper()
	script := fmt.Sprintf(checkTeamLoad+`
set -e
while [ "$#" -lt %d ]; do
	while :; do :; done &
	set -- "$@" "$!"
done
check_load "$@"
echo load-ready
read -r line
check_load "$@"
echo load-alive
wait`, vcpus)
	att, err := b.e.execTTY(t.Context(), key, []string{"/bin/sh", "-c", script}, "", 80, 24)
	if err != nil {
		t.Fatalf("start load in %s: %v", key, err)
	}
	t.Cleanup(func() { _ = att.Close() })
	readUntil(t, att, "load-ready")
	return func() {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), echoLimit)
		defer cancel()
		if _, writeErr := att.Stdin().(runtime.ContextWriter).WriteContext(ctx, []byte("\n")); writeErr != nil {
			t.Fatalf("check load in %s: %v", key, writeErr)
		}
		readUntil(t, att, "load-alive")
	}
}

var stallReport = regexp.MustCompile(`(?i)rcu.*stall|soft lockup|blocked for more than`)

// stallReports counts the stall reports in key's guest kernel log.
func (b *teamBench) stallReports(t *testing.T, key string) int {
	t.Helper()
	out, code := vmRun(t, b.e, key, "dmesg")
	if code != 0 || out == "" {
		t.Fatalf("cannot read the kernel log of %s: dmesg exited %d with %d bytes", key, code, len(out))
	}
	return len(stallReport.FindAllString(out, -1))
}

// echoLine types lines into a terminal of a guest and times their echo.
type echoLine struct {
	key   string
	att   runtime.Attachment
	lines chan string
}

func (b *teamBench) echo(t *testing.T, key string) *echoLine {
	t.Helper()
	att, err := b.e.execTTY(t.Context(), key, []string{"/bin/cat"}, "", 80, 24)
	if err != nil {
		t.Fatalf("open a terminal in %s: %v", key, err)
	}
	t.Cleanup(func() { _ = att.Close() })
	p := &echoLine{key: key, att: att, lines: make(chan string, 1024)}
	go func() {
		defer close(p.lines)
		sc := bufio.NewScanner(att.Stdout())
		for sc.Scan() {
			p.lines <- sc.Text()
		}
	}()
	return p
}

type echoTimes struct {
	took    []time.Duration
	missing int
	err     error
}

func (r echoTimes) p95() time.Duration {
	sorted := slices.Sorted(slices.Values(r.took))
	return sorted[(len(sorted)*95+99)/100-1]
}

func (r echoTimes) summary() string {
	loss := fmt.Sprintf("lost %d/%d", r.missing, len(r.took)+r.missing)
	if len(r.took) == 0 {
		return loss
	}
	return fmt.Sprintf("%s, p95 %s, longest %s", loss, r.p95(), slices.Max(r.took))
}

// echoLimit is how long an echo may take before it counts as missing.
const echoLimit = 5 * time.Second

// run types a line every 200 ms until ctx ends.
func (p *echoLine) run(ctx context.Context) (r echoTimes) {
	for n := 0; ctx.Err() == nil; n++ {
		// The terminal echoes the line and cat prints it again: what is
		// left of the line before is not this one's echo.
		for len(p.lines) > 0 {
			<-p.lines
		}
		token := fmt.Sprintf("echo%06d", n)
		start := time.Now()
		// A line sent just before the sample ends still gets its full deadline.
		lineCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), echoLimit)
		if _, err := p.att.Stdin().(runtime.ContextWriter).WriteContext(lineCtx, []byte(token+"\n")); err != nil {
			cancel()
			r.err = fmt.Errorf("type into %s: %w", p.key, err)
			return r
		}
	wait:
		for {
			select {
			case line, ok := <-p.lines:
				if !ok {
					cancel()
					r.err = fmt.Errorf("the terminal of %s closed", p.key)
					return r
				}
				if strings.Contains(line, token) {
					r.took = append(r.took, time.Since(start))
					break wait
				}
			case <-lineCtx.Done():
				r.missing++
				break wait
			}
		}
		cancel()
		time.Sleep(200 * time.Millisecond)
	}
	return r
}

// sample types into every guest for d and returns the cores the slice used
// meanwhile, with its counters before and after.
func (b *teamBench) sample(t *testing.T, phase string, echoes []*echoLine, d time.Duration) (cores float64, times []echoTimes, before, after sysstats.CgroupCPUStat) {
	t.Helper()
	units := make([]unitCPU, len(echoes))
	for i, p := range echoes {
		units[i] = readUnitCPU(b.unitDir(p.key))
	}
	ctx, cancel := context.WithTimeout(t.Context(), d)
	defer cancel()
	times = make([]echoTimes, len(echoes))
	var wg sync.WaitGroup
	for i, p := range echoes {
		wg.Go(func() { times[i] = p.run(ctx) })
	}
	before = b.usage(t).CPU
	start := time.Now()
	<-ctx.Done()
	after = b.usage(t).CPU
	elapsed := time.Since(start)
	for i, p := range echoes {
		t.Logf("%s %s window %s: %s", phase, p.key, d, units[i].comparison(readUnitCPU(b.unitDir(p.key))))
	}
	wg.Wait()
	for i, r := range times {
		t.Logf("%s %s echoes: %s", phase, echoes[i].key, r.summary())
	}
	for i, r := range times {
		if r.err != nil {
			t.Fatal(r.err)
		}
		if len(r.took) < 20 {
			t.Fatalf("only %d echoes from %s in %s: too few to measure", len(r.took), echoes[i].key, d)
		}
	}
	return float64(after.UsageUsec-before.UsageUsec) / 1e6 / elapsed.Seconds(), times, before, after
}

// TestKVMTeamQuotaHoldsThreeBusyVMsWithoutAStall measures a CPU quota on a
// team's slice that is under the vCPUs of the VMs in it: three VMs of 4
// vCPUs, all busy, under a quota of 4 cores with a 10 ms period. Over 60 s
// the slice uses 4.0 cores within 0.2, each guest's typing echo is under
// 50 ms slower at the 95th percentile than idle, none is missing or takes
// a second, and no guest kernel reports a stall.
func TestKVMTeamQuotaHoldsThreeBusyVMsWithoutAStall(t *testing.T) {
	const (
		limit     = 4
		vcpus     = 4
		window    = 60 * time.Second
		tolerance = 0.2
		added     = 50 * time.Millisecond
		// A guest whose echo takes this long was stopped as a whole.
		stalled = time.Second
	)
	b := teamLimitBench(t)
	keys := []string{"run-teamquota-a", "run-teamquota-b", "run-teamquota-c"}
	var echoes []*echoLine
	for _, key := range keys {
		b.vm(t, key, vcpus, 1<<30)
		echoes = append(echoes, b.echo(t, key))
	}

	_, idle, _, _ := b.sample(t, "idle", echoes, window)
	stallsBefore := make([]int, len(keys))
	var checkLoad []func()
	for i, key := range keys {
		if idle[i].missing > 0 {
			t.Fatalf("%s lost %d echoes while idle with no quota: the machine cannot measure this", key, idle[i].missing)
		}
		stallsBefore[i] = b.stallReports(t, key)
		checkLoad = append(checkLoad, b.busy(t, key, vcpus))
	}

	free, _, _, _ := b.sample(t, "uncapped", echoes, 10*time.Second)
	if free < limit+1 {
		t.Fatalf("three busy VMs used %.2f cores with no quota: the machine cannot show a quota of %d holding them", free, limit)
	}
	t.Logf("no quota: %.2f cores", free)

	settings := teamlimit.Settings{CPUQuota: true, HeldAfter: 30 * time.Second, HeldGap: 20 * time.Second}
	milli, err := teamlimit.MilliCores(limit)
	if err != nil {
		t.Fatal(err)
	}
	b.apply(t, settings, teamlimit.Limits{CPUMilliCores: milli})
	if got := strings.TrimSpace(string(mustRead(t, filepath.Join(b.dir, "cpu.max")))); got != "40000 10000" {
		t.Fatalf("the slice's cpu.max is %q; want 40000 10000, 4 cores in a 10 ms period", got)
	}
	time.Sleep(5 * time.Second)

	var held teamlimit.Held
	held.Observe(time.Now(), b.usage(t).CPU, settings)
	var states []teamlimit.HeldState
	var readErr error
	stop := make(chan struct{})
	observed := make(chan struct{})
	go func() {
		defer close(observed)
		tick := time.NewTicker(10 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case now := <-tick.C:
				u, usageErr := b.slice.Usage(b.key)
				if usageErr != nil {
					readErr = usageErr
					return
				}
				states = append(states, held.Observe(now, u.CPU, settings))
			}
		}
	}()
	stopReading := sync.OnceFunc(func() {
		close(stop)
		<-observed
	})
	defer stopReading()
	cores, busy, before, after := b.sample(t, "quota", echoes, window)
	stopReading()
	if readErr != nil {
		t.Fatalf("read quota counters: %v", readErr)
	}
	for _, check := range checkLoad {
		check()
	}

	t.Logf("quota %d: %.2f cores over %s, throttled in %d of %d periods for %d ms", limit, cores, window,
		after.Throttled-before.Throttled, after.Periods-before.Periods, (after.ThrottledUsec-before.ThrottledUsec)/1000)
	if cores < limit-tolerance || cores > limit+tolerance {
		t.Errorf("the slice used %.2f cores; want %d within %.1f", cores, limit, tolerance)
	}
	if after.Throttled == before.Throttled {
		t.Error("the quota never held the slice back: nothing was measured")
	}
	for i, key := range keys {
		was, is, longest := idle[i].p95(), busy[i].p95(), slices.Max(busy[i].took)
		t.Logf("%s echo p95: idle %s, busy %s, longest %s, %d of %d missing", key, was, is, longest, busy[i].missing, busy[i].missing+len(busy[i].took))
		if is-was >= added {
			t.Errorf("%s: echo p95 is %s slower under the quota; want under %s", key, is-was, added)
		}
		if busy[i].missing > 0 || longest >= stalled {
			t.Errorf("%s stalled: %d echoes missing, the longest took %s", key, busy[i].missing, longest)
		}
		if n := b.stallReports(t, key) - stallsBefore[i]; n != 0 {
			t.Errorf("%s: its kernel reported %d stalls", key, n)
		}
	}
	tells := 0
	for i, st := range states {
		if !st.Held {
			t.Errorf("reading %d of the held signal: not held, with the slice at its quota", i+1)
		}
		if st.Tell {
			tells++
		}
	}
	if len(states) < 5 || tells != 1 {
		t.Errorf("the held signal told %d times in %d readings; want once, after %s", tells, len(states), settings.HeldAfter)
	}
}

// eventCount is the value of key in a control group events file or
// /proc/vmstat.
func eventCount(t *testing.T, path, key string) uint64 {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if v, ok := strings.CutPrefix(line, key+" "); ok {
			return parseUint(t, v)
		}
	}
	t.Fatalf("%s has no %s", path, key)
	return 0
}

// TestKVMTeamMemoryGuardStopsTheLongestPausedBeforeTheCap fills a team's
// slice towards a hard memory cap while two of its VMs are paused. The
// guard, acting at 90% of the cap, stops the longest paused, then the
// other, then freezes the VM that grows. The kernel ends nothing for
// memory, in the slice or on the machine, and the VM stopped first starts
// again on its disks.
func TestKVMTeamMemoryGuardStopsTheLongestPausedBeforeTheCap(t *testing.T) {
	const (
		paused1, paused2, grower = "run-teammem-a", "run-teammem-b", "run-teammem-c"
		heldBytes                = 512 << 20
		room                     = 768 << 20
	)
	b := teamLimitBench(t)
	hold := func(bytes int) string {
		return fmt.Sprintf("CLOUDFIELD_VM_TEST_HOLD_NOW=%d exec /opt/cloudfield-vmtest -test.run '^TestKVMHoldNow$'", bytes)
	}
	workingSet := func(key string) uint64 {
		t.Helper()
		n, err := sysstats.CgroupWorkingSet(b.unitDir(key))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	pausedSince := map[string]time.Time{}
	for _, key := range []string{paused1, paused2} {
		b.vm(t, key, 1, 2<<30)
		if out, code := vmRun(t, b.e, key, "echo kept-"+key+" > /var/tmp/marker && sync"); code != 0 {
			t.Fatalf("write the marker in %s: %d %s", key, code, out)
		}
		start := workingSet(key)
		b.background(t, key, hold(heldBytes))
		deadline := time.Now().Add(time.Minute)
		for workingSet(key) < start+heldBytes*9/10 {
			if time.Now().After(deadline) {
				t.Fatalf("%s holds %d bytes a minute after it was to take %d more than %d", key, workingSet(key), heldBytes, start)
			}
			time.Sleep(200 * time.Millisecond)
		}
		if err := b.e.pause(t.Context(), key); err != nil {
			t.Fatal(err)
		}
		pausedSince[key] = time.Now()
		time.Sleep(2 * time.Second)
	}
	b.vm(t, grower, 1, 4<<30)

	settings := teamlimit.Settings{MemoryCap: true, GuardPercent: 90}
	limits := teamlimit.Limits{MemoryBytes: int64(b.usage(t).MemoryBytes) + room}
	b.apply(t, settings, limits)
	if got := strings.TrimSpace(string(mustRead(t, filepath.Join(b.dir, "memory.max")))); got != fmt.Sprint(limits.MemoryBytes) {
		t.Fatalf("the slice's memory.max is %s; want %d", got, limits.MemoryBytes)
	}
	events := filepath.Join(b.dir, "memory.events")
	killedBefore, hostKilledBefore, atCapBefore := eventCount(t, events, "oom_kill"), eventCount(t, "/proc/vmstat", "oom_kill"), eventCount(t, events, "max")

	// 16 MiB twice a second, to more than the cap has room for even after
	// both paused VMs are gone.
	b.background(t, grower, "n=0; while [ $n -lt 200 ]; do n=$((n+1)); "+strings.Replace(hold(16<<20), "exec ", "", 1)+" >/dev/null 2>&1 & sleep 0.5; done; wait")

	vms := &teamMemoryVMs{t: t, b: b, grower: grower, pausedSince: pausedSince}
	guard := &teamlimit.CapGuard{Settings: settings, Slice: b.slice, VMs: vms}
	if err := guard.AfterCap(t.Context(), b.key, limits.MemoryBytes); err != nil {
		t.Fatal(err)
	}
	var peak uint64
	deadline := time.Now().Add(4 * time.Minute)
	for len(vms.frozen) == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("the guard froze nothing in 4 minutes: stopped %v, the slice peaked at %d of %d bytes", vms.stopped, peak, limits.MemoryBytes)
		}
		time.Sleep(250 * time.Millisecond)
		peak = max(peak, b.usage(t).MemoryBytes)
		if err := guard.Check(t.Context(), b.key); err != nil {
			if !errors.Is(err, teamlimit.ErrPending) {
				t.Fatal(err)
			}
			t.Log(err)
		}
	}
	stopped := vms.stopped
	// A frozen VM takes no more: the slice stays where the guard left it.
	time.Sleep(5 * time.Second)
	held := b.usage(t).MemoryBytes
	t.Logf("the slice peaked at %d and holds %d of %d bytes; it reached the cap %d times", peak, held, limits.MemoryBytes, eventCount(t, events, "max")-atCapBefore)

	if !slices.Equal(stopped, []string{paused1, paused2}) {
		t.Errorf("the guard stopped %v; want %s, paused longest, then %s", stopped, paused1, paused2)
	}
	if !slices.Equal(vms.frozen, []string{grower}) {
		t.Errorf("the guard froze %v; want only %s, the VM that grew", vms.frozen, grower)
	}
	if held > uint64(limits.MemoryBytes) {
		t.Errorf("the slice holds %d bytes, above its cap of %d", held, limits.MemoryBytes)
	}
	if n := eventCount(t, events, "oom_kill") - killedBefore; n != 0 {
		t.Errorf("the kernel ended %d processes of the slice for memory", n)
	}
	if n := eventCount(t, "/proc/vmstat", "oom_kill") - hostKilledBefore; n != 0 {
		t.Errorf("the kernel ended %d processes on the machine for memory", n)
	}
	for _, key := range stopped {
		if info, err := b.e.inspect(t.Context(), key); err != nil || !info.Exited {
			t.Errorf("stopped VM %s inspects as %+v, %v", key, info, err)
		}
	}

	if err := guard.BeforeCap(t.Context(), b.key, 0); err != nil {
		t.Fatal(err)
	}
	if !b.e.frozen(grower) {
		t.Fatalf("%s thawed before the cap was lifted", grower)
	}
	b.apply(t, teamlimit.Settings{}, teamlimit.Limits{})
	if err := guard.AfterCap(t.Context(), b.key, 0); err != nil {
		t.Fatal(err)
	}
	if b.e.frozen(grower) {
		t.Fatalf("%s is still frozen after the cap was lifted", grower)
	}
	if out, code := vmRun(t, b.e, grower, "true"); code != 0 {
		t.Errorf("the VM that was frozen does not answer after its thaw: %d %s", code, out)
	}
	if err := b.e.start(t.Context(), paused1); err != nil {
		t.Fatalf("start the VM the guard stopped first: %v", err)
	}
	if out, code := vmRun(t, b.e, paused1, "cat /var/tmp/marker"); code != 0 || strings.TrimSpace(out) != "kept-"+paused1 {
		t.Errorf("the VM stopped first came back with %q (%d) on its disk; want kept-%s", out, code, paused1)
	}
}

// teamMemoryVMs is the team's VMs as the memory test knows them, acted on
// through the engine.
type teamMemoryVMs struct {
	t           *testing.T
	b           *teamBench
	grower      string
	pausedSince map[string]time.Time
	stopped     []string
	frozen      []string
}

func (v *teamMemoryVMs) List(context.Context, teamkey.Key) ([]teamslice.VM, error) {
	held, err := sysstats.CgroupWorkingSet(v.b.unitDir(v.grower))
	if err != nil {
		return nil, err
	}
	vms := []teamslice.VM{{Team: v.b.key, ID: v.grower, State: teamslice.AwakeWorking, MemoryBytes: held}}
	for key, since := range v.pausedSince {
		if !slices.Contains(v.stopped, key) {
			vms = append(vms, teamslice.VM{Team: v.b.key, ID: key, State: teamslice.Paused, PausedSince: since})
		}
	}
	return vms, nil
}

func (v *teamMemoryVMs) Stop(ctx context.Context, _ teamkey.Key, vm teamslice.VM) error {
	if err := v.b.e.stop(ctx, vm.ID, 2*time.Second); err != nil {
		return err
	}
	v.stopped = append(v.stopped, vm.ID)
	return nil
}

func (v *teamMemoryVMs) Freeze(_ context.Context, _ teamkey.Key, vm teamslice.VM) error {
	if ok, err := v.b.e.freeze(vm.ID); err != nil || !ok {
		return fmt.Errorf("freeze %s: %v, %w", vm.ID, ok, err)
	}
	v.frozen = append(v.frozen, vm.ID)
	return nil
}

func (v *teamMemoryVMs) Thaw(_ context.Context, _ teamkey.Key, id string) error {
	return v.b.e.thaw(id)
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
