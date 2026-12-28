package home

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto"
)

func TestLockLeaseIsTheHostGrace(t *testing.T) {
	if LockLease != hostproto.Grace {
		t.Errorf("home.LockLease = %v and hostproto.Grace = %v; docs/vm-guest.md states them as one pair", LockLease, hostproto.Grace)
	}
}

// runLease runs s's lease loop for n ticks, each counted at the time now
// returns, and returns once it has counted them.
func runLease(s *server, n int, now func() time.Time) {
	ticks, stop, done := make(chan time.Time), make(chan struct{}), make(chan struct{})
	go func() { s.lease(ticks, stop, now); close(done) }()
	for range n {
		ticks <- time.Time{}
	}
	close(stop)
	<-done
}

// leaseTicksAt counts one tick at each of times.
func leaseTicksAt(s *server, times ...time.Time) {
	for _, at := range times {
		runLease(s, 1, func() time.Time { return at })
	}
}

// lastTick is when s counted its last tick, or now for none.
func lastTick(s *server) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastTick.IsZero() {
		return time.Now()
	}
	return s.lastTick
}

// leaseTicks counts n ticks a leaseTick apart, as a service that runs on.
func leaseTicks(s *server, n int) { leaseTicksAfter(s, leaseTick, n) }

// leaseTicksAfter is leaseTicks with the first tick gap after s's last.
func leaseTicksAfter(s *server, gap time.Duration, n int) {
	times := make([]time.Time, n)
	at := lastTick(s).Add(gap - leaseTick)
	for i := range times {
		at = at.Add(leaseTick)
		times[i] = at
	}
	leaseTicksAt(s, times...)
}

// A service that stalled with its guest, as under the memory brake, does
// not count its own stall as the guest's silence: a holder silent for all
// but a tick of the lease when the stall began keeps its locks for
// LockRenewInterval after it, and loses them if it stays silent that long.
func TestOwnStallLeavesTheGuestARenewal(t *testing.T) {
	c := newLeaseCase(t)
	c.hold()
	leaseTicks(c.s, lapseTicks-1)
	leaseTicksAfter(c.s, time.Hour, 1)
	leaseTicks(c.s, int(LockRenewInterval/leaseTick)-1)
	if rng, fl := c.othersTake(); rng || fl {
		t.Fatalf("within %v of the stall's end the other VM took the range %v, the flock %v; want neither", LockRenewInterval, rng, fl)
	}
	leaseTicks(c.s, 1)
	if rng, fl := c.othersTake(); !rng || !fl {
		t.Errorf("%v after the stall's end the other VM took the range %v, the flock %v; want both", LockRenewInterval, rng, fl)
	}
}

// The grace after a stall is the whole LockRenewInterval whatever the
// ticker's phase: the overdue tick that ends the stall comes 0.1 s before
// the next one is due, and the ten ticks due after it, the last 9.1 s
// after the stall, do not lapse the locks; the one 10.1 s after does.
func TestStallGraceIsTheWholeInterval(t *testing.T) {
	c := newLeaseCase(t)
	c.hold()
	leaseTicks(c.s, lapseTicks-1)
	last := lastTick(c.s)
	leaseTicksAt(c.s, last.Add(time.Minute-100*time.Millisecond))
	for k := range int(LockRenewInterval / leaseTick) {
		leaseTicksAt(c.s, last.Add(time.Minute+time.Duration(k)*leaseTick))
	}
	if rng, fl := c.othersTake(); rng || fl {
		t.Fatalf("9.1s after the stall the other VM took the range %v, the flock %v; want neither", rng, fl)
	}
	leaseTicksAt(c.s, last.Add(time.Minute+LockRenewInterval))
	if rng, fl := c.othersTake(); !rng || !fl {
		t.Errorf("10.1s after the stall the other VM took the range %v, the flock %v; want both", rng, fl)
	}
}

