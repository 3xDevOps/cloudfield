//go:build kvm

package scheduler

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
)

// TestKVMIdleSessionHaltsInMemoryAndWakesAtOnce puts an Enhanced session in
// a real VM to sleep through the sleep sweep, which halts it in memory, and
// wakes it as a port forward and as a message do. Each wake must leave the
// guest's boot, the agent's process and this server's session with the
// agent as they were, and the guest's clock right. CLOUDFIELD_VM_TEST_HALT_HOLD
// sets how long the first halt lasts (default 10s). The session's checkout
// is a virtio-fs share here, which no save takes, so the save of a halted
// VM is TestKVMHaltedVMSavesAsItStandsAndWakes in the VM runtime.
func TestKVMIdleSessionHaltsInMemoryAndWakesAtOnce(t *testing.T) {
	hold := 10 * time.Second
	if v := os.Getenv("CLOUDFIELD_VM_TEST_HALT_HOLD"); v != "" {
		var err error
		if hold, err = time.ParseDuration(v); err != nil {
			t.Fatal(err)
		}
	}
	e, run, cid := kvmEnhancedSession(t, func(cfg *Config) {
		cfg.VMSleepAfter, cfg.VMUnloadAfter = 2*time.Second, time.Hour
	})
	vms := e.cfg.Runtime.(*vm.Runtime)
	agent := e.sched.acp.session(run.ID)
	guest := func(script string) string {
		t.Helper()
		code, stdout, stderr, err := vms.Exec(t.Context(), cid, []string{"/bin/sh", "-c", script}, "")
		if err != nil || code != 0 {
			t.Fatalf("%s: exit %d, %v: %s", script, code, err, stderr)
		}
		return strings.TrimSpace(stdout)
	}
	// The guest's boot and the agent's process.
	const identity = `cat /proc/sys/kernel/random/boot_id; for p in /proc/[0-9]*; do [ "$(cat "$p/comm" 2>/dev/null)" != acp-mock ] || echo "${p#/proc/}"; done`
	before := guest(identity)
	if len(strings.Fields(before)) != 2 {
		t.Fatalf("the guest's boot and its one agent read %q", before)
	}
	held := func() uint64 {
		t.Helper()
		use, err := vms.MemoryUse(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return use[cid]
	}
	halt := func() {
		t.Helper()
		e.sleepRun(t, run.ID)
		if state := e.sched.Sleep(run.ID); !state.InMemory || !vms.Halted(t.Context(), cid) {
			t.Fatalf("the idle session is %+v, its VM halted %v; want it asleep and halted in memory", state, vms.Halted(t.Context(), cid))
		}
	}
	same := func(when string) {
		t.Helper()
		if got := guest(identity); got != before {
			t.Fatalf("%s the guest's boot and agent are %q, were %q", when, got, before)
		}
	}

	uptime := func() time.Duration {
		t.Helper()
		seconds, err := strconv.ParseFloat(guest("cut -d' ' -f1 /proc/uptime"), 64)
		if err != nil {
			t.Fatal(err)
		}
		return time.Duration(seconds * float64(time.Second))
	}
	var woke, ran []time.Duration
	for i := range 6 {
		up, at := uptime(), time.Now()
		halt()
		wait, memory := time.Second, held()
		if i == 0 {
			wait = hold
		}
		time.Sleep(wait)
		after := held()
		start := time.Now()
		release, err := e.sched.HoldRunAwake(t.Context(), run.ID)
		wake := time.Since(start)
		if err != nil {
			t.Fatalf("wake %d: %v", i, err)
		}
		if code, _, stderr, execErr := vms.Exec(t.Context(), cid, []string{"/bin/true"}, ""); execErr != nil || code != 0 {
			t.Fatalf("a command after wake %d: exit %d, %v: %s", i, code, execErr, stderr)
		}
		done := time.Since(start)
		nanos, err := strconv.ParseInt(guest("date +%s%N"), 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		skew := time.Until(time.Unix(0, nanos))
		if skew.Abs() > 500*time.Millisecond {
			t.Fatalf("after %s halted the guest's clock is %s off the host's", wait, skew)
		}
		if i == 0 {
			t.Logf("over %s of host time, %s of them halted, the guest's uptime advanced %s", time.Since(at).Round(time.Millisecond), wait, uptime()-up)
		}
		same("after wake " + strconv.Itoa(i))
		if e.sched.acp.session(run.ID) != agent {
			t.Fatalf("wake %d reattached to the agent", i)
		}
		release()
		woke, ran = append(woke, wake), append(ran, done)
		t.Logf("halted %s holding %d bytes (%d before): woke in %s, a command had run after %s, guest clock %s off", wait, after, memory, wake, done, skew)
	}
	slices.Sort(woke)
	slices.Sort(ran)
	t.Logf("wake of a halted session, %d wakes: %s to %s, median %s; to a command having run: %s to %s, median %s",
		len(woke), woke[0], woke[len(woke)-1], woke[len(woke)/2], ran[0], ran[len(ran)-1], ran[len(ran)/2])

	halt()
	start := time.Now()
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "to the halted session"}, false, nil); err != nil {
		t.Fatalf("a prompt to the halted session: %v", err)
	}
	accepted := time.Since(start)
	waitItems(t, e.sched, run.ID, "the turn after the halt", turnEnded("end_turn", 2))
	t.Logf("a prompt to the halted session was accepted in %s and its turn had ended after %s", accepted, time.Since(start))
	if e.sched.acp.session(run.ID) != agent {
		t.Fatal("the prompt's wake reattached to the agent")
	}

	trouble := regexp.MustCompile(`rcu.*stall|soft lockup|Kernel panic|BUG:`)
	logs := 0
	err := filepath.WalkDir(os.Getenv("CLOUDFIELD_VM_TEST_DIR"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasPrefix(d.Name(), "console.log") {
			return err
		}
		logs++
		data, err := os.ReadFile(path)
		if line := trouble.Find(data); line != nil {
			t.Errorf("%s: the guest kernel logged %q", path, line)
		}
		return err
	})
	if err != nil || logs == 0 {
		t.Fatalf("read the guest's console log: %d files, %v", logs, err)
	}
}

