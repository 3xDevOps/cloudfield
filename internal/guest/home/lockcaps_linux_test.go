package home

import (
	"context"
	"slices"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hanwen/go-fuse/v2/fuse"
	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

func read(start, end uint64) *fuse.FileLock {
	return &fuse.FileLock{Start: start, End: end, Typ: unix.F_RDLCK, Pid: 42}
}

func flockOf(typ uint32) *fuse.FileLock { return &fuse.FileLock{Typ: typ} }

func (s *fakeService) writeBacks() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.wroteBack)
}

// The file's pages are written back before, and only before, a lock call
// that can leave its owner less exclusive coverage than it believes held:
// an unlock or read lock over a write-locked byte, a shared flock or an
// unlock over an exclusive one, the first step of a blocking conversion
// included.
func TestWriteBackBeforeGivingUpExclusive(t *testing.T) {
	ctx, _ := fuseCtx()
	for _, tc := range []struct {
		name        string
		first, then func(f *file) syscall.Errno
		want        bool
	}{
		{"unlock over a write lock", func(f *file) syscall.Errno { return f.Setlk(ctx, 5, write(0, 9), 0) },
			func(f *file) syscall.Errno { return f.Setlk(ctx, 5, unlock(0, 9), 0) }, true},
		{"read lock inside a write lock", func(f *file) syscall.Errno { return f.Setlk(ctx, 5, write(0, 9), 0) },
			func(f *file) syscall.Errno { return f.Setlkw(ctx, 5, read(5, 5), 0) }, true},
		{"unlock beside a write lock", func(f *file) syscall.Errno { return f.Setlk(ctx, 5, write(0, 9), 0) },
			func(f *file) syscall.Errno { return f.Setlk(ctx, 5, unlock(10, 19), 0) }, false},
		{"another owner's unlock", func(f *file) syscall.Errno { return f.Setlk(ctx, 5, write(0, 9), 0) },
			func(f *file) syscall.Errno { return f.Setlk(ctx, 6, unlock(0, 9), 0) }, false},
		{"unlock over a read lock", func(f *file) syscall.Errno { return f.Setlk(ctx, 5, read(0, 9), 0) },
			func(f *file) syscall.Errno { return f.Setlk(ctx, 5, unlock(0, 9), 0) }, false},
		{"write lock over a write lock", func(f *file) syscall.Errno { return f.Setlk(ctx, 5, write(0, 9), 0) },
			func(f *file) syscall.Errno { return f.Setlkw(ctx, 5, write(0, 9), 0) }, false},
		{"shared flock over an exclusive one, blocking", func(f *file) syscall.Errno { return f.Setlk(ctx, 0, flockOf(unix.F_WRLCK), fuse.FUSE_LK_FLOCK) },
			func(f *file) syscall.Errno { return f.Setlkw(ctx, 0, flockOf(unix.F_RDLCK), fuse.FUSE_LK_FLOCK) }, true},
		{"flock unlock over an exclusive one", func(f *file) syscall.Errno { return f.Setlk(ctx, 0, flockOf(unix.F_WRLCK), fuse.FUSE_LK_FLOCK) },
			func(f *file) syscall.Errno { return f.Setlk(ctx, 0, flockOf(unix.F_UNLCK), fuse.FUSE_LK_FLOCK) }, true},
		{"exclusive flock over an exclusive one", func(f *file) syscall.Errno { return f.Setlk(ctx, 0, flockOf(unix.F_WRLCK), fuse.FUSE_LK_FLOCK) },
			func(f *file) syscall.Errno { return f.Setlkw(ctx, 0, flockOf(unix.F_WRLCK), fuse.FUSE_LK_FLOCK) }, false},
		{"flock unlock over a shared one", func(f *file) syscall.Errno { return f.Setlk(ctx, 0, flockOf(unix.F_RDLCK), fuse.FUSE_LK_FLOCK) },
			func(f *file) syscall.Errno { return f.Setlk(ctx, 0, flockOf(unix.F_UNLCK), fuse.FUSE_LK_FLOCK) }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, s := lockMount(t, numbered(func(fakeCall) (syscall.Errno, error) { return 0, nil }))
			if errno := tc.first(f); errno != 0 {
				t.Fatalf("the first call = %v", errno)
			}
			if errno := tc.then(f); errno != 0 {
				t.Fatalf("the second call = %v", errno)
			}
			want := []int(nil)
			if tc.want {
				// After the first call was sent, before the second.
				want = []int{1}
			}
			if got := s.writeBacks(); !slices.Equal(got, want) {
				t.Errorf("writebacks after %v calls, want %v", got, want)
			}
			if n := len(s.sent()); n != 2 {
				t.Errorf("sent %d calls, want 2", n)
			}
		})
	}
}

