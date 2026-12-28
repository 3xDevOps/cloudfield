package vm

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// The ID of each quarantine the tests make: what a caller's order names.
const (
	testHeld  = "held-0123456789abcdef0123456789abcdef"
	otherHeld = "held-fedcba9876543210fedcba9876543210"
)

// instance is Held.Instance of key's VM as a read under its lock gives it.
func (h *harness) instance(key string) string {
	h.t.Helper()
	unlock := h.engine.lock(key)
	defer unlock()
	_, held, err := h.engine.held(key)
	if err != nil {
		h.t.Fatal(err)
	}
	if held.State != nil {
		_ = held.State.Close()
	}
	return held.Instance
}

// lockHeld reports whether the lock of key's VM is held now.
func (h *harness) lockHeld(key string) bool {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(h.t.Context(), 20*time.Millisecond)
	defer cancel()
	unlock, err := h.engine.lockCtx(ctx, key)
	if err != nil {
		return true
	}
	unlock()
	return false
}

// names is the name of every file in dir, in order.
func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, entry := range entries {
		out = append(out, entry.Name())
	}
	return out
}

// quarantined is where the quarantine id keeps the folder of a VM of team.
func (h *harness) quarantined(team, id string) string {
	return filepath.Join(filepath.Dir(h.engine.root), "teams", team, "quarantine", id, "vm")
}

// whole fails the test unless key's VM is where it was made, with its
// record and no quarantine begun on it.
func (h *harness) whole(key, when string) {
	h.t.Helper()
	if _, err := h.engine.load(key); err != nil {
		h.t.Fatalf("%s: the record of VM %s: %v", when, key, err)
	}
	if !exists(h.t, h.engine.path(key, rootDisk)) || exists(h.t, h.engine.path(key, quarantineFile)) {
		h.t.Fatalf("%s: VM %s has its root disk %t and a quarantine begun %t", when, key,
			exists(h.t, h.engine.path(key, rootDisk)), exists(h.t, h.engine.path(key, quarantineFile)))
	}
}

func TestOrdinaryVMNeedsNoQuarantine(t *testing.T) {
	for _, name := range []string{"absent", "unrelated file"} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			host := &Host{e: h.engine}
			for _, key := range []string{"run-release", "run-destroy"} {
				h.stoppedWithState(key)
				if name == "unrelated file" {
					if err := os.WriteFile(h.engine.path(key, quarantineFile), nil, 0o600); err != nil {
						t.Fatal(err)
					}
				}
				if err := host.Start(t.Context(), key); err != nil {
					t.Fatal(err)
				}
				if err := host.Stop(t.Context(), key, 0); err != nil {
					t.Fatal(err)
				}
				if key == "run-release" {
					let := func(Held) (string, error) { return testMark, nil }
					if err := host.Release(t.Context(), key, let, func() error { return nil }, func() error { return nil }); err != nil {
						t.Fatal(err)
					}
				} else if err := host.Destroy(t.Context(), key); err != nil {
					t.Fatal(err)
				}
				if exists(t, h.engine.dir(key)) || exists(t, h.engine.recordPath(key)) {
					t.Fatalf("%s still has a VM or record", key)
				}
			}
		})
	}
}

func TestOnlyTeamVMsAreHeldOnQuarantineLookupError(t *testing.T) {
	h := newTeamHarness(t)
	for _, key := range []string{"run-a", teamA + "-run-a"} {
		dir := h.engine.dir(key)
		if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
			t.Fatal(err)
		}
		// A non-directory gives a lookup error even when the tests run as root.
		if err := os.WriteFile(dir, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if got := h.engine.quarantining(key); got != (key != "run-a") {
			t.Errorf("quarantining(%q) = %t", key, got)
		}
	}
}

