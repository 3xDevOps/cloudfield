package home

import (
	"context"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// fakeCall is one attempt the guest sent the fake service.
type fakeCall struct {
	method  string
	req     proto.Message
	op      uint64
	attempt int
	// heard is the service run the call names as the last the guest heard.
	heard string
}

func (c fakeCall) lock() *guestpb.HomeLockRequest {
	r, _ := c.req.(*guestpb.HomeLockRequest)
	return r
}

// fakeService answers the guest's calls with answer, in place of the
// service, and names run in each reply's header. The calls go through the
// mount's real client and its interceptor (ops.hear).
type fakeService struct {
	mu     sync.Mutex
	run    string
	calls  []fakeCall
	answer func(ctx context.Context, c fakeCall) (proto.Message, error)
	// wroteBack has, for each writeback of the file's pages, the number of
	// calls sent before it; each answers writeBackErrno.
	wroteBack      []int
	writeBackErrno syscall.Errno
}

func (s *fakeService) intercept(ctx context.Context, method string, req, reply any, _ *grpc.ClientConn, _ grpc.UnaryInvoker, opts ...grpc.CallOption) error {
	md, _ := metadata.FromOutgoingContext(ctx)
	id, _ := strings.CutPrefix(md.Get(OpIDKey)[0], lockBoot+"-")
	op, _ := strconv.ParseUint(id, 10, 64)
	attempt, _ := strconv.Atoi(md.Get(AttemptKey)[0])
	c := fakeCall{method: path.Base(method), req: req.(proto.Message), op: op, attempt: attempt, heard: md.Get(ServiceKey)[0]}
	s.mu.Lock()
	s.calls = append(s.calls, c)
	answer := s.answer
	s.mu.Unlock()
	r, err := answer(ctx, c)
	s.mu.Lock()
	run := s.run
	s.mu.Unlock()
	for _, o := range opts {
		if h, ok := o.(grpc.HeaderCallOption); ok {
			*h.HeaderAddr = metadata.Pairs(ServiceKey, run)
		}
	}
	if r != nil {
		proto.Merge(reply.(proto.Message), r)
	}
	return err
}

func (s *fakeService) sent() []fakeCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

func (s *fakeService) restart(run string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.run = run
}

// lockMount is a mount with locks on the fake service, before the kernel,
// which has heard run-1: its file is handle 1 of host node 7 through share
// 0, opened.
func lockMount(t *testing.T, answer func(ctx context.Context, c fakeCall) (proto.Message, error)) (*file, *fakeService) {
	t.Helper()
	s := &fakeService{run: "run-1", answer: answer}
	o := &ops{boot: lockBoot, flying: map[uint64]struct{}{}, heard: "run-1", locks: newLockTable(), runs: map[string]bool{"run-1": true}}
	o.locks.newRun("run-1")
	conn, err := grpc.NewClient("passthrough:///home", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithChainUnaryInterceptor(o.hear, s.intercept))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	fsys := &filesystem{api: guestpb.NewHomeClient(conn), ops: o}
	fsys.lockOn(o.locks)
	fsys.writeBack = func(*file) syscall.Errno {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.wroteBack = append(s.wroteBack, len(s.calls))
		return s.writeBackErrno
	}
	// The file is 0/f, as the kernel knows it: a node under the share's.
	root := &node{fsys: fsys, share: -1}
	fs.NewNodeFS(root, &fs.Options{})
	dir := root.NewPersistentInode(t.Context(), &node{fsys: fsys, share: 0}, fs.StableAttr{Mode: syscall.S_IFDIR, Ino: 2})
	root.AddChild("0", dir, false)
	n := &node{fsys: fsys, share: 0, opened: version{node: 7}}
	dir.AddChild("f", dir.NewPersistentInode(t.Context(), n, fs.StableAttr{Mode: syscall.S_IFREG, Ino: ino(0, 7)}), false)
	f := &file{handle: &guestpb.HomeHandle{Id: 1, Node: 7, Share: proto.Uint32(0)}, inode: n.EmbeddedInode(), fsys: fsys}
	if errno := f.opened(t.Context()); errno != 0 {
		t.Fatal(errno)
	}
	return f, s
}

func errnoReply(errno syscall.Errno, seq uint64) *guestpb.HomeErrnoReply {
	return &guestpb.HomeErrnoReply{Errno: int32(errno), LockSeq: seq, LockGen: 1}
}

// numbered answers each lock call as a service does, numbering it; a
// Getlk finds no conflict.
func numbered(answer func(c fakeCall) (syscall.Errno, error)) func(context.Context, fakeCall) (proto.Message, error) {
	var mu sync.Mutex
	var seq uint64
	return func(_ context.Context, c fakeCall) (proto.Message, error) {
		if c.method == "Getlk" {
			return &guestpb.HomeLockReply{Type: unix.F_UNLCK, LockGen: 1}, nil
		}
		errno, err := answer(c)
		mu.Lock()
		defer mu.Unlock()
		seq++
		return errnoReply(errno, seq), err
	}
}

func fuseCtx() (*fuse.Context, func()) {
	cancel := make(chan struct{})
	return &fuse.Context{Cancel: cancel}, sync.OnceFunc(func() { close(cancel) })
}

func write(start, end uint64) *fuse.FileLock {
	return &fuse.FileLock{Start: start, End: end, Typ: unix.F_WRLCK, Pid: 42}
}

func unlock(start, end uint64) *fuse.FileLock {
	return &fuse.FileLock{Start: start, End: end, Typ: unix.F_UNLCK, Pid: 42}
}

func (f *file) believes(owner uint64) []lockRange {
	t := f.fsys.locks
	t.mu.Lock()
	defer t.mu.Unlock()
	if r := t.records[f.lockID(owner)]; r != nil {
		return r.now().ranges
	}
	return nil
}

func (f *file) believesFlock() []lockRange {
	t := f.fsys.locks
	t.mu.Lock()
	defer t.mu.Unlock()
	if e := t.files[f.handle.GetId()]; e != nil {
		return e.flock.now().ranges
	}
	return nil
}

func (f *file) recovering() bool {
	t := f.fsys.locks
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.recovering
}

// opsOf lists the operations sent, one per operation, with its last attempt.
func opsOf(calls []fakeCall) map[uint64]fakeCall {
	m := map[uint64]fakeCall{}
	for _, c := range calls {
		m[c.op] = c
	}
	return m
}

// A take and an unlock each go to the service as one Lock, through the
// table: what the program asked, without wait; the table believes what the
// service answered, and a refusal reaches the program.
func TestLockRequestsGoThroughTheTable(t *testing.T) {
	refuse := false
	f, s := lockMount(t, numbered(func(c fakeCall) (syscall.Errno, error) {
		if refuse {
			return unix.EAGAIN, nil
		}
		return 0, nil
	}))
	ctx, _ := fuseCtx()
	if errno := f.Setlk(ctx, 5, write(10, 19), 0); errno != 0 {
		t.Fatalf("the take = %v, want 0", errno)
	}
	got := s.sent()[0].lock()
	want := &guestpb.HomeLockRequest{Handle: f.handle, Owner: 5, Type: unix.F_WRLCK, Start: 10, End: 19, Pid: 42}
	if !proto.Equal(got, want) || s.sent()[0].method != "Lock" {
		t.Fatalf("sent %s %v, want Lock %v", s.sent()[0].method, got, want)
	}
	if r := f.believes(5); !slices.Equal(r, []lockRange{{10, 19, unix.F_WRLCK}}) {
		t.Fatalf("the table believes %v, want the write lock on 10-19", r)
	}
	refuse = true
	if errno := f.Setlk(ctx, 6, write(0, 0), 0); errno != unix.EAGAIN {
		t.Errorf("the refused take = %v, want EAGAIN", errno)
	}
	if r := f.believes(6); r != nil {
		t.Errorf("the table believes %v after a refusal, want nothing", r)
	}
	refuse = false
	if errno := f.Setlkw(ctx, 5, unlock(10, 19), 0); errno != 0 {
		t.Fatalf("the unlock = %v, want 0", errno)
	}
	if last := s.sent()[2].lock(); last.GetWait() || last.GetType() != unix.F_UNLCK {
		t.Errorf("an unlock through F_SETLKW sent %v, want an unlock without wait", last)
	}
	if r := f.believes(5); r != nil {
		t.Errorf("the table believes %v after the unlock, want nothing", r)
	}
	if n := len(s.sent()); n != 3 {
		t.Errorf("%d calls sent, want 3", n)
	}
}

// Getlk reports the service's answer.
func TestGetlkReportsTheConflict(t *testing.T) {
	f, s := lockMount(t, func(context.Context, fakeCall) (proto.Message, error) {
		return &guestpb.HomeLockReply{Type: unix.F_RDLCK, Start: 3, End: 8, Pid: 77, LockGen: 1}, nil
	})
	ctx, _ := fuseCtx()
	var out fuse.FileLock
	if errno := f.Getlk(ctx, 5, write(0, offsetMax), 0, &out); errno != 0 {
		t.Fatal(errno)
	}
	if want := (fuse.FileLock{Start: 3, End: 8, Typ: unix.F_RDLCK, Pid: 77}); out != want {
		t.Errorf("getlk = %+v, want %+v", out, want)
	}
	if c := s.sent()[0]; c.method != "Getlk" || c.lock().GetOwner() != 5 || c.lock().GetEnd() != offsetMax {
		t.Errorf("sent %s %v, want the Getlk of owner 5 to the end of the file", c.method, c.lock())
	}
	if f.recovering() {
		t.Fatal("a recovery began under the first generation")
	}
	s.answer = func(context.Context, fakeCall) (proto.Message, error) {
		return &guestpb.HomeLockReply{Type: unix.F_UNLCK, LockGen: 2}, nil
	}
	if errno := f.Getlk(ctx, 5, write(0, offsetMax), 0, &out); errno != 0 || !f.recovering() {
		t.Errorf("getlk under a newer generation = %v, recovering %v; want 0 and a recovery", errno, f.recovering())
	}
}

// A blocking take waits in slices: a new operation, with wait, after each
// slice that ended with nothing taken; after EBUSY, a new one after a
// pause; until a slice takes the lock.
func TestWaitIsANewOperationPerSlice(t *testing.T) {
	answers := []syscall.Errno{unix.EAGAIN, unix.EBUSY, unix.EAGAIN, 0}
	f, s := lockMount(t, numbered(func(c fakeCall) (syscall.Errno, error) {
		errno := answers[0]
		answers = answers[1:]
		return errno, nil
	}))
	ctx, _ := fuseCtx()
	start := time.Now()
	if errno := f.Setlkw(ctx, 5, write(0, offsetMax), 0); errno != 0 {
		t.Fatalf("the wait = %v, want 0", errno)
	}
	if d := time.Since(start); d < busyPause {
		t.Errorf("the wait took %v, want a pause of %v after EBUSY", d, busyPause)
	}
	calls := s.sent()
	if len(calls) != 4 || len(opsOf(calls)) != 4 {
		t.Fatalf("sent %d attempts of %d operations, want 4 operations", len(calls), len(opsOf(calls)))
	}
	for _, c := range calls {
		if !c.lock().GetWait() || c.attempt != 1 {
			t.Errorf("slice %d attempt %d wait=%v, want each slice a first attempt with wait", c.op, c.attempt, c.lock().GetWait())
		}
	}
	if r := f.believes(5); len(r) != 1 {
		t.Errorf("the table believes %v, want the lock the last slice took", r)
	}
}

// An operation is repeated under its id, with the next attempt, while the
// service answers EINPROGRESS or the reply is lost, past the three attempts
// other calls give up after.
func TestLockOperationIsRepeatedUntilAnswered(t *testing.T) {
	f, s := lockMount(t, numbered(func(c fakeCall) (syscall.Errno, error) {
		switch c.attempt {
		case 1, 2:
			return unix.EINPROGRESS, nil
		case 3, 4, 5:
			return 0, status.Error(codes.Unavailable, "cut")
		}
		return 0, nil
	}))
	ctx, _ := fuseCtx()
	if errno := f.Setlkw(ctx, 5, write(0, 0), 0); errno != 0 {
		t.Fatalf("the wait = %v, want 0", errno)
	}
	calls := s.sent()
	if len(calls) != 6 || len(opsOf(calls)) != 1 {
		t.Fatalf("sent %d attempts of %d operations, want 6 attempts of one", len(calls), len(opsOf(calls)))
	}
	for i, c := range calls {
		if c.attempt != i+1 {
			t.Errorf("attempt %d numbered %d", i+1, c.attempt)
		}
	}
}

// An interrupt cancels the slice out and repeats it; the repeat's answer
// decides: EAGAIN ends the wait with EINTR, a lock it took is kept.
func TestInterruptedWaitEndsAtItsSlicesAnswer(t *testing.T) {
	for _, tc := range []struct {
		name   string
		repeat syscall.Errno
		want   syscall.Errno
	}{{"nothing taken", unix.EAGAIN, syscall.EINTR}, {"taken", 0, 0}} {
		t.Run(tc.name, func(t *testing.T) {
			waiting := make(chan struct{})
			sliced := sync.OnceFunc(func() { close(waiting) })
			f, s := lockMount(t, func(ctx context.Context, c fakeCall) (proto.Message, error) {
				if c.attempt == 1 {
					sliced()
					<-ctx.Done()
					return nil, status.FromContextError(ctx.Err()).Err()
				}
				return errnoReply(tc.repeat, 1), nil
			})
			ctx, interrupt := fuseCtx()
			done := make(chan syscall.Errno, 1)
			go func() { done <- f.Setlkw(ctx, 5, write(0, 0), 0) }()
			untilClosed(t, "the slice", waiting)
			interrupt()
			select {
			case errno := <-done:
				if errno != tc.want {
					t.Errorf("the interrupted wait = %v, want %v", errno, tc.want)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the interrupt did not end the slice")
			}
			if calls := s.sent(); len(calls) != 2 || len(opsOf(calls)) != 1 {
				t.Errorf("sent %d attempts of %d operations, want the slice and its repeat", len(calls), len(opsOf(calls)))
			}
			if held := f.believes(5) != nil; held != (tc.repeat == 0) {
				t.Errorf("the table believes held = %v, want %v", held, tc.repeat == 0)
			}
		})
	}
}

// An interrupt during the pause after EBUSY ends the wait with EINTR.
func TestInterruptDuringTheBusyPause(t *testing.T) {
	busy := make(chan struct{}, 1)
	f, s := lockMount(t, numbered(func(fakeCall) (syscall.Errno, error) {
		select {
		case busy <- struct{}{}:
		default:
		}
		return unix.EBUSY, nil
	}))
	ctx, interrupt := fuseCtx()
	done := make(chan syscall.Errno, 1)
	go func() { done <- f.Setlkw(ctx, 5, write(0, 0), 0) }()
	untilClosed(t, "the first slice", busy)
	interrupt()
	select {
	case errno := <-done:
		if errno != syscall.EINTR {
			t.Errorf("the wait = %v, want EINTR", errno)
		}
	case <-time.After(busyPause / 2):
		t.Fatalf("the wait did not end within %v of the interrupt", busyPause/2)
	}
	if n := len(s.sent()); n != 1 {
		t.Errorf("%d calls sent, want 1", n)
	}
}

// A blocking flock that the open file's flock would convert is a
// non-waiting Lock first; the wait only after that answered EAGAIN; after
// EEXIST from the wait, the non-waiting Lock again. A failure of either
// step reaches the program.
func TestBlockingFlockIsTwoSteps(t *testing.T) {
	type step struct {
		wait  bool
		errno syscall.Errno
	}
	for _, tc := range []struct {
		name  string
		steps []step
		want  syscall.Errno
	}{
		{"granted at once", []step{{false, 0}}, 0},
		{"waited for", []step{{false, unix.EAGAIN}, {true, unix.EAGAIN}, {true, 0}}, 0},
		{"converted again after EEXIST", []step{{false, unix.EAGAIN}, {true, unix.EEXIST}, {false, unix.EAGAIN}, {true, 0}}, 0},
		{"the first step fails", []step{{false, unix.ENOLCK}}, unix.ENOLCK},
		{"the second step fails", []step{{false, unix.EAGAIN}, {true, unix.ENOLCK}}, unix.ENOLCK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := tc.steps
			f, s := lockMount(t, numbered(func(c fakeCall) (syscall.Errno, error) {
				if len(steps) == 0 {
					t.Fatalf("call %v after the last step", c.lock())
				}
				st := steps[0]
				steps = steps[1:]
				if r := c.lock(); !r.GetFlock() || r.GetWait() != st.wait || r.GetType() != unix.F_WRLCK {
					t.Errorf("sent %v, want a flock with wait=%v", r, st.wait)
				}
				return st.errno, nil
			}))
			ctx, _ := fuseCtx()
			if errno := f.Setlkw(ctx, 9, write(0, 0), fuse.FUSE_LK_FLOCK); errno != tc.want {
				t.Errorf("flock = %v, want %v", errno, tc.want)
			}
			if len(steps) != 0 {
				t.Errorf("%d steps not sent", len(steps))
			}
			if held := f.believesFlock() != nil; held != (tc.want == 0) {
				t.Errorf("the table believes the flock held = %v, want %v", held, tc.want == 0)
			}
			if n := len(s.sent()); n != len(tc.steps) {
				t.Errorf("%d calls, want %d", n, len(tc.steps))
			}
		})
	}
}

// An interrupt between the two steps of a blocking flock, or during the
// wait, ends it with EINTR.
func TestInterruptedFlockWait(t *testing.T) {
	ctx, interrupt := fuseCtx()
	f, s := lockMount(t, numbered(func(c fakeCall) (syscall.Errno, error) {
		if c.lock().GetWait() {
			t.Errorf("sent the wait after the interrupt")
		}
		interrupt()
		return unix.EAGAIN, nil
	}))
	if errno := f.Setlkw(ctx, 9, write(0, 0), fuse.FUSE_LK_FLOCK); errno != syscall.EINTR {
		t.Errorf("flock = %v, want EINTR", errno)
	}
	if n := len(s.sent()); n != 1 {
		t.Errorf("%d calls, want 1", n)
	}
}

// flush closes a descriptor as the kernel's FLUSH does, through the
// mount's raw wrapper, which knows the owner.
func flush(f *file, owner uint64) syscall.Errno {
	raw := rawHooks{RawFileSystem: bridgeTo{f: f}, fsys: f.fsys}
	return syscall.Errno(raw.Flush(make(chan struct{}), &fuse.FlushIn{LockOwner: owner}))
}

// writeBackWrite writes as the kernel writes a cached page back, through
// the mount's raw wrapper.
func writeBackWrite(f *file, data []byte, off int64) syscall.Errno {
	raw := rawHooks{RawFileSystem: bridgeTo{f: f}, fsys: f.fsys}
	_, status := raw.Writev(make(chan struct{}), &fuse.WriteIn{Offset: uint64(off), WriteFlags: fuse.WRITE_CACHE}, [][]byte{data})
	return syscall.Errno(status)
}

// bridgeTo is go-fuse's bridge for one file's FLUSH and WRITE.
type bridgeTo struct {
	fuse.RawFileSystem
	f *file
}

func (r bridgeTo) Flush(cancel <-chan struct{}, _ *fuse.FlushIn) fuse.Status {
	return fuse.Status(r.f.Flush(&fuse.Context{Cancel: cancel}))
}

func (r bridgeTo) Writev(cancel <-chan struct{}, in *fuse.WriteIn, data [][]byte) (uint32, fuse.Status) {
	n, errno := r.f.Write(&fuse.Context{Cancel: cancel}, data[0], int64(in.Offset))
	return n, fuse.Status(errno)
}

// A close sends a LockRelease for an owner the table has a record of, and
// for no other; the table then believes nothing held.
func TestFlushReleasesTheOwnersLocks(t *testing.T) {
	f, s := lockMount(t, numbered(func(fakeCall) (syscall.Errno, error) { return 0, nil }))
	ctx, _ := fuseCtx()
	if errno := f.Setlk(ctx, 5, write(0, 9), 0); errno != 0 {
		t.Fatal(errno)
	}
	if errno := flush(f, 6); errno != 0 || len(s.sent()) != 1 {
		t.Fatalf("the close of an owner holding nothing = %v and sent %d calls, want 0 and none", errno, len(s.sent())-1)
	}
	if errno := flush(f, 5); errno != 0 {
		t.Fatalf("the close = %v, want 0", errno)
	}
	calls := s.sent()
	if len(calls) != 2 {
		t.Fatalf("the close sent %d calls, want the LockRelease", len(calls)-1)
	}
	c := calls[1]
	if want := (&guestpb.HomeLockRequest{Handle: f.handle, Owner: 5}); c.method != "LockRelease" || !proto.Equal(c.lock(), want) {
		t.Errorf("sent %s %v, want LockRelease %v", c.method, c.lock(), want)
	}
	if r := f.believes(5); r != nil {
		t.Errorf("the table believes %v after the close, want nothing", r)
	}
}

// The handle's Release goes through the table: after EBUSY it is sent again
// as a new operation, and once it ran the table forgets the handle.
func TestReleaseIsSentAgainAfterEBUSY(t *testing.T) {
	busy := true
	f, s := lockMount(t, numbered(func(c fakeCall) (syscall.Errno, error) {
		if c.method == "Release" && busy {
			busy = false
			return unix.EBUSY, nil
		}
		return 0, nil
	}))
	ctx, _ := fuseCtx()
	if errno := f.Setlk(ctx, 9, write(0, 0), fuse.FUSE_LK_FLOCK); errno != 0 {
		t.Fatal(errno)
	}
	if errno := f.Release(ctx); errno != 0 {
		t.Fatalf("release = %v, want 0", errno)
	}
	calls := s.sent()
	if len(calls) != 3 || calls[1].method != "Release" || calls[2].method != "Release" || calls[1].op == calls[2].op {
		t.Fatalf("sent %v, want the flock and two Release operations", calls)
	}
	tbl := f.fsys.locks
	tbl.mu.Lock()
	defer tbl.mu.Unlock()
	if e := tbl.files[f.handle.GetId()]; e != nil {
		t.Errorf("the table keeps the released handle: %+v", e)
	}
}

// refuseOnce answers every call 0, numbered, and refuses as lost (DataLoss)
// the first call of method sent once armed is closed.
func refuseOnce(method string, armed <-chan struct{}, refused *atomic.Bool) func(context.Context, fakeCall) (proto.Message, error) {
	return numbered(func(c fakeCall) (syscall.Errno, error) {
		select {
		case <-armed:
			if c.method == method && refused.CompareAndSwap(false, true) {
				return 0, status.Error(codes.DataLoss, "lost")
			}
		default:
		}
		return 0, nil
	})
}

// A call the service refuses as lost (DataLoss) ends without an answer:
// an unlock, a LockRelease and a flock unlock the program was told ran
// leave what the program believes, and their locks lost; a take fails with
// EIO, and the lock held before stays believed and lost. Each begins a
// recovery.
func TestLockCallsWithoutAnAnswer(t *testing.T) {
	for _, tc := range []struct {
		name   string
		call   func(f *file, ctx context.Context) syscall.Errno
		method string
		want   syscall.Errno
		// ranges and flock: whether owner 5's write lock on 0-9 and the
		// flock are believed held after.
		ranges, flock bool
	}{
		{"take", func(f *file, ctx context.Context) syscall.Errno { return f.Setlk(ctx, 5, write(20, 29), 0) }, "Lock", syscall.EIO, true, true},
		{"wait", func(f *file, ctx context.Context) syscall.Errno { return f.Setlkw(ctx, 5, write(20, 29), 0) }, "Lock", syscall.EIO, true, true},
		{"unlock", func(f *file, ctx context.Context) syscall.Errno { return f.Setlk(ctx, 5, unlock(0, 9), 0) }, "Lock", 0, false, true},
		{"close", func(f *file, _ context.Context) syscall.Errno { return flush(f, 5) }, "LockRelease", 0, false, true},
		{"flock unlock", func(f *file, ctx context.Context) syscall.Errno {
			return f.Setlk(ctx, 0, unlock(0, 0), fuse.FUSE_LK_FLOCK)
		}, "Lock", 0, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			armed, refused := make(chan struct{}), new(atomic.Bool)
			f, s := lockMount(t, refuseOnce(tc.method, armed, refused))
			ctx, _ := fuseCtx()
			if errno := f.Setlk(ctx, 5, write(0, 9), 0); errno != 0 {
				t.Fatal(errno)
			}
			if errno := f.Setlk(ctx, 0, &fuse.FileLock{Typ: unix.F_RDLCK}, fuse.FUSE_LK_FLOCK); errno != 0 {
				t.Fatal(errno)
			}
			close(armed)
			if errno := tc.call(f, ctx); errno != tc.want {
				t.Errorf("%s = %v, want %v", tc.name, errno, tc.want)
			}
			if !refused.Load() {
				t.Fatalf("no %s was refused", tc.method)
			}
			if n := len(s.sent()); n != 3 {
				t.Errorf("%d calls sent, want 3: the refused one is not sent again", n)
			}
			if !f.recovering() {
				t.Error("no recovery began")
			}
			if ranges := slices.Equal(f.believes(5), []lockRange{{0, 9, unix.F_WRLCK}}); ranges != tc.ranges {
				t.Errorf("owner 5's lock believed: %v, want %v", f.believes(5), tc.ranges)
			}
			if flock := f.believesFlock() != nil; flock != tc.flock {
				t.Errorf("the flock believed: %v, want %v", flock, tc.flock)
			}
		})
	}
}

