package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// On 2026-11-27 a production host short of memory logged "memory guard: no
// room on disk to save a session VM" 2,163 times in 30 minutes: launches and
// guests had taken the disk down to its reserve, a save needed 4 GiB more
// than that, and nothing could hand memory back.
func TestInTheSaveBandALaunchIsRefusedAndAMemorySaveFits(t *testing.T) {
	t.Parallel()
	e, mr := newMemoryEnv(t)
	// A 100 GiB disk on a 32 GiB host keeps 5 GiB, and 10 GiB above that
	// for memory saves.
	useLedger(e.sched, 32<<30)
	idle := e.launchVM(t, mr, "say pong", 2<<30)
	var free atomic.Uint64
	free.Store(8 << 30)
	setFreeBytes(e, &free)
	mr.setAvailable(3 << 30)

	e.guard(t)
	if !mr.isSaved(idle) {
		t.Fatal("the memory guard did not save an idle VM whose 2 GiB fit above the reserve")
	}
	if booked := e.sched.cfg.Ledger.Booked(); booked != 0 {
		t.Fatalf("the finished save left %d bytes booked", booked)
	}
	_, err := e.sched.reserveLaunch(t.Context(), "", false, nil)
	want := "scheduler: insufficient disk headroom: Cloudfield data filesystem has 8589934592 free bytes and 0 bytes booked by writes under way; " +
		"a launch needs 1073741824 bytes above the 16106127360 kept free (the 5368709120 reserve, 10737418240 for saving session VM memory): 8589934592 bytes short; " +
		"disk cleanup is saving the work of a sleeping session and removing its sandbox"
	if !errors.Is(err, ErrDiskFull) || !strings.HasPrefix(err.Error(), want) {
		t.Fatalf("a launch into the room kept for memory saves:\n%v\nwant\n%s...", err, want)
	}
}

func TestBelowTheReserveNothingIsWrittenAndAWakeStillStarts(t *testing.T) {
	t.Parallel()
	e, mr := newMemoryEnv(t)
	useLedger(e.sched, 32<<30)
	idle := e.launchVM(t, mr, "say pong", 2<<30)
	var free atomic.Uint64
	free.Store(6 << 30)
	setFreeBytes(e, &free)
	mr.setAvailable(3 << 30)

	e.guard(t)
	if mr.isSaved(idle) || mr.saveCount() != 0 {
		t.Fatal("the memory guard saved 2 GiB of memory into 1 GiB above the reserve")
	}
	run := e.runOf(t, idle)
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	e.sched.mu.Unlock()
	var err error
	waitFor(t, "an idle sleep tried", func() bool {
		err = e.sched.sleepLive(t.Context(), entry)
		return !errors.Is(err, errStayAwake)
	})
	var short *disk.Shortage
	if !errors.As(err, &short) || short.Class != disk.Save || short.Short() != 1<<30 || mr.saveCount() != 0 {
		t.Fatalf("an idle sleep the reserve has no room for reached the runtime, or gave no reason: %v", err)
	}
	if e.asleep(run) || containerState(e.container(t, run)) != "running" {
		t.Fatal("a refused save did not leave the session awake and its VM running")
	}
	if _, err = e.sched.reserveLaunch(t.Context(), "", false, nil); !errors.Is(err, ErrDiskFull) {
		t.Fatalf("a launch below the reserve: %v", err)
	}
	mr.setAvailable(24 << 30)
	free.Store(1 << 30)
	release, err := e.sched.reserveWake(t.Context(), run, idle, false)
	if err != nil {
		t.Fatalf("a wake with 1 GiB free, below the reserve: %v", err)
	}
	if _, err = e.sched.reserveWake(t.Context(), run, idle, false); !errors.Is(err, ErrDiskFull) || !strings.Contains(err.Error(), "free bytes and 1073741824 bytes booked by writes under way; a wake needs 1073741824 bytes: 1073741824 bytes short") {
		t.Fatalf("a second wake into the 1 GiB the first booked: %v", err)
	}
	release()
}

