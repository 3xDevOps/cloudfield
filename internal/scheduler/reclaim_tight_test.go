package scheduler

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// sandboxDisk is a filesystem of total bytes with free bytes left while each
// of holders, the closed sessions, still has its sandbox of held bytes.
func sandboxDisk(e *testEnv, total, free, held uint64, holders ...*domain.Run) {
	e.sched.cfg.filesystemCapacity = func(string) (disk.Usage, error) {
		left := free
		for _, run := range holders {
			if e.rt.byName(string(run.ID)) == nil {
				left += held
			}
		}
		return disk.Usage{TotalBytes: total, FreeBytes: left}, nil
	}
}

// A host 86% full, with 140 GiB free over a 24 GiB floor, kept every closed
// session's sandbox for its 720 hours: nothing was released until free space
// fell to the floor, where the disk guard pauses working sessions. The tight
// sweep releases them by fullness, the soonest to expire first, down to 80%
// and no further, and never drives an evidence capture.
func TestATightDiskReleasesClosedSandboxesSoonestToExpireFirst(t *testing.T) {
	clock, advance := movableClock()
	// Each sweep drops the kept checkout disks once.
	sweeps := 0
	e := newTestEnv(t, func(cfg *Config) {
		cfg.RunContainerTTL = 720 * time.Hour
		cfg.Now = clock
		cfg.Git = vmDiskGit{cfg.Git.(*fakeGit)}
		cfg.Runtime = &keptDiskRuntime{fakeRuntime: cfg.Runtime.(*fakeRuntime), dropped: func() { sweeps++ }}
	})
	capture := newSchedulerEvidenceCapture(e.ws.ID)
	e.sched.UseEvidence(capture)
	uncaptured, _ := e.launchFake(t, "guest disk went read-only")
	cause := errors.New("evidence: retain git state: guest: stage: read-only file system")
	capture.gitErr = func(run domain.RunID) error {
		if run == uncaptured.ID {
			return cause
		}
		return nil
	}
	if err := e.sched.CloseRun(t.Context(), uncaptured.ID, e.member.ID, domain.RunMerged); !errors.Is(err, cause) {
		t.Fatalf("close of a session whose capture fails = %v, want %v", err, cause)
	}
	oldest := closeRetained(t, e, "closed first")
	older := closeRetained(t, e, "closed second")
	newest := closeRetained(t, e, "closed last")
	// The failed capture's next try is due: only its own schedule makes it.
	advance(cleanupRetryBase)
	sub := e.subscribe(t)
	const gib = 1 << 30
	sandboxDisk(e, 1000*gib, 140*gib, 30*gib, uncaptured, oldest, older, newest)
	kept := func(run *domain.Run) bool { return e.rt.byName(string(run.ID)) != nil }

	e.sched.reclaimDisk(t.Context(), "")
	if kept(oldest) || kept(older) || !kept(newest) {
		t.Fatalf("at 86%% used the sweep kept: oldest %t, older %t, newest %t; want the two soonest to expire released, which is 80%%, and the newest kept",
			kept(oldest), kept(older), kept(newest))
	}
	if !kept(uncaptured) || finishCaptures(capture, uncaptured.ID) != 1 {
		t.Fatalf("the sandbox whose evidence is pending: kept %t after %d captures; want it kept and no capture made by the sweep",
			kept(uncaptured), finishCaptures(capture, uncaptured.ID))
	}
	if got := finishCaptures(capture, oldest.ID); got != 1 {
		t.Fatalf("releasing a sandbox made %d captures, want only the close's", got)
	}
	row, err := e.db.GetRun(t.Context(), oldest.ID)
	if err != nil || row.Reason != retainedReclaimedReason || retentionValid(row.Mode, row.Status, row.Reason) {
		t.Fatalf("the released session = %+v, %v; want reason %q, which no Relaunch takes", row, err, retainedReclaimedReason)
	}
	if note := timelineNote(t, sub, oldest.ID, "Removed this closed session's container early"); !strings.Contains(note, "85% full") {
		t.Fatalf("the release's note does not name the reason: %q", note)
	}

	advance(reclaimSweepEvery)
	e.sched.reclaimDisk(t.Context(), "")
	if !kept(newest) || sweeps != 1 {
		t.Fatalf("on a filesystem already back at 80%%: newest kept %t after %d sweeps, want it kept and no second sweep", kept(newest), sweeps)
	}

	// Full again with one sandbox left to release: the sweep after it finds
	// nothing, and is not repeated inside its period.
	sandboxDisk(e, 1000*gib, 30*gib, 30*gib, uncaptured, oldest, older, newest)
	advance(reclaimSweepEvery)
	for range 5 {
		e.sched.reclaimDisk(t.Context(), "")
	}
	if kept(newest) || !kept(uncaptured) || sweeps != 2 || finishCaptures(capture, uncaptured.ID) != 1 {
		t.Fatalf("5 requests on a filesystem that stays over 85%% full: newest kept %t, uncaptured kept %t, %d sweeps in all, %d captures; want one more sweep, which releases the newest and tries no capture",
			kept(newest), kept(uncaptured), sweeps, finishCaptures(capture, uncaptured.ID))
	}
	advance(reclaimSweepEvery)
	e.sched.reclaimDisk(t.Context(), "")
	if sweeps != 3 {
		t.Fatalf("%v later the sweep ran %d times in all, want 3", reclaimSweepEvery, sweeps)
	}
}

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
// cost every closed session VM its sandbox within 5 minutes of its close,
// and each launch its prepared checkout disk: no VM's disk is on that
// filesystem, so none of it freed a byte there.
func TestATightDiskReleasesOnlySandboxesItHolds(t *testing.T) {
	t.Parallel()
	clock, advance := movableClock()
	rt := &storageRuntime{}
	const gib = 1 << 30
	rt.root.Store(&runtime.FilesystemCapacity{Name: "Docker data", TotalBytes: 100 * gib, FreeBytes: 80 * gib, Holds: runtime.ContainerStorage})
	e, _, _ := newSaveEnv(t, true, func(cfg *Config) {
		cfg.RunContainerTTL = 720 * time.Hour
		cfg.Now = clock
		rt.saveRuntime = cfg.Runtime.(*saveRuntime)
		cfg.Runtime = rt
	})
	closed := e.launchACP(t, "say pong")
	waitItems(t, e.sched, closed.ID, "the session's turn", turnEnded("end_turn", 1))
	if err := e.sched.CloseRun(t.Context(), closed.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	kept := func() bool { return e.rt.byName(string(closed.ID)) != nil }

	rt.root.Store(&runtime.FilesystemCapacity{Name: "Docker data", TotalBytes: 100 * gib, FreeBytes: 14 * gib, Holds: runtime.ContainerStorage})
	e.sched.reclaimDisk(t.Context(), "")
	if !kept() || rt.dropped.Load() != 0 {
		t.Fatalf("with only Docker's storage 86%% full: the closed VM kept %t, kept checkout disks dropped %d times; want both left, as neither is on that filesystem",
			kept(), rt.dropped.Load())
	}

	advance(reclaimSweepEvery)
	rt.root.Store(&runtime.FilesystemCapacity{Name: "Session VM disks", TotalBytes: 100 * gib, FreeBytes: 14 * gib, Holds: runtime.VMStorage})
	e.sched.reclaimDisk(t.Context(), "")
	if kept() || rt.dropped.Load() != 1 {
		t.Fatalf("with the VM disks' filesystem 86%% full: the closed VM kept %t, kept checkout disks dropped %d times; want both released",
			kept(), rt.dropped.Load())
	}
}