func TestQuarantineMovesOneStoppedVMOfOneTeamAsideAndRemovesNothing(t *testing.T) {
	h := newTeamHarness(t)
	host := &Host{e: h.engine}
	keyA, keyB := teamA+"-run-a", teamB+"-run-a"
	stateA := h.stoppedWithState(keyA)
	stateB := h.stoppedWithState(keyB)
	h.stoppedWithState("run-a")
	instanceA, instanceB := h.instance(keyA), h.instance(keyB)
	record, err := os.ReadFile(h.engine.recordPath(keyA))
	if err != nil {
		t.Fatal(err)
	}
	had := names(t, h.engine.dir(keyA))
	var bound []string
	bind := func(instance string) error {
		bound = append(bound, instance)
		return nil
	}

	for _, call := range [][3]string{
		{"no ID", keyA, ""},
		{"an ID that is a path", keyA, "held-0123456789abcdef/../../../../vm"},
		{"an ID in another form", keyA, strings.TrimPrefix(testHeld, "held-")},
		{"a key that is a path", "../" + keyA, testHeld},
		{"a key with no VM", teamA + "-run-b", testHeld},
		{"the key of no team's VM", "run-a", testHeld},
		{"a team with no VM", "tcccccccccccc-run-a", testHeld},
	} {
		if err = host.Quarantine(t.Context(), call[1], call[2], bind); err == nil {
			t.Fatalf("a quarantine with %s was done", call[0])
		}
	}
	kept := errors.New("the order does not cover this VM")
	if err = host.Quarantine(t.Context(), keyA, testHeld, func(instance string) error {
		if !h.lockHeld(keyA) {
			t.Error("bind was asked without the VM's lock held")
		}
		if exists(t, h.engine.path(keyA, quarantineFile)) || exists(t, filepath.Dir(h.quarantined(teamA, testHeld))) {
			t.Error("bind was asked after the quarantine changed something")
		}
		return kept
	}); !errors.Is(err, kept) || !errors.Is(err, ErrQuarantineRefused) {
		t.Fatalf("a quarantine bind refused = %v", err)
	}
	if len(bound) != 0 {
		t.Fatalf("bind was asked for %q by quarantines that were refused", bound)
	}
	for _, key := range []string{keyA, keyB, "run-a"} {
		h.whole(key, "after every refused quarantine")
	}
	if exists(t, filepath.Join(filepath.Dir(h.engine.root), "teams", teamA, "quarantine")) {
		t.Fatal("a refused quarantine made a folder")
	}

	if err = host.Quarantine(t.Context(), keyA, testHeld, bind); err != nil {
		t.Fatal(err)
	}
	moved := h.quarantined(teamA, testHeld)
	if !slices.Equal(bound, []string{instanceA}) {
		t.Fatalf("bind was asked for %q, and the VM is %q", bound, instanceA)
	}
	if exists(t, h.engine.dir(keyA)) || exists(t, h.engine.recordPath(keyA)) {
		t.Fatal("the quarantined VM is still under its key")
	}
	if _, err = h.engine.load(keyA); !errors.Is(err, runtime.ErrNotFound) {
		t.Fatalf("the quarantined VM is read as %v", err)
	}
	want := append(slices.Clone(had), quarantineFile)
	slices.Sort(want)
	if got := names(t, moved); !slices.Equal(got, want) {
		t.Fatalf("the quarantined folder holds %v, and the VM's held %v", got, had)
	}
	if copied, readErr := os.ReadFile(filepath.Join(moved, recordFile)); readErr != nil || !bytes.Equal(copied, record) {
		t.Fatalf("the quarantined folder's record is not the VM's: %v", readErr)
	}
	if claim, readErr := os.ReadFile(filepath.Join(moved, quarantineFile)); readErr != nil || string(claim) != testHeld+" "+instanceA {
		t.Fatalf("the quarantined folder's claim is %q, %v", claim, readErr)
	}
	if !exists(t, filepath.Join(stateA, stateDiskFile)) || !exists(t, filepath.Join(stateB, stateDiskFile)) {
		t.Fatal("a quarantine removed a state disk")
	}
	if got := names(t, filepath.Dir(moved)); !slices.Equal(got, []string{"vm"}) {
		t.Fatalf("the quarantine's folder holds %v", got)
	}
	h.whole(keyB, "after team A's quarantine")
	h.whole("run-a", "after team A's quarantine")
	if exists(t, filepath.Join(filepath.Dir(h.engine.root), "teams", teamB, "quarantine")) {
		t.Fatal("team A's quarantine made a folder of team B's")
	}
	if h.lockHeld(keyA) {
		t.Fatal("the quarantine kept the VM's lock")
	}

	// Asked again as it was, it reads the moved folder's own claim and
	// changes nothing.
	if err = host.Quarantine(t.Context(), keyA, testHeld, bind); err != nil || !slices.Equal(bound, []string{instanceA, instanceA}) {
		t.Fatalf("the same quarantine again = %v, bind asked for %q", err, bound)
	}
	if err = host.Quarantine(t.Context(), keyA, testHeld, func(string) error { return kept }); !errors.Is(err, kept) || errors.Is(err, ErrQuarantineRefused) {
		t.Fatalf("the same quarantine again with a bind that refuses = %v", err)
	}
	// Under another ID there is nothing here and nothing moved.
	if err = host.Quarantine(t.Context(), keyA, otherHeld, bind); !errors.Is(err, runtime.ErrNotFound) || !errors.Is(err, ErrQuarantineRefused) || len(bound) != 2 {
		t.Fatalf("a quarantine of the same VM under another ID = %v, bind asked for %q", err, bound)
	}
	if exists(t, h.quarantined(teamA, otherHeld)) {
		t.Fatal("a refused quarantine made a second VM folder")
	}
	// Another session's VM is not what this ID moved.
	if err = host.Quarantine(t.Context(), keyB, testHeld, bind); err != nil {
		t.Fatalf("team B's quarantine under the same ID = %v", err)
	}
	if !exists(t, h.quarantined(teamB, testHeld)) || !slices.Equal(bound, []string{instanceA, instanceA, instanceB}) {
		t.Fatalf("missing team B's quarantine or wrong instances bound: %v", bound)
	}
	if got := names(t, moved); !slices.Equal(got, want) {
		t.Fatalf("team B's quarantine changed team A's folder to %v", got)
	}

	// A VM made since under the same key is another: with both there the
	// quarantine answers an error and touches neither.
	h.createStarted(keyA, sessionSpec(keyA))
	later, err := os.ReadFile(h.engine.recordPath(keyA))
	if err != nil {
		t.Fatal(err)
	}
	if err = host.Quarantine(t.Context(), keyA, testHeld, bind); err == nil || errors.Is(err, ErrQuarantineRefused) || len(bound) != 3 {
		t.Fatalf("the same quarantine with a later VM under the key = %v, bind asked for %q", err, bound)
	}
	if now, readErr := os.ReadFile(h.engine.recordPath(keyA)); readErr != nil || !bytes.Equal(now, later) || h.units.vmm(keyA) == nil {
		t.Fatalf("the quarantine touched the VM made since: %v", readErr)
	}
	if got := names(t, moved); !slices.Equal(got, want) {
		t.Fatalf("the quarantined folder now holds %v", got)
	}
}

