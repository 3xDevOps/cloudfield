package helper

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// pidGroup stands in for a command's cgroup, which these tests cannot make
// because they do not run as root: it is the process group whose leader
// wrote its PID to file, and holds nothing while that file is missing. A
// process that leaves the group is out of it, which a cgroup does not
// allow; the VM test (TestKVMHelperCommandStop) has the real one.
func pidGroup(owner *slot, file string) *commandGroup {
	leader := func() int {
		data, _ := os.ReadFile(file)
		pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
		return pid
	}
	return &commandGroup{
		owner: owner,
		kill: func() error {
			if pid := leader(); pid > 0 {
				if err := unix.Kill(-pid, unix.SIGKILL); !errors.Is(err, unix.ESRCH) {
					return err
				}
			}
			return nil
		},
		populated: func() (bool, error) {
			pid := leader()
			return pid > 0 && unix.Kill(-pid, 0) == nil, nil
		},
		remove: func() error { return nil },
	}
}

// commandRuns numbers the IDs of these tests' processes. The package's
// tests share one process table, which keeps a used ID, and a test can run
// more than once in a process.
var commandRuns atomic.Uint64

func commandID(t *testing.T, name string) string {
	return t.Name() + "/" + name + "/" + strconv.FormatUint(commandRuns.Add(1), 10)
}

// startCommand starts a shell in the test's process table that writes its
// PID to the file pid of its working directory and runs script. With an
// owner it is that helper's command in a group of its own. It returns once
// the PID is written.
func startCommand(t *testing.T, id string, owner *slot, script string) (*process, string) {
	t.Helper()
	startReaper.Do(func() { go reapForever(testProcs) })
	dir := t.TempDir()
	spec := spawnSpec{ProcessSpec: guest.ProcessSpec{
		ID: commandID(t, id), User: self, Dir: dir, Argv: []string{"sh", "-c", "echo $$ > pid; " + script}, Env: []string{"PATH=" + os.Getenv("PATH")},
	}}
	if owner != nil {
		spec.owner, spec.group = owner, pidGroup(owner, filepath.Join(dir, "pid"))
	}
	p, err := testProcs.spawn(spec)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Kill(-p.pid, unix.SIGKILL) })
	written(t, dir, "pid")
	return p, dir
}

// written waits for the files names in dir and returns the PIDs they hold.
func written(t *testing.T, dir string, names ...string) []int {
	t.Helper()
	pids := make([]int, len(names))
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		missing := ""
		for i, name := range names {
			data, _ := os.ReadFile(filepath.Join(dir, name))
			if pids[i], _ = strconv.Atoi(strings.TrimSpace(string(data))); pids[i] == 0 {
				missing = name
			}
		}
		if missing == "" {
			return pids
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s was never written in %s", missing, dir)
		}
	}
}

// runs reports whether pid is a process, once a kill it was sent had the
// time to be collected.
func runs(pid int) bool {
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if errors.Is(unix.Kill(pid, 0), unix.ESRCH) {
			return false
		}
	}
	return true
}

func stillRuns(t *testing.T, p *process, what string) {
	t.Helper()
	if p.exited() || unix.Kill(p.pid, 0) != nil {
		t.Errorf("%s ended with the stop", what)
	}
}

// A stop ends the command's shell, the child it started and that child's
// child, and returns once none is left; another command of the same helper
// runs on.
func TestAStopEndsEveryProcessOfItsCommand(t *testing.T) {
	owner := &slot{}
	p, dir := startCommand(t, "tree", owner, "(sleep 60 & echo $! > grandchild; wait) & echo $! > child; wait")
	beside, _ := startCommand(t, "beside", owner, "sleep 60")
	pids := written(t, dir, "pid", "child", "grandchild")
	if err := testProcs.stop(t.Context(), owner, p.id); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if !p.exited() || p.code != 128+int(syscall.SIGKILL) {
		t.Fatalf("the command after its stop: exited %v, code %d", p.exited(), p.code)
	}
	for i, name := range []string{"shell", "child", "grandchild"} {
		if unix.Kill(pids[i], 0) == nil && runs(pids[i]) {
			t.Errorf("the command's %s, PID %d, runs after the stop returned", name, pids[i])
		}
	}
	stillRuns(t, beside, "another command of the helper")
	if err := testProcs.stop(t.Context(), owner, p.id); err != nil {
		t.Fatalf("a repeated stop: %v", err)
	}
}

// A stop that arrives before the spawn it names leaves the ID used, so
// that spawn starts nothing.
func TestAStopBeforeItsSpawnLeavesNothingToStart(t *testing.T) {
	owner, id := &slot{}, commandID(t, "late")
	if err := testProcs.stop(t.Context(), owner, id); err != nil {
		t.Fatalf("stop of a command the guest has not seen: %v", err)
	}
	dir := t.TempDir()
	_, err := testProcs.spawn(spawnSpec{
		ProcessSpec: guest.ProcessSpec{ID: id, User: self, Dir: dir, Argv: []string{"touch", "ran"}, Env: []string{"PATH=" + os.Getenv("PATH")}},
		owner:       owner, group: pidGroup(owner, filepath.Join(dir, "pid")),
	})
	if !errors.Is(err, errExists) {
		t.Fatalf("the spawn after its stop = %v, want the ID refused as used", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "ran")); statErr == nil {
		t.Fatal("the command ran after its stop")
	}
}

