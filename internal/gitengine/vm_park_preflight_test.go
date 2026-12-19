package gitengine

import (
	"path/filepath"
	"strings"
	"testing"
)

// A disk made before the server recorded its base keeps none when the VM
// mounts it again, and the check before a park refuses it while the VM
// still runs, before anything stops it.
func TestAParkIsRefusedBeforeTheVMStopsForADiskWithNoRecordedBase(t *testing.T) {
	t.Run("a recorded base", func(t *testing.T) {
		disks, running := &flatDisks{}, true
		e, run, _ := vmCheckoutOn(t, disks, &running)
		if err := e.CanFlattenVMCheckout(run); err != nil {
			t.Fatalf("check: %v", err)
		}
	})
	t.Run("a disk from before the base was recorded", func(t *testing.T) {
		disks, running := &flatDisks{}, true
		e, run, disk := vmCheckoutOn(t, disks, &running)
		meta, err := e.readRunMeta(run)
		if err != nil {
			t.Fatal(err)
		}
		meta.DiskBase = ""
		if err = e.writeRunMeta(run, meta); err != nil {
			t.Fatal(err)
		}
		checkout := filepath.Dir(disk)
		if _, _, ok, diskErr := e.VMCheckoutDisk(t.Context(), checkout, "/workspace", 1000, 1000); diskErr != nil || !ok {
			t.Fatalf("checkout disk = %v, %v", ok, diskErr)
		}
		if meta, err = e.readRunMeta(run); err != nil || meta.DiskBase != "" {
			t.Fatalf("base of an existing disk %q, %v", meta.DiskBase, err)
		}
		if err = e.CanFlattenVMCheckout(run); err == nil || !strings.Contains(err.Error(), "was not recorded") {
			t.Fatalf("check: %v", err)
		}
	})
	t.Run("a store that does not flatten", func(t *testing.T) {
		running := false
		e, run, _ := vmCheckoutOn(t, &fakeDisks{}, &running)
		if err := e.CanFlattenVMCheckout(run); err == nil || !strings.Contains(err.Error(), "does not flatten") {
			t.Fatalf("check: %v", err)
		}
	})
}