// A writeback that fails, or during which a writeback Write of the file
// fails, as when the kernel writes a dirty page back through a handle,
// fails the lock call with that error, unsent: the program keeps what it
// held.
func TestFailedWriteBackSendsNoLockCall(t *testing.T) {
	ctx, _ := fuseCtx()
	for _, tc := range []struct {
		name         string
		take, giveUp func(f *file) syscall.Errno
		held         func(f *file) []lockRange
	}{
		{"fcntl", func(f *file) syscall.Errno { return f.Setlk(ctx, 5, write(0, 9), 0) },
			func(f *file) syscall.Errno { return f.Setlk(ctx, 5, unlock(0, 9), 0) },
			func(f *file) []lockRange { return f.believes(5) }},
		{"flock", func(f *file) syscall.Errno { return f.Setlk(ctx, 0, flockOf(unix.F_WRLCK), fuse.FUSE_LK_FLOCK) },
			func(f *file) syscall.Errno { return f.Setlkw(ctx, 0, flockOf(unix.F_RDLCK), fuse.FUSE_LK_FLOCK) },
			func(f *file) []lockRange { return f.believesFlock() }},
	} {
		t.Run(tc.name+", a Write fails", func(t *testing.T) {
			var seq atomic.Uint64
			f, s := lockMount(t, func(_ context.Context, c fakeCall) (proto.Message, error) {
				if c.method == "Write" {
					return &guestpb.HomeWriteReply{Errno: int32(unix.ENOSPC)}, nil
				}
				return errnoReply(0, seq.Add(1)), nil
			})
			f.fsys.writeBack = func(*file) syscall.Errno {
				_ = writeBackWrite(f, []byte("page"), 0)
				return 0
			}
			if errno := tc.take(f); errno != 0 {
				t.Fatal(errno)
			}
			if errno := tc.giveUp(f); errno != unix.ENOSPC {
				t.Errorf("the lock call = %v, want the Write's ENOSPC", errno)
			}
			if calls := s.sent(); len(calls) != 2 || calls[1].method != "Write" {
				t.Errorf("sent %v, want the take and the Write only", calls)
			}
			if held := tc.held(f); len(held) != 1 || held[0].typ != unix.F_WRLCK {
				t.Errorf("the table believes %v, want the write lock", held)
			}
		})
		t.Run(tc.name+", the writeback fails", func(t *testing.T) {
			f, s := lockMount(t, numbered(func(fakeCall) (syscall.Errno, error) { return 0, nil }))
			s.writeBackErrno = syscall.EIO
			if errno := tc.take(f); errno != 0 {
				t.Fatal(errno)
			}
			if errno := tc.giveUp(f); errno != syscall.EIO {
				t.Errorf("the lock call = %v, want EIO", errno)
			}
			if n := len(s.sent()); n != 1 {
				t.Errorf("sent %d calls, want the take only", n)
			}
		})
	}
}

// A program's own write(2) that fails while another owner's unlock waits
// in its writeback fails that program only: the unlock is sent, as only a
// writeback's own Writes count against it.
func TestOwnWriteFailingDuringAWriteBack(t *testing.T) {
	ctx, _ := fuseCtx()
	var seq atomic.Uint64
	f, s := lockMount(t, func(_ context.Context, c fakeCall) (proto.Message, error) {
		if c.method == "Write" {
			return &guestpb.HomeWriteReply{Errno: int32(unix.EFBIG)}, nil
		}
		return errnoReply(0, seq.Add(1)), nil
	})
	other := &file{handle: &guestpb.HomeHandle{Id: 2, Node: 7}, inode: f.inode, fsys: f.fsys}
	if errno := other.opened(t.Context()); errno != 0 {
		t.Fatal(errno)
	}
	var own syscall.Errno
	f.fsys.writeBack = func(*file) syscall.Errno {
		_, own = other.Write(ctx, []byte("x"), 1<<50)
		return 0
	}
	if errno := f.Setlk(ctx, 5, write(0, 9), 0); errno != 0 {
		t.Fatal(errno)
	}
	if errno := f.Setlk(ctx, 5, unlock(0, 9), 0); errno != 0 {
		t.Errorf("the unlock = %v, want 0", errno)
	}
	if own != unix.EFBIG {
		t.Errorf("the other handle's write = %v, want EFBIG", own)
	}
	if calls := s.sent(); len(calls) != 3 || calls[2].lock().GetType() != unix.F_UNLCK {
		t.Errorf("sent %v, want the take, the Write and the unlock", calls)
	}
	if held := f.believes(5); len(held) != 0 {
		t.Errorf("the table believes %v held, want nothing", held)
	}
}