// A spawn of a command whose caller is gone once the helper admitted it is
// refused before a cgroup is made or a process started; and only a
// helper's process gets a cgroup of its own.
func TestASpawnWhoseCallerLeftStartsNothing(t *testing.T) {
	records, vm := t.TempDir(), &countedSlots{}
	system, made := vm.system(), 0
	system.group = func(*slot) (*commandGroup, error) {
		made++
		return nil, errors.New("no cgroup in this test")
	}
	table, err := newSlots(records, testProcs, slotCheckouts, system)
	if err != nil {
		t.Fatal(err)
	}
	start := helperStart("a", "one")
	if err = table.start(t.Context(), start); err != nil {
		t.Fatal(err)
	}
	mark(t, cutPath(records, "a", "a-tree"))
	svc := newService(testProcs, nil, "boot-"+t.Name(), "")
	svc.helpers = table
	left, cancel := context.WithCancel(t.Context())
	cancel()
	command := &guestpb.Process{Id: commandID(t, "left"), Argv: []string{"true"}, Helper: start.GetHelper(), OwnGroup: true}
	if _, err = svc.Spawn(left, &guestpb.SpawnRequest{Process: command}); status.Code(err) != codes.Canceled {
		t.Fatalf("the spawn whose caller left = %v, want it refused as cancelled", err)
	}
	if _, err = testProcs.get(command.GetId()); !errors.Is(err, errUnknown) || made != 0 {
		t.Fatalf("the refused spawn left a record (%v) or made %d cgroups", err, made)
	}
	command.Helper = nil
	if _, err = svc.Spawn(t.Context(), &guestpb.SpawnRequest{Process: command}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("a cgroup of its own for a process of the session = %v, want it refused", err)
	}
}

// heldCommand starts a command of owner whose start is held (slowStart),
// in group, and returns its working directory, the spawn's result and the
// PID of its child once that is held.
func heldCommand(t *testing.T, owner *slot, group func(dir string) *commandGroup) (id, dir string, pid int, spawned chan error) {
	t.Helper()
	startReaper.Do(func() { go reapForever(testProcs) })
	id, dir = commandID(t, "held"), t.TempDir()
	if err := unix.Mkfifo(filepath.Join(dir, startGate), 0o600); err != nil {
		t.Fatal(err)
	}
	spawned = make(chan error, 1)
	go func() {
		_, err := testProcs.spawn(spawnSpec{
			ProcessSpec: guest.ProcessSpec{ID: id, User: self, Dir: dir, Argv: []string{"sleep", "60"}, Env: []string{"PATH=" + os.Getenv("PATH")}},
			owner:       owner, group: group(dir),
		})
		spawned <- err
	}()
	pid = written(t, dir, startHeld)[0]
	t.Cleanup(func() { _ = unix.Kill(-pid, unix.SIGKILL) })
	return id, dir, pid, spawned
}

// A stop during a spawn, after the fork and before the program runs, ends
// the child: the spawn fails and nothing of the program runs.
func TestAStopDuringASpawnEndsIt(t *testing.T) {
	owner := &slot{}
	id, _, pid, spawned := heldCommand(t, owner, func(dir string) *commandGroup { return pidGroup(owner, filepath.Join(dir, startHeld)) })
	if err := testProcs.stop(t.Context(), owner, id); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if err := <-spawned; err == nil {
		t.Fatal("the spawn that was stopped before its program ran succeeded")
	}
	if runs(pid) {
		t.Fatalf("the child of the stopped spawn, PID %d, still runs", pid)
	}
}

// A stop whose kill found the command's cgroup still empty, as one that
// lands before the child entered it, is made good by the spawn: it kills
// the cgroup again once the child is in it.
func TestAStopBeforeTheChildEnteredItsCgroupStillEndsIt(t *testing.T) {
	owner := &slot{}
	var entered atomic.Bool
	id, dir, pid, spawned := heldCommand(t, owner, func(dir string) *commandGroup {
		g := pidGroup(owner, filepath.Join(dir, startHeld))
		kill, populated := g.kill, g.populated
		g.kill = func() error {
			if !entered.Load() {
				return nil
			}
			return kill()
		}
		g.populated = func() (bool, error) {
			if !entered.Load() {
				return false, nil
			}
			return populated()
		}
		return g
	})
	stopped := make(chan error, 1)
	go func() { stopped <- testProcs.stop(t.Context(), owner, id) }()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		testProcs.mu.Lock()
		marked := testProcs.byID[id].stopped
		testProcs.mu.Unlock()
		if marked {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the stop never marked the command")
		}
	}
	entered.Store(true)
	gate, err := os.OpenFile(filepath.Join(dir, startGate), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = gate.Close() }()
	if err = <-spawned; err != nil {
		t.Fatalf("the spawn whose start went on: %v", err)
	}
	if err = <-stopped; err != nil {
		t.Fatalf("stop: %v", err)
	}
	if runs(pid) {
		t.Fatalf("the command, PID %d, runs after a stop that came before it entered its cgroup", pid)
	}
}