// endRecovery ends the recovery a loss began, as G3 will, answering no retake.
func endRecovery(t *testing.T, f *file) {
	t.Helper()
	tbl := f.fsys.locks
	_, retakes, err := tbl.recover(t.Context())
	if err != nil || len(retakes) != 0 {
		t.Fatalf("recover = %v retakes, %v", retakes, err)
	}
	if !tbl.recovered() {
		t.Fatal("the recovery did not end")
	}
}

// untilClosed waits until what is sent or closed on ch.
func untilClosed(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s was not sent within 10s", what)
	}
}

// untilSent waits until the fake service got n calls.
func untilSent(t *testing.T, s *fakeService, n int) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); len(s.sent()) < n; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d calls sent after 10s, want %d", len(s.sent()), n)
		}
	}
}

// A Release refused as lost is sent again as a new operation, once the
// recovery its loss began has ended: a second Release ends no lock the
// first did not. The first counts as run, so the recovery retakes no read
// lock through the closed handle.
func TestReleaseWithoutAnAnswerIsSentAgain(t *testing.T) {
	armed, refused := make(chan struct{}), new(atomic.Bool)
	f, s := lockMount(t, refuseOnce("Release", armed, refused))
	ctx, _ := fuseCtx()
	if errno := f.Setlk(ctx, 5, &fuse.FileLock{Start: 0, End: 9, Typ: unix.F_RDLCK, Pid: 42}, 0); errno != 0 {
		t.Fatal(errno)
	}
	close(armed)
	done := make(chan syscall.Errno, 1)
	go func() { done <- f.Release(ctx) }()
	untilSent(t, s, 2)
	select {
	case errno := <-done:
		t.Fatalf("release = %v during the recovery, want it to wait", errno)
	case <-time.After(50 * time.Millisecond):
	}
	if !refused.Load() || !f.recovering() {
		t.Fatalf("refused %v, recovering %v; want both", refused.Load(), f.recovering())
	}
	endRecovery(t, f)
	if errno := <-done; errno != 0 {
		t.Errorf("release = %v, want 0", errno)
	}
	if calls := s.sent(); len(calls) != 3 || calls[2].method != "Release" || calls[2].op == calls[1].op {
		t.Errorf("sent %v, want the Release again as a new operation", calls)
	}
}

