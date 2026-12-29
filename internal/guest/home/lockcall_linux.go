package home

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fuse"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// busyPause is how long a call the service refused for room (EBUSY) waits
// before it is sent again as a new operation; repeatPause, how long a lock
// operation waits before its next attempt.
const (
	busyPause   = 100 * time.Millisecond
	repeatPause = 10 * time.Millisecond
)

// With locks, at most otherCalls calls other than waiting lock slices are in
// flight, and at most maxWaiters slices, so a renewal always finds one of
// the service's maxStreams streams. Past maxBlocked blocking lock requests
// the next answers ENOLCK at once; past maxWritingBack lock calls waiting
// for their file's writeback, the next answers ENOLCK at once, unsent. Each
// of them holds a go-fuse request until another request of the mount is
// read, and some 9,000 would use up the mount's 8 MiB of requests in
// flight, which would stop go-fuse reading any.
const (
	otherCalls = maxStreams - maxWaiters - 1
	maxBlocked = 256
)

// maxWritingBack is a variable only so that a mounting test can lower it.
var maxWritingBack = 256

// rawHooks gives file.Flush the kernel's lock owner of the FLUSH, and
// file.Write whether the kernel writes a cached page back
// (FUSE_WRITE_CACHE), which go-fuse does not pass on: keyed by the
// request's cancel channel, which no other request in flight shares, and
// only while the call runs, since go-fuse reuses requests.
type rawHooks struct {
	fuse.RawFileSystem
	fsys *filesystem
}

func (r rawHooks) Flush(cancel <-chan struct{}, in *fuse.FlushIn) fuse.Status {
	r.fsys.flushing.Store(cancel, in.LockOwner)
	defer r.fsys.flushing.Delete(cancel)
	return r.RawFileSystem.Flush(cancel, in)
}

// Writev is the one go-fuse calls for every WRITE.
func (r rawHooks) Writev(cancel <-chan struct{}, in *fuse.WriteIn, data [][]byte) (uint32, fuse.Status) {
	if in.WriteFlags&fuse.WRITE_CACHE != 0 {
		r.fsys.writebacks.Store(cancel, struct{}{})
		defer r.fsys.writebacks.Delete(cancel)
	}
	return r.RawFileSystem.Writev(cancel, in, data)
}

// lockOp runs one lock operation until the service answers it other than
// EINPROGRESS. Every attempt carries the operation's id: neither a cut
// connection nor the time limit ends it, since the service may have run it
// and its repeat learns how. The interrupt of a wait, or a recovery's
// start, cancels the attempt out, so that the service ends the slice, and
// the repeat gets its answer.
// It returns the run that answered, and refused when the service refused
// the repeat as lost (DataLoss), which ends the operation without an answer.
func lockOp[R reply](ctx context.Context, fsys *filesystem, wait bool, op func(context.Context, ...grpc.CallOption) (R, error)) (r R, run string, refused bool) {
	n, heard := fsys.ops.begin()
	defer fsys.ops.end(n)
	id := fsys.ops.boot + "-" + strconv.FormatUint(n, 10)
	for attempt := 1; ; attempt++ {
		actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), callTimeout)
		stop := func() bool { return false }
		if wait && ctx.Err() == nil {
			stop = context.AfterFunc(ctx, cancel)
		}
		var md metadata.MD
		var err error
		if wait {
			fsys.sliceCancels.Store(&actx, cancel)
		} else {
			fsys.others <- struct{}{}
		}
		r, err = op(metadata.AppendToOutgoingContext(actx, OpIDKey, id, AttemptKey, strconv.Itoa(attempt),
			DoneBelowKey, strconv.FormatUint(fsys.ops.doneBelow(), 10), ServiceKey, heard), grpc.Header(&md))
		if wait {
			fsys.sliceCancels.Delete(&actx)
		} else {
			<-fsys.others
		}
		stop()
		cancel()
		if s := md.Get(ServiceKey); len(s) == 1 {
			run = s[0]
		}
		switch code := status.Code(err); {
		case err == nil && r.GetErrno() != int32(unix.EINPROGRESS):
			return r, run, false
		case code == codes.DataLoss:
			return r, run, true
		case err != nil && code != codes.Canceled && attempt == 1:
			slog.Warn("guest: home file service: a lock call is repeated until answered", "error", err)
		}
		time.Sleep(repeatPause)
	}
}

func answerOf(r *guestpb.HomeErrnoReply, run string) lockAnswer {
	return lockAnswer{run: run, seq: r.GetLockSeq(), gen: r.GetLockGen(), errno: syscall.Errno(r.GetErrno())}
}

func (f *file) lockID(owner uint64) lockID {
	return lockID{share: f.share, node: f.handle.GetNode(), owner: owner}
}