// A tick reads the time once it holds s.mu, so a stall spent waiting for
// it is seen: the tick that was queued behind it does not lapse the locks
// of a holder silent for all but a tick. now answers the time before the
// stall while s.mu is free, as a read before taking it would, and the
// time after it while s.mu is held.
func TestTickQueuedBehindAStallDoesNotLapse(t *testing.T) {
	c := newLeaseCase(t)
	c.hold()
	leaseTicks(c.s, lapseTicks-1)
	before := lastTick(c.s).Add(leaseTick)
	after := before.Add(time.Minute)
	runLease(c.s, 1, func() time.Time {
		if c.s.mu.TryLock() {
			c.s.mu.Unlock()
			return before
		}
		return after
	})
	if rng, fl := c.othersTake(); rng || fl {
		t.Errorf("after the queued tick the other VM took the range %v, the flock %v; want neither", rng, fl)
	}
}

// A gap of leaseStall between ticks is no stall: the count goes on.
func TestShortGapIsNoStall(t *testing.T) {
	c := newLeaseCase(t)
	c.hold()
	leaseTicks(c.s, lapseTicks-1)
	leaseTicksAfter(c.s, leaseStall, 1)
	if rng, fl := c.othersTake(); !rng || !fl {
		t.Errorf("after a gap of %v at the last tick the other VM took the range %v, the flock %v; want both", leaseStall, rng, fl)
	}
}

// leaseCase is a VM whose lock boot calls through the service's
// interceptor, and another VM over the same home.
type leaseCase struct {
	*keptCall
	n     uint64
	f     lockFile
	other *server
	peer  lockFile
}

func newLeaseCase(t *testing.T) *leaseCase {
	t.Helper()
	dir, _ := lockDir(t)
	c := &leaseCase{keptCall: &keptCall{t: t, s: lockVM(t, dir), k: newKept()}, f: lockFile{handle(1, unix.O_RDWR)}, other: lockVM(t, dir)}
	c.must(&guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: c.f.h})
	c.peer = openToLock(t, c.other, 1, "0/a.txt", unix.O_RDWR)
	return c
}

// call makes the lock boot's next operation and returns its errno, lock_gen
// and lock_seq.
func (c *leaseCase) call(req any) (syscall.Errno, uint64, uint64) {
	c.t.Helper()
	c.n++
	r, err := c.do(lockBoot, c.n, c.n, 1, req)
	errno := errnoOfReply(c.t, r, err)
	switch r := r.(type) {
	case *guestpb.HomeErrnoReply:
		return errno, r.GetLockGen(), r.GetLockSeq()
	case *guestpb.HomeLockReply:
		return errno, r.GetLockGen(), 0
	}
	return errno, 0, 0
}

func (c *leaseCase) must(req any) {
	c.t.Helper()
	if errno, _, _ := c.call(req); errno != 0 {
		c.t.Fatalf("%T = %v", req, errno)
	}
}

// hold takes a write lock on byte 0 and a write flock through the lock
// boot's handle, and returns the last answer's lock_seq.
func (c *leaseCase) hold() uint64 {
	c.t.Helper()
	var seq uint64
	for _, req := range []*guestpb.HomeLockRequest{c.f.span(1, unix.F_WRLCK, 0, 0), c.f.flock(unix.F_WRLCK)} {
		var errno syscall.Errno
		var gen uint64
		if errno, gen, seq = c.call(req); errno != 0 || gen != 1 {
			c.t.Fatalf("take %v = %v under generation %d, want 0 under 1", req, errno, gen)
		}
	}
	return seq
}

// othersTake reports whether the other VM takes a write lock on byte 0 and
// a write flock, and lets go of what it took.
func (c *leaseCase) othersTake() (rng, fl bool) {
	c.t.Helper()
	rng = lock(c.t, c.other, c.peer.span(9, unix.F_WRLCK, 0, 0)) == 0
	fl = lock(c.t, c.other, c.peer.flock(unix.F_WRLCK)) == 0
	_ = lock(c.t, c.other, c.peer.span(9, unix.F_UNLCK, 0, 0))
	_ = lock(c.t, c.other, c.peer.flock(unix.F_UNLCK))
	return rng, fl
}

