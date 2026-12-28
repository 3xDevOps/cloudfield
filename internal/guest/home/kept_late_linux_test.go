package home

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// lateCase is the lock boot of one VM, which has heard this service and
// opened a.txt as handle 1 in operation 1, and another VM over the same
// home with a.txt open.
type lateCase struct {
	*keptCall
	f     lockFile
	other *server
	peer  lockFile
}

func newLateCase(t *testing.T) *lateCase {
	t.Helper()
	dir, _ := lockDir(t)
	c := &lateCase{keptCall: &keptCall{t: t, s: lockVM(t, dir), k: newKept()}, f: lockFile{handle(1, unix.O_RDWR)}, other: lockVM(t, dir)}
	c.heard = c.k.service
	c.must(1, 1, 1, &guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: c.f.h})
	c.peer = openToLock(t, c.other, 1, "0/a.txt", unix.O_RDWR)
	return c
}

func (c *lateCase) must(n, below uint64, attempt int, req any) {
	c.t.Helper()
	if errno := c.errno(lockBoot, n, below, attempt, req); errno != 0 {
		c.t.Fatalf("%T operation %d attempt %d = %v", req, n, attempt, errno)
	}
}

// refused makes a call that must be refused as lost without running.
func (c *lateCase) refused(n, below uint64, attempt int, req any) {
	c.t.Helper()
	runs := c.runs
	if _, err := c.do(lockBoot, n, below, attempt, req); !lost(err) || c.runs != runs {
		c.t.Errorf("%T operation %d attempt %d below %d = %v, ran %v; want its result lost and no run", req, n, attempt, below, err, c.runs != runs)
	}
}

// othersTake reports whether the other VM takes byte 0 and then drops it.
func (c *lateCase) othersTake() bool {
	ok := lock(c.t, c.other, c.peer.span(9, unix.F_WRLCK, 0, 0)) == 0
	_ = lock(c.t, c.other, c.peer.span(9, unix.F_UNLCK, 0, 0))
	return ok
}

// A first attempt the guest gave up on, here after the 2-minute limit of
// its attempt, reaches the service after the operation was answered by a
// repeat and done-below passed it. It is refused and changes no lock.
func TestLateFirstAttemptOfALockCallIsRefused(t *testing.T) {
	t.Run("take", func(t *testing.T) {
		c := newLateCase(t)
		take := c.f.span(1, unix.F_WRLCK, 0, 0)
		c.must(2, 2, 2, take)
		c.must(3, 3, 1, c.f.span(1, unix.F_UNLCK, 0, 0))
		c.refused(2, 2, 1, take)
		if n := len(c.s.locks.records); n != 0 {
			t.Errorf("the service holds %d records after the late take, want none", n)
		}
		c.other.waitSlice = 2 * time.Second
		if errno := lock(t, c.other, waiting(c.peer.span(9, unix.F_WRLCK, 0, 0))); errno != 0 {
			t.Errorf("another VM's waiting take after the late take = %v, want 0", errno)
		}
	})
	t.Run("unlock", func(t *testing.T) {
		c := newLateCase(t)
		take, unlock := c.f.span(1, unix.F_WRLCK, 0, 0), c.f.span(1, unix.F_UNLCK, 0, 0)
		c.must(2, 2, 1, take)
		c.must(3, 3, 2, unlock)
		c.must(4, 4, 1, take)
		c.refused(3, 3, 1, unlock)
		if c.othersTake() {
			t.Error("another VM took byte 0 after the late unlock: the owner's later take is gone")
		}
	})
	t.Run("LockRelease", func(t *testing.T) {
		c := newLateCase(t)
		take := c.f.span(1, unix.F_WRLCK, 0, 0)
		c.must(2, 2, 1, take)
		c.must(3, 3, 2, lockRelease{c.f.span(1, unix.F_UNLCK, 0, 0)})
		c.must(4, 4, 1, take)
		c.refused(3, 3, 1, lockRelease{c.f.span(1, unix.F_UNLCK, 0, 0)})
		if c.othersTake() {
			t.Error("another VM took byte 0 after the late LockRelease: the owner's later take is gone")
		}
	})
	t.Run("flock take", func(t *testing.T) {
		c := newLateCase(t)
		c.must(2, 2, 2, c.f.flock(unix.F_WRLCK))
		c.must(3, 3, 1, c.f.flock(unix.F_UNLCK))
		c.refused(2, 2, 1, c.f.flock(unix.F_WRLCK))
		if errno := lock(t, c.other, c.peer.flock(unix.F_WRLCK)); errno != 0 || len(c.s.locks.flocks) != 0 {
			t.Errorf("another VM's flock after the late flock = %v with %d flocks held here, want 0 and none", errno, len(c.s.locks.flocks))
		}
	})
	t.Run("flock unlock", func(t *testing.T) {
		c := newLateCase(t)
		c.must(2, 2, 1, c.f.flock(unix.F_WRLCK))
		c.must(3, 3, 2, c.f.flock(unix.F_UNLCK))
		c.must(4, 4, 1, c.f.flock(unix.F_WRLCK))
		c.refused(3, 3, 1, c.f.flock(unix.F_UNLCK))
		if errno := lock(t, c.other, c.peer.flock(unix.F_WRLCK)); errno == 0 {
			t.Error("another VM took the flock after the late flock unlock: the owner's later flock is gone")
		}
	})
}