// opened registers the handle with the lock table. A handle whose file was
// fenced while its Open was out is closed again, and the open fails.
func (f *file) opened(ctx context.Context) syscall.Errno {
	if f.fsys.locks == nil {
		return 0
	}
	f.fsys.files.Store(f.handle.GetId(), f)
	if !f.fsys.locks.opened(f.handle.GetId(), f.share, f.handle.GetNode()) {
		return 0
	}
	_ = f.Release(ctx)
	return syscall.EIO
}

// writeBack writes the file's dirty pages back before a lock call that can
// leave its owner less exclusive coverage, as the kernel does not for a lock
// call; it does for a close. Dropping the file's pages writes each dirty one
// back through a writable handle and waits for its Write's answer; a lock
// request's syscall holds no page or inode lock, so its handler can wait. A
// writeback Write of the file that failed meanwhile fails the lock call.
func (f *file) writeBack() syscall.Errno {
	select {
	case f.fsys.writingBack <- struct{}{}:
	default:
		return syscall.ENOLCK
	}
	defer func() { <-f.fsys.writingBack }()
	n := f.inode.Operations().(*node)
	failed := n.failedWrites.Load()
	if errno := f.fsys.writeBack(f); errno != 0 {
		return errno
	}
	if n.failedWrites.Load() != failed {
		return syscall.Errno(n.writeErrno.Load())
	}
	return 0
}

// reopen opens f's handle at the service again after a lock call through
// it was answered EBADFD, the service not holding it, as after a new run:
// with Getattr naming f's path and the handle, which opens the path only
// for an id the service does not hold and never replaces one, never with
// Open (#1938 condition 1). ESTALE, the path not naming the file open
// any more, fences the file; any other failure leaves it as it is. Either
// answers the lock call EIO.
func (f *file) reopen(ctx context.Context) syscall.Errno {
	errno := f.getattr(ctx)
	if errno == unix.ESTALE {
		f.fsys.locks.fence(fileKey{f.share, f.handle.GetNode()})
		logFence(f.path(), causeElsewhere)
	}
	return errno
}

// getattr sends the Getattr that reopens f's handle.
func (f *file) getattr(ctx context.Context) syscall.Errno {
	req := &guestpb.HomeNodeRequest{Path: f.path(), Handle: f.handle}
	_, errno := call(ctx, f.fsys, func(ctx context.Context) (*guestpb.HomeEntryReply, error) { return f.fsys.api.Getattr(ctx, req) })
	return errno
}

func (f *file) Getlk(ctx context.Context, owner uint64, lk *fuse.FileLock, _ uint32, out *fuse.FileLock) syscall.Errno {
	if f.fsys.locks.fenced(f.handle.GetId()) {
		return syscall.EIO
	}
	req := &guestpb.HomeLockRequest{Handle: f.handle, Owner: owner, Type: lk.Typ, Start: lk.Start, End: lk.End, Pid: lk.Pid}
	for {
		r, run, refused := lockOp(ctx, f.fsys, false, func(ctx context.Context, opts ...grpc.CallOption) (*guestpb.HomeLockReply, error) {
			return f.fsys.api.Getlk(ctx, req, opts...)
		})
		if refused {
			return syscall.EIO
		}
		f.fsys.locks.heard(run, 0, r.GetLockGen())
		switch errno := f.answer(ctx, syscall.Errno(r.GetErrno())); errno {
		case unix.EBADFD:
			continue
		case 0:
		default:
			return errno
		}
		*out = fuse.FileLock{Start: r.GetStart(), End: r.GetEnd(), Typ: r.GetType(), Pid: r.GetPid()}
		return 0
	}
}

func (f *file) Setlk(ctx context.Context, owner uint64, lk *fuse.FileLock, flags uint32) syscall.Errno {
	return f.setlk(ctx, owner, lk, flags&fuse.LK_FLOCK != 0, false)
}

func (f *file) Setlkw(ctx context.Context, owner uint64, lk *fuse.FileLock, flags uint32) syscall.Errno {
	return f.setlk(ctx, owner, lk, flags&fuse.LK_FLOCK != 0, true)
}

func (f *file) setlk(ctx context.Context, owner uint64, lk *fuse.FileLock, flock, wait bool) syscall.Errno {
	typ := int16(lk.Typ)
	wait = wait && typ != unix.F_UNLCK
	if wait {
		if f.fsys.blocked.Add(1) > maxBlocked {
			f.fsys.blocked.Add(-1)
			return syscall.ENOLCK
		}
		defer f.fsys.blocked.Add(-1)
	}
	if flock {
		return f.flock(ctx, typ, wait)
	}
	req := &guestpb.HomeLockRequest{Handle: f.handle, Owner: owner, Type: lk.Typ, Start: lk.Start, End: lk.End, Pid: lk.Pid}
	if !wait {
		return f.rangeLock(ctx, req)
	}
	waiting := &guestpb.HomeLockRequest{Handle: f.handle, Owner: owner, Type: lk.Typ, Start: lk.Start, End: lk.End, Pid: lk.Pid, Wait: true}
	return f.fsys.waitFor(ctx, func() syscall.Errno { return f.rangeLock(ctx, waiting) })
}

