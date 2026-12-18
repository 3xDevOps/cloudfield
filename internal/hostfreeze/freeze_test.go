package hostfreeze

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// fakeHost stands in for nft and systemd's notify socket: it records each
// command and watchdog feed and keeps the fence as nft would.
type fakeHost struct {
	mu                  sync.Mutex
	calls               []string
	fenced              bool
	feeds               int
	notifyErr, fenceErr error
	deleteErr           error
}

func (h *fakeHost) notify(state string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if state != "WATCHDOG=1" {
		return errors.New("not a watchdog feed: " + state)
	}
	if h.notifyErr != nil {
		return h.notifyErr
	}
	h.feeds++
	return nil
}

func (h *fakeHost) fed() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.feeds
}

func (h *fakeHost) command(_ context.Context, stdin string, name string, args ...string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	call := strings.Join(append([]string{name}, args...), " ")
	h.calls = append(h.calls, call)
	switch call {
	case "nft -f -":
		if h.fenceErr != nil {
			return h.fenceErr
		}
		if !strings.Contains(stdin, "table inet "+fenceTable) || !strings.Contains(stdin, `iifname "aethervm*" drop`) {
			return errors.New("not the fence")
		}
		h.fenced = true
	case "nft list table inet " + fenceTable:
		if !h.fenced {
			return errors.New("no such table")
		}
	case "nft delete table inet " + fenceTable:
		if h.deleteErr != nil {
			return h.deleteErr
		}
		if !h.fenced {
			return errors.New("nft delete table inet " + fenceTable + ": exit status 1: Error: Could not process rule: No such file or directory")
		}
		h.fenced = false
	}
	return nil
}

func (h *fakeHost) isFenced() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.fenced
}

func (h *fakeHost) count(call string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, c := range h.calls {
		if c == call {
			n++
		}
	}
	return n
}

// joinedHost is a host data directory with a link, and a cgroup root.
func joinedHost(t *testing.T) (dataDir, root string) {
	t.Helper()
	dataDir, root = t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(dataDir, "host"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dataDir, "host", "link.json"), `{"primary":"primary.example:2222","server_id":"srv","host_id":"host-test"}`)
	return dataDir, root
}