// TestKVMBrakeLeavesAHaltedVMsMonitorAnswering halts an idle session's real
// VM between two checks of the memory brake, the second on a host short of
// memory, and asks for the VM's git service as the Changes and Files views
// do. The brake must leave the VM thawed, so the answer, that the VM does
// not run, comes at once and the views read the last recorded snapshot.
func TestKVMBrakeLeavesAHaltedVMsMonitorAnswering(t *testing.T) {
	var short atomic.Bool
	e, run, cid := kvmEnhancedSession(t, func(cfg *Config) {
		cfg.VMSleepAfter, cfg.VMUnloadAfter = 2*time.Second, time.Hour
		cfg.hostMemory = func() (total, available uint64, err error) {
			if short.Load() {
				return 32 << 30, 3 << 30, nil
			}
			return 32 << 30, 24 << 30, nil
		}
	})
	vms := e.cfg.Runtime.(*vm.Runtime)
	e.sched.brakeVMMemory(t.Context(), vms)
	e.sleepRun(t, run.ID)
	if !vms.Halted(t.Context(), cid) {
		t.Fatal("the idle session's VM is not halted")
	}
	short.Store(true)
	for range 2 {
		e.sched.brakeVMMemory(t.Context(), vms)
	}
	if frozen := vms.Frozen(); len(frozen) != 0 {
		t.Errorf("the brake left %v frozen, want the halted VM thawed", frozen)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	start := time.Now()
	_, err := vms.Git(ctx, run.ID)
	if took := time.Since(start); !errors.Is(err, guest.ErrVMNotRunning) || took > 5*time.Second {
		t.Fatalf("the halted VM's git service answered %v after %s; want at once that the VM does not run", err, took)
	}
	t.Logf("the git service of the halted VM said after %s that the VM does not run", time.Since(start))

	short.Store(false)
	release, err := e.sched.HoldRunAwake(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("wake: %v", err)
	}
	defer release()
	if code, _, stderr, execErr := vms.Exec(t.Context(), cid, []string{"/bin/true"}, ""); execErr != nil || code != 0 {
		t.Fatalf("a command after the wake: exit %d, %v: %s", code, execErr, stderr)
	}
}