// A VM not heard from for LockLease, in ticks a second apart, loses every
// lock it holds and keeps its handles. The lapse takes a lock_seq, and the
// next answer carries the new generation.
func TestSilentHolderLosesLocksAtLease(t *testing.T) {
	c := newLeaseCase(t)
	seq := c.hold()
	leaseTicks(c.s, lapseTicks-1)
	if rng, fl := c.othersTake(); rng || fl {
		t.Fatalf("one tick before the lease the other VM took the range %v, the flock %v; want neither", rng, fl)
	}
	leaseTicks(c.s, 1)
	if rng, fl := c.othersTake(); !rng || !fl {
		t.Fatalf("at the lease the other VM took the range %v, the flock %v; want both", rng, fl)
	}
	l := &c.s.locks
	if len(l.records)+len(l.flocks)+len(l.memfds) != 0 || l.fds != 0 || l.ranges != 0 || l.links != 0 || len(c.s.handles) != 1 {
		t.Errorf("after the lapse: %d records, %d flocks, %d memfds, %d fds, %d ranges, %d links, %d handles; want only the handle",
			len(l.records), len(l.flocks), len(l.memfds), l.fds, l.ranges, l.links, len(c.s.handles))
	}
	if errno, gen, next := c.call(c.f.span(1, unix.F_WRLCK, 0, 0)); errno != 0 || gen != 2 || next != seq+2 {
		t.Errorf("a lock on the same handle after the lapse = %v under generation %d with lock_seq %d; want 0 under 2 with %d", errno, gen, next, seq+2)
	}
}

// A silence with nothing held and nothing waiting changes nothing: the
// next lock answer is under the same generation with the next lock_seq.
func TestLapseWithNothingHeldChangesNothing(t *testing.T) {
	c := newLeaseCase(t)
	_, _, seq := c.call(&guestpb.HomeLockRenewRequest{})
	leaseTicks(c.s, 2*lapseTicks)
	if errno, gen, next := c.call(c.f.span(1, unix.F_WRLCK, 0, 0)); errno != 0 || gen != 1 || next != seq+1 {
		t.Errorf("a lock after a silence with nothing held = %v under generation %d with lock_seq %d; want 0 under 1 with %d", errno, gen, next, seq+1)
	}
}

// Each lock call of the lock boot starts its silence again: one every
// LockLease less a tick keeps the locks.
func TestLockCallsRenew(t *testing.T) {
	c := newLeaseCase(t)
	c.hold()
	for _, req := range []any{
		&guestpb.HomeLockRenewRequest{},
		getlk{c.f.span(2, unix.F_RDLCK, 5, 5)},
		c.f.span(2, unix.F_RDLCK, 5, 5),
		lockRelease{c.f.whole(2, unix.F_UNLCK)},
	} {
		leaseTicks(c.s, lapseTicks-1)
		if errno, gen, _ := c.call(req); errno != 0 || gen != 1 {
			t.Fatalf("%T = %v under generation %d, want 0 under 1", req, errno, gen)
		}
	}
	leaseTicks(c.s, lapseTicks-1)
	if rng, fl := c.othersTake(); rng || fl {
		t.Errorf("the other VM took the range %v, the flock %v; want neither", rng, fl)
	}
}

// Other calls do not renew: a guest whose lock calls stopped, as in a
// session frozen inside the VM, loses its locks while its other calls go on.
func TestOtherCallsDoNotRenew(t *testing.T) {
	c := newLeaseCase(t)
	c.hold()
	h := handle(2, unix.O_RDWR)
	reqs := []any{
		&guestpb.HomeOpenRequest{Path: "0/dir/login.json", Handle: h},
		&guestpb.HomeWriteRequest{Path: "0/dir/login.json", Handle: h, Data: []byte("x")},
		&guestpb.HomeReadRequest{Path: "0/a.txt", Handle: c.f.h, Size: 5},
		&guestpb.HomeHandleRequest{Path: "0/dir/login.json", Handle: h},
	}
	every := lapseTicks / len(reqs)
	for _, req := range reqs {
		leaseTicks(c.s, every)
		c.must(req)
	}
	leaseTicks(c.s, lapseTicks-every*len(reqs))
	if rng, fl := c.othersTake(); !rng || !fl {
		t.Errorf("the other VM took the range %v, the flock %v; want both", rng, fl)
	}
}