// Past maxWritingBack lock calls waiting in their file's writeback, the
// next lock call that needs one answers ENOLCK at once, unsent, and its
// owner keeps the lock; reads and lock calls needing no writeback go on,
// and once the writebacks end the call is served again.
func TestWriteBacksAreCapped(t *testing.T) {
	writingBack := uint64(maxWritingBack)
	var seq atomic.Uint64
	f, s := lockMount(t, func(_ context.Context, c fakeCall) (proto.Message, error) {
		if c.method == "Read" {
			return &guestpb.HomeReadReply{Data: []byte("data")}, nil
		}
		return errnoReply(0, seq.Add(1)), nil
	})
	ctx, _ := fuseCtx()
	release := make(chan struct{})
	var out atomic.Uint64
	f.fsys.writeBack = func(*file) syscall.Errno {
		out.Add(1)
		<-release
		return 0
	}
	for i := range writingBack + 1 {
		if errno := f.Setlk(ctx, 1000+i, write(i, i), 0); errno != 0 {
			t.Fatal(errno)
		}
	}
	if errno := f.Setlk(ctx, 0, flockOf(unix.F_WRLCK), fuse.FUSE_LK_FLOCK); errno != 0 {
		t.Fatal(errno)
	}
	unlocks := make(chan syscall.Errno, writingBack)
	for i := range writingBack {
		go func() { unlocks <- f.Setlk(ctx, 1000+i, unlock(i, i), 0) }()
	}
	for deadline := time.Now().Add(10 * time.Second); out.Load() < writingBack; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d unlocks in their writeback after 10s, want %d", out.Load(), writingBack)
		}
	}
	before := len(s.sent())
	got := make(chan syscall.Errno, 2)
	go func() {
		got <- f.Setlk(ctx, 1000+writingBack, unlock(writingBack, writingBack), 0)
		got <- f.Setlkw(ctx, 0, flockOf(unix.F_RDLCK), fuse.FUSE_LK_FLOCK)
	}()
	for _, what := range []string{"an unlock past the cap", "a flock downgrade past the cap"} {
		if errno := answeredWithin(t, what, got); errno != syscall.ENOLCK {
			t.Errorf("%s = %v, want ENOLCK", what, errno)
		}
	}
	if n := len(s.sent()); n != before {
		t.Errorf("the calls past the cap sent %d calls", n-before)
	}
	if held := f.believes(1000 + writingBack); len(held) != 1 || held[0].typ != unix.F_WRLCK {
		t.Errorf("the table believes %v, want the write lock still held", held)
	}
	if held := f.believesFlock(); len(held) != 1 || held[0].typ != unix.F_WRLCK {
		t.Errorf("the table believes the flock %v, want it still exclusive", held)
	}
	go func() {
		_, errno := f.Read(ctx, make([]byte, 4), 0)
		got <- errno
		got <- f.Setlk(ctx, 7, read(5000, 5009), 0)
		got <- f.Setlk(ctx, 7, unlock(5000, 5009), 0)
	}()
	for _, what := range []string{"a read", "a read lock", "its unlock"} {
		if errno := answeredWithin(t, what+" past the cap", got); errno != 0 {
			t.Errorf("%s past the cap = %v", what, errno)
		}
	}
	close(release)
	for range writingBack {
		if errno := answeredWithin(t, "an unlock", unlocks); errno != 0 {
			t.Errorf("an unlock = %v", errno)
		}
	}
	if errno := f.Setlk(ctx, 1000+writingBack, unlock(writingBack, writingBack), 0); errno != 0 {
		t.Errorf("the unlock after the writebacks ended = %v, want 0", errno)
	}
}