// An answer from another run than the one the call was begun under makes
// the table learn the new run, which lost what the call may have taken, and
// the call is sent again as a new operation once the recovery ended; so is
// a call the new run refused as lost, whose program gets no error. A late
// reply from the run before does not make it current again.
func TestAnswerFromANewRunIsSentAgain(t *testing.T) {
	for _, refuse := range []bool{false, true} {
		t.Run("refused "+strconv.FormatBool(refuse), func(t *testing.T) {
			var s *fakeService
			f, s := lockMount(t, numbered(func(c fakeCall) (syscall.Errno, error) {
				if c.op > 10 {
					// A guest that never learns the new run sends the call
					// again for ever; this ends it, as lost in run-1.
					s.restart("run-1")
					return 0, status.Error(codes.DataLoss, "sent again for ever")
				}
				if c.op == 1 {
					s.restart("run-2")
					if refuse {
						return 0, status.Error(codes.DataLoss, "lost")
					}
				}
				return 0, nil
			}))
			ctx, _ := fuseCtx()
			done := make(chan syscall.Errno, 1)
			go func() { done <- f.Setlk(ctx, 5, write(0, 9), 0) }()
			untilSent(t, s, 1)
			for deadline := time.Now().Add(10 * time.Second); !f.recovering(); time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("no recovery began after the new run answered")
				}
			}
			endRecovery(t, f)
			if errno := <-done; errno != 0 {
				t.Fatal(errno)
			}
			if calls := s.sent(); len(calls) != 2 || calls[0].op == calls[1].op {
				t.Fatalf("sent %v, want the take and its new operation", calls)
			}
			if r := f.believes(5); len(r) != 1 {
				t.Errorf("the table believes %v, want the lock the new run took", r)
			}
			s.restart("run-1")
			var out fuse.FileLock
			if errno := f.Getlk(ctx, 6, write(0, 0), 0, &out); errno != 0 {
				t.Fatal(errno)
			}
			s.restart("run-2")
			go func() { done <- f.Setlk(ctx, 5, unlock(0, 9), 0) }()
			select {
			case errno := <-done:
				if errno != 0 || len(s.sent()) != 4 || f.believes(5) != nil {
					t.Errorf("an unlock answered by the current run after a late reply of the run before = %v, %d calls, believed %v; want it applied once",
						errno, len(s.sent())-3, f.believes(5))
				}
				if calls := s.sent(); len(calls) == 4 && calls[3].heard != "run-2" {
					t.Errorf("the unlock after a late reply of the run before names %s as heard, want run-2", calls[3].heard)
				}
			case <-time.After(5 * time.Second):
				t.Error("an unlock after a late reply of the run before waits: that reply began a recovery")
			}
		})
	}
}