// A lapse ends a wait of the silent VM, which holds nothing else, with
// EAGAIN under the new generation, and the wait takes nothing once the
// holder lets go.
func TestLapseEndsWaiterWithoutTaking(t *testing.T) {
	c := newLeaseCase(t)
	c.s.waitSlice = time.Minute
	if errno := lock(t, c.other, c.peer.span(9, unix.F_WRLCK, 0, 0)); errno != 0 {
		t.Fatal(errno)
	}
	c.n++
	done := make(chan syscall.Errno, 1)
	var gen uint64
	go func(n uint64) {
		r, err := c.do(lockBoot, n, n, 1, waiting(c.f.span(1, unix.F_WRLCK, 0, 0)))
		if err != nil {
			done <- unix.EIO
			return
		}
		gen = r.(*guestpb.HomeErrnoReply).GetLockGen()
		done <- syscall.Errno(r.(*guestpb.HomeErrnoReply).GetErrno())
	}(c.n)
	untilWaiting(t, c.s, 1, done)
	leaseTicks(c.s, lapseTicks)
	_ = lock(t, c.other, c.peer.span(9, unix.F_UNLCK, 0, 0))
	if errno := <-done; errno != unix.EAGAIN || gen != 2 || len(c.s.locks.records) != 0 {
		t.Errorf("the wait across the lapse = %v under generation %d with %d records; want EAGAIN under 2 with none", errno, gen, len(c.s.locks.records))
	}
}

// A lapse ends the VM's locks on a read-only share's stand-in too, which
// only its own open files meet.
func TestLapseDropsReadOnlyShareLocks(t *testing.T) {
	c := newLeaseCase(t)
	ro := lockFile{handle(2, unix.O_RDONLY)}
	c.must(&guestpb.HomeOpenRequest{Path: "1/a.txt", Handle: ro.h})
	c.must(ro.flock(unix.F_RDLCK))
	c.must(ro.span(1, unix.F_RDLCK, 0, 0))
	mine := openToLock(t, c.s, 3, "1/a.txt", unix.O_RDONLY)
	if errno := lock(t, c.s, mine.flock(unix.F_WRLCK)); errno != unix.EAGAIN {
		t.Fatalf("another open file's flock before the lapse = %v, want EAGAIN", errno)
	}
	leaseTicks(c.s, lapseTicks)
	if l := &c.s.locks; len(l.memfds) != 0 || l.fds != 0 || l.ranges != 0 {
		t.Errorf("after the lapse: %d memfds, %d fds, %d ranges; want none", len(l.memfds), l.fds, l.ranges)
	}
	if errno := lock(t, c.s, mine.flock(unix.F_WRLCK)); errno != 0 {
		t.Errorf("another open file's flock after the lapse = %v, want 0", errno)
	}
}

// After a reboot the old boot is silent and its locks lapse; the new
// boot's lock calls are refused, renew nothing and stay refused, since the
// lapse does not free the claim.
func TestRebootedBootsLocksLapse(t *testing.T) {
	c := newLeaseCase(t)
	c.hold()
	refused := func(n uint64) {
		t.Helper()
		for i, req := range []any{&guestpb.HomeLockRenewRequest{}, c.f.span(3, unix.F_RDLCK, 5, 5)} {
			if errno := c.errno(otherBoot, 2*n+uint64(i)+1, 1, 1, req); errno != unix.ENOLCK {
				t.Fatalf("the new boot's %T = %v, want ENOLCK", req, errno)
			}
		}
	}
	const every = 5
	for n := range uint64(lapseTicks / every) {
		refused(n)
		leaseTicks(c.s, every)
	}
	if rng, fl := c.othersTake(); !rng || !fl {
		t.Errorf("the other VM took the range %v, the flock %v; want both", rng, fl)
	}
	refused(uint64(lapseTicks / every))
}