// heldAnswers answers every Read at offset 0 and every waiting Lock once
// release is closed; other calls at once.
func heldAnswers(release <-chan struct{}) func(context.Context, fakeCall) (proto.Message, error) {
	var seq atomic.Uint64
	return func(_ context.Context, c fakeCall) (proto.Message, error) {
		switch r, ok := c.req.(*guestpb.HomeReadRequest); {
		case ok:
			if r.GetOffset() == 0 {
				<-release
			}
			return &guestpb.HomeReadReply{Data: []byte("data")}, nil
		case c.lock().GetWait():
			<-release
		}
		return errnoReply(0, seq.Add(1)), nil
	}
}

func countSent(s *fakeService, keep func(fakeCall) bool) int {
	n := 0
	for _, c := range s.sent() {
		if keep(c) {
			n++
		}
	}
	return n
}

func settle() { time.Sleep(100 * time.Millisecond) }

// At most otherCalls calls other than waiting slices are in flight; a
// non-waiting lock call is one of them. A slice still goes out while they
// are all taken.
func TestOtherCallsLeaveSlotsForWaits(t *testing.T) {
	release := make(chan struct{})
	f, s := lockMount(t, heldAnswers(release))
	ctx, _ := fuseCtx()
	reads := make(chan syscall.Errno, otherCalls+5)
	for range otherCalls + 5 {
		go func() { _, errno := f.Read(ctx, make([]byte, 4), 0); reads <- errno }()
	}
	untilSent(t, s, otherCalls)
	take := make(chan syscall.Errno, 1)
	go func() { take <- f.Setlk(ctx, 5, write(0, 9), 0) }()
	settle()
	if n := len(s.sent()); n != otherCalls {
		t.Fatalf("%d calls in flight, want %d", n, otherCalls)
	}
	wait := make(chan syscall.Errno, 1)
	go func() { wait <- f.Setlkw(ctx, 6, write(20, 29), 0) }()
	untilSent(t, s, otherCalls+1)
	if c := s.sent()[otherCalls]; !c.lock().GetWait() {
		t.Errorf("sent %s %v, want the waiting slice", c.method, c.req)
	}
	close(release)
	for range otherCalls + 5 {
		if errno := answeredWithin(t, "a read", reads); errno != 0 {
			t.Errorf("a read = %v", errno)
		}
	}
	if errno := answeredWithin(t, "the take", take); errno != 0 {
		t.Errorf("the take = %v", errno)
	}
	if errno := answeredWithin(t, "the wait", wait); errno != 0 {
		t.Errorf("the wait = %v", errno)
	}
}

// At most maxWaiters slices are in flight; a blocking request past them
// waits in the guest, sends nothing, and an interrupt ends it with EINTR.
func TestWaitingSlicesAreCapped(t *testing.T) {
	release := make(chan struct{})
	f, s := lockMount(t, heldAnswers(release))
	ctx, _ := fuseCtx()
	waits := make(chan syscall.Errno, maxWaiters)
	for i := range maxWaiters {
		go func() { waits <- f.Setlkw(ctx, uint64(10+i), write(uint64(i), uint64(i)), 0) }()
	}
	untilSent(t, s, maxWaiters)
	last, interrupt := fuseCtx()
	done := make(chan syscall.Errno, 1)
	go func() { done <- f.Setlkw(last, 99, write(99, 99), 0) }()
	settle()
	if n := len(s.sent()); n != maxWaiters {
		t.Fatalf("%d slices in flight, want %d", n, maxWaiters)
	}
	interrupt()
	if errno := answeredWithin(t, "the interrupted wait", done); errno != syscall.EINTR {
		t.Errorf("the interrupted wait = %v, want EINTR", errno)
	}
	close(release)
	for range maxWaiters {
		if errno := answeredWithin(t, "a wait", waits); errno != 0 {
			t.Errorf("a wait = %v", errno)
		}
	}
	if n := countSent(s, func(c fakeCall) bool { return c.lock().GetOwner() == 99 }); n != 0 {
		t.Errorf("the interrupted wait sent %d calls", n)
	}
}