// waitFor runs a blocking lock request as the service waits: one operation
// per slice of up to 10 seconds, each holding one of the waiting slots, a
// new one after a slice that ended with nothing taken (EAGAIN), and after
// busyPause when the service already has as many waiters as it serves
// (EBUSY). An interrupt ends the wait with EINTR before a slice or once its
// slice answered EAGAIN; a slice that took the lock decides, and nothing is
// unlocked to make up for it.
func (fsys *filesystem) waitFor(ctx context.Context, slice func() syscall.Errno) syscall.Errno {
	for {
		if ctx.Err() != nil {
			return syscall.EINTR
		}
		select {
		case <-ctx.Done():
			return syscall.EINTR
		case fsys.waiting <- struct{}{}:
		}
		errno := slice()
		<-fsys.waiting
		switch errno {
		case unix.EAGAIN:
			if ctx.Err() != nil {
				return syscall.EINTR
			}
		case unix.EBUSY:
			select {
			case <-ctx.Done():
				return syscall.EINTR
			case <-time.After(busyPause):
			}
		default:
			return errno
		}
	}
}

// notBegun answers a lock call the table did not begin: EIO through a
// fenced handle, else EINTR, the wait for a recovery interrupted.
func notBegun(err error) syscall.Errno {
	if errors.Is(err, errFenced) {
		return syscall.EIO
	}
	return syscall.EINTR
}

// rangeLock sends one range Lock through the lock table, again as a new
// operation when its answer came from another run than the one it was
// begun under.
func (f *file) rangeLock(ctx context.Context, req *guestpb.HomeLockRequest) syscall.Errno {
	t, id := f.fsys.locks, f.lockID(req.GetOwner())
	if req.GetType() != unix.F_WRLCK && t.exclusive(id, req.GetStart(), req.GetEnd()) {
		if errno := f.writeBack(); errno != 0 {
			return errno
		}
	}
	for {
		c, err := t.begin(ctx, id, f.handle.GetId())
		if err != nil {
			return notBegun(err)
		}
		r, run, refused := lockOp(ctx, f.fsys, req.GetWait(), func(ctx context.Context, opts ...grpc.CallOption) (*guestpb.HomeErrnoReply, error) {
			return f.fsys.api.Lock(ctx, req, opts...)
		})
		switch {
		case refused && run != c.run:
			t.failed(c)
		case refused && req.GetType() == unix.F_UNLCK:
			t.lostUnlock(c, req.GetStart(), req.GetEnd())
			return 0
		case refused:
			t.failed(c)
			return syscall.EIO
		default:
			a := answerOf(r, run)
			if _, stale := t.ranged(c, a, f.handle.GetId(), req.GetStart(), req.GetEnd(), int16(req.GetType()), req.GetPid()); !stale {
				if req.GetType() != unix.F_UNLCK && t.fencedCall(c) {
					return syscall.EIO
				}
				if errno := f.answer(ctx, a.errno); errno != unix.EBADFD {
					return errno
				}
			}
		}
	}
}

// answer is what a lock call answered errno returns, or EBADFD for the
// call to be sent again, its handle reopened.
func (f *file) answer(ctx context.Context, errno syscall.Errno) syscall.Errno {
	switch {
	case errno != unix.EBADFD:
		return errno
	case f.reopen(ctx) == 0:
		return unix.EBADFD
	}
	return syscall.EIO
}

// flock takes, converts or drops the open file's flock. The service's wait
// only takes: a blocking conversion is a non-waiting one first, the wait
// only after that answered EAGAIN, and the non-waiting one again after the
// wait answered EEXIST, the open file still holding the other type.
func (f *file) flock(ctx context.Context, typ int16, wait bool) syscall.Errno {
	for {
		errno := f.flockOp(ctx, typ, false)
		if !wait || errno != unix.EAGAIN {
			return errno
		}
		if ctx.Err() != nil {
			return syscall.EINTR
		}
		if errno = f.fsys.waitFor(ctx, func() syscall.Errno { return f.flockOp(ctx, typ, true) }); errno != unix.EEXIST {
			return errno
		}
	}
}