// A 64 GB disk on an 8 GiB host keeps 5 GiB and 6.4 GB for memory saves, so
// a launch needs 12.8 GB free of 64.
func TestASmallHostStillLaunchesOnAnEmptyDataDirectory(t *testing.T) {
	t.Parallel()
	const total, memory = uint64(64e9), uint64(8 << 30)
	var free atomic.Uint64
	e, _ := newAdmissionEnv(t, func(cfg *Config) {
		cfg.filesystemCapacity = func(string) (disk.Usage, error) {
			return disk.Usage{TotalBytes: total, FreeBytes: free.Load()}, nil
		}
	})
	useLedger(e.sched, memory)
	free.Store(total - 4<<30)
	release, err := e.sched.reserveLaunch(t.Context(), "", false, nil)
	if err != nil {
		t.Fatalf("a launch on an empty 64 GB data directory: %v", err)
	}
	release()
	line := disk.LinesFor(total, 0, memory).Growth
	if line != 5<<30+64e8 {
		t.Fatalf("growth line = %d", line)
	}
	free.Store(line + startupDiskBytes - 1)
	if _, err = e.sched.reserveLaunch(t.Context(), "", false, nil); !errors.Is(err, ErrDiskFull) {
		t.Fatalf("a launch one byte into the room kept for memory saves: %v", err)
	}
	free.Store(line + startupDiskBytes)
	if release, err = e.sched.reserveLaunch(t.Context(), "", false, nil); err != nil {
		t.Fatalf("a launch with exactly its room above the line: %v", err)
	}
	release()
}

// Docker's filesystem holds no saved VM memory: it keeps no room for it,
// and a save writing to the data filesystem takes none of its free space.
func TestAnotherFilesystemIsNotHeldToTheSaveBandOrToWritesOnTheDataFilesystem(t *testing.T) {
	t.Parallel()
	e, rt := newAdmissionEnv(t, func(cfg *Config) {
		cfg.filesystemCapacity = func(string) (disk.Usage, error) {
			return disk.Usage{TotalBytes: 2000 << 30, FreeBytes: 1000 << 30}, nil
		}
	})
	useLedger(e.sched, 64<<30)
	rt.host.Filesystems = []runtime.FilesystemCapacity{{Name: "Docker data-root", TotalBytes: 100 << 30, FreeBytes: 7 << 30}}
	saved, err := e.sched.bookSave(4 << 30)
	if err != nil {
		t.Fatal(err)
	}
	defer saved()
	release, err := e.sched.reserveLaunch(t.Context(), "", false, nil)
	if err != nil {
		t.Fatalf("a launch with 2 GiB above the reserve of Docker's filesystem, while a save writes to the data filesystem: %v", err)
	}
	release()
	m := e.sched.Machine(t.Context())
	want := []MachineFilesystem{
		{Name: disk.DataFilesystem, TotalBytes: 2000 << 30, FreeBytes: 1000 << 30, ReserveBytes: 84 << 30, SaveBandBytes: 64 << 30, BookedBytes: 4 << 30},
		{Name: "Docker data-root", TotalBytes: 100 << 30, FreeBytes: 7 << 30, ReserveBytes: 5 << 30},
	}
	if !slices.Equal(m.Filesystems, want) {
		t.Fatalf("filesystems = %+v\nwant          %+v", m.Filesystems, want)
	}
	if level, ok := e.sched.reclaimLevel(t.Context(), 100); !ok || !level.short {
		t.Fatal("Docker's filesystem, 2 GiB above its reserve, is not below its reclaim line")
	}
	rt.host.Filesystems[0].FreeBytes = 9 << 30
	if level, ok := e.sched.reclaimLevel(t.Context(), 100); !ok || level.short {
		t.Fatal("disk reclaim holds Docker's filesystem to the room kept for memory saves")
	}
}

