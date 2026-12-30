package vm

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// onOwnDisks names key's VM as a create on disks of its own names one.
func (h *harness) onOwnDisks(key string) {
	h.t.Helper()
	rec, err := h.engine.load(key)
	if err == nil {
		rec.Instance, err = newInstance()
	}
	if err == nil {
		err = h.engine.store(rec)
	}
	if err != nil {
		h.t.Fatal(err)
	}
}

// locked reports whether the lock of the VM run-a is held now.
func (h *harness) locked() bool {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(h.t.Context(), 20*time.Millisecond)
	defer cancel()
	unlock, err := h.engine.lockCtx(ctx, "run-a")
	if err != nil {
		return true
	}
	unlock()
	return false
}

func TestExportStoppedReadsAStoppedVMUnderItsLockAndChangesNothing(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	asked := 0
	never := func(Exported) error {
		asked++
		return nil
	}

	if err := host.ExportStopped(t.Context(), "run-a", never); !errors.Is(err, runtime.ErrNotFound) {
		t.Fatalf("an export of no VM = %v", err)
	}
	h.createStarted("run-a", sessionSpec("run-a"))
	h.onOwnDisks("run-a")
	if err := host.ExportStopped(t.Context(), "run-a", never); err == nil {
		t.Fatal("a running VM was exported as a stopped one")
	}
	if err := h.engine.destroy(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}

	state := h.stoppedWithState("run-a")
	disk := filepath.Join(state, stateDiskFile)
	want := []byte("the agent's own database")
	if err := os.WriteFile(disk, want, 0o600); err != nil {
		t.Fatal(err)
	}
	rec, err := h.engine.load("run-a")
	if err != nil {
		t.Fatal(err)
	}
	made := rec.Instance
	rec.Instance = ""
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	if err = host.ExportStopped(t.Context(), "run-a", never); err == nil {
		t.Fatal("a VM that was not made on disks of its own was exported")
	}
	rec.Instance, rec.WakeCount, rec.CacheSynced = made, 3, true
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	if asked != 0 {
		t.Fatalf("visit was asked %d times of VMs no export reads", asked)
	}
	before, err := os.ReadFile(h.engine.recordPath("run-a"))
	if err != nil {
		t.Fatal(err)
	}

	var seen Exported
	var got []byte
	if err = host.ExportStopped(t.Context(), "run-a", func(e Exported) error {
		seen = e
		if !h.locked() {
			t.Error("the VM's lock was not held while visit read it")
		}
		var readErr error
		got, readErr = io.ReadAll(e.State)
		return readErr
	}); err != nil {
		t.Fatal(err)
	}
	if !seen.Booted || !seen.Stopped || !seen.Clean || seen.Frozen || seen.Wake != 3 || len(seen.Instance) != 64 ||
		seen.State == nil || seen.State.Name() != disk || len(seen.Checkouts) != 0 || !bytes.Equal(got, want) {
		t.Fatalf("visit saw %+v and read %q", seen, got)
	}
	if h.locked() {
		t.Fatal("the VM's lock was kept after the export")
	}
	after, err := os.ReadFile(h.engine.recordPath("run-a"))
	if err != nil || !bytes.Equal(after, before) {
		t.Fatalf("the export changed the VM's record: %v", err)
	}
	if _, err = os.Stat(h.engine.path("run-a", releaseFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the export began a removal: %v", err)
	}

	kept := errors.New("not stored")
	if err = host.ExportStopped(t.Context(), "run-a", func(Exported) error { return kept }); !errors.Is(err, kept) {
		t.Fatalf("visit's error came back as %v", err)
	}

	// A guest that did not power off cleanly is read as it is.
	rec.CacheSynced = false
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	if err = host.ExportStopped(t.Context(), "run-a", func(e Exported) error {
		seen = e
		return nil
	}); err != nil || seen.Clean {
		t.Fatalf("a VM that did not power off cleanly was read as clean=%v: %v", seen.Clean, err)
	}

	// A release that follows reads the VM the export read, at its wake.
	var held Held
	err = host.Release(t.Context(), "run-a", func(read Held) (string, error) {
		held = read
		return "", kept
	}, func() error { return nil }, func() error { return nil })
	if !errors.Is(err, kept) || held.Instance != seen.Instance || held.Wake != seen.Wake || held.Stopped != seen.Stopped {
		t.Fatalf("a release after the export read %+v, the export %+v: %v", held, seen.Held, err)
	}

	// A VM whose removal has begun is no export's.
	if err = os.WriteFile(h.engine.path("run-a", releaseFile), []byte(testMark), 0o600); err != nil {
		t.Fatal(err)
	}
	asked = 0
	if err = host.ExportStopped(t.Context(), "run-a", never); !errors.Is(err, ErrReleaseBegun) || asked != 0 {
		t.Fatalf("an export of a VM whose removal has begun = %v, visit asked %d times", err, asked)
	}
}

func TestCloneStateIsOfARunningVMAtItsStoredWake(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	dir := t.TempDir()
	spec := sessionSpec("run-a")
	spec.Mounts = []runtime.Mount{{HostPath: dir, Subpath: "0", ContainerPath: "/root/.agent/state", Kind: runtime.MountState}}
	h.createStarted("run-a", spec)
	h.onOwnDisks("run-a")
	disk := filepath.Join(dir, stateDiskFile)
	if err := os.WriteFile(disk, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	unsupported := func(err error) bool { return errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.ENOTTY) }

	// A session no pause froze has no frozen clone, and its guest is not
	// asked.
	flushed := h.guest("run-a").flushes
	if _, err := host.CloneState(t.Context(), "run-a", true); err == nil || unsupported(err) {
		t.Fatalf("a frozen clone of a session that runs = %v", err)
	}
	if got := h.guest("run-a").flushes; got != flushed {
		t.Fatalf("the guest was asked to write out its data %d times for a clone that was refused", got-flushed)
	}

	e, err := host.CloneState(t.Context(), "run-a", false)
	switch {
	case err == nil:
		defer func() { _ = e.State.Close() }()
		if err = os.WriteFile(disk, []byte("new"), 0o600); err != nil {
			t.Fatal(err)
		}
		var data [3]byte
		if _, err = e.State.ReadAt(data[:], 0); err != nil || string(data[:]) != "old" {
			t.Fatalf("the clone holds %q: %v", data, err)
		}
		if !e.Booted || e.Stopped || e.Clean || e.Frozen || e.Wake != 1 || len(e.Instance) != 64 || e.State.Name() == disk {
			t.Fatalf("the clone was read as %+v", e)
		}
	case !unsupported(err):
		t.Fatal(err)
	}
	if got := h.guest("run-a").flushes; got != flushed+1 {
		t.Fatalf("the guest was asked to write out its data %d times before the clone, want once", got-flushed)
	}
	if h.locked() {
		t.Fatal("the VM's lock was kept after the clone")
	}

	// A frozen session is cloned only once its guest wrote out its data.
	rec, err := h.engine.load("run-a")
	if err != nil {
		t.Fatal(err)
	}
	rec.Frozen = true
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	h.guest("run-a").unresponsive = true
	if _, err = host.CloneState(t.Context(), "run-a", true); err == nil || unsupported(err) {
		t.Fatalf("a frozen clone with a guest that does not answer = %v", err)
	}
	h.guest("run-a").unresponsive = false
	frozen, err := host.CloneState(t.Context(), "run-a", true)
	switch {
	case err == nil:
		defer func() { _ = frozen.State.Close() }()
		if !frozen.Frozen || frozen.Clean || frozen.Stopped || frozen.Wake != 1 {
			t.Fatalf("the frozen clone was read as %+v", frozen)
		}
	case !unsupported(err):
		t.Fatal(err)
	}

	// A record that stores no wake gives no point a wake to be of.
	rec.WakeCount = 0
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	if _, err = host.CloneState(t.Context(), "run-a", false); err == nil || unsupported(err) {
		t.Fatalf("a clone at no stored wake = %v", err)
	}

	if err = h.engine.stop(t.Context(), "run-a", 0); err != nil {
		t.Fatal(err)
	}
	if _, err = host.CloneState(t.Context(), "run-a", false); err == nil || unsupported(err) {
		t.Fatalf("a clone of a stopped VM = %v", err)
	}
	left, err := filepath.Glob(filepath.Join(dir, ".point-*"))
	if err != nil || len(left) != 0 {
		t.Fatalf("temporary disks %v: %v", left, err)
	}
}

// lingering makes key's VM on disks of its own, with a checkout disk and
// a state disk, whose main process exited: its unit stays up.
func (h *harness) lingering(key string) (state string) {
	h.t.Helper()
	state = h.t.TempDir()
	h.createWithCheckoutDisk(key, runtime.Mount{HostPath: state, Subpath: "0", ContainerPath: "/root/.agent/state", Kind: runtime.MountState})
	h.onOwnDisks(key)
	if err := h.engine.stop(h.t.Context(), key, time.Second); err != nil {
		h.t.Fatal(err)
	}
	if h.units.vmm(key) == nil {
		h.t.Fatal("a VM with a checkout disk powered off at its stop")
	}
	return state
}

func TestExportFinishedPowersOffAnExitedVMBeforeItsDisksAreRead(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	state := h.lingering("run-a")
	if err := os.WriteFile(filepath.Join(state, stateDiskFile), []byte("state"), 0o600); err != nil {
		t.Fatal(err)
	}
	asked := 0
	never := func(Exported) error {
		asked++
		return nil
	}
	allowed := func(Held) error { return nil }

	// The read-only export leaves the VM up, and reads nothing of it.
	if err := host.ExportStopped(t.Context(), "run-a", never); err == nil || asked != 0 || h.units.vmm("run-a") == nil {
		t.Fatalf("a read-only export of a VM whose unit is up = %v, visit asked %d times", err, asked)
	}

	// Work that was done at another wake, or at none, finishes nothing,
	// and nothing is asked about the VM.
	asks := 0
	for _, wake := range []uint64{0, 2} {
		if err := host.ExportFinished(t.Context(), "run-a", wake, func(Held) error {
			asks++
			return nil
		}, never); err == nil || asks != 0 || asked != 0 || h.units.vmm("run-a") == nil {
			t.Fatalf("a finished export at wake %d = %v, allow asked %d times, visit %d", wake, err, asks, asked)
		}
	}
	// The VM is as it was read, still up and with no disk open, when its
	// caller is asked, and a caller that does not allow it changes nothing.
	kept := errors.New("the session has another create")
	if err := host.ExportFinished(t.Context(), "run-a", 1, func(read Held) error {
		asks++
		if h.units.vmm("run-a") == nil || read.State != nil || !read.Stopped || read.Wake != 1 || !h.locked() {
			t.Errorf("allow was asked of %+v with the unit up=%v", read, h.units.vmm("run-a") != nil)
		}
		return kept
	}, never); !errors.Is(err, kept) || asks != 1 || asked != 0 || h.units.vmm("run-a") == nil {
		t.Fatalf("a finished export that was not allowed = %v, allow asked %d times, visit %d", err, asks, asked)
	}

	// While the machine's VMs are frozen a power-off would run the VM.
	frozen := filepath.Join(h.engine.cgroupRoot, runtime.SessionSlice)
	if err := os.MkdirAll(frozen, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(frozen, "cgroup.freeze"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := host.ExportFinished(t.Context(), "run-a", 1, allowed, never); !errors.Is(err, ErrGroupFrozen) || asked != 0 || h.units.vmm("run-a") == nil {
		t.Fatalf("a finished export while the machine's VMs are frozen = %v, visit asked %d times", err, asked)
	}
	if err := os.WriteFile(filepath.Join(frozen, "cgroup.freeze"), []byte("0\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// A power-off that cannot end the unit reads nothing.
	h.guest("run-a").unresponsive = true
	h.units.mu.Lock()
	h.units.stopHangs = true
	h.units.mu.Unlock()
	short, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	err := host.ExportFinished(short, "run-a", 1, allowed, never)
	cancel()
	if err == nil || asked != 0 || h.units.vmm("run-a") == nil {
		t.Fatalf("a finished export whose power-off failed = %v, visit asked %d times", err, asked)
	}
	h.units.mu.Lock()
	h.units.stopHangs = false
	h.units.mu.Unlock()
	h.guest("run-a").unresponsive = false

	var seen Exported
	if err = host.ExportFinished(t.Context(), "run-a", 1, allowed, func(e Exported) error {
		seen = e
		if h.units.vmm("run-a") != nil {
			t.Error("visit was asked with the VM's unit still up")
		}
		if !h.locked() {
			t.Error("the VM's lock was not held while visit read it")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !seen.Booted || !seen.Stopped || !seen.Clean || seen.Wake != 1 || seen.State == nil || len(seen.Instance) != 64 {
		t.Fatalf("visit saw %+v", seen)
	}
	// Asked again, the VM that is down is read as the read-only export
	// reads it, of the same instance, and still only at its wake.
	again := seen
	if err = host.ExportFinished(t.Context(), "run-a", 1, allowed, func(e Exported) error {
		again = e
		return nil
	}); err != nil || again.Instance != seen.Instance || again.Wake != seen.Wake || !again.Clean {
		t.Fatalf("a second finished export = %+v, %v", again, err)
	}
	if err = host.ExportFinished(t.Context(), "run-a", 2, allowed, never); err == nil || asked != 0 {
		t.Fatalf("a finished export of a VM that is down at another wake = %v, visit asked %d times", err, asked)
	}
	if err = host.ExportStopped(t.Context(), "run-a", never); err != nil || asked != 1 {
		t.Fatalf("a read-only export after the power-off = %v, visit asked %d times", err, asked)
	}
}

func TestExportFinishedLeavesEveryVMThatHasNotExited(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	asked := 0
	never := func(Exported) error {
		asked++
		return nil
	}
	allowed := func(Held) error { return nil }
	// A VM whose main process runs is not stopped for an export.
	h.createWithCheckoutDisk("run-a")
	h.onOwnDisks("run-a")
	if err := host.ExportFinished(t.Context(), "run-a", 1, allowed, never); err == nil || asked != 0 || h.units.vmm("run-a") == nil {
		t.Fatalf("a finished export of a VM that runs = %v, visit asked %d times", err, asked)
	}
	if info, err := h.engine.inspect(t.Context(), "run-a"); err != nil || info.Exited {
		t.Fatalf("the VM that runs after the refused export: %+v, %v", info, err)
	}

	// Nor is an exited VM whose record stores no wake, was not made on
	// disks of its own, or has a removal begun.
	h.lingering("run-b")
	for name, change := range map[string]func(rec *record){
		"no stored wake":      func(rec *record) { rec.WakeCount = 0 },
		"no disks of its own": func(rec *record) { rec.Instance = "" },
		"a saved guest":       func(rec *record) { rec.Saved = true },
	} {
		rec, err := h.engine.load("run-b")
		if err != nil {
			t.Fatal(err)
		}
		kept := *rec
		change(rec)
		if err = h.engine.store(rec); err != nil {
			t.Fatal(err)
		}
		if err = host.ExportFinished(t.Context(), "run-b", 1, allowed, never); err == nil || asked != 0 || h.units.vmm("run-b") == nil {
			t.Fatalf("a finished export of a VM with %s = %v, visit asked %d times", name, err, asked)
		}
		if err = h.engine.store(&kept); err != nil {
			t.Fatal(err)
		}
	}
	// No wake is no word that the work was done: a record that stores no
	// wake is not matched by it, and nothing is asked about the VM.
	rec, err := h.engine.load("run-b")
	if err != nil {
		t.Fatal(err)
	}
	stored := *rec
	rec.WakeCount = 0
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	asks := 0
	if err = host.ExportFinished(t.Context(), "run-b", 0, func(Held) error {
		asks++
		return nil
	}, never); err == nil || asks != 0 || asked != 0 || h.units.vmm("run-b") == nil {
		t.Fatalf("a finished export at no wake = %v, allow asked %d times, visit %d", err, asks, asked)
	}
	if err = h.engine.store(&stored); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.engine.path("run-b", releaseFile), []byte(testMark), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := host.ExportFinished(t.Context(), "run-b", 1, allowed, never); !errors.Is(err, ErrReleaseBegun) || asked != 0 || h.units.vmm("run-b") == nil {
		t.Fatalf("a finished export of a VM whose removal has begun = %v, visit asked %d times", err, asked)
	}

	// A guest that does not answer is powered off by its unit's stop,
	// and is read as not clean.
	h.lingering("run-c")
	h.guest("run-c").unresponsive = true
	var seen Exported
	if err := host.ExportFinished(t.Context(), "run-c", 1, allowed, func(e Exported) error {
		seen = e
		return nil
	}); err != nil || seen.Clean || !seen.Stopped || h.units.vmm("run-c") != nil {
		t.Fatalf("a finished export of a VM whose guest does not answer = %+v, %v", seen, err)
	}
}

type quiescedLinkCut struct {
	helper
	cut context.CancelFunc
}

func (g quiescedLinkCut) PowerOffWithState(ctx context.Context) error {
	// The guest accepted power-off and finishes it even if the link stops
	// waiting for the reply while the disks sync.
	g.cut()
	if err := g.helper.PowerOffWithState(context.WithoutCancel(ctx)); err != nil {
		return err
	}
	return ctx.Err()
}

func TestExportQuiesced(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	ctx := t.Context()
	const key = "run-a"
	dir := t.TempDir()
	h.createWithCheckoutDisk(key, runtime.Mount{HostPath: dir, Subpath: "0", ContainerPath: "/root/.agent/state", Kind: runtime.MountState})
	h.onOwnDisks(key)
	g := h.guest(key)
	rec, err := h.engine.load(key)
	if err != nil {
		t.Fatal(err)
	}
	rec.CheckoutDisks[0].Checkout.Key = key
	rec.CheckoutDisks[0].Disk.Path = filepath.Join(dir, "repo")
	if err = os.WriteFile(rec.CheckoutDisks[0].Disk.Path, []byte("checkout"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	denied := errors.New("keep")
	never := func(Exported) error { t.Fatal("unexpected visit"); return nil }
	allow := func(Held) error { return nil }
	refuse := func(wake uint64) {
		t.Helper()
		if refuseErr := host.ExportQuiesced(ctx, key, wake, allow, never); refuseErr == nil || h.units.vmm(key) == nil {
			t.Fatalf("quiesce at %d: %v", wake, refuseErr)
		}
	}
	refuse(1)
	if err = host.Pause(ctx, key); err != nil {
		t.Fatal(err)
	}
	refuse(0)
	refuse(2)
	if err = host.ExportFinished(ctx, key, 1, allow, never); err == nil {
		t.Fatal("finished a paused session")
	}
	if err = host.ExportQuiesced(ctx, key, 1, func(Held) error { return denied }, never); !errors.Is(err, denied) || g.flushes != 0 {
		t.Fatal(err)
	}
	rec, err = h.engine.load(key)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*record){
		func(r *record) { r.Saved = true },
		func(r *record) { r.CaptureMain = true },
		func(r *record) { r.Lost = true },
		func(r *record) { r.Mounts = []runtime.Mount{{Kind: runtime.MountSeed}} },
		func(r *record) { r.CheckoutDisks = []checkoutDisk{{}} },
	} {
		bad := *rec
		change(&bad)
		if err = h.engine.store(&bad); err != nil {
			t.Fatal(err)
		}
		refuse(1)
	}
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	if g.flushes != 0 || !g.isSessionFrozen() {
		t.Fatal("guest changed")
	}
	g.syncErr = denied
	refuse(1)
	g.syncErr = nil
	g.stateFreezeErr = errors.ErrUnsupported
	refuse(1)
	g.stateFreezeErr = nil
	h.units.mu.Lock()
	h.units.stopHangs = true
	h.units.mu.Unlock()
	short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	err = host.ExportQuiesced(short, key, 1, allow, never)
	cancel()
	h.units.mu.Lock()
	h.units.stopHangs = false
	h.units.mu.Unlock()
	if !errors.Is(err, context.DeadlineExceeded) || h.units.vmm(key) == nil {
		t.Fatal(err)
	}
	if kept, readErr := h.engine.load(key); readErr != nil || !kept.Frozen || kept.Quiesced != "" || kept.Exited {
		t.Fatal(readErr)
	}
	flushed := g.flushes
	var instance string
	allowed := func(read Held) error {
		if read.Wake != 1 || read.State != nil || !h.locked() {
			t.Fatal(read)
		}
		if instance == "" {
			instance = read.Instance
		}
		if instance != read.Instance {
			t.Fatal("different VM")
		}
		return nil
	}
	visits := 0
	visit := func(e Exported) error {
		if !h.locked() || h.units.vmm(key) != nil || e.Wake != 1 || e.Instance != instance || e.State == nil || !e.Clean || !e.Stopped || e.Frozen {
			t.Fatal(e)
		}
		visits++
		if visits == 1 {
			return context.Canceled
		}
		return nil
	}
	link, cut := context.WithCancel(ctx)
	defer cut()
	h.engine.mu.Lock()
	h.engine.helpers[key] = quiescedLinkCut{helper: g, cut: cut}
	h.engine.mu.Unlock()
	if err = host.ExportQuiesced(link, key, 1, allowed, visit); !errors.Is(err, context.Canceled) || link.Err() == nil || visits != 1 {
		t.Fatal(err, visits)
	}
	if err = host.ExportQuiesced(ctx, key, 1, allowed, visit); err != nil || visits != 2 {
		t.Fatal(err, visits)
	}
	if !g.isSessionFrozen() || g.flushes != flushed+1 {
		t.Fatal("unexpected guest calls")
	}
	rec, err = h.engine.load(key)
	if err != nil || rec.Quiesced != instance || rec.Frozen || rec.WakeCount != 1 {
		t.Fatal(err)
	}
	path := rec.CheckoutDisks[0].Disk.Path
	if err = os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte("checkout"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = host.ExportQuiesced(ctx, key, 1, allow, never); err == nil {
		t.Fatal("unexpected disk")
	}
	if err = os.Rename(path+".old", path); err != nil {
		t.Fatal(err)
	}
	if err = h.engine.reserveWake(rec); err != nil || rec.Quiesced != "" {
		t.Fatal(err)
	}
	if err = host.ExportQuiesced(ctx, key, 2, allow, never); err == nil {
		t.Fatal("unexpected retry")
	}
}