// A fenced handle answers EIO to every lock request without sending it,
// and an Open out when its file was fenced fails and closes its handle.
func TestFencedHandleTakesNoLock(t *testing.T) {
	f, s := lockMount(t, numbered(func(fakeCall) (syscall.Errno, error) { return 0, nil }))
	f.fsys.locks.fence(fileKey{0, 7})
	ctx, _ := fuseCtx()
	var out fuse.FileLock
	for name, errno := range map[string]syscall.Errno{
		"getlk":  f.Getlk(ctx, 5, write(0, 0), 0, &out),
		"setlk":  f.Setlk(ctx, 5, write(0, 0), 0),
		"setlkw": f.Setlkw(ctx, 5, write(0, 0), 0),
		"flock":  f.Setlk(ctx, 0, write(0, 0), fuse.FUSE_LK_FLOCK),
	} {
		if errno != syscall.EIO {
			t.Errorf("%s = %v, want EIO", name, errno)
		}
	}
	if n := len(s.sent()); n != 0 {
		t.Fatalf("%d calls sent, want none", n)
	}
	g := &file{handle: &guestpb.HomeHandle{Id: 2, Node: 7}, fsys: f.fsys}
	if errno := g.opened(ctx); errno != syscall.EIO {
		t.Errorf("an open of the fenced file = %v, want EIO", errno)
	}
	if calls := s.sent(); len(calls) != 1 || calls[0].method != "Release" {
		t.Errorf("sent %v, want the new handle's Release", calls)
	}
}

