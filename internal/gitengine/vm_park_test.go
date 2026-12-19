package gitengine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
)

// flatDisks is a disk store that records what it is asked to flatten and
// restore.
type flatDisks struct {
	fakeDisks
	flattened, restored []string
}

func (d *flatDisks) PreparedDiskID(key string) string { return "prepared:" + key }

func (d *flatDisks) FlattenCheckoutDisk(_ context.Context, path, base, dst string) (string, int64, error) {
	d.flattened = append(d.flattened, path+" over "+base+" to "+dst)
	return "digest", 7, nil
}

func (d *flatDisks) RestoreCheckoutDisk(_ context.Context, raw, digest, path string) (string, error) {
	d.restored = append(d.restored, raw+" "+digest+" at "+path)
	return "parked:" + digest, nil
}

// vmCheckoutOn makes a session whose checkout is on a VM disk of disks,
// with the VM stopped unless running is set.
func vmCheckoutOn(t *testing.T, disks VMDisks, running *bool) (*Engine, domain.RunID, string) {
	t.Helper()
	e := newUnitEngine(t)
	ctx := t.Context()
	repo, err := e.InitWorkspaceRepo(ctx, "ws1")
	if err != nil {
		t.Fatal(err)
	}
	seedBareMain(t, e, "ws1")
	fork := runCheckoutGit(t, repo, "rev-parse", "refs/heads/main")
	e.cfg.VM = &VM{Disks: disks, Guest: func(context.Context, domain.RunID) (*guest.Git, error) {
		if *running {
			return nil, nil
		}
		return nil, guest.ErrVMNotRunning
	}}
	const run = domain.RunID("run-vm")
	checkout, _, err := e.CreateRunCheckoutAt(ctx, "ws1", run, fork, "main", domain.DefaultBranchPrefix, "a task", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok, diskErr := e.VMCheckoutDisk(ctx, checkout, "/workspace", 1000, 1000); diskErr != nil || !ok {
		t.Fatalf("checkout disk = %v, %v", ok, diskErr)
	}
	return e, run, filepath.Join(checkout, vmCheckoutDisk)
}

// A checkout disk is flattened over the base recorded when the server
// made it, and a disk restored from an image records the image as its base.
func TestAStoppedVMCheckoutFlattensOverItsRecordedBase(t *testing.T) {
	disks, running := &flatDisks{}, false
	e, run, disk := vmCheckoutOn(t, disks, &running)
	ctx := t.Context()
	if len(disks.cut) != 1 {
		t.Fatalf("disks cut: %v", disks.cut)
	}
	base := "prepared:" + disks.cut[0]
	if meta, err := e.readRunMeta(run); err != nil || meta.DiskBase != base {
		t.Fatalf("recorded base %q, %v; want %s", meta.DiskBase, err, base)
	}
	got, err := e.FlattenVMCheckout(ctx, run, "/dst")
	if err != nil || got != (FlatDisk{Path: "/dst", Digest: "digest", Size: 7}) {
		t.Fatalf("flattened %+v, %v", got, err)
	}
	if want := disk + " over " + base + " to /dst"; len(disks.flattened) != 1 || disks.flattened[0] != want {
		t.Fatalf("flattened %v, want %s", disks.flattened, want)
	}
	if _, err = os.Stat(disk); err != nil {
		t.Fatalf("the checkout's disk: %v", err)
	}

	if err = e.RestoreVMCheckoutDisk(ctx, run, "/raw", "abc", "", ""); err != nil {
		t.Fatal(err)
	}
	if want := "/raw abc at " + disk; len(disks.restored) != 1 || disks.restored[0] != want {
		t.Fatalf("restored %v, want %s", disks.restored, want)
	}
	if meta, metaErr := e.readRunMeta(run); metaErr != nil || meta.DiskBase != "parked:abc" {
		t.Fatalf("recorded base %q, %v", meta.DiskBase, metaErr)
	}
}

func TestACheckoutDiskIsNotFlattenedOrRestoredOnDoubt(t *testing.T) {
	t.Run("a VM that may run", func(t *testing.T) {
		disks, running := &flatDisks{}, true
		e, run, _ := vmCheckoutOn(t, disks, &running)
		if _, err := e.FlattenVMCheckout(t.Context(), run, "/dst"); !errors.Is(err, ErrVMRunning) {
			t.Fatalf("flatten: %v", err)
		}
		if err := e.RestoreVMCheckoutDisk(t.Context(), run, "/raw", "abc", "", ""); !errors.Is(err, ErrVMRunning) {
			t.Fatalf("restore: %v", err)
		}
		if len(disks.flattened)+len(disks.restored) != 0 {
			t.Fatalf("reached the store: %v %v", disks.flattened, disks.restored)
		}
	})
	t.Run("a base that was not recorded", func(t *testing.T) {
		disks, running := &flatDisks{}, false
		e, run, _ := vmCheckoutOn(t, disks, &running)
		meta, err := e.readRunMeta(run)
		if err != nil {
			t.Fatal(err)
		}
		meta.DiskBase = ""
		if err = e.writeRunMeta(run, meta); err != nil {
			t.Fatal(err)
		}
		if _, err = e.FlattenVMCheckout(t.Context(), run, "/dst"); err == nil || !strings.Contains(err.Error(), "was not recorded") {
			t.Fatalf("flatten: %v", err)
		}
		if len(disks.flattened) != 0 {
			t.Fatalf("reached the store: %v", disks.flattened)
		}
	})
	t.Run("a store that does not flatten", func(t *testing.T) {
		running := false
		e, run, _ := vmCheckoutOn(t, &fakeDisks{}, &running)
		if _, err := e.FlattenVMCheckout(t.Context(), run, "/dst"); err == nil || !strings.Contains(err.Error(), "does not flatten") {
			t.Fatalf("flatten: %v", err)
		}
	})
}

func TestCheckoutParkRemovesOnlyRecordedDisks(t *testing.T) {
	disks, running := &flatDisks{}, false
	e, run, disk := vmCheckoutOn(t, disks, &running)
	ctx := t.Context()
	extra := filepath.Dir(disk) + "-r2"
	if err := os.Mkdir(extra, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := e.RemoveParkedCheckouts(ctx, run, []domain.RunID{run, "run-other"}); err == nil {
		t.Fatal("removed a mixed set")
	}
	if _, err := os.Stat(disk); err != nil {
		t.Fatal(err)
	}
	running = true
	if err := e.RemoveParkedCheckouts(ctx, run, []domain.RunID{run}); !errors.Is(err, ErrVMRunning) {
		t.Fatalf("active checkout: %v", err)
	}
	running = false
	for range 2 {
		if err := e.RemoveParkedCheckouts(ctx, run, []domain.RunID{run}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(disk); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("recorded disk: %v", err)
	}
	if _, err := os.Stat(extra); err != nil {
		t.Fatalf("unlisted checkout: %v", err)
	}
}

func TestParkCleanupReplaysAfterTheDirectoryIsGone(t *testing.T) {
	running := false
	e, key, _ := vmCheckoutOn(t, &flatDisks{}, &running)
	if err := e.recordUncarried(key, nil, errors.New("work in nested repository")); err != nil {
		t.Fatal(err)
	}
	if err := e.removeRunCheckout(t.Context(), key, false); err != nil {
		t.Fatal(err)
	}
	if e.keptMarks(key) == nil {
		t.Fatal("missing record before replay")
	}
	for range 2 {
		if err := e.RemoveParkedCheckouts(t.Context(), key, []domain.RunID{key}); err != nil {
			t.Fatal(err)
		}
		if err := e.keptMarks(key); err != nil {
			t.Fatalf("parked checkout still marked as kept: %v", err)
		}
	}
}
