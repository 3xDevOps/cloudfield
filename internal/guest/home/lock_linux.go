package home

import (
	"cmp"
	"context"
	"io"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// A VM holds locks on at most maxLockFDs host descriptors, at most
// maxLockRanges byte ranges and at most maxLockLinks (record, handle)
// pairs: every lock on a host file slows each lock call on it, from any VM
// or container, and every pair is host memory.
const (
	maxLockFDs    = 1024
	maxLockRanges = 4096
	maxLockLinks  = 4096
	offsetMax     = 1<<63 - 1
	// maxWaiters bounds the VM's Lock calls that wait at once, each on one
	// of its maxStreams.
	maxWaiters = 32
)

// locks are a VM's host locks; server.mu guards them. A byte-range owner's
// locks on a file through one share live on a descriptor of their own, as
// open file description locks, so they never conflict with each other and
// closing any other descriptor of the file keeps them. Through two shares
// of one host file they conflict, as two VMs' do. A flock lives on the
// handle's own descriptor. On a read-only share both live on a memfd per
// file instead, so they hold only within the VM and never lock the host
// file. Lock state belongs to an open file, never to a handle id, which
// Open can give another file.
type locks struct {
	records map[recordKey]*record
	flocks  map[*openFile]*flockHeld
	memfds  map[uint64]*memfd
	// fds counts records, memfds, memfd descriptors and handles holding a
	// flock.
	fds    int
	ranges int
	links  int
}

// recordKey keeps an owner's locks on one host file apart for each share it
// reaches the file through, as the guest's inodes do.
type recordKey struct {
	node, owner uint64
	share       *share
}

// record is one owner's byte ranges on one file through one share. It
// ends with its last range, at LockRelease, or when the last handle a lock
// was taken through is released, which ends its locks even when the
// guest's flush did not reach the service.
type record struct {
	fd       int
	writable bool
	memfd    *memfd
	handles  map[*openFile]struct{}
	pid      uint32
	ranges   []lockRange
}

type lockRange struct {
	start, end uint64
	typ        int16
}

// flockHeld is a handle's flock; fd is its memfd descriptor on a read-only
// share, -1 for the handle's own.
type flockHeld struct {
	fd    int
	memfd *memfd
	typ   int16
}

func (s *server) Lock(ctx context.Context, req *guestpb.HomeLockRequest) (*guestpb.HomeErrnoReply, error) {
	gen := s.renew()
	if req.GetType() > unix.F_UNLCK || !req.GetFlock() && !validSpan(req) || req.GetWait() && req.GetType() == unix.F_UNLCK {
		return &guestpb.HomeErrnoReply{Errno: int32(unix.EINVAL)}, nil
	}
	cancel := context.CancelFunc(func() {})
	if req.GetWait() {
		ctx, cancel = context.WithTimeout(ctx, s.waitSlice)
		defer cancel()
	}
	var first *openFile
	var seq, answerGen uint64
	try := func() syscall.Errno {
		var errno syscall.Errno
		errno, seq, answerGen = s.locked(req, &first, func(f *openFile, node uint64) syscall.Errno {
			// A waiter outlives no lapse: its guest has been silent since.
			if req.GetWait() && (superseded(ctx) || s.lockGen != gen) {
				cancel()
			}
			switch h := s.locks.flocks[f]; {
			case req.GetWait() && ctx.Err() != nil:
				return unix.EAGAIN
			case req.GetWait() && req.GetFlock() && h != nil && h.typ != int16(req.GetType()):
				// A non-blocking flock of another type would convert, and
				// a refused conversion drops the held flock.
				return unix.EEXIST
			case req.GetWait() && req.GetFlock() && h != nil:
				return 0
			case req.GetFlock():
				return s.locks.flock(f, node, int16(req.GetType()))
			}
			return s.locks.setRange(f, node, req)
		})
		return errno
	}
	errno := try()
	if req.GetWait() && errno == unix.EAGAIN && ctx.Err() == nil {
		errno = s.wait(ctx, try)
	}
	return &guestpb.HomeErrnoReply{Errno: int32(errno), LockSeq: seq, LockGen: answerGen}, nil
}

// wait tries again, with a backoff, until try takes the lock or fails
// otherwise, or ctx ends. Each try is non-blocking and runs under s.mu,
// which nothing holds between tries; a host call blocked in the kernel
// could not be stopped once its call ended. ctx bounds the polling, not
// the answer: a try can queue on s.mu behind a slow call.
func (s *server) wait(ctx context.Context, try func() syscall.Errno) syscall.Errno {
	for n := s.waiting.Load(); ; n = s.waiting.Load() {
		if n >= maxWaiters {
			return unix.EBUSY
		}
		if s.waiting.CompareAndSwap(n, n+1) {
			break
		}
	}
	defer s.waiting.Add(-1)
	for pause := time.Millisecond; ; pause = min(2*pause, 50*time.Millisecond) {
		select {
		case <-ctx.Done():
			return unix.EAGAIN
		case <-time.After(pause):
		}
		// select picks either when the timer and a cancel are both ready.
		if ctx.Err() != nil {
			return unix.EAGAIN
		}
		if errno := try(); errno != unix.EAGAIN || ctx.Err() != nil {
			return errno
		}
	}
}

func (s *server) LockRelease(_ context.Context, req *guestpb.HomeLockRequest) (*guestpb.HomeErrnoReply, error) {
	s.renew()
	errno, seq, gen := s.locked(req, nil, func(f *openFile, node uint64) syscall.Errno {
		s.locks.end(recordKey{node, req.GetOwner(), f.share})
		return 0
	})
	return &guestpb.HomeErrnoReply{Errno: int32(errno), LockSeq: seq, LockGen: gen}, nil
}

func (s *server) Getlk(_ context.Context, req *guestpb.HomeLockRequest) (*guestpb.HomeLockReply, error) {
	s.renew()
	if req.GetFlock() || req.GetType() > unix.F_WRLCK || !validSpan(req) {
		return &guestpb.HomeLockReply{Errno: int32(unix.EINVAL)}, nil
	}
	reply := &guestpb.HomeLockReply{}
	errno, _, gen := s.locked(req, nil, func(f *openFile, node uint64) syscall.Errno {
		l := &s.locks
		key := recordKey{node, req.GetOwner(), f.share}
		lk := flockT(req.GetStart(), req.GetEnd(), int16(req.GetType()))
		errno := l.test(f, key, &lk)
		if errno != 0 || lk.Type == unix.F_UNLCK {
			reply.Type = unix.F_UNLCK
			return errno
		}
		reply.Type, reply.Start, reply.End = uint32(lk.Type), uint64(lk.Start), offsetMax
		if lk.Len != 0 {
			reply.End = uint64(lk.Start + lk.Len - 1)
		}
		if lk.Pid == -1 {
			reply.Pid = l.holder(key, lockRange{reply.Start, reply.End, lk.Type})
		}
		return 0
	})
	reply.Errno, reply.LockGen = int32(errno), gen
	return reply, nil
}

// test asks the kernel for the first lock of another owner that conflicts
// with lk, on a descriptor that holds key's locks and no other's. s.mu is
// held.
func (l *locks) test(f *openFile, key recordKey, lk *unix.Flock_t) syscall.Errno {
	getlk := func(fd int) syscall.Errno { return errnoOf(unix.FcntlFlock(uintptr(fd), unix.F_OFD_GETLK, lk)) }
	switch r, m := l.records[key], l.memfds[key.node]; {
	case r != nil:
		return getlk(r.fd)
	case key.share.ReadOnly && m == nil:
		lk.Type = unix.F_UNLCK
		return 0
	case key.share.ReadOnly:
		return getlk(m.fd)
	}
	return withFD(f.File, getlk)
}

func validSpan(req *guestpb.HomeLockRequest) bool {
	return req.GetStart() <= req.GetEnd() && req.GetEnd() <= offsetMax
}

// locked runs fn on the open regular file req's handle names and its node,
// holding s.mu from finding the file until fn returns, so the call sees one
// binding of the handle id and never acts on a file already retired. A
// missing handle, or one the service does not hold, is EBADFD, which
// neither fcntl nor flock returns: the guest opens the file again and sets
// its locks again, and no call here opens one. With pin, the handle must
// name the open file *pin names, set by the first call. It also returns
// the call's place in the order of the VM's lock calls and the generation
// of the locks it saw, both 0 when the handle failed these checks before fn
// looked at the locks. A handle id the service holds for another file than
// the handle's node is EBADFD too, so a lock call never reaches a file the
// guest did not mean, also in a new operation after a wait's slice.
func (s *server) locked(req *guestpb.HomeLockRequest, pin **openFile, fn func(*openFile, uint64) syscall.Errno) (syscall.Errno, uint64, uint64) {
	if req.GetHandle() == nil {
		return unix.EBADFD, 0, 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.noteLocks()
	f, _ := s.held(req.GetHandle())
	switch {
	case f == nil, pin != nil && *pin != nil && *pin != f:
		return unix.EBADFD, 0, 0
	case pin != nil:
		*pin = f
	}
	var st unix.Statx_t
	errno := withFD(f.File, func(fd int) syscall.Errno {
		var errno syscall.Errno
		st, errno = statFD(fd)
		return errno
	})
	if errno == 0 && st.Mode&unix.S_IFMT != unix.S_IFREG {
		errno = unix.EINVAL
	}
	if errno != 0 {
		return errno, 0, 0
	}
	s.lockSeq++
	return fn(f, nodeID(&st)), s.lockSeq, s.lockGen
}

func flockT(start, end uint64, typ int16) unix.Flock_t {
	lk := unix.Flock_t{Type: typ, Whence: io.SeekStart, Start: int64(start)}
	if end != offsetMax {
		lk.Len = int64(end - start + 1)
	}
	return lk
}

// access returns whether f was opened for reading and for writing, which a
// read and a write lock need, as fcntl's do.
func access(f *openFile) (readable, writable bool, errno syscall.Errno) {
	errno = withFD(f.File, func(fd int) syscall.Errno {
		flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
		mode := flags & unix.O_ACCMODE
		readable, writable = mode == unix.O_RDONLY || mode == unix.O_RDWR, mode == unix.O_WRONLY || mode == unix.O_RDWR
		return errnoOf(err)
	})
	return readable, writable, errno
}

// setRange sets owner's lock on req's bytes to its type. A refused change
// leaves the record as it was. s.mu is held.
func (l *locks) setRange(f *openFile, node uint64, req *guestpb.HomeLockRequest) syscall.Errno {
	typ := int16(req.GetType())
	readable, writable, errno := access(f)
	switch {
	case errno != 0:
		return errno
	case typ == unix.F_RDLCK && !readable, typ == unix.F_WRLCK && !writable:
		return unix.EBADF
	}
	key := recordKey{node, req.GetOwner(), f.share}
	if lk := flockT(req.GetStart(), req.GetEnd(), typ); req.GetWait() && typ != unix.F_UNLCK {
		// A waiter's try that would conflict opens nothing and copies no ranges.
		if errno = l.test(f, key, &lk); errno != 0 || lk.Type != unix.F_UNLCK {
			return cmp.Or(errno, unix.EAGAIN)
		}
	}
	r := l.records[key]
	if r == nil {
		if typ == unix.F_UNLCK {
			return 0
		}
		if r, errno = l.open(f, node, typ == unix.F_WRLCK); errno != 0 {
			return errno
		}
		l.records[key] = r
	}
	_, linked := r.handles[f]
	switch {
	case typ == unix.F_UNLCK:
		errno = l.apply(r, req.GetStart(), req.GetEnd(), typ)
	case !linked && l.links >= maxLockLinks:
		errno = unix.ENOLCK
	case typ == unix.F_WRLCK && !r.writable:
		errno = l.upgrade(r, f, req.GetStart(), req.GetEnd())
	default:
		errno = l.apply(r, req.GetStart(), req.GetEnd(), typ)
	}
	if errno == 0 && typ != unix.F_UNLCK {
		if !linked {
			r.handles[f] = struct{}{}
			l.links++
		}
		r.pid = req.GetPid()
	}
	if len(r.ranges) == 0 {
		l.end(key)
	}
	return errno
}

func (l *locks) apply(r *record, start, end uint64, typ int16) syscall.Errno {
	next := set(r.ranges, start, end, typ)
	if l.ranges-len(r.ranges)+len(next) > maxLockRanges {
		return unix.ENOLCK
	}
	lk := flockT(start, end, typ)
	if err := unix.FcntlFlock(uintptr(r.fd), unix.F_OFD_SETLK, &lk); err != nil {
		return errnoOf(err)
	}
	l.ranges += len(next) - len(r.ranges)
	r.ranges = next
	return 0
}

// upgrade takes a write lock for an owner whose descriptor was opened for
// reading only: it moves the owner's ranges to a descriptor opened for
// writing, and back if the lock is refused, so a refused lock leaves no
// descriptor open for writing unless the move back fails too. s.mu is held.
func (l *locks) upgrade(r *record, f *openFile, start, end uint64) syscall.Errno {
	if next := set(r.ranges, start, end, unix.F_WRLCK); l.ranges-len(r.ranges)+len(next) > maxLockRanges {
		return unix.ENOLCK
	}
	lk := flockT(start, end, unix.F_WRLCK)
	if err := unix.FcntlFlock(uintptr(r.fd), unix.F_OFD_GETLK, &lk); err != nil {
		return errnoOf(err)
	}
	if lk.Type != unix.F_UNLCK {
		return unix.EAGAIN
	}
	if errno := l.move(r, f, true); errno != 0 {
		return errno
	}
	errno := l.apply(r, start, end, unix.F_WRLCK)
	if errno != 0 {
		// A failed move back leaves the writable descriptor until the
		// record ends, never a link of f: no lock was taken through it.
		_ = l.move(r, f, false)
	}
	return errno
}

// move reopens r's descriptor for writing or for reading only, taking every
// range on the new descriptor before closing the old, so the owner holds
// them throughout. The copies count against the limits while both exist.
// s.mu is held.
func (l *locks) move(r *record, f *openFile, writable bool) syscall.Errno {
	if l.fds+1 > maxLockFDs || l.ranges+len(r.ranges) > maxLockRanges {
		return unix.ENOLCK
	}
	fd, errno := reopenFor(f, writable)
	if errno != 0 {
		return errno
	}
	for _, held := range r.ranges {
		lk := flockT(held.start, held.end, held.typ)
		if err := unix.FcntlFlock(uintptr(fd), unix.F_OFD_SETLK, &lk); err != nil {
			_ = unix.Close(fd)
			return errnoOf(err)
		}
	}
	_ = unix.Close(r.fd)
	r.fd, r.writable = fd, writable
	return 0
}

// set returns ranges, sorted and apart, with [start, end] set to typ,
// merging neighbours of one type as the kernel does.
func set(ranges []lockRange, start, end uint64, typ int16) []lockRange {
	out := make([]lockRange, 0, len(ranges)+2)
	add := func(r lockRange) {
		if n := len(out); n > 0 && out[n-1].typ == r.typ && out[n-1].end+1 == r.start {
			out[n-1].end = r.end
			return
		}
		out = append(out, r)
	}
	placed := typ == unix.F_UNLCK
	place := func() {
		if !placed {
			add(lockRange{start, end, typ})
			placed = true
		}
	}
	for _, r := range ranges {
		switch {
		case r.end < start:
			add(r)
		case r.start > end:
			place()
			add(r)
		default:
			if r.start < start {
				add(lockRange{r.start, start - 1, r.typ})
			}
			place()
			if r.end > end {
				add(lockRange{end + 1, r.end, r.typ})
			}
		}
	}
	place()
	return out
}

// flock sets f's flock to typ. A failed change leaves none, as Linux drops
// the old lock before it takes a new one. s.mu is held.
func (l *locks) flock(f *openFile, node uint64, typ int16) syscall.Errno {
	h := l.flocks[f]
	if h == nil {
		if typ == unix.F_UNLCK {
			return 0
		}
		h = &flockHeld{fd: -1, typ: unix.F_UNLCK}
		if f.share.ReadOnly {
			var errno syscall.Errno
			if h.fd, h.memfd, errno = l.reopenMemfd(node); errno != 0 {
				return errno
			}
		} else if l.fds >= maxLockFDs {
			return unix.ENOLCK
		} else {
			l.fds++
		}
		l.flocks[f] = h
	}
	how := [...]int{unix.LOCK_SH, unix.LOCK_EX, unix.LOCK_UN}[typ] | unix.LOCK_NB
	var errno syscall.Errno
	if h.fd >= 0 {
		errno = errnoOf(unix.Flock(h.fd, how))
	} else {
		errno = withFD(f.File, func(fd int) syscall.Errno { return errnoOf(unix.Flock(fd, how)) })
	}
	switch {
	case errno == 0:
		h.typ = typ
	case h.typ != typ:
		h.typ = unix.F_UNLCK
	}
	if h.typ == unix.F_UNLCK {
		l.dropFlock(f)
	}
	return errno
}

// open gives a new record a descriptor of its own, opened for writing only
// for a write lock, so a read lock never keeps a program from executing the
// file. s.mu is held.
func (l *locks) open(f *openFile, node uint64, writable bool) (*record, syscall.Errno) {
	r := &record{handles: map[*openFile]struct{}{}}
	var errno syscall.Errno
	if f.share.ReadOnly {
		r.fd, r.memfd, errno = l.reopenMemfd(node)
		r.writable = true
		return r, errno
	}
	if l.fds >= maxLockFDs {
		return nil, unix.ENOLCK
	}
	if r.fd, errno = reopenFor(f, writable); errno != 0 {
		return nil, errno
	}
	r.writable = writable
	l.fds++
	return r, 0
}

// reopenFor opens f's file again. O_APPEND lets an append-only file open
// for writing; O_NONBLOCK keeps a host lease from blocking the open.
func reopenFor(f *openFile, writable bool) (int, syscall.Errno) {
	mode := unix.O_RDONLY
	if writable {
		mode = unix.O_RDWR | unix.O_APPEND
	}
	fd := -1
	errno := withFD(f.File, func(own int) syscall.Errno {
		var err error
		fd, err = unix.Open(procPath(own), mode|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		return errnoOf(err)
	})
	return fd, errno
}

// closeFD closes a lock descriptor, and the memfd it was opened from with
// the memfd's last. s.mu is held.
func (l *locks) closeFD(fd int, m *memfd) {
	_ = unix.Close(fd)
	l.fds--
	if m != nil {
		m.refs--
		l.unref(m)
	}
}

// end closes key's record, dropping its ranges. s.mu is held.
func (l *locks) end(key recordKey) {
	if r := l.records[key]; r != nil {
		l.closeFD(r.fd, r.memfd)
		l.ranges -= len(r.ranges)
		l.links -= len(r.handles)
		delete(l.records, key)
	}
}

// dropFlock ends f's flock. s.mu is held.
func (l *locks) dropFlock(f *openFile) {
	switch h := l.flocks[f]; {
	case h == nil:
		return
	case h.fd >= 0:
		l.closeFD(h.fd, h.memfd)
	default:
		_ = withFD(f.File, func(fd int) syscall.Errno { return errnoOf(unix.Flock(fd, unix.LOCK_UN)) })
		l.fds--
	}
	delete(l.flocks, f)
}

// released ends the flock of an open file the guest released, or whose
// handle id Open gave another file, and unlinks it from the records a
// lock was taken through it, ending each it was the last link of. An OFD
// owner is the guest's open file's address, which a new open can reuse
// before the old one's release arrives; a take through the new one keeps
// the record. s.mu is held.
func (l *locks) released(f *openFile) {
	l.dropFlock(f)
	for key, r := range l.records {
		if _, ok := r.handles[f]; !ok {
			continue
		}
		delete(r.handles, f)
		l.links--
		if len(r.handles) == 0 {
			l.end(key)
		}
	}
}

// holder returns the guest pid of another record that holds exactly the
// lock the kernel reported, or 0. s.mu is held.
func (l *locks) holder(asking recordKey, held lockRange) uint32 {
	for key, r := range l.records {
		if key.node != asking.node || key.share.ReadOnly != asking.share.ReadOnly || key == asking {
			continue
		}
		for _, mine := range r.ranges {
			if mine == held {
				return r.pid
			}
		}
	}
	return 0
}

// close ends every lock. s.mu is held.
func (l *locks) close() {
	for key := range l.records {
		l.end(key)
	}
	for f := range l.flocks {
		l.dropFlock(f)
	}
}