// A start in flight is booked on the runtime's filesystems too, and the
// next start is held to it there, so the Machines page has to count it.
func TestTheMachineCountsAStartInFlightOnTheRuntimesFilesystem(t *testing.T) {
	t.Parallel()
	e, rt := newAdmissionEnv(t, func(cfg *Config) {
		cfg.filesystemCapacity = func(string) (disk.Usage, error) {
			return disk.Usage{TotalBytes: 2000 << 30, FreeBytes: 1000 << 30}, nil
		}
	})
	useLedger(e.sched, 0)
	rt.host.Filesystems = []runtime.FilesystemCapacity{{Name: "Docker data-root", TotalBytes: 100 << 30, FreeBytes: 7 << 30}}
	release, err := e.sched.reserveLaunch(t.Context(), "", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	m := e.sched.Machine(t.Context())
	want := []MachineFilesystem{
		{Name: disk.DataFilesystem, TotalBytes: 2000 << 30, FreeBytes: 1000 << 30, ReserveBytes: 20 << 30, BookedBytes: startupDiskBytes},
		{Name: "Docker data-root", TotalBytes: 100 << 30, FreeBytes: 7 << 30, ReserveBytes: 5 << 30, BookedBytes: startupDiskBytes},
	}
	if !slices.Equal(m.Filesystems, want) {
		t.Fatalf("filesystems = %+v\nwant          %+v", m.Filesystems, want)
	}
}

// A launch that only a write under way keeps out needs nothing freed, and
// disk cleanup, which had nothing to free for it, is not blamed.
func TestALaunchRefusedOnlyForBookedWritesSaysNothingHasToBeFreed(t *testing.T) {
	t.Parallel()
	var free atomic.Uint64
	e, _ := newAdmissionEnv(t, nil)
	setFreeBytes(e, &free)
	// A 100 GiB disk on a 32 GiB host: a launch needs 16 GiB free.
	useLedger(e.sched, 32<<30)
	free.Store(17 << 30)
	saved, err := e.sched.bookSave(2 << 30)
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.sched.reserveLaunch(t.Context(), "", false, nil)
	want := "scheduler: insufficient disk headroom: Cloudfield data filesystem has 18253611008 free bytes and 2147483648 bytes booked by writes under way; " +
		"a launch needs 1073741824 bytes above the 16106127360 kept free (the 5368709120 reserve, 10737418240 for saving session VM memory): 1073741824 bytes short; " +
		"no disk space has to be freed for it now: writes under way have booked the room, and what they write may still leave too little free once they end"
	if !errors.Is(err, ErrDiskFull) || err.Error() != want {
		t.Fatalf("a launch into room a save has booked:\n%v\nwant\n%s", err, want)
	}
	saved()
	release, err := e.sched.reserveLaunch(t.Context(), "", false, nil)
	if err != nil {
		t.Fatalf("a launch once the save ended: %v", err)
	}
	release()
}

// A filesystem really short of room outranks one that only writes under way
// hold: the refusal names it, and promises nothing once those writes end.
func TestALaunchShortOnOneFilesystemIsNotToldNothingHasToBeFreed(t *testing.T) {
	t.Parallel()
	var free atomic.Uint64
	e, rt := newAdmissionEnv(t, nil)
	setFreeBytes(e, &free)
	useLedger(e.sched, 32<<30)
	free.Store(17 << 30)
	rt.host.Filesystems = []runtime.FilesystemCapacity{{Name: "Docker data-root", TotalBytes: 100 << 30, FreeBytes: 11 << 29}}
	saved, err := e.sched.bookSave(2 << 30)
	if err != nil {
		t.Fatal(err)
	}
	defer saved()
	_, err = e.sched.reserveLaunch(t.Context(), "", false, nil)
	var short *disk.Shortage
	if !errors.As(err, &short) || short.Filesystem != "Docker data-root" || short.Lacking() != 1<<29 {
		t.Fatalf("a launch short on Docker's filesystem while a save holds the data filesystem: %v", err)
	}
	if !strings.Contains(err.Error(), "536870912 bytes short; disk cleanup ") || strings.Contains(err.Error(), "has to be freed") {
		t.Fatalf("the refusal does not end with what disk cleanup is doing: %v", err)
	}
}

// An idle sleep refused only for what a write under way had booked stamped
// its VM as one whose save failed, which kept it from the memory guard for
// five minutes after that write ended.
func TestAVMWhoseSleepWasRefusedForRoomIsSavedOnceTheRoomIsBack(t *testing.T) {
	t.Parallel()
	e, mr := newMemoryEnv(t)
	useLedger(e.sched, 32<<30)
	idle := e.launchVM(t, mr, "say pong", 2<<30)
	var free atomic.Uint64
	free.Store(8 << 30)
	setFreeBytes(e, &free)
	// Of the 3 GiB above the reserve, a write under way holds 2.
	written, err := e.sched.bookSave(2 << 30)
	if err != nil {
		t.Fatal(err)
	}
	run := e.runOf(t, idle)
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	e.sched.mu.Unlock()
	waitFor(t, "an idle sleep tried", func() bool {
		err = e.sched.sleepLive(t.Context(), entry)
		return !errors.Is(err, errStayAwake)
	})
	var short *disk.Shortage
	if !errors.As(err, &short) || short.Lacking() != 0 || mr.saveCount() != 0 {
		t.Fatalf("an idle sleep into room a write under way holds: %v", err)
	}
	written()
	mr.setAvailable(3 << 30)

	e.guard(t)
	if !mr.isSaved(idle) {
		t.Fatal("the memory guard left out an idle VM whose sleep was refused for room that is back")
	}
}

// A save books the memory its VM holds. With that unknown it would book
// nothing and write anything, so it is not started, as the memory guard
// starts none.
func TestASleepIsNotSavedWhenTheMemoryItsVMHoldsIsUnknown(t *testing.T) {
	t.Parallel()
	e, mr := newMemoryEnv(t)
	useLedger(e.sched, 32<<30)
	idle := e.launchVM(t, mr, "say pong", 2<<30)
	mr.memMu.Lock()
	delete(mr.vm, idle)
	mr.memMu.Unlock()
	run := e.runOf(t, idle)
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	e.sched.mu.Unlock()
	var err error
	waitFor(t, "an idle sleep tried", func() bool {
		err = e.sched.sleepLive(t.Context(), entry)
		return !errors.Is(err, errStayAwake)
	})
	if err == nil || !strings.Contains(err.Error(), "the memory the VM holds could not be read") || mr.saveCount() != 0 {
		t.Fatalf("a sleep of a VM whose memory is unknown reached the runtime, or gave no reason: %v", err)
	}
	if e.asleep(run) || containerState(e.container(t, run)) != "running" {
		t.Fatal("a refused save did not leave the session awake and its VM running")
	}
	if booked := e.sched.cfg.Ledger.Booked(); booked != 0 {
		t.Fatalf("the refused save left %d bytes booked", booked)
	}
}

// The runtime's filesystems are measured outside the ledger, so a start
// that has written and releases during another's probe would be in neither
// that measurement nor the bookings.
func TestAStartThatEndsDuringAnotherProbeIsStillCounted(t *testing.T) {
	t.Parallel()
	e, rt := newAdmissionEnv(t, func(cfg *Config) {
		cfg.filesystemCapacity = func(string) (disk.Usage, error) {
			return disk.Usage{TotalBytes: 2000 << 30, FreeBytes: 1000 << 30}, nil
		}
	})
	useLedger(e.sched, 0)
	// 1 GiB above the reserve, measured before the first start wrote its own.
	rt.host.Filesystems = []runtime.FilesystemCapacity{{Name: "Docker data-root", TotalBytes: 100 << 30, FreeBytes: 6 << 30}}
	first, err := e.sched.reserveLaunch(t.Context(), "", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	released := make(chan struct{})
	rt.probe = func(context.Context) error {
		go func() {
			first()
			close(released)
		}()
		deadline := time.Now().Add(200 * time.Millisecond)
		for e.sched.cfg.Ledger.Booked() != 0 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		return nil
	}
	_, err = e.sched.tryReserveCapacity(t.Context(), &memoryClaim{bytes: startupMemoryBytes})
	<-released
	if !errors.Is(err, ErrDiskFull) || !strings.Contains(err.Error(), "Docker data-root has 6442450944 free bytes and 1073741824 bytes booked by writes under way") {
		t.Fatalf("a start probed while the start before it ended, into the 1 GiB that start wrote: %v", err)
	}
}