func (f *file) flockOp(ctx context.Context, typ int16, wait bool) syscall.Errno {
	t := f.fsys.locks
	req := &guestpb.HomeLockRequest{Handle: f.handle, Flock: true, Type: uint32(typ), Wait: wait}
	if typ != unix.F_WRLCK && t.flockExclusive(f.handle.GetId()) {
		if errno := f.writeBack(); errno != 0 {
			return errno
		}
	}
	for {
		c, err := t.beginFlock(ctx, f.handle.GetId())
		if err != nil {
			return notBegun(err)
		}
		r, run, refused := lockOp(ctx, f.fsys, wait, func(ctx context.Context, opts ...grpc.CallOption) (*guestpb.HomeErrnoReply, error) {
			return f.fsys.api.Lock(ctx, req, opts...)
		})
		switch {
		case refused && run != c.run:
			t.failed(c)
		case refused && typ == unix.F_UNLCK:
			t.lostFlockUnlock(c)
			return 0
		case refused:
			t.failed(c)
			return syscall.EIO
		default:
			a := answerOf(r, run)
			if _, stale := t.flocked(c, a, wait, typ); !stale {
				if typ != unix.F_UNLCK && t.fencedCall(c) {
					return syscall.EIO
				}
				if errno := f.answer(ctx, a.errno); errno != unix.EBADFD {
					return errno
				}
			}
		}
	}
}

// releaseOwner sends the LockRelease of the closing owner, if it may hold
// a lock on the file. close(2) waits for it, even when interrupted. One
// refused ENOLCK stays pending (#1938 condition 3): the close returns once
// no call of the owner on the file is out, and the release is sent again.
func (f *file) releaseOwner(ctx context.Context) syscall.Errno {
	owner, ok := f.fsys.flushing.Load(ctx.(*fuse.Context).Cancel)
	if !ok {
		return 0
	}
	t, id := f.fsys.locks, f.lockID(owner.(uint64))
	if !t.owned(id) {
		return 0
	}
	ctx = context.WithoutCancel(ctx)
	for {
		c, _ := t.releasingOwner(ctx, id)
		errno, answered := f.fsys.lockRelease(c, f.handle)
		if answered && (errno != unix.EBADFD || f.reopen(ctx) != 0) {
			break
		}
	}
	if resend, _ := t.quiet(ctx, id); resend {
		go f.fsys.resend(id)
	}
	return 0
}

// resend sends id's pending release again, as a new operation after each
// busyPause, through a handle linked to its record, until it is answered.
// An EBADFD, the handle's Release having run first, is not answered by a
// reopen, which would open a released id again: the next try takes
// another handle.
func (fsys *filesystem) resend(id lockID) {
	for {
		time.Sleep(busyPause)
		c, h, _ := fsys.locks.resending(context.Background(), id)
		if c == nil {
			return
		}
		share := id.share
		_, _ = fsys.lockRelease(c, &guestpb.HomeHandle{Id: h, Node: id.node, Share: &share})
	}
}

// lockRelease sends c, a LockRelease of c's owner through h, and ends it
// in the table with its answer; answered is false when the answer was
// stale, and the caller begins it again.
func (fsys *filesystem) lockRelease(c *lockCall, h *guestpb.HomeHandle) (errno syscall.Errno, answered bool) {
	t := fsys.locks
	req := &guestpb.HomeLockRequest{Handle: h, Owner: c.ids[0].owner}
	r, run, refused := lockOp(context.Background(), fsys, false, func(ctx context.Context, opts ...grpc.CallOption) (*guestpb.HomeErrnoReply, error) {
		return fsys.api.LockRelease(ctx, req, opts...)
	})
	switch {
	case refused && run != c.run:
		t.failed(c)
		return 0, false
	case refused:
		t.lostOwnerRelease(c)
		return 0, true
	}
	a := answerOf(r, run)
	_, stale := t.ownerReleased(c, a)
	return a.errno, !stale
}

// release closes the handle through the lock table: sent again as a new
// operation after EBUSY, a refusal for room, after busyPause, under the
// same table call; after an answer from another run; and after DataLoss,
// which leaves unknown whether it ran: a second Release ends no lock the
// first did not.
func (f *file) release(ctx context.Context) syscall.Errno {
	t := f.fsys.locks
	ctx = context.WithoutCancel(ctx)
	req := &guestpb.HomeHandleRequest{Handle: f.handle}
	defer f.fsys.files.Delete(f.handle.GetId())
	var c *lockCall
	for {
		if c == nil {
			c, _ = t.releasing(ctx, f.handle.GetId())
		}
		r, run, refused := lockOp(ctx, f.fsys, false, func(ctx context.Context, opts ...grpc.CallOption) (*guestpb.HomeErrnoReply, error) {
			return f.fsys.api.Release(ctx, req, opts...)
		})
		switch {
		case refused && run != c.run:
			t.failed(c)
		case refused:
			t.lostRelease(c)
		default:
			a := answerOf(r, run)
			if _, stale := t.released(c, a); stale {
				c = nil
				continue
			}
			if a.errno != unix.EBUSY {
				return a.errno
			}
			time.Sleep(busyPause)
			continue
		}
		c = nil
	}
}