// A stop reaches only a command with a cgroup of its own in the helper the
// stop names. A process of the session, a helper's main process, keeper,
// holder and connection have no cgroup of their own, as the first process
// here; a command of another helper has another owner; and a call for
// another life of the helper is refused before the table is read.
func TestAStopReachesOnlyItsOwnCommand(t *testing.T) {
	records, vm := t.TempDir(), &countedSlots{}
	table, err := newSlots(records, testProcs, slotCheckouts, vm.system())
	if err != nil {
		t.Fatal(err)
	}
	for _, run := range []string{"a", "b"} {
		if err = table.start(t.Context(), helperStart(run, "one")); err != nil {
			t.Fatal(err)
		}
	}
	a, b := table.byRun["a"], table.byRun["b"]
	ref := helperStart("a", "one").GetHelper()
	plain, _ := startCommand(t, "plain", nil, "sleep 60")
	others, _ := startCommand(t, "others", b, "sleep 60")
	own, _ := startCommand(t, "own", a, "sleep 60")

	if err = table.stopCommand(t.Context(), ref, plain.id); !errors.Is(err, errNotCommand) || status.Code(rpcError(err)) != codes.FailedPrecondition {
		t.Errorf("stop of a process without a cgroup of its own = %v", err)
	}
	stillRuns(t, plain, "a process without a cgroup of its own")
	if err = table.stopCommand(t.Context(), ref, others.id); !errors.Is(err, errNotCommand) {
		t.Errorf("stop of another helper's command = %v", err)
	}
	stillRuns(t, others, "another helper's command")
	for _, stale := range []*guestpb.HelperRef{
		{RunId: "a", Generation: ref.GetGeneration(), Incarnation: "two"},
		{RunId: "a", Generation: ref.GetGeneration() + 1, Incarnation: "one"},
	} {
		if err = table.stopCommand(t.Context(), stale, own.id); !errors.Is(err, errStale) {
			t.Errorf("stop for %s of generation %d = %v, want it refused", stale.GetIncarnation(), stale.GetGeneration(), err)
		}
	}
	if err = table.stopCommand(t.Context(), &guestpb.HelperRef{RunId: "c", Incarnation: "one"}, own.id); !errors.Is(err, errUnknown) {
		t.Errorf("stop for a helper the guest does not hold = %v", err)
	}
	stillRuns(t, own, "the command, under a call for another life of its helper,")
	if err = table.stopCommand(t.Context(), ref, own.id); err != nil || !own.exited() {
		t.Fatalf("stop of the helper's own command = %v, exited %v", err, own.exited())
	}
	stillRuns(t, plain, "a process without a cgroup of its own")
	stillRuns(t, others, "another helper's command")
}

// A stop whose processes do not end says so within its limit, as the
// status the server reads.
func TestAStopThatCannotConfirmSaysSo(t *testing.T) {
	limit := commandStopped
	commandStopped = 200 * time.Millisecond
	t.Cleanup(func() { commandStopped = limit })
	owner := &slot{}
	p, _ := startCommand(t, "stuck", owner, "sleep 60")
	p.group.kill = func() error { return nil }
	began := time.Now()
	err := testProcs.stop(t.Context(), owner, p.id)
	if !errors.Is(err, os.ErrDeadlineExceeded) || status.Code(rpcError(err)) != codes.DeadlineExceeded {
		t.Fatalf("a stop whose processes stay = %v, want its limit", err)
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Fatalf("the stop gave up after %s, want about %s", took, commandStopped)
	}
}

// The cgroup of a command that ended with a process still in it is removed
// at a later command's end, once it is empty.
func TestACommandsCgroupGoesOnceItIsEmpty(t *testing.T) {
	table := newProcesses(nil)
	held, removed := true, 0
	busy := &commandGroup{remove: func() error {
		if held {
			return unix.EBUSY
		}
		removed++
		return nil
	}}
	table.release(busy)
	if len(table.left) != 1 || removed != 0 {
		t.Fatalf("a cgroup that still holds a process: %d kept, %d removed", len(table.left), removed)
	}
	held = false
	table.release(&commandGroup{remove: func() error { return nil }})
	if len(table.left) != 0 || removed != 1 {
		t.Fatalf("after its last process ended: %d kept, %d removed", len(table.left), removed)
	}
}