func TestQuarantineRefusesWhatIsNotOneStoppedVMMadeWhole(t *testing.T) {
	h := newTeamHarness(t)
	host := &Host{e: h.engine}
	key := teamA + "-run-a"
	h.stoppedWithState(key)
	want := h.instance(key)
	asked := 0
	bind := func(instance string) error {
		asked++
		if instance != want {
			return errors.New("the VM is not the original instance")
		}
		return nil
	}
	refused := func(when string) {
		t.Helper()
		if err := host.Quarantine(t.Context(), key, testHeld, bind); !errors.Is(err, ErrQuarantineRefused) {
			t.Fatalf("a quarantine of a VM %s = %v", when, err)
		}
		if asked != 0 || !exists(t, h.engine.dir(key)) || exists(t, h.engine.path(key, quarantineFile)) || exists(t, h.quarantined(teamA, testHeld)) {
			t.Fatalf("a quarantine of a VM %s changed it, bind asked %d times", when, asked)
		}
	}
	// with stores the record changed and puts it back as it was.
	with := func(when string, change func(*record)) {
		t.Helper()
		was := mustLoad(t, h.engine, key)
		changed := *was
		change(&changed)
		if err := h.engine.store(&changed); err != nil {
			t.Fatal(err)
		}
		refused(when)
		if err := h.engine.store(was); err != nil {
			t.Fatal(err)
		}
	}
	with("that has not exited", func(r *record) { r.Exited = false })
	with("that is saved", func(r *record) { r.Saved = true })
	with("whose session is frozen", func(r *record) { r.Frozen = true })
	with("that was not made on disks of its own", func(r *record) { r.Instance = "" })
	with("that shares a checkout from this machine", func(r *record) {
		r.Checkouts = []runtime.Mount{{HostPath: t.TempDir(), ContainerPath: "/workspace"}}
	})

	// Half made: its folder with no record the server reads.
	raw, err := os.ReadFile(h.engine.recordPath(key))
	if err == nil {
		err = os.Remove(h.engine.recordPath(key))
	}
	if err != nil {
		t.Fatal(err)
	}
	refused("that is half made")
	if err = os.WriteFile(h.engine.recordPath(key), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	// Frozen, with its unit's group still there.
	if err = os.MkdirAll(filepath.Dir(h.engine.freezeFile(key)), 0o755); err == nil {
		err = os.WriteFile(h.engine.freezeFile(key), []byte("1\n"), 0o644)
	}
	if err != nil {
		t.Fatal(err)
	}
	refused("whose unit is frozen")
	if err = os.Remove(h.engine.freezeFile(key)); err != nil {
		t.Fatal(err)
	}

	h.engine.setFlag(h.engine.booting, key, true)
	refused("that is booting")
	h.engine.setFlag(h.engine.booting, key, false)

	h.units.mu.Lock()
	h.units.stateErr = errors.New("systemd does not answer")
	h.units.mu.Unlock()
	refused("whose unit cannot be read")
	h.units.mu.Lock()
	h.units.stateErr = nil
	h.units.mu.Unlock()

	// The team's quarantine folder is a link out of the team's own.
	quarantine := filepath.Join(filepath.Dir(h.engine.root), "teams", teamA, "quarantine")
	elsewhere := t.TempDir()
	if err = os.Symlink(elsewhere, quarantine); err != nil {
		t.Fatal(err)
	}
	if err = host.Quarantine(t.Context(), key, testHeld, bind); err == nil || asked != 0 || len(names(t, elsewhere)) != 0 {
		t.Fatalf("a quarantine through a link = %v, bind asked %d times", err, asked)
	}
	h.whole(key, "after a quarantine through a link")
	if err = os.Remove(quarantine); err != nil {
		t.Fatal(err)
	}

	// An ordinary removal has begun.
	if err = os.WriteFile(h.engine.path(key, releaseFile), []byte(testMark), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = host.Quarantine(t.Context(), key, testHeld, bind); !errors.Is(err, ErrReleaseBegun) {
		t.Fatalf("a quarantine of a VM whose removal has begun = %v", err)
	}
	refused("whose removal has begun")
	if err = os.Remove(h.engine.path(key, releaseFile)); err != nil {
		t.Fatal(err)
	}

	// Running.
	running := teamA + "-run-b"
	h.createStarted(running, sessionSpec(running))
	h.onOwnDisks(running)
	if err = host.Quarantine(t.Context(), running, otherHeld, bind); err == nil || asked != 0 {
		t.Fatalf("a quarantine of a running VM = %v, bind asked %d times", err, asked)
	}
	if h.units.vmm(running) == nil || exists(t, h.engine.path(running, quarantineFile)) {
		t.Fatal("a refused quarantine changed a running VM")
	}

	if err = host.Quarantine(t.Context(), key, testHeld, bind); err != nil || asked != 1 {
		t.Fatalf("the quarantine of the VM as it was made = %v, bind asked %d times", err, asked)
	}
}

func TestAQuarantineCutShortGoesOnUnderItsIDAndTheVMNeverRunsAgain(t *testing.T) {
	h := newTeamHarness(t)
	host := &Host{e: h.engine}
	key := teamA + "-run-a"
	state := h.stoppedWithState(key)
	instance := h.instance(key)
	record, err := os.ReadFile(h.engine.recordPath(key))
	if err != nil {
		t.Fatal(err)
	}
	var bound []string
	bind := func(instance string) error {
		bound = append(bound, instance)
		return nil
	}
	// The machine stopped with the quarantine's claim in the VM's folder
	// and the VM still under its key.
	if err = os.WriteFile(h.engine.path(key, quarantineFile), []byte(testHeld+" "+instance), 0o600); err != nil {
		t.Fatal(err)
	}

	if err = h.engine.start(t.Context(), key); err == nil {
		t.Fatal("a VM whose quarantine has begun was started")
	}
	if err = h.engine.destroy(t.Context(), key); err == nil || !exists(t, h.engine.path(key, rootDisk)) {
		t.Fatalf("a destroy of a VM whose quarantine has begun = %v", err)
	}
	asked := 0
	err = host.Release(t.Context(), key, func(Held) (string, error) {
		asked++
		return testMark, nil
	}, func() error { return nil }, func() error { return nil })
	if err == nil || errors.Is(err, ErrReleaseBegun) || asked != 0 || !exists(t, h.engine.path(key, rootDisk)) {
		t.Fatalf("a release of a VM whose quarantine has begun = %v, decide asked %d times", err, asked)
	}
	if err = host.Quarantine(t.Context(), key, otherHeld, bind); err == nil || errors.Is(err, ErrQuarantineRefused) || len(bound) != 0 || !exists(t, h.engine.dir(key)) {
		t.Fatalf("a quarantine under another ID over the one that began = %v, bind asked for %q", err, bound)
	}
	// The VM is another once a disk it has is another file.
	disk := filepath.Join(state, stateDiskFile)
	if err = os.Rename(disk, disk+".was"); err == nil {
		err = os.WriteFile(disk, nil, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err = host.Quarantine(t.Context(), key, testHeld, bind); err == nil || errors.Is(err, ErrQuarantineRefused) || len(bound) != 0 || !exists(t, h.engine.dir(key)) {
		t.Fatalf("a quarantine went on over a VM that is not the one it began on: %v, bind asked for %q", err, bound)
	}
	if err = os.Rename(disk+".was", disk); err != nil {
		t.Fatal(err)
	}

	if err = host.Quarantine(t.Context(), key, testHeld, bind); err != nil || !slices.Equal(bound, []string{instance}) {
		t.Fatalf("the quarantine that began = %v, bind asked for %q", err, bound)
	}
	moved := h.quarantined(teamA, testHeld)
	if exists(t, h.engine.dir(key)) || exists(t, h.engine.recordPath(key)) || !exists(t, filepath.Join(moved, rootDisk)) || !exists(t, disk) {
		t.Fatal("the quarantine that went on did not move the VM whole")
	}

	// The machine stopped with the folder moved and the record still there.
	if err = os.WriteFile(h.engine.recordPath(key), record, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = host.Quarantine(t.Context(), key, testHeld, bind); err != nil || exists(t, h.engine.recordPath(key)) {
		t.Fatalf("the quarantine over the record it left = %v", err)
	}
	// A record that is not the quarantined VM's is not this quarantine's
	// to remove.
	other := append(slices.Clone(record), '\n')
	if err = os.WriteFile(h.engine.recordPath(key), other, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = host.Quarantine(t.Context(), key, testHeld, bind); err == nil {
		t.Fatal("a quarantine removed a record that is not its VM's")
	}
	if now, readErr := os.ReadFile(h.engine.recordPath(key)); readErr != nil || !bytes.Equal(now, other) {
		t.Fatalf("the record that is not the quarantined VM's: %v", readErr)
	}
	if err = os.Remove(h.engine.recordPath(key)); err != nil {
		t.Fatal(err)
	}

	// A moved folder whose claim is not this ID's and instance's is not
	// what a repeat answers for.
	if err = os.WriteFile(filepath.Join(moved, quarantineFile), []byte(otherHeld+" "+instance), 0o600); err != nil {
		t.Fatal(err)
	}
	asks := len(bound)
	if err = host.Quarantine(t.Context(), key, testHeld, bind); err == nil || errors.Is(err, ErrQuarantineRefused) || len(bound) != asks {
		t.Fatalf("a repeat over a folder with another claim = %v, bind asked for %q", err, bound)
	}
	if !exists(t, filepath.Join(moved, rootDisk)) {
		t.Fatal("the quarantined folder lost its root disk")
	}
}