// A write whose attempt timed out ends with EIO, and done-below passes it
// with the next call; the attempt, read late, does not overwrite the later
// write.
func TestLateFirstAttemptOfAWriteIsRefused(t *testing.T) {
	dir, s := fixture(t)
	c := &lateCase{keptCall: &keptCall{t: t, s: s, k: newKept()}}
	c.heard = c.k.service
	h := handle(1, unix.O_WRONLY)
	c.must(1, 1, 1, &guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: h})
	c.must(3, 3, 1, &guestpb.HomeWriteRequest{Path: "0/a.txt", Handle: h, Data: []byte("B")})
	c.refused(2, 2, 1, &guestpb.HomeWriteRequest{Path: "0/a.txt", Handle: h, Data: []byte("A")})
	if data, _ := os.ReadFile(filepath.Join(dir, "home/a.txt")); string(data) != "Bello" {
		t.Errorf("the file = %q, want Bello: the later write stands", data)
	}
}

// The check never refuses a live attempt: done-below may equal its number,
// and only a number below it is refused.
func TestDoneBelowRefusesOnlyNumbersBelowIt(t *testing.T) {
	c := newLateCase(t)
	c.must(5, 5, 1, c.f.span(1, unix.F_WRLCK, 0, 0))
	c.must(6, 6, 1, c.f.span(1, unix.F_UNLCK, 0, 0))
	c.refused(5, 5, 1, c.f.span(1, unix.F_WRLCK, 0, 0))
	if !c.othersTake() {
		t.Error("another VM could not take byte 0 after operation 5, one below done-below, was refused")
	}
}

// Two attempts of one operation in flight together, with done-below at
// its number on another call meanwhile, are answered from one run.
func TestConcurrentAttemptsAtDoneBelowShareOneRun(t *testing.T) {
	k := newKept()
	release, started := make(chan struct{}), make(chan struct{})
	var runs atomic.Int32
	var handler grpc.UnaryHandler = func(context.Context, any) (any, error) {
		if runs.Add(1) == 1 {
			close(started)
		}
		<-release
		return &guestpb.HomeErrnoReply{}, nil
	}
	call := func(method, n, attempt, below string, h grpc.UnaryHandler) (any, error) {
		ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs(OpIDKey, lockBoot+"-"+n, AttemptKey, attempt, DoneBelowKey, below, ServiceKey, k.service))
		return k.intercept(ctx, &guestpb.HomeHandleRequest{Handle: handle(1, unix.O_RDONLY)}, &grpc.UnaryServerInfo{FullMethod: "/guestpb.Home/" + method}, h)
	}
	var wg sync.WaitGroup
	replies := make([]any, 2)
	errs := make([]error, 2)
	first := make(chan struct{})
	wg.Go(func() { replies[0], errs[0] = call("Fsync", "7", "1", "7", handler); close(first) })
	select {
	case <-started:
	case <-first:
		t.Fatalf("attempt 1 at done-below = %v, want it run", errs[0])
	}
	read := func(context.Context, any) (any, error) { return &guestpb.HomeReadReply{}, nil }
	if _, err := call("Read", "8", "1", "7", read); err != nil {
		t.Fatal(err)
	}
	wg.Go(func() { replies[1], errs[1] = call("Fsync", "7", "2", "7", handler) })
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if errs[0] != nil || errs[1] != nil || replies[0] != replies[1] || runs.Load() != 1 {
		t.Errorf("attempts = %v, %v, same reply %v, runs %d; want one run answering both", errs[0], errs[1], replies[0] == replies[1], runs.Load())
	}
}