// fenceInRecovery runs a recovery, as G3 will, that fences the mount's file.
func fenceInRecovery(t *testing.T, f *file) {
	t.Helper()
	tbl := f.fsys.locks
	if _, _, err := tbl.recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	tbl.fence(fileKey{0, 7})
	if !tbl.recovered() {
		t.Fatal("the recovery did not end")
	}
}

func answeredWithin(t *testing.T, what string, done <-chan syscall.Errno) syscall.Errno {
	t.Helper()
	select {
	case errno := <-done:
		return errno
	case <-time.After(10 * time.Second):
		t.Fatalf("%s was not answered within 10s", what)
		return 0
	}
}

// A recovery that fences the file while a blocking take waits between two
// slices ends the wait with EIO: the next slice is not sent, and the table
// believes nothing held.
func TestFenceBetweenSlicesEndsTheWait(t *testing.T) {
	var f *file
	f, s := lockMount(t, numbered(func(c fakeCall) (syscall.Errno, error) {
		if c.op == 1 {
			// The lease lapsed while the slice was out: a recovery begins
			// before the slice's answer, so the next slice waits for it.
			f.fsys.locks.heard("run-1", 0, 2)
			return unix.EAGAIN, nil
		}
		return 0, nil
	}))
	ctx, _ := fuseCtx()
	done := make(chan syscall.Errno, 1)
	go func() { done <- f.Setlkw(ctx, 5, write(0, 9), 0) }()
	untilSent(t, s, 1)
	fenceInRecovery(t, f)
	if errno := answeredWithin(t, "the wait", done); errno != syscall.EIO {
		t.Errorf("the wait = %v, want EIO", errno)
	}
	if calls := s.sent(); len(calls) != 1 {
		t.Errorf("sent %d calls, want the first slice only", len(calls))
	}
	if r := f.believes(5); r != nil {
		t.Errorf("the table believes %v, want nothing", r)
	}
}

