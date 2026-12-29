package home

import (
	"context"
	"strconv"
	"testing"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// fullLockTable has c's lock boot open c.f on a.txt, write-lock its byte 0
// and take a shared flock through it, then fills the boot's kept results
// to maxKept with done-below at 1. It returns the next operation number.
func fullLockTable(c *bootCase) uint64 {
	c.t.Helper()
	c.heard = c.k.service
	c.open(lockBoot, 1)
	c.want(lockBoot, 2, 1, c.f.span(1, unix.F_WRLCK, 0, 0), 0)
	c.want(lockBoot, 3, 1, c.f.flock(unix.F_RDLCK), 0)
	return fillTable(c, &c.k.lockTable, 4)
}

// fillTable keeps results of the lock boot's calls in t, numbered from n with
// done-below at 1, until t holds maxKept, and returns the next number.
func fillTable(c *bootCase, t *table, n uint64) uint64 {
	c.t.Helper()
	info := &grpc.UnaryServerInfo{FullMethod: "/guestpb.Home/Fsync"}
	handler := func(context.Context, any) (any, error) { return &guestpb.HomeErrnoReply{}, nil }
	for ; len(t.results) < maxKept; n++ {
		ctx := metadata.NewIncomingContext(c.t.Context(), metadata.Pairs(OpIDKey, lockBoot+"-"+strconv.FormatUint(n, 10), AttemptKey, "1", DoneBelowKey, "1"))
		if _, err := c.k.intercept(ctx, &guestpb.HomeHandleRequest{}, info, handler); err != nil {
			c.t.Fatal(err)
		}
	}
	return n
}

// A Release that ran unkept before its boot claimed the locks, its answer
// lost, does not run again after the claim: the claim keeps the span it
// ran in, so its repeat is refused as lost, and a lock taken since through
// a new open under the same handle id stays.
func TestReleaseRunUnkeptBeforeTheClaimRunsOnce(t *testing.T) {
	c := newBootCase(t)
	c.heard = c.k.service
	c.open(lockBoot, 1)
	n := fillTable(c, &c.k.table, 2)
	release := &guestpb.HomeHandleRequest{Handle: c.f.h}
	c.want(lockBoot, n, 1, release, 0)
	if errno := c.errno(lockBoot, n+1, n, 1, &guestpb.HomeLockRenewRequest{}); errno != 0 {
		t.Fatal(errno)
	}
	c.open(lockBoot, n+2)
	c.want(lockBoot, n+3, 1, c.f.span(1, unix.F_WRLCK, 0, 0), 0)
	if _, err := c.do(lockBoot, n, n, 2, release); !lost(err) || !c.held() {
		t.Errorf("the repeat of the Release after the claim = %v, byte 0 held %v; want its result lost and the lock held", err, c.held())
	}
}

// heldByte5 reports whether another VM's write lock on byte 5 is refused.
func (c *bootCase) heldByte5() bool {
	r, _ := c.other.Getlk(c.t.Context(), c.peer.span(9, unix.F_WRLCK, 5, 5))
	return r.GetType() != unix.F_UNLCK
}

// Past the kept bound every Lock and LockRelease, waiting or not, answers
// ENOLCK with lock_seq 0 before it runs, and a Release EBUSY: no range is
// taken or dropped, the shared flock is neither converted nor dropped, as
// the guest reads lock_seq 0, and the handle stays open. Getlk and
// LockRenew, never kept, still run, and an ordinary call still runs
// unkept, its repeat failed as lost, as on main.
func TestLockCallsPastTheKeptBoundDoNotRun(t *testing.T) {
	c := newBootCase(t)
	n := fullLockTable(c)
	seq := c.s.lockSeq
	for _, req := range []any{
		c.f.span(1, unix.F_WRLCK, 5, 5),
		c.f.span(1, unix.F_UNLCK, 0, 0),
		c.f.flock(unix.F_WRLCK),
		c.f.flock(unix.F_UNLCK),
		waiting(c.f.span(1, unix.F_WRLCK, 5, 5)),
		waiting(c.f.flock(unix.F_WRLCK)),
		lockRelease{c.f.whole(1, unix.F_UNLCK)},
	} {
		runs := c.runs
		r, err := c.do(lockBoot, n, 1, 1, req)
		n++
		errno := errnoOfReply(t, r, err)
		if reply := r.(*guestpb.HomeErrnoReply); errno != unix.ENOLCK || reply.GetLockSeq() != 0 || reply.GetLockGen() != 0 || c.runs != runs {
			t.Errorf("%v past the bound = %v, lock_seq %d, lock_gen %d, ran %v; want ENOLCK, 0, 0, not run", req, errno, reply.GetLockSeq(), reply.GetLockGen(), c.runs != runs)
		}
	}
	runs := c.runs
	r, err := c.do(lockBoot, n, 1, 1, &guestpb.HomeHandleRequest{Handle: c.f.h})
	n++
	if errno := errnoOfReply(t, r, err); errno != unix.EBUSY || r.(*guestpb.HomeErrnoReply).GetLockSeq() != 0 || c.runs != runs {
		t.Errorf("Release past the bound = %v, lock_seq %d, ran %v; want EBUSY, 0, not run", errno, r.(*guestpb.HomeErrnoReply).GetLockSeq(), c.runs != runs)
	}
	open, _ := c.s.known(c.f.h)
	exclusive := lock(t, c.other, c.peer.flock(unix.F_WRLCK))
	shared := lock(t, c.other, c.peer.flock(unix.F_RDLCK))
	_ = lock(t, c.other, c.peer.flock(unix.F_UNLCK))
	if open == nil || !c.held() || c.heldByte5() || exclusive != unix.EAGAIN || shared != 0 || c.s.lockSeq != seq {
		t.Errorf("after the refusals: handle open %v, byte 0 held %v, byte 5 held %v, another VM's exclusive flock %v, shared %v, lock_seq moved %v; want true, true, false, EAGAIN, 0, false",
			open != nil, c.held(), c.heldByte5(), exclusive, shared, c.s.lockSeq != seq)
	}

	runs = c.runs
	probe, err := c.do(lockBoot, n, 1, 1, getlk{c.f.span(2, unix.F_WRLCK, 0, 0)})
	if err != nil || c.runs != runs+1 || probe.(*guestpb.HomeLockReply).GetLockGen() == 0 {
		t.Errorf("Getlk past the bound = %v, ran %v, want it run", err, c.runs != runs)
	}
	renewed, err := c.do(lockBoot, n+1, 1, 1, &guestpb.HomeLockRenewRequest{})
	if err != nil || c.runs != runs+2 || renewed.(*guestpb.HomeErrnoReply).GetLockSeq() == 0 {
		t.Errorf("LockRenew past the bound = %v, ran %v, want it run", err, c.runs != runs+1)
	}
	write := &guestpb.HomeWriteRequest{Path: "0/a.txt", Handle: c.f.h, Data: []byte("X")}
	c.want(lockBoot, n+2, 1, write, 0)
	if _, err = c.do(lockBoot, n+2, 1, 2, write); !lost(err) {
		t.Errorf("the repeat of a Write that ran past the bound = %v, want its result lost", err)
	}
}

// The answer to a refused Lock can be lost, here between two Writes that
// ran unkept on either side of it. Its repeat is refused again while there
// is no room, not failed as lost, and once done-below makes room it runs
// as a first attempt: what it answers is what it did.
func TestRepeatOfALostLockRefusalRunsOnceThereIsRoom(t *testing.T) {
	c := newBootCase(t)
	n := fullLockTable(c)
	write := &guestpb.HomeWriteRequest{Path: "0/a.txt", Handle: c.f.h, Data: []byte("x")}
	take := c.f.span(1, unix.F_WRLCK, 5, 5)
	c.want(lockBoot, n, 1, write, 0)
	c.want(lockBoot, n+1, 1, take, unix.ENOLCK)
	c.want(lockBoot, n+2, 1, write, 0)
	c.want(lockBoot, n+1, 2, take, unix.ENOLCK)
	if c.heldByte5() {
		t.Fatal("byte 5 is held after two refusals")
	}
	if errno := c.errno(lockBoot, n+3, n+1, 1, &guestpb.HomeLockRenewRequest{}); errno != 0 {
		t.Fatal(errno)
	}
	r, err := c.do(lockBoot, n+1, n+1, 2, take)
	if err != nil {
		t.Fatalf("the repeat once done-below made room = %v, want it run", err)
	}
	if reply := r.(*guestpb.HomeErrnoReply); reply.GetErrno() != 0 || reply.GetLockSeq() == 0 || !c.heldByte5() {
		t.Errorf("the repeat once there is room = %+v, byte 5 held %v; want 0 with a lock_seq, held", reply, c.heldByte5())
	}
}

// A Release at the bound whose request was lost before it reached the
// service, numbered between two Writes that ran unkept, is repeated. The
// repeat is refused with EBUSY while there is no room, never failed as
// lost while the handle and its locks stay, and once done-below makes room
// it closes the handle and ends its locks, with a lock_seq.
func TestLostReleaseAtTheBoundRunsOnceThereIsRoom(t *testing.T) {
	c := newBootCase(t)
	n := fullLockTable(c)
	write := &guestpb.HomeWriteRequest{Path: "0/a.txt", Handle: c.f.h, Data: []byte("x")}
	release := &guestpb.HomeHandleRequest{Handle: c.f.h}
	c.want(lockBoot, n, 1, write, 0)
	c.want(lockBoot, n+2, 1, write, 0)
	c.want(lockBoot, n+1, 2, release, unix.EBUSY)
	if !c.held() {
		t.Fatal("byte 0 is free after a refused Release")
	}
	if errno := c.errno(lockBoot, n+3, n+1, 1, &guestpb.HomeLockRenewRequest{}); errno != 0 {
		t.Fatal(errno)
	}
	r, err := c.do(lockBoot, n+1, n+1, 2, release)
	if err != nil {
		t.Fatalf("the repeat once done-below made room = %v, want it run", err)
	}
	open, _ := c.s.known(c.f.h)
	if reply := r.(*guestpb.HomeErrnoReply); reply.GetErrno() != 0 || reply.GetLockSeq() == 0 || c.held() || open != nil {
		t.Errorf("the repeat once there is room = %+v, byte 0 held %v, handle open %v; want 0 with a lock_seq, neither", reply, c.held(), open != nil)
	}
}

// A wait refused at the bound on one connection, its answer lost, is
// repeated on a newer connection after an unlock of its owner ran there.
// The repeat runs as a first attempt and takes; its lock_seq is above the
// unlock's, so a guest applying answers in lock_seq order holds the byte,
// as the host does.
func TestLostLockRefusalRepeatIsOrderedAfterANewerUnlock(t *testing.T) {
	c := newBootCase(t)
	n := fullLockTable(c)
	wait := waiting(c.f.span(1, unix.F_WRLCK, 5, 5))
	c.conn = 1
	c.want(lockBoot, n, 1, wait, unix.ENOLCK)
	c.conn = 2
	if errno := c.errno(lockBoot, n+1, n, 1, &guestpb.HomeLockRenewRequest{}); errno != 0 {
		t.Fatal(errno)
	}
	unlock, err := c.do(lockBoot, n+2, n, 1, c.f.span(1, unix.F_UNLCK, 5, 5))
	if errnoOfReply(t, unlock, err) != 0 {
		t.Fatalf("the unlock = %v", errnoOfReply(t, unlock, err))
	}
	r, err := c.do(lockBoot, n, n, 2, wait)
	if err != nil {
		t.Fatalf("the repeat of the refused wait = %v, want it run", err)
	}
	if reply := r.(*guestpb.HomeErrnoReply); reply.GetErrno() != 0 || reply.GetLockSeq() <= unlock.(*guestpb.HomeErrnoReply).GetLockSeq() || !c.heldByte5() {
		t.Errorf("the repeat = %+v after the unlock's lock_seq %d, byte 5 held %v; want 0 numbered after it, held",
			reply, unlock.(*guestpb.HomeErrnoReply).GetLockSeq(), c.heldByte5())
	}
}