// Past maxBlocked blocking lock requests the next answers ENOLCK at once,
// unsent; reads, non-blocking lock calls and unlocks still go, and once the
// waits end a blocking request is served again.
func TestBlockedLockRequestsAreCapped(t *testing.T) {
	release := make(chan struct{})
	f, s := lockMount(t, heldAnswers(release))
	ctx, _ := fuseCtx()
	waits := make(chan syscall.Errno, maxBlocked)
	for i := range maxBlocked {
		go func() { waits <- f.Setlkw(ctx, uint64(1000+i), read(0, 9), 0) }()
	}
	for deadline := time.Now().Add(10 * time.Second); f.fsys.blocked.Load() < maxBlocked; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d requests blocked after 10s, want %d", f.fsys.blocked.Load(), maxBlocked)
		}
	}
	untilSent(t, s, maxWaiters)
	before := len(s.sent())
	got := make(chan syscall.Errno, 3)
	go func() {
		got <- f.Setlkw(ctx, 1, write(20, 29), 0)
		got <- f.Setlkw(ctx, 2, flockOf(unix.F_WRLCK), fuse.FUSE_LK_FLOCK)
	}()
	for _, what := range []string{"a blocking request past the cap", "a blocking flock past the cap"} {
		if errno := answeredWithin(t, what, got); errno != syscall.ENOLCK {
			t.Errorf("%s = %v, want ENOLCK", what, errno)
		}
	}
	if n := len(s.sent()); n != before {
		t.Errorf("the requests past the cap sent %d calls", n-before)
	}
	go func() {
		got <- f.Setlk(ctx, 3, write(40, 49), 0)
		got <- f.Setlkw(ctx, 3, unlock(40, 49), 0)
	}()
	for range 2 {
		if errno := answeredWithin(t, "a lock call past the cap", got); errno != 0 {
			t.Errorf("a non-blocking lock call past the cap = %v", errno)
		}
	}
	go func() {
		_, errno := f.Read(ctx, make([]byte, 4), 4096)
		got <- errno
	}()
	if errno := answeredWithin(t, "a read past the cap", got); errno != 0 {
		t.Errorf("a read past the cap = %v", errno)
	}
	close(release)
	for range maxBlocked {
		if errno := answeredWithin(t, "a wait", waits); errno != 0 {
			t.Errorf("a wait = %v", errno)
		}
	}
	if errno := f.Setlkw(ctx, 1, write(20, 29), 0); errno != 0 {
		t.Errorf("a blocking request after the waits ended = %v, want 0", errno)
	}
}

// A blocking flock conversion past maxBlocked sends nothing: the service
// drops the held flock of a conversion it refuses, so even a try would
// leave the program with no flock.
func TestBlockedConversionPastTheCapKeepsTheFlock(t *testing.T) {
	release := make(chan struct{})
	held := heldAnswers(release)
	var seq atomic.Uint64
	f, s := lockMount(t, func(ctx context.Context, c fakeCall) (proto.Message, error) {
		if l := c.lock(); c.method == "Lock" && l.GetFlock() && l.GetType() == unix.F_WRLCK {
			return errnoReply(unix.EAGAIN, 1000+seq.Add(1)), nil
		}
		return held(ctx, c)
	})
	ctx, _ := fuseCtx()
	if errno := f.Setlk(ctx, 0, flockOf(unix.F_RDLCK), fuse.FUSE_LK_FLOCK); errno != 0 {
		t.Fatal(errno)
	}
	waits := make(chan syscall.Errno, maxBlocked)
	for i := range maxBlocked {
		go func() { waits <- f.Setlkw(ctx, uint64(1000+i), read(0, 9), 0) }()
	}
	for deadline := time.Now().Add(10 * time.Second); f.fsys.blocked.Load() < maxBlocked; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d requests blocked after 10s, want %d", f.fsys.blocked.Load(), maxBlocked)
		}
	}
	untilSent(t, s, 1+maxWaiters)
	before := len(s.sent())
	got := make(chan syscall.Errno, 1)
	go func() { got <- f.Setlkw(ctx, 0, flockOf(unix.F_WRLCK), fuse.FUSE_LK_FLOCK) }()
	if errno := answeredWithin(t, "a blocking conversion past the cap", got); errno != syscall.ENOLCK {
		t.Errorf("a blocking conversion past the cap = %v, want ENOLCK", errno)
	}
	if n := len(s.sent()); n != before {
		t.Errorf("the conversion past the cap sent %d calls, want none", n-before)
	}
	if held := f.believesFlock(); len(held) != 1 || held[0].typ != unix.F_RDLCK {
		t.Errorf("the table believes the flock %v, want it still shared", held)
	}
	close(release)
	for range maxBlocked {
		if errno := answeredWithin(t, "a wait", waits); errno != 0 {
			t.Errorf("a wait = %v", errno)
		}
	}
}