// A take that waited to begin while a recovery ran answers EIO, unsent,
// when that recovery fenced its file.
func TestLockAdmittedAfterAFencingRecovery(t *testing.T) {
	f, s := lockMount(t, numbered(func(fakeCall) (syscall.Errno, error) { return 0, nil }))
	tbl := f.fsys.locks
	if lost, _ := tbl.heard("run-1", 0, 2); !lost {
		t.Fatal("a lapse began no recovery")
	}
	ctx, _ := fuseCtx()
	done := make(chan syscall.Errno, 1)
	go func() { done <- f.Setlk(ctx, 5, write(0, 9), 0) }()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		tbl.mu.Lock()
		waiting := tbl.wake != nil
		tbl.mu.Unlock()
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the take did not wait for the recovery")
		}
	}
	fenceInRecovery(t, f)
	if errno := answeredWithin(t, "the take", done); errno != syscall.EIO {
		t.Errorf("the take = %v, want EIO", errno)
	}
	if n := len(s.sent()); n != 0 {
		t.Errorf("sent %d calls, want none", n)
	}
	if r := f.believes(5); r != nil {
		t.Errorf("the table believes %v, want nothing", r)
	}
}

// A blocking flock whose file is fenced between its two steps ends with
// EIO: the wait is not sent.
func TestFenceBetweenFlockStepsEndsIt(t *testing.T) {
	var f *file
	f, s := lockMount(t, numbered(func(c fakeCall) (syscall.Errno, error) {
		if c.op == 1 {
			f.fsys.locks.fence(fileKey{0, 7})
			return unix.EAGAIN, nil
		}
		return 0, nil
	}))
	ctx, _ := fuseCtx()
	if errno := f.Setlkw(ctx, 0, write(0, 0), fuse.FUSE_LK_FLOCK); errno != syscall.EIO {
		t.Errorf("the flock = %v, want EIO", errno)
	}
	if calls := s.sent(); len(calls) != 1 {
		t.Errorf("sent %d calls, want the first step only", len(calls))
	}
	if r := f.believesFlock(); r != nil {
		t.Errorf("the table believes flock %v, want none", r)
	}
}