func newTestFreezer(t *testing.T) (*Freezer, *fakeHost, string) {
	t.Helper()
	dataDir, root := joinedHost(t)
	group := filepath.Join(root, runtime.SessionSlice)
	f, err := newFreezer(dataDir, filepath.Join(t.TempDir(), "aether-server.service"), t.TempDir(), group)
	if err != nil {
		t.Fatal(err)
	}
	h := &fakeHost{}
	f.command, f.notify, f.confirm = h.command, h.notify, 100*time.Millisecond
	if err := os.MkdirAll(group, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(group, "cgroup.freeze"), "0\n")
	writeFile(t, filepath.Join(group, "cgroup.events"), "populated 1\nfrozen 0\n")
	return f, h, group
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

func events(t *testing.T, f *Freezer) []string {
	t.Helper()
	var out []string
	for line := range strings.Lines(readFile(t, filepath.Join(f.hostDir(), "freeze.jsonl"))) {
		var v map[string]any
		if err := json.Unmarshal([]byte(line), &v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v["event"].(string)+":"+v["by"].(string))
	}
	return out
}

// A server never freezes the slice its own sessions run in: the freezer
// refuses a server's data directory, a machine with the server's unit, and
// a directory that never joined a primary.
func TestFreezerRefusesAServer(t *testing.T) {
	dataDir, root := joinedHost(t)
	unit := filepath.Join(t.TempDir(), "aether-server.service")

	writeFile(t, unit, "[Unit]\n")
	proc := t.TempDir()
	if _, err := newFreezer(dataDir, unit, proc, root); err == nil || !strings.Contains(err.Error(), "runs a Cloudfield server") {
		t.Fatalf("a machine with the server's unit: %v", err)
	}
	if err := os.Remove(unit); err != nil {
		t.Fatal(err)
	}

	// A server started by hand, with no unit.
	if err := os.Mkdir(filepath.Join(proc, "4242"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(proc, "4242", "cmdline"), "/usr/local/bin/aether-server\x00serve\x00--config\x00/etc/aether/config.json\x00")
	// A user's process named aether-server does not stop the freeze.
	writeFile(t, filepath.Join(proc, "4242", "status"), "Name:\taether-server\nUid:\t1000\t1000\t1000\t1000\n")
	if _, err := newFreezer(dataDir, unit, proc, root); err != nil {
		t.Fatalf("a user's process taken for a server: %v", err)
	}
	writeFile(t, filepath.Join(proc, "4242", "status"), "Name:\taether-server\nUid:\t0\t0\t0\t0\n")
	for _, name := range []string{"aether-server", "cloudfield-server", "cfd-server"} {
		writeFile(t, filepath.Join(proc, "4242", "cmdline"), "/usr/local/bin/"+name+"\x00serve\x00")
		if _, err := newFreezer(dataDir, unit, proc, root); err == nil || !strings.Contains(err.Error(), "(process 4242)") {
			t.Fatalf("a machine running %s serve: %v", name, err)
		}
	}
	writeFile(t, filepath.Join(proc, "4242", "cmdline"), "/usr/local/bin/aether-server\x00host\x00serve\x00")
	if _, err := newFreezer(dataDir, unit, proc, root); err != nil {
		t.Fatalf("host serve taken for a server: %v", err)
	}

	writeFile(t, filepath.Join(dataDir, "aether.db"), "")
	if _, err := newFreezer(dataDir, unit, proc, root); err == nil || !strings.Contains(err.Error(), "a Cloudfield server's data directory") {
		t.Fatalf("a server's data directory: %v", err)
	}

	if _, err := newFreezer(t.TempDir(), unit, proc, root); err == nil || !strings.Contains(err.Error(), "has not joined a Cloudfield server") {
		t.Fatalf("a directory with no link: %v", err)
	}
}

func TestFreezeConfirmedByTheGroupsEvents(t *testing.T) {
	f, h, group := newTestFreezer(t)
	writeFile(t, filepath.Join(group, "cgroup.events"), "populated 1\nfrozen 1\n")
	if err := f.Freeze(t.Context(), "stopped", true, 0); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(group, "cgroup.freeze")); got != "1" {
		t.Fatalf("cgroup.freeze = %q", got)
	}
	if h.fenced {
		t.Fatal("a confirmed freeze fenced the VMs")
	}
	if got := events(t, f); !slices.Equal(got, []string{"frozen:stopped"}) {
		t.Fatalf("freeze log %v", got)
	}
}

// After a cgroup.kill of one VM unit the group's events read frozen 0
// while its freeze is 1 and every remaining VM is frozen: that is frozen.
// One VM unit that is not frozen is not.
func TestFreezeConfirmedByEveryVMUnit(t *testing.T) {
	f, h, group := newTestFreezer(t)
	for _, unit := range []string{"aether-vm-run-a.service", "aether-vm-run-b.service"} {
		if err := os.Mkdir(filepath.Join(group, unit), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(group, unit, "cgroup.events"), "populated 1\nfrozen 1\n")
	}
	if err := f.Freeze(t.Context(), "stopped", true, 0); err != nil {
		t.Fatal(err)
	}
	if h.fenced {
		t.Fatal("fenced a freeze every VM confirmed")
	}

	writeFile(t, filepath.Join(group, "aether-vm-run-b.service", "cgroup.events"), "populated 1\nfrozen 0\n")
	if st := f.State(t.Context()); st.Frozen {
		t.Fatal("frozen with one VM running")
	}
	if err := f.Freeze(t.Context(), "stopped", true, 0); err == nil {
		t.Fatal("confirmed a freeze one VM did not take")
	}
	if !h.fenced {
		t.Fatal("an unconfirmed freeze did not fence the VMs")
	}
	if got := events(t, f); !slices.Equal(got, []string{"frozen:stopped", "unconfirmed:stopped", "fenced:stopped"}) {
		t.Fatalf("freeze log %v", got)
	}
}

// A VM unit in a slice below the group counts as one beside it: the group
// is not frozen while one of them runs, or while a slice cannot be read.
func TestFreezeConfirmedByTheVMUnitsOfEverySlice(t *testing.T) {
	f, _, group := newTestFreezer(t)
	team := filepath.Join(group, "aether-t.slice", "aether-t-taaaaaaaaaaaa.slice")
	units := []string{
		filepath.Join(group, "aether-vm-run-a.service"),
		filepath.Join(team, "aether-vm-taaaaaaaaaaaa-run-a.service"),
		filepath.Join(group, "aether-t.slice", "aether-t-tbbbbbbbbbbbb.slice", "aether-vm-tbbbbbbbbbbbb-run-a.service"),
	}
	for _, unit := range units {
		if err := os.MkdirAll(unit, 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(unit, "cgroup.events"), "populated 1\nfrozen 1\n")
	}
	// A slice's own events read frozen 0 after a kill in it, as the
	// group's do.
	writeFile(t, filepath.Join(team, "cgroup.events"), "populated 1\nfrozen 0\n")
	if err := f.Freeze(t.Context(), "stopped", true, 0); err != nil {
		t.Fatal(err)
	}
	if st := f.State(t.Context()); !st.Frozen {
		t.Fatal("not frozen with every VM unit frozen")
	}
	for _, unit := range units[1:] {
		writeFile(t, filepath.Join(unit, "cgroup.events"), "populated 1\nfrozen 0\n")
		if st := f.State(t.Context()); st.Frozen {
			t.Fatalf("frozen with %s running", unit)
		}
		writeFile(t, filepath.Join(unit, "cgroup.events"), "populated 1\nfrozen 1\n")
	}
	if os.Geteuid() == 0 {
		return
	}
	if err := os.Chmod(team, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(team, 0o755) })
	if st := f.State(t.Context()); st.Frozen {
		t.Fatal("frozen with a slice that cannot be read")
	}
}

