package vm

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	"golang.org/x/sys/unix"
)

// recordSpec is a session with a checkout, a home and a read-only file
// mounted, the host paths a record names.
func recordSpec(t *testing.T, key string) runtime.Spec {
	spec := sessionSpec(key)
	spec.WorktreeHostPath, spec.WorktreeMountPath = t.TempDir(), "/workspace"
	login := filepath.Join(t.TempDir(), "login.json")
	if err := os.WriteFile(login, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	spec.Mounts = []runtime.Mount{
		{HostPath: t.TempDir(), ContainerPath: "/root"},
		{HostPath: login, ContainerPath: "/root/.login.json", ReadOnly: true},
	}
	return spec
}

// asEarlierRelease leaves run-a's record only in its directory, as a release
// that kept it there wrote it, with its root disk's base linked beside the
// disk, and change applied after.
func asEarlierRelease(t *testing.T, e *engine, change func(*record)) {
	t.Helper()
	const key = "run-a"
	rec, err := e.load(key)
	if err != nil {
		t.Fatal(err)
	}
	rec.Base.Path = filepath.Join(filepath.Dir(e.root), key+"-base.raw")
	err = errors.Join(
		os.WriteFile(rec.Base.Path, []byte("base"), 0o444),
		os.Link(rec.Base.Path, vmimage.RootPin(rec.Root.Path, rec.Base.ID)),
	)
	if err != nil {
		t.Fatal(err)
	}
	change(rec)
	data, err := json.Marshal(rec)
	if err == nil {
		err = os.WriteFile(e.path(key, recordFile), data, 0o600)
	}
	if err = errors.Join(err, os.Remove(e.recordPath(key))); err != nil {
		t.Fatal(err)
	}
}

// TestVMRecordIsReadOutsideTheVMsDirectory checks that a record is stored
// in both places and read only from recordsDir.
func TestVMRecordIsReadOutsideTheVMsDirectory(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	outside, errOut := os.ReadFile(h.engine.recordPath("run-a"))
	inside, errIn := os.ReadFile(h.engine.path("run-a", recordFile))
	if err := errors.Join(errOut, errIn); err != nil || string(outside) != string(inside) {
		t.Fatalf("the record reads %q outside and %q in the VM's directory, %v", outside, inside, err)
	}
	if err := os.WriteFile(h.engine.path("run-a", recordFile), []byte(`{"key":"run-a","user":"0:0"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	rec, err := h.engine.load("run-a")
	if err != nil || rec.User != "" || !rec.Booted {
		t.Errorf("the record loads as %+v, %v, want the one kept outside", rec, err)
	}
}

// TestVMRecordFromAnEarlierReleaseIsCopiedOnce checks that a record found
// only in the VM's directory is copied out on its first load, taking along
// what its last launch cannot confirm, and is not read again.
func TestVMRecordFromAnEarlierReleaseIsCopiedOnce(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", recordSpec(t, "run-a"))
	asEarlierRelease(t, h.engine, func(rec *record) { rec.Command = []string{"/bin/true"} })
	rec, err := h.engine.load("run-a")
	if err != nil || rec.Command[0] != "/bin/true" {
		t.Fatalf("the earlier release's record loads as %+v, %v", rec, err)
	}
	if _, err = os.Stat(h.engine.recordPath("run-a")); err != nil {
		t.Errorf("the record was not copied out: %v", err)
	}
	if err = os.WriteFile(h.engine.path("run-a", recordFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if rec, err = h.engine.load("run-a"); err != nil || rec.Command[0] != "/bin/true" {
		t.Errorf("after the copy the record loads as %+v, %v", rec, err)
	}
	if err = h.engine.stop(t.Context(), "run-a", 0); err != nil {
		t.Fatal(err)
	}
	if err = h.engine.start(t.Context(), "run-a"); err != nil {
		t.Errorf("a boot from the copied record: %v", err)
	}
}

// TestVMRecordOfAVMNeverLaunchedIsCopiedAsItIs checks that a record with no
// launch file beside it is copied whatever it names: no unit ran.
func TestVMRecordOfAVMNeverLaunchedIsCopiedAsItIs(t *testing.T) {
	h := newHarness(t)
	if _, err := h.engine.create(t.Context(), "run-a", sessionSpec("run-a"), options{Kind: vmkind.Session}); err != nil {
		t.Fatal(err)
	}
	rec, err := h.engine.load("run-a")
	if err != nil {
		t.Fatal(err)
	}
	rec.CPUs = 7
	data, err := json.Marshal(rec)
	if err == nil {
		err = os.WriteFile(h.engine.path("run-a", recordFile), data, 0o600)
	}
	if err = errors.Join(err, os.Remove(h.engine.recordPath("run-a"))); err != nil {
		t.Fatal(err)
	}
	if rec, err = h.engine.load("run-a"); err != nil || rec.CPUs != 7 {
		t.Errorf("the record of a VM never launched loads as %+v, %v", rec, err)
	}
}

// TestVMRecordFromAnEarlierReleaseNamingMoreThanItsLaunchIsRefused checks
// that a record naming what its VM's last launch did not is not copied,
// fails its loads with what to do, lists its VM as partial, and leaves the
// other VMs their launches and unit ids.
func TestVMRecordFromAnEarlierReleaseNamingMoreThanItsLaunchIsRefused(t *testing.T) {
	elsewhere := t.TempDir()
	other := filepath.Join(elsewhere, "other.raw")
	if err := os.WriteFile(other, []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*record){
		"key":     func(rec *record) { rec.Key = "run-z" },
		"unit id": func(rec *record) { rec.UnitID = firstUnitID + 7 },
		"checkout": func(rec *record) {
			rec.Checkouts = append(rec.Checkouts, runtime.Mount{HostPath: elsewhere, ContainerPath: "/x"})
		},
		"home": func(rec *record) {
			rec.Mounts = append(rec.Mounts, runtime.Mount{HostPath: elsewhere, ContainerPath: "/x"})
		},
		"writable":   func(rec *record) { rec.Mounts[1].ReadOnly = false },
		"disk":       func(rec *record) { rec.Data.Path = other },
		"state disk": func(rec *record) { rec.State = vmimage.Disk{Path: other, Format: vmimage.FormatRaw} },
		"base":       func(rec *record) { rec.Base.Path = other },
		"processors": func(rec *record) { rec.CPUs++ },
		"memory":     func(rec *record) { rec.MemoryMiB *= 2 },
		"growth":     func(rec *record) { rec.Growth = &memoryGrowth{TargetMiB: rec.MemoryMiB * 2} },
		"network":    func(rec *record) { rec.Egress = !rec.Egress },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.createStarted("run-a", recordSpec(t, "run-a"))
			asEarlierRelease(t, h.engine, change)
			_, err := h.engine.load("run-a")
			if !errors.Is(err, errRecordRefused) || !strings.Contains(err.Error(), "cloudfield delete") {
				t.Fatalf("a changed record loads with %v", err)
			}
			if _, statErr := os.Stat(h.engine.recordPath("run-a")); !errors.Is(statErr, os.ErrNotExist) {
				t.Errorf("a refused record was copied: %v", statErr)
			}
			if vm, stateErr := (&Host{e: h.engine}).State(t.Context(), "run-a"); stateErr != nil || !vm.Partial {
				t.Errorf("the VM's state = %+v, %v, want partial", vm, stateErr)
			}
			h.createStarted("run-b", sessionSpec("run-b"))
			if got := h.units.last().launch.UnitID; got != firstUnitID+1 {
				t.Errorf("run-b got unit id %d, want %d past run-a's", got, firstUnitID+1)
			}
			if b, loadErr := h.engine.load("run-b"); loadErr != nil || b.Net == 1 {
				t.Errorf("run-b's record = %+v, %v, want a network other than run-a's 1", b, loadErr)
			}
		})
	}
}

// TestVMRecordFromAnEarlierReleaseThatIsNoRecordIsRefused checks that a
// link, a pipe, an oversized file or one that does not decode in place of
// a launched VM's record is refused, without blocking or reading past the
// limit, and leaves the other VMs their launches.
func TestVMRecordFromAnEarlierReleaseThatIsNoRecordIsRefused(t *testing.T) {
	for name, replace := range map[string]func(path string) error{
		"link":     func(path string) error { return os.Symlink(launchFile, path) },
		"pipe":     func(path string) error { return unix.Mkfifo(path, 0o600) },
		"oversize": func(path string) error { return os.Truncate(path, maxRecordBytes+1) },
		"garbage":  func(path string) error { return os.WriteFile(path, []byte("{"), 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.createStarted("run-a", sessionSpec("run-a"))
			asEarlierRelease(t, h.engine, func(*record) {})
			path := h.engine.path("run-a", recordFile)
			if name != "oversize" {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}
			if err := replace(path); err != nil {
				t.Fatal(err)
			}
			if _, err := h.engine.load("run-a"); !errors.Is(err, errRecordRefused) {
				t.Errorf("a %s in place of the record loads with %v", name, err)
			}
			h.createStarted("run-b", sessionSpec("run-b"))
		})
	}
}

// cacheSpec is a session with a cache mount over the given pool host path.
func cacheSpec(key, pool string) runtime.Spec {
	spec := sessionSpec(key)
	spec.Mounts = []runtime.Mount{{HostPath: pool, ContainerPath: "/cloudfield-cache", Kind: runtime.MountCache}}
	return spec
}

// TestAMigratedVMTakesItsCachePoolFromItsMemberOnResume checks that a cold
// VM's migrated record carries no cache mount, so a boot and stop touch no
// pool, and that once the scheduler re-supplies the mount from the member a
// boot makes a cache disk over the member's pool and a stop promotes it there.
func TestAMigratedVMTakesItsCachePoolFromItsMemberOnResume(t *testing.T) {
	h := newHarness(t)
	h.images.promoted = make(chan string, 2)
	seed, grown := guest.CacheUse{FreeBlocks: 900, FreeInodes: 90}, guest.CacheUse{FreeBlocks: 800, FreeInodes: 90}
	count := func(use guest.CacheUse) {
		g := h.guest("run-a")
		g.mu.Lock()
		g.cacheUse = use
		g.mu.Unlock()
	}

	count(seed)
	h.createStarted("run-a", cacheSpec("run-a", "/data/cache/stale/runs"))
	if err := h.engine.stop(t.Context(), "run-a", time.Second); err != nil {
		t.Fatal(err)
	}
	h.engine.promotions.Wait()
	for len(h.images.promoted) > 0 {
		<-h.images.promoted
	}
	asEarlierRelease(t, h.engine, func(rec *record) { rec.Exited = true })

	rec, err := h.engine.load("run-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cacheMount(rec.Mounts); ok {
		t.Fatalf("the migrated VM kept a cache mount: %+v", rec.Mounts)
	}

	// With no cache mount a boot and stop promote to no pool.
	if err = h.engine.start(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if err = h.engine.stop(t.Context(), "run-a", time.Second); err != nil {
		t.Fatal(err)
	}
	h.engine.promotions.Wait()
	if n := len(h.images.promoted); n != 0 {
		t.Fatalf("a migrated VM with no cache mount promoted %d caches", n)
	}

	// The member re-supplies the mount; a boot rebuilds and a grown stop
	// promotes in the member's pool.
	const memberPool = "/data/cache/member/runs"
	if err = h.engine.setCacheMount("run-a", cacheRunMount(memberPool)); err != nil {
		t.Fatal(err)
	}
	if err = h.engine.start(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	count(grown)
	if err = h.engine.stop(t.Context(), "run-a", time.Second); err != nil {
		t.Fatal(err)
	}
	h.engine.promotions.Wait()
	select {
	case got := <-h.images.promoted:
		if want := cachePool(runtime.Mount{HostPath: memberPool}) + " "; !strings.HasPrefix(got, want) {
			t.Errorf("the migrated VM promoted %q, want the member pool %q", got, want)
		}
	default:
		t.Error("the migrated VM promoted nothing after its member re-supplied the mount")
	}
}

// TestVMRecordFromAnEarlierReleaseDropsAColdVMsCacheMountAndDisk checks that a
// cold VM's migrated record drops its cache mount and lets go of the cache disk
// left in its directory, so a later boot rebuilds a fresh disk once the member
// re-supplies the mount.
func TestVMRecordFromAnEarlierReleaseDropsAColdVMsCacheMountAndDisk(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", cacheSpec("run-a", "/data/cache/m1/runs"))
	if files, _ := filepath.Glob(h.engine.path("run-a", cacheDisk+"*")); len(files) == 0 {
		t.Fatal("setup: the VM holds no cache disk")
	}
	asEarlierRelease(t, h.engine, func(rec *record) { rec.Exited = true })

	rec, err := h.engine.load("run-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cacheMount(rec.Mounts); ok {
		t.Errorf("the migrated cold VM kept a cache mount: %+v", rec.Mounts)
	}
	if rec.Cache.Path != "" {
		t.Errorf("the migrated cold VM kept its stale cache disk record %+v", rec.Cache)
	}
	if files, _ := filepath.Glob(h.engine.path("run-a", cacheDisk+"*")); len(files) != 0 {
		t.Errorf("the migrated cold VM still holds cache disk files %v", files)
	}
}

// TestVMRecordFromAnEarlierReleaseDropsASavedVMsMountKeepingItsDisk checks that
// a saved VM's migrated record drops its cache mount but keeps the cache disk
// its snapshot names, so a wake reopens it.
func TestVMRecordFromAnEarlierReleaseDropsASavedVMsMountKeepingItsDisk(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", cacheSpec("run-a", "/data/cache/m1/runs"))
	if err := h.engine.save(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	asEarlierRelease(t, h.engine, func(*record) {})

	rec, err := h.engine.load("run-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cacheMount(rec.Mounts); ok {
		t.Errorf("the migrated saved VM kept a cache mount: %+v", rec.Mounts)
	}
	if rec.Cache.Path == "" {
		t.Errorf("the migrated saved VM lost its cache disk record")
	}
	if files, _ := filepath.Glob(h.engine.path("run-a", cacheDisk+"*")); len(files) == 0 {
		t.Errorf("the migrated saved VM's cache disk files were removed")
	}
	if err = h.engine.restore(t.Context(), "run-a"); err != nil {
		t.Errorf("a wake of the migrated saved VM: %v", err)
	}
}

// TestVMRecordCopyKeepsARecordStoredMeanwhile checks that a copy finding a
// record already outside takes that one.
func TestVMRecordCopyKeepsARecordStoredMeanwhile(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	asEarlierRelease(t, h.engine, func(*record) {})
	data, err := os.ReadFile(h.engine.path("run-a", recordFile))
	if err != nil {
		t.Fatal(err)
	}
	rec, err := decodeRecord("run-a", data)
	if err != nil {
		t.Fatal(err)
	}
	rec.Command = []string{"/bin/stored"}
	data, err = json.Marshal(rec)
	if err == nil {
		err = os.WriteFile(h.engine.recordPath("run-a"), data, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	if rec, err = h.engine.migrate("run-a"); err != nil || rec.Command[0] != "/bin/stored" {
		t.Errorf("the copy returned %+v, %v, want the record stored outside", rec, err)
	}
}

// TestVMDestroyRemovesBothRecords checks that a destroy leaves neither
// record.
func TestVMDestroyRemovesBothRecords(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	if err := h.engine.destroy(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{h.engine.recordPath("run-a"), h.engine.dir("run-a")} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s after a destroy: %v", path, err)
		}
	}
}