// A close and a Release through a fenced handle are still sent, as they end
// what the service holds through it; a Getlk answers EIO unsent.
func TestFencedHandleStillCloses(t *testing.T) {
	answer := make(chan struct{})
	f, s := lockMount(t, numbered(func(c fakeCall) (syscall.Errno, error) {
		if c.method == "Lock" {
			<-answer
			return unix.EAGAIN, nil
		}
		return 0, nil
	}))
	ctx, _ := fuseCtx()
	done := make(chan syscall.Errno, 1)
	go func() { done <- f.Setlkw(ctx, 5, write(0, 9), 0) }()
	untilSent(t, s, 1)
	f.fsys.locks.fence(fileKey{0, 7})
	var out fuse.FileLock
	if errno := f.Getlk(ctx, 6, write(0, 0), 0, &out); errno != syscall.EIO || len(s.sent()) != 1 {
		t.Errorf("a Getlk through the fenced handle = %v and sent %d calls, want EIO and none", errno, len(s.sent())-1)
	}
	if errno := flush(f, 5); errno != 0 {
		t.Errorf("the close = %v, want 0", errno)
	}
	if calls := s.sent(); len(calls) != 2 || calls[1].method != "LockRelease" {
		t.Fatalf("sent %v, want the slice and the close's LockRelease", calls)
	}
	close(answer)
	if errno := answeredWithin(t, "the wait", done); errno != syscall.EIO {
		t.Errorf("the wait = %v, want EIO", errno)
	}
	if errno := f.Release(ctx); errno != 0 {
		t.Errorf("the Release = %v, want 0", errno)
	}
	if calls := s.sent(); len(calls) != 3 || calls[2].method != "Release" {
		t.Errorf("sent %v, want the Release last", calls)
	}
}