// A repeat refused as lost while done-below has not passed its number
// keeps the refusal, so its first attempt, read later, is refused as well.
func TestFirstAttemptAfterItsRepeatWasRefusedIsRefused(t *testing.T) {
	c := newLateCase(t)
	take, unlock := c.f.span(1, unix.F_WRLCK, 0, 0), c.f.span(1, unix.F_UNLCK, 0, 0)
	c.heard = "an-earlier-run"
	c.refused(5, 2, 2, take)
	c.heard = c.k.service
	c.must(6, 2, 1, take)
	c.must(7, 2, 1, unlock)
	c.heard = "an-earlier-run"
	c.refused(5, 2, 1, take)
	if !c.othersTake() {
		t.Error("another VM could not take byte 0: the first attempt of the refused repeat ran")
	}
	c.heard = c.k.service
	c.must(8, 8, 1, &guestpb.HomeLockRenewRequest{})
	if n := len(c.k.lockTable.results); n != 0 {
		t.Errorf("%d results kept once done-below passed the refusal, want 0", n)
	}
}

// A call from an older connection is refused without keeping the refusal:
// its operation may still be in flight on the newer one.
func TestRefusalOnAnOlderConnectionIsNotKept(t *testing.T) {
	c := newLateCase(t)
	take := c.f.span(1, unix.F_WRLCK, 0, 0)
	c.conn = 2
	c.must(2, 2, 1, &guestpb.HomeLockRenewRequest{})
	runs := c.runs
	if _, err := c.doIn(t.Context(), 1, lockBoot, 3, 3, 2, take); !lost(err) || c.runs != runs {
		t.Fatalf("a repeat on the older connection = %v, ran %v; want it refused", err, c.runs != runs)
	}
	c.must(3, 3, 3, take)
	if c.othersTake() {
		t.Error("another VM took byte 0: the repeat on the newer connection did not run")
	}
}

// A Release the guest gave up on still runs when it arrives late: the kernel
// sent it once nothing used the file, and a guest without locks does not
// send it again, so a refusal would leave the host's handle open.
func TestLateReleaseClosesItsHandle(t *testing.T) {
	t.Run("without locks", func(t *testing.T) {
		_, s := fixture(t)
		c := &lateCase{keptCall: &keptCall{t: t, s: s, k: newKept()}}
		c.heard = c.k.service
		c.must(1, 1, 1, &guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: handle(1, unix.O_RDONLY)})
		c.must(3, 3, 1, &guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: handle(2, unix.O_RDONLY)})
		c.must(2, 2, 1, &guestpb.HomeHandleRequest{Handle: handle(1, unix.O_RDONLY)})
		if _, open := s.handles[1]; open {
			t.Error("handle 1 is still open on the host after its late Release")
		}
	})
	t.Run("with locks", func(t *testing.T) {
		c := newLateCase(t)
		c.must(2, 2, 1, c.f.span(1, unix.F_WRLCK, 0, 0))
		c.must(3, 3, 1, c.f.flock(unix.F_WRLCK))
		// The Release, operation 4, ended without an answer, as after its
		// repeat was refused as lost, and the guest's next call passed it.
		c.must(5, 5, 1, &guestpb.HomeLockRenewRequest{})
		c.must(4, 4, 1, &guestpb.HomeHandleRequest{Handle: c.f.h})
		if _, open := c.s.handles[1]; open || len(c.s.locks.records) != 0 || len(c.s.locks.flocks) != 0 || !c.othersTake() {
			t.Errorf("after the late Release: handle open %v, %d records, %d flocks, another VM takes byte 0 %v; want none held",
				open, len(c.s.locks.records), len(c.s.locks.flocks), c.othersTake())
		}
		_ = c.errno(lockBoot, 6, 6, 1, &guestpb.HomeHandleRequest{Handle: c.f.h})
		if _, open := c.s.handles[1]; open || len(c.s.locks.records) != 0 || !c.othersTake() {
			t.Errorf("after the guest's Release sent again: handle open %v, %d records; want nothing changed", open, len(c.s.locks.records))
		}
	})
}