// LockRenew is never kept, so renewals while an earlier operation is
// unfinished leave room for the lock calls' results.
func TestRenewKeepsNoResult(t *testing.T) {
	c := newLeaseCase(t)
	for n := uint64(2); n < maxKept+10; n++ {
		if errno := c.errno(lockBoot, n, 1, 1, &guestpb.HomeLockRenewRequest{}); errno != 0 {
			t.Fatal(errno)
		}
	}
	take := c.f.span(1, unix.F_WRLCK, 0, 0)
	if errno := c.errno(lockBoot, maxKept+10, 1, 1, take); errno != 0 {
		t.Fatal(errno)
	}
	runs := c.runs
	if _, err := c.do(lockBoot, maxKept+10, 1, 2, take); err != nil || c.runs != runs {
		t.Errorf("the repeat of a Lock after %d renewals = %v, ran again %v; want its kept answer", maxKept, err, c.runs != runs)
	}
}

// TestLockServiceHolder is not a test: frozenHolder runs it as another
// VM's service in a process of its own, which takes a write lock on all of
// HOME_LOCK_SERVICE's home/a.txt, prints "locked" and holds it until killed.
func TestLockServiceHolder(t *testing.T) {
	dir := os.Getenv("HOME_LOCK_SERVICE")
	if dir == "" {
		t.Skip("a helper process of frozenHolder")
	}
	s := lockVM(t, dir)
	f := openToLock(t, s, 1, "0/a.txt", unix.O_RDWR)
	if errno := lock(t, s, f.whole(1, unix.F_WRLCK)); errno != 0 {
		fmt.Println(errno)
		return
	}
	fmt.Println("locked")
	_, _ = io.Copy(io.Discard, os.Stdin)
}

// frozenHolder starts TestLockServiceHolder over dir, stops it with
// SIGSTOP once it holds its lock, and returns a func that kills it.
func frozenHolder(t *testing.T, dir string) func() {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockServiceHolder$")
	cmd.Env = append(os.Environ(), "HOME_LOCK_SERVICE="+dir)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	kill := sync.OnceFunc(func() { _ = cmd.Process.Kill(); _ = in.Close(); _ = cmd.Wait() })
	t.Cleanup(kill)
	if line, _ := bufio.NewReader(out).ReadString('\n'); strings.TrimSpace(line) != "locked" {
		t.Fatalf("the holder's service printed %q, want \"locked\"", line)
	}
	if err := cmd.Process.Signal(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	return kill
}

// A lock a stopped service holds stays held, and goes when the process
// ends: a waiter in another VM then takes it. SIGSTOP stands in for the
// memory brake's freeze of the VM's unit and SIGKILL for the end of the
// monitor that a save brings. The holder runs no lease ticker; what its
// lease does across a freeze is TestOwnStallLeavesTheGuestARenewal's.
func TestWaiterGetsLockAfterFrozenHolderIsSaved(t *testing.T) {
	dir, _ := lockDir(t)
	save := frozenHolder(t, dir)
	s := lockVM(t, dir)
	f := openToLock(t, s, 1, "0/a.txt", unix.O_RDWR)
	s.waitSlice = 10 * time.Millisecond
	for range 3 {
		if errno := lock(t, s, waiting(f.whole(1, unix.F_WRLCK))); errno != unix.EAGAIN {
			t.Fatalf("a slice of the wait while the holder is frozen = %v, want EAGAIN", errno)
		}
	}
	s.waitSlice = time.Minute
	done := lockAsync(t, s, waiting(f.whole(1, unix.F_WRLCK)))
	untilWaiting(t, s, 1, done)
	save()
	if errno := <-done; errno != 0 {
		t.Errorf("the wait after the holder's service ended = %v, want the lock", errno)
	}
}
