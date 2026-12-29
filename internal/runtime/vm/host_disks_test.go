package vm

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// oneDisk answers every checkout with a disk in its directory, or, shared,
// as one the machine shares from its files.
type oneDisk struct {
	CheckoutDisks
	shared bool
}

func (d oneDisk) VMCheckoutDisk(_ context.Context, path, _ string, uid, gid int) (string, guest.Checkout, bool, error) {
	return filepath.Join(path, "disk.qcow2"), guest.Checkout{Key: filepath.Base(path), UID: uid, GID: gid}, !d.shared, nil
}

// A create on disks of its own makes no VM whose checkout the machine would
// share from its files, and gives the state mount's target to the VM's
// user. Any other create is made as before.
func TestHostOnOwnDisksSharesNoCheckout(t *testing.T) {
	h := newHarness(t)
	host := &Host{e: h.engine}
	onDisks := func(key string) runtime.Spec {
		spec := sessionSpec(key)
		spec.User = "1000:1000"
		spec.WorktreeHostPath, spec.WorktreeMountPath = t.TempDir(), "/workspace"
		spec.Mounts = []runtime.Mount{{HostPath: t.TempDir(), Subpath: "0", ContainerPath: "/var/lib/state", Kind: runtime.MountState}}
		return spec
	}
	refused := func(name string, spec runtime.Spec) {
		t.Helper()
		if err := host.Create(OnOwnDisks(t.Context()), spec); err == nil || !strings.Contains(err.Error(), "has no disk of its own") {
			t.Errorf("%s: create = %v", name, err)
		}
		if exists(t, h.engine.dir(spec.CreationKey)) {
			t.Errorf("%s: a VM was left", name)
		}
	}
	refused("no record of checkout disks", onDisks("run-a"))
	h.engine.cfg.CheckoutDisks = oneDisk{shared: true}
	refused("a checkout the record leaves shared", onDisks("run-b"))
	refused("no checkout", sessionSpec("run-c"))

	h.engine.cfg.CheckoutDisks = oneDisk{}
	if err := host.Create(OnOwnDisks(t.Context()), onDisks("run-d")); err != nil {
		t.Fatal(err)
	}
	if rec := mustLoad(t, h.engine, "run-d"); len(rec.CheckoutDisks) != 1 || len(rec.Checkouts) != 0 || !slices.Equal(rec.OwnedDirs, []string{"/var/lib/state"}) || rec.State.Path == "" || len(rec.Instance) != 32 {
		t.Errorf("record on own disks = %+v", rec)
	}

	h.engine.cfg.CheckoutDisks = nil
	if err := host.Create(t.Context(), onDisks("run-e")); err != nil {
		t.Fatal(err)
	}
	if rec := mustLoad(t, h.engine, "run-e"); len(rec.Checkouts) != 1 || len(rec.CheckoutDisks) != 0 || len(rec.OwnedDirs) != 0 || rec.Instance != "" {
		t.Errorf("record of a create as before = %+v", rec)
	}
}