func TestFreezeWithNoGroupHasNothingToDo(t *testing.T) {
	f, h, group := newTestFreezer(t)
	if err := os.RemoveAll(group); err != nil {
		t.Fatal(err)
	}
	if err := f.Freeze(t.Context(), "agent-start", true, 0); err != nil {
		t.Fatal(err)
	}
	if h.fenced {
		t.Fatal("fenced a host with no VM")
	}
}

// Decision 4: a freeze during an engine operation fences the VMs at once
// and freezes the group only when the operation ends.
func TestFreezeDuringAnOperationFencesThenWaits(t *testing.T) {
	f, h, group := newTestFreezer(t)
	writeFile(t, filepath.Join(group, "cgroup.events"), "populated 1\nfrozen 1\n")
	end, err := f.Operation("boot", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- f.Freeze(context.Background(), "stopped", true, 0) }()
	deadline := time.Now().Add(5 * time.Second)
	for !f.fenced(t.Context()) {
		if time.Now().After(deadline) {
			t.Fatal("not fenced while the operation runs")
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	if got := readFile(t, filepath.Join(group, "cgroup.freeze")); got != "0" {
		t.Fatalf("froze the group during the operation: cgroup.freeze %q", got)
	}
	end()
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(group, "cgroup.freeze")); got != "1" {
		t.Fatalf("not frozen after the operation: %q", got)
	}
	if got := events(t, f); !slices.Equal(got, []string{"operation-running:stopped", "fenced:stopped", "frozen:stopped"}) {
		t.Fatalf("freeze log %v", got)
	}
	if h.count("nft -f -") != 1 {
		t.Fatalf("calls %v", h.calls)
	}

	// The sleep hook does not wait: it fences and freezes at once.
	writeFile(t, filepath.Join(group, "cgroup.freeze"), "0\n")
	end, err = f.Operation("boot", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer end()
	if err := f.SleepFreeze(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(group, "cgroup.freeze")); got != "1" {
		t.Fatalf("sleep freeze during an operation: cgroup.freeze %q", got)
	}
}

// A freeze that comes while the first VM is created, before systemd has
// made the slice, waits for the create and freezes the slice it made.
func TestFreezeDuringTheFirstCreateFreezesTheNewSlice(t *testing.T) {
	f, _, group := newTestFreezer(t)
	writeFile(t, filepath.Join(group, "cgroup.events"), "populated 1\nfrozen 1\n")
	made := group + ".later"
	if err := os.Rename(group, made); err != nil {
		t.Fatal(err)
	}
	end, err := f.Operation("create", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- f.Freeze(context.Background(), "stopped", true, 0) }()
	deadline := time.Now().Add(5 * time.Second)
	for !f.fenced(t.Context()) {
		if time.Now().After(deadline) {
			t.Fatal("not fenced while the create runs")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err = os.Rename(made, group); err != nil {
		t.Fatal(err)
	}
	end()
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(group, "cgroup.freeze")); got != "1" {
		t.Fatalf("the slice the create made is not frozen: cgroup.freeze %q", got)
	}
}

// The primary's thaw while the freeze service's freeze waits for an
// operation ends the wait: the primary is back, and a late freeze would
// stop its VMs.
func TestAThawSupersedesAWaitingFreeze(t *testing.T) {
	f, _, group := newTestFreezer(t)
	writeFile(t, filepath.Join(group, "cgroup.events"), "populated 1\nfrozen 1\n")
	end, err := f.Operation("boot", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer end()
	done := make(chan error, 1)
	go func() { done <- f.Freeze(context.Background(), "stopped", true, time.Minute) }()
	for !f.fenced(t.Context()) {
		time.Sleep(5 * time.Millisecond)
	}
	if err := f.thaw(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the freeze still waits after the primary's thaw")
	}
	if got := readFile(t, filepath.Join(group, "cgroup.freeze")); got != "0" {
		t.Fatalf("froze after the primary's thaw: %q", got)
	}
	got := events(t, f)
	if len(got) != 4 || !slices.Equal(got[:2], []string{"operation-running:stopped", "fenced:stopped"}) || !slices.Contains(got, "superseded:stopped") || !slices.Contains(got, "thawed:primary") {
		t.Fatalf("freeze log %v", got)
	}
}

// The freeze service's freeze that cannot be confirmed retries without
// the lock, so the engine's operations go on; and a restarted agent's start freeze does
// not wait for a lock another freeze holds.
func TestRetriesAndStartDoNotWaitOnTheLock(t *testing.T) {
	f, _, group := newTestFreezer(t)
	vm := filepath.Join(group, "aether-vm-run-a.service")
	if err := os.Mkdir(vm, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(vm, "cgroup.events"), "populated 1\nfrozen 0\n")
	retrying := make(chan error, 1)
	go func() { retrying <- f.Freeze(context.Background(), "stopped", true, 2*time.Second) }()
	for !f.fenced(t.Context()) {
		time.Sleep(5 * time.Millisecond)
	}
	got := make(chan error, 1)
	go func() {
		end, err := f.Operation("boot", time.Minute)
		if err == nil {
			end()
		}
		got <- err
	}()
	select {
	case err := <-got:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("an operation waited for a retrying freeze")
	}
	if err := <-retrying; err == nil {
		t.Fatal("confirmed a freeze nothing showed")
	}

	other, err := f.lockFile()
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close() //nolint:errcheck // a test's lock
	if err = syscall.Flock(int(other.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(group, "cgroup.events"), "populated 1\nfrozen 1\n")
	started := time.Now()
	if err = f.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if time.Since(started) > time.Second {
		t.Fatalf("start waited %s on another freeze's lock", time.Since(started))
	}
	if got := readFile(t, filepath.Join(group, "cgroup.freeze")); got != "1" {
		t.Fatalf("start did not freeze: %q", got)
	}
}

func TestOnlyTheLinkedPrimaryThaws(t *testing.T) {
	f, h, group := newTestFreezer(t)
	writeFile(t, filepath.Join(group, "cgroup.events"), "populated 1\nfrozen 1\n")
	if err := f.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Group(t.Context(), 1, OpThaw); err == nil || !strings.Contains(err.Error(), "not up") {
		t.Fatalf("thaw with no link: %v", err)
	}
	if got := readFile(t, filepath.Join(group, "cgroup.freeze")); got != "1" {
		t.Fatalf("thawed with no link: %q", got)
	}

	if err := f.Up(); err != nil {
		t.Fatal(err)
	}
	if h.fed() != 1 {
		t.Fatalf("link up fed the watchdog %d times, want 1", h.fed())
	}
	h.fenced = true
	writeFile(t, filepath.Join(group, "cgroup.events"), "populated 1\nfrozen 0\n")
	link := f.Link()
	st, err := f.Group(t.Context(), link, OpThaw)
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(group, "cgroup.freeze")); got != "0" || st.Fenced {
		t.Fatalf("after the thaw: cgroup.freeze %q, state %+v", got, st)
	}
	if err := f.Answered(); err != nil {
		t.Fatal(err)
	}

	// The sleep hook froze the group under the live link: the next
	// answer ends the link so the primary's link-up thaws it.
	writeFile(t, filepath.Join(group, "cgroup.events"), "populated 1\nfrozen 1\n")
	if err := f.Answered(); err == nil || !strings.Contains(err.Error(), "frozen or fenced while linked") {
		t.Fatalf("answer with the group frozen under the link: %v", err)
	}
	f.Down()
	if _, err := f.Group(t.Context(), link, OpThaw); err == nil {
		t.Fatal("thawed after the link went down")
	}
	// A late thaw sent on the old link is not taken on the next one.
	writeFile(t, filepath.Join(group, "cgroup.freeze"), "1\n")
	if err := f.Up(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Group(t.Context(), link, OpThaw); err == nil {
		t.Fatal("took the old link's thaw on the new link")
	}
	if got := readFile(t, filepath.Join(group, "cgroup.freeze")); got != "1" {
		t.Fatalf("an old link's thaw thawed: %q", got)
	}
}

// With no answer, the watchdog is fed only while no VM can run: the group
// reads frozen or does not exist, and no engine operation runs.
func TestFeedWhileFrozenFeedsOnlyAStoppedGroup(t *testing.T) {
	f, h, group := newTestFreezer(t)
	f.feedEvery = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); f.FeedWhileFrozen(ctx) }()
	defer func() { cancel(); <-done }()
	// Twice: one feed may have read the group before it changed.
	fedAgain := func() bool {
		before := h.fed()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if h.fed() > before+1 {
				return true
			}
		}
		return false
	}
	time.Sleep(200 * time.Millisecond)
	if n := h.fed(); n != 0 {
		t.Fatalf("fed %d times with the group running", n)
	}
	writeFile(t, filepath.Join(group, "cgroup.events"), "populated 1\nfrozen 1\n")
	if !fedAgain() {
		t.Fatal("not fed with the group frozen")
	}
	if err := os.RemoveAll(group); err != nil {
		t.Fatal(err)
	}
	if !fedAgain() {
		t.Fatal("not fed with no group")
	}
	// A create in flight may make the group's first VM: no feed until it
	// ends.
	end, err := f.Operation("create", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	before := h.fed()
	time.Sleep(200 * time.Millisecond)
	if n := h.fed() - before; n != 0 {
		t.Fatalf("fed %d times while an operation ran", n)
	}
	end()
	if !fedAgain() {
		t.Fatal("not fed once the operation ended")
	}
}

// A failed watchdog feed is a fault: it freezes the group and its error
// ends the link.
func TestAFailedWatchdogFeedFreezes(t *testing.T) {
	f, h, group := newTestFreezer(t)
	writeFile(t, filepath.Join(group, "cgroup.events"), "populated 1\nfrozen 1\n")
	if err := f.Up(); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	h.notifyErr = errors.New("dial unixgram /run/systemd/notify: connect: connection refused")
	h.mu.Unlock()
	if err := f.Answered(); err == nil || !strings.Contains(err.Error(), "feed aether-host.service's watchdog: dial unixgram") {
		t.Fatalf("answer with a failed feed: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for readFile(t, filepath.Join(group, "cgroup.freeze")) != "1" {
		if time.Now().After(deadline) {
			t.Fatal("a failed feed did not freeze")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := f.Group(t.Context(), f.Link(), OpThaw); err == nil {
		t.Fatal("thawed after a failed feed")
	}
	if err := f.Up(); err == nil {
		t.Fatal("linked while the watchdog cannot be fed")
	}
	h.mu.Lock()
	h.notifyErr = nil
	h.mu.Unlock()
	if err := f.Up(); err != nil {
		t.Fatal(err)
	}
	for f.faulting.Load() {
		time.Sleep(10 * time.Millisecond)
	}
}

// A freeze needs neither its lock file, the holds nor its log: a host
// directory it cannot write, or holds it cannot read, stop no freeze.
func TestFreezeNeedsNoFilesOfItsOwn(t *testing.T) {
	f, _, group := newTestFreezer(t)
	writeFile(t, filepath.Join(f.hostDir(), "holds.json"), "not json")
	if err := f.LoadHolds(); err == nil {
		t.Fatal("read holds that are not JSON")
	}
	writeFile(t, filepath.Join(group, "cgroup.events"), "populated 1\nfrozen 1\n")
	if err := os.RemoveAll(f.hostDir()); err != nil {
		t.Fatal(err)
	}
	writeFile(t, f.hostDir(), "a file where the host directory was")
	if err := f.StoppedFreeze(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(group, "cgroup.freeze")); got != "1" {
		t.Fatalf("not frozen: %q", got)
	}
}

// A fence nft refuses does not abandon the freeze after the operation.
func TestFreezeAfterAFailedFence(t *testing.T) {
	f, h, group := newTestFreezer(t)
	writeFile(t, filepath.Join(group, "cgroup.events"), "populated 1\nfrozen 1\n")
	h.fenceErr = errors.New("nft: Operation not permitted")
	end, err := f.Operation("boot", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- f.Freeze(context.Background(), "stopped", true, 0) }()
	time.Sleep(200 * time.Millisecond)
	end()
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(group, "cgroup.freeze")); got != "1" {
		t.Fatalf("not frozen after a failed fence: %q", got)
	}
}

// A thaw whose fence nft cannot remove fails with nft's words.
func TestThawKeepsAFenceError(t *testing.T) {
	f, h, _ := newTestFreezer(t)
	if err := f.Up(); err != nil {
		t.Fatal(err)
	}
	h.fenced, h.deleteErr = true, errors.New("nft delete table inet aether_host_fence: exit status 1: Error: Could not process rule: Device or resource busy")
	if _, err := f.Group(t.Context(), f.Link(), OpThaw); err == nil || !strings.Contains(err.Error(), "Device or resource busy") {
		t.Fatalf("thaw with a fence nft keeps: %v", err)
	}
}

// A machine that joined a fleet and no server has a freezer too: host
// serve starts it, and the freeze service and the sleep hook freeze with
// it. A registration that is there and cannot be read never counts as none.
func TestFreezerOfAFleetWorker(t *testing.T) {
	const worker = `{"url":"https://fleet.example:8443","pin":"sha256:test","worker_id":"worker-1","cell_id":"cell-1"}`
	fleetOnly := func(t *testing.T) (dataDir string) {
		t.Helper()
		dataDir = t.TempDir()
		if err := os.MkdirAll(filepath.Join(dataDir, "host"), 0o700); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dataDir, "host", "fleet.json"), worker)
		return dataDir
	}
	noUnit := filepath.Join(t.TempDir(), "aether-server.service")

	for _, freeze := range []string{"start", "stopped", "sleep"} {
		dataDir, root := fleetOnly(t), t.TempDir()
		group := filepath.Join(root, runtime.SessionSlice)
		f, err := newFreezer(dataDir, noUnit, t.TempDir(), group)
		if err != nil {
			t.Fatalf("a machine that joined only a fleet: %v", err)
		}
		h := &fakeHost{}
		f.command, f.notify, f.confirm = h.command, h.notify, 100*time.Millisecond
		if err = os.MkdirAll(group, 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(group, "cgroup.freeze"), "0\n")
		writeFile(t, filepath.Join(group, "cgroup.events"), "populated 1\nfrozen 1\n")
		switch freeze {
		case "start":
			err = f.Start(t.Context())
		case "stopped":
			err = f.StoppedFreeze(t.Context())
		case "sleep":
			err = f.SleepFreeze(t.Context())
		}
		if got := readFile(t, filepath.Join(group, "cgroup.freeze")); err != nil || got != "1" {
			t.Fatalf("%s freeze on a fleet worker: %v, cgroup.freeze %q", freeze, err, got)
		}
	}

	// It is still refused on a server's machine.
	unit := filepath.Join(t.TempDir(), "aether-server.service")
	writeFile(t, unit, "[Unit]\n")
	if _, err := newFreezer(fleetOnly(t), unit, t.TempDir(), t.TempDir()); err == nil || !strings.Contains(err.Error(), "runs a Cloudfield server") {
		t.Fatalf("a fleet worker with the server's unit: %v", err)
	}

	damagedFleet := fleetOnly(t)
	writeFile(t, filepath.Join(damagedFleet, "host", "fleet.json"), "{")
	if _, err := newFreezer(damagedFleet, noUnit, t.TempDir(), t.TempDir()); err == nil || !strings.Contains(err.Error(), "fleet.json") {
		t.Fatalf("a fleet registration that cannot be read: %v", err)
	}
	damagedLink := fleetOnly(t)
	writeFile(t, filepath.Join(damagedLink, "host", "link.json"), "{")
	if _, err := newFreezer(damagedLink, noUnit, t.TempDir(), t.TempDir()); err == nil || !strings.Contains(err.Error(), "link.json") {
		t.Fatalf("a server registration that cannot be read, beside a fleet's: %v", err)
	}
}
