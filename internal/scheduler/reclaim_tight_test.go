package scheduler

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// storageRuntime is a VM host that measures one storage root of its own
// beside the data filesystem, and counts the drops of its kept checkout
// disks.
type storageRuntime struct {
	*saveRuntime
	root    atomic.Pointer[runtime.FilesystemCapacity]
	dropped atomic.Int32
}

func (r *storageRuntime) Capacity(context.Context) (runtime.HostCapacity, error) {
	host := healthyAdmissionHost()
	host.Filesystems = []runtime.FilesystemCapacity{*r.root.Load()}
	return host, nil
}

func (r *storageRuntime) SweepImages() error { return nil }

func (r *storageRuntime) DropKeptCheckoutDisks() error {
	r.dropped.Add(1)
	return nil
}

// Docker's storage on a filesystem of its own, 86% full of images in use,
// cost each launch its prepared checkout disk: no VM's disk is on that
// filesystem, so dropping them freed nothing there.
func TestATightDiskDropsOnlyDisksItHolds(t *testing.T) {
	t.Parallel()
	clock, advance := movableClock()
	rt := &storageRuntime{}
	const gib = 1 << 30
	rt.root.Store(&runtime.FilesystemCapacity{Name: "Docker data", TotalBytes: 100 * gib, FreeBytes: 14 * gib, Holds: runtime.ContainerStorage})
	e, _, _ := newSaveEnv(t, true, func(cfg *Config) {
		cfg.Now = clock
		rt.saveRuntime = cfg.Runtime.(*saveRuntime)
		cfg.Runtime = rt
	})
	e.sched.reclaimDisk(t.Context(), "")
	if rt.dropped.Load() != 0 {
		t.Fatalf("with only Docker's storage 86%% full the kept checkout disks were dropped %d times; want none, as they are not on that filesystem", rt.dropped.Load())
	}

	advance(reclaimSweepEvery)
	rt.root.Store(&runtime.FilesystemCapacity{Name: "Session VM disks", TotalBytes: 100 * gib, FreeBytes: 14 * gib, Holds: runtime.VMStorage})
	e.sched.reclaimDisk(t.Context(), "")
	if rt.dropped.Load() != 1 {
		t.Fatalf("with the VM disks' filesystem 86%% full the kept checkout disks were dropped %d times, want once", rt.dropped.Load())
	}
}
