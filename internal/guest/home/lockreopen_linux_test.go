package home

import (
	"context"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/hanwen/go-fuse/v2/fuse"
	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// forgetting answers as a service that does not hold the handle until a
// Getattr names it: each lock call EBADFD with lock_seq 0, until a Getattr
// with the handle answers reopen; then every call 0, numbered.
func forgetting(reopen syscall.Errno) func(context.Context, fakeCall) (proto.Message, error) {
	var mu sync.Mutex
	var seq uint64
	held := false
	return func(_ context.Context, c fakeCall) (proto.Message, error) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case c.method == "Getattr":
			if reopen != 0 {
				return &guestpb.HomeEntryReply{Errno: int32(reopen)}, nil
			}
			held = true
			return &guestpb.HomeEntryReply{Attr: &guestpb.HomeAttr{Node: 7, Mode: syscall.S_IFREG | 0o644}}, nil
		case !held && c.method == "Getlk":
			return &guestpb.HomeLockReply{Errno: int32(unix.EBADFD)}, nil
		case !held && c.method != "Release":
			return &guestpb.HomeErrnoReply{Errno: int32(unix.EBADFD)}, nil
		case c.method == "Getlk":
			return &guestpb.HomeLockReply{Type: unix.F_UNLCK, LockGen: 1}, nil
		}
		seq++
		return errnoReply(0, seq), nil
	}
}

func methods(calls []fakeCall) []string {
	var m []string
	for _, c := range calls {
		m = append(m, c.method)
	}
	return m
}

// A lock call answered EBADFD, the service not holding the handle, reopens
// it with a Getattr naming its path and the handle, never an Open, and is
// sent again as a new operation: the program never sees EBADFD.
func TestLockCallAnsweredEBADFDReopensTheHandle(t *testing.T) {
	for _, tc := range []struct {
		name, method string
		call         func(f *file, ctx context.Context) syscall.Errno
	}{
		{"take", "Lock", func(f *file, ctx context.Context) syscall.Errno { return f.Setlk(ctx, 5, write(0, 9), 0) }},
		{"wait", "Lock", func(f *file, ctx context.Context) syscall.Errno { return f.Setlkw(ctx, 5, write(0, 9), 0) }},
		{"flock", "Lock", func(f *file, ctx context.Context) syscall.Errno {
			return f.Setlk(ctx, 0, write(0, 0), fuse.FUSE_LK_FLOCK)
		}},
		{"getlk", "Getlk", func(f *file, ctx context.Context) syscall.Errno {
			var out fuse.FileLock
			return f.Getlk(ctx, 5, write(0, 9), 0, &out)
		}},
		{"close", "LockRelease", func(f *file, _ context.Context) syscall.Errno { return flush(f, 5) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, s := lockMount(t, forgetting(0))
			ctx, _ := fuseCtx()
			if tc.method == "LockRelease" {
				// The owner's record, as a take before the service forgot
				// the handle leaves it.
				tab := f.fsys.locks
				tab.ranged(started(tab.begin(noWait(), f.lockID(5), 1)), lockAnswer{run: "run-1", seq: 1, gen: 1}, 1, 0, 9, unix.F_WRLCK, 0)
			}
			if errno := tc.call(f, ctx); errno != 0 {
				t.Fatalf("%s = %v, want 0", tc.name, errno)
			}
			calls := s.sent()
			if got := methods(calls); !slices.Equal(got, []string{tc.method, "Getattr", tc.method}) {
				t.Fatalf("sent %v, want %s, the Getattr reopen, %s", got, tc.method, tc.method)
			}
			want := &guestpb.HomeNodeRequest{Path: "0/f", Handle: f.handle}
			if !proto.Equal(calls[1].req, want) {
				t.Errorf("the reopen sent %v, want %v", calls[1].req, want)
			}
			if calls[2].op == calls[0].op {
				t.Errorf("the call after the reopen is operation %d again, want a new one", calls[2].op)
			}
		})
	}
}

// A reopen answered ESTALE, the path now naming another file, fences the
// file: the program gets EIO, nothing is sent again, and every call through
// the handle answers EIO unsent.
func TestReopenAnsweredESTALEFencesTheFile(t *testing.T) {
	f, s := lockMount(t, forgetting(unix.ESTALE))
	ctx, _ := fuseCtx()
	if errno := f.Setlk(ctx, 5, write(0, 9), 0); errno != syscall.EIO {
		t.Fatalf("the take = %v, want EIO", errno)
	}
	if got := methods(s.sent()); !slices.Equal(got, []string{"Lock", "Getattr"}) {
		t.Fatalf("sent %v, want the Lock and the Getattr reopen", got)
	}
	if !f.fenced() {
		t.Fatal("the handle is not fenced")
	}
	if _, errno := f.Read(ctx, make([]byte, 1), 0); errno != syscall.EIO || len(s.sent()) != 2 {
		t.Errorf("a read after = %v and sent %d calls, want EIO and none", errno, len(s.sent())-2)
	}
	if r := f.believes(5); r != nil {
		t.Errorf("the table believes %v, want nothing", r)
	}
}

// A reopen that fails for a reason that does not say the file changed
// (ENFILE, EROFS, EACCES, EIO) neither fences nor retakes: the program gets
// EIO, the call is not sent again, and the handle stays usable.
func TestReopenNotReopenedNeitherFencesNorRetakes(t *testing.T) {
	for _, errno := range []syscall.Errno{unix.ENFILE, unix.EROFS, unix.EACCES, unix.EIO} {
		t.Run(errno.Error(), func(t *testing.T) {
			f, s := lockMount(t, forgetting(errno))
			ctx, _ := fuseCtx()
			if got := f.Setlk(ctx, 5, write(0, 9), 0); got != syscall.EIO {
				t.Fatalf("the take = %v, want EIO", got)
			}
			if got := methods(s.sent()); !slices.Equal(got, []string{"Lock", "Getattr"}) {
				t.Fatalf("sent %v, want the Lock and the Getattr reopen", got)
			}
			if f.fenced() {
				t.Error("the handle is fenced")
			}
			if f.recovering() {
				t.Error("a recovery began")
			}
			if r := f.believes(5); r != nil {
				t.Errorf("the table believes %v, want nothing", r)
			}
		})
	}
}

// A Release answered EBADFD, the service holding no such handle, ends the
// handle in the table: its entry is dropped and its links ended, at no
// position, so the records it was the last link of are lost.
func TestReleaseAnsweredEBADFDDropsItsEntry(t *testing.T) {
	f, _ := lockMount(t, numbered(func(c fakeCall) (syscall.Errno, error) {
		if c.method == "Release" {
			return unix.EBADFD, nil
		}
		return 0, nil
	}))
	ctx, _ := fuseCtx()
	if errno := f.Setlk(ctx, 5, &fuse.FileLock{Start: 0, End: 9, Typ: unix.F_RDLCK, Pid: 42}, 0); errno != 0 {
		t.Fatal(errno)
	}
	_ = f.Release(ctx)
	tbl := f.fsys.locks
	tbl.mu.Lock()
	e := tbl.files[f.handle.GetId()]
	var links []uint64
	if r := tbl.records[f.lockID(5)]; r != nil {
		links = r.now().links
	}
	tbl.mu.Unlock()
	if e != nil {
		t.Errorf("the table keeps the handle's entry: %+v", e)
	}
	if slices.Contains(links, f.handle.GetId()) {
		t.Errorf("owner 5's record is still linked to the handle: %v", links)
	}
	if !f.recovering() {
		t.Error("no recovery began")
	}
}

// Open and Create send the share the handle is opened through, the first
// part of its path, and every later call naming the handle sends it too.
func TestOpenAndCreateSendTheShare(t *testing.T) {
	f, s := lockMount(t, func(_ context.Context, c fakeCall) (proto.Message, error) {
		if c.method == "Read" {
			return &guestpb.HomeReadReply{}, nil
		}
		return &guestpb.HomeEntryReply{Attr: &guestpb.HomeAttr{Node: 7, Mode: syscall.S_IFREG | 0o644}}, nil
	})
	ctx, _ := fuseCtx()
	n := f.inode.Operations().(*node)
	opened, _, errno := n.Open(ctx, syscall.O_RDWR)
	if errno != 0 {
		t.Fatal(errno)
	}
	dir := f.inode.Root().GetChild("0").Operations().(*node)
	_, created, _, errno := dir.Create(ctx, "g", syscall.O_RDWR, 0o644, &fuse.EntryOut{})
	if errno != 0 {
		t.Fatal(errno)
	}
	for name, fh := range map[string]*file{"Open": opened.(*file), "Create": created.(*file)} {
		if fh.handle.Share == nil || fh.handle.GetShare() != 0 {
			t.Errorf("%s's handle names share %v, want 0", name, fh.handle.Share)
		}
	}
	if _, errno = opened.(*file).Read(ctx, make([]byte, 1), 0); errno != 0 {
		t.Fatal(errno)
	}
	calls := s.sent()
	if r := calls[len(calls)-1].req.(*guestpb.HomeReadRequest); r.GetHandle().Share == nil {
		t.Errorf("a Read sent %v, want the handle's share", r.GetHandle())
	}
}

// refusingRelease answers every call 0, numbered, but a LockRelease ENOLCK
// with lock_seq 0, as a service with no room to keep it, until release is
// closed; a waiting Lock is held until slice is closed and then answered
// EAGAIN once.
func refusingRelease(release, slice <-chan struct{}) func(context.Context, fakeCall) (proto.Message, error) {
	var mu sync.Mutex
	var seq uint64
	sliced := false
	return func(_ context.Context, c fakeCall) (proto.Message, error) {
		if c.method == "LockRelease" {
			select {
			case <-release:
			default:
				return errnoReply(unix.ENOLCK, 0), nil
			}
		}
		if c.method == "Lock" && c.lock().GetWait() {
			<-slice
			mu.Lock()
			again := !sliced
			sliced = true
			mu.Unlock()
			if again {
				return errnoReply(unix.EAGAIN, 0), nil
			}
		}
		mu.Lock()
		defer mu.Unlock()
		seq++
		return errnoReply(0, seq), nil
	}
}

// lockCallsAfter counts the Lock calls sent after the i-th call.
func lockCallsAfter(s *fakeService, i int) int {
	n := 0
	for _, c := range s.sent()[i+1:] {
		if c.method == "Lock" {
			n++
		}
	}
	return n
}

// A close's LockRelease refused ENOLCK stays pending: the close returns 0,
// the LockRelease is sent again, as a new operation after a pause, through
// the handle linked to the owner's record, until it is answered; meanwhile
// every later lock call of that owner on the file is held in the guest. The
// kernel can give the owner id to another process once the first is gone:
// that one's take and its unlock of the dead owner's range reach the
// service only after the release, so it neither inherits nor ends the dead
// owner's range, and the table believes only what it took.
func TestCloseRefusedENOLCKHoldsTheOwnersLaterCalls(t *testing.T) {
	release := make(chan struct{})
	f, s := lockMount(t, refusingRelease(release, nil))
	ctx, _ := fuseCtx()
	if errno := f.Setlk(ctx, 5, write(0, 9), 0); errno != 0 {
		t.Fatal(errno)
	}
	closed := make(chan syscall.Errno, 1)
	go func() { closed <- flush(f, 5) }()
	if errno := answeredWithin(t, "the close", closed); errno != 0 {
		t.Fatalf("the close = %v, want 0", errno)
	}
	refusedAt := len(s.sent()) - 1
	took, unlocked := make(chan syscall.Errno, 1), make(chan syscall.Errno, 1)
	go func() { took <- f.Setlk(ctx, 5, write(20, 29), 0) }()
	go func() { unlocked <- f.Setlk(ctx, 5, unlock(0, 9), 0) }()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		ops := map[uint64]bool{}
		for _, c := range s.sent()[refusedAt:] {
			if c.method == "LockRelease" {
				ops[c.op] = true
			}
		}
		if len(ops) >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the refused LockRelease was sent as %d operations within 10s, want it sent again", len(ops))
		}
	}
	if n := lockCallsAfter(s, refusedAt); n != 0 {
		t.Fatalf("%d lock calls of the owner were sent while its release was pending, want none", n)
	}
	for _, c := range s.sent()[refusedAt+1:] {
		if want := (&guestpb.HomeLockRequest{Handle: &guestpb.HomeHandle{Id: 1, Node: 7, Share: proto.Uint32(0)}, Owner: 5}); c.method == "LockRelease" && !proto.Equal(c.lock(), want) {
			t.Fatalf("sent LockRelease %v, want %v", c.lock(), want)
		}
	}
	close(release)
	if errno := answeredWithin(t, "the reused owner's take", took); errno != 0 {
		t.Errorf("the reused owner's take = %v, want 0", errno)
	}
	if errno := answeredWithin(t, "the reused owner's unlock", unlocked); errno != 0 {
		t.Errorf("the reused owner's unlock = %v, want 0", errno)
	}
	calls := s.sent()
	answered := slices.IndexFunc(calls, func(c fakeCall) bool { return c.method == "Lock" && c.op > calls[refusedAt].op })
	for _, c := range calls[refusedAt:answered] {
		if c.method != "LockRelease" {
			t.Errorf("sent %s before the release was answered", c.method)
		}
	}
	if r := f.believes(5); !slices.Equal(r, []lockRange{{20, 29, unix.F_WRLCK}}) {
		t.Errorf("the table believes %v for the reused owner, want only the 20-29 it took", r)
	}
}

// Before a close whose LockRelease was refused ENOLCK returns, the owner's
// calls still out on the file end: a waiting slice is answered, and the
// wait's next slice is held until the release is answered.
func TestCloseRefusedENOLCKEndsTheOwnersCallsOut(t *testing.T) {
	release, slice := make(chan struct{}), make(chan struct{})
	f, s := lockMount(t, refusingRelease(release, slice))
	ctx, _ := fuseCtx()
	if errno := f.Setlk(ctx, 5, write(0, 9), 0); errno != 0 {
		t.Fatal(errno)
	}
	waited := make(chan syscall.Errno, 1)
	go func() { waited <- f.Setlkw(ctx, 5, write(20, 29), 0) }()
	untilSent(t, s, 2)
	closed := make(chan syscall.Errno, 1)
	go func() { closed <- flush(f, 5) }()
	untilSent(t, s, 3)
	select {
	case errno := <-closed:
		t.Fatalf("the close = %v while the owner's slice was out, want it to wait", errno)
	case <-time.After(300 * time.Millisecond):
	}
	close(slice)
	if errno := answeredWithin(t, "the close", closed); errno != 0 {
		t.Fatalf("the close = %v, want 0", errno)
	}
	time.Sleep(300 * time.Millisecond)
	if n := lockCallsAfter(s, 1); n != 0 {
		t.Fatalf("the wait sent %d slices after the refused close, want none until the release", n)
	}
	close(release)
	if errno := answeredWithin(t, "the wait", waited); errno != 0 {
		t.Errorf("the wait = %v, want 0", errno)
	}
	if r := f.believes(5); !slices.Equal(r, []lockRange{{20, 29, unix.F_WRLCK}}) {
		t.Errorf("the table believes %v, want only the lock the wait took after the release", r)
	}
}

// A pending release with no linked handle left ends unsent: the last linked
// handle's Release ended the record. Until then the owner's later calls,
// through another handle of the file too, are held; then they go.
func TestPendingReleaseEndsWithItsLastLink(t *testing.T) {
	release := make(chan struct{})
	f, s := lockMount(t, refusingRelease(release, nil))
	ctx, _ := fuseCtx()
	if errno := f.Setlk(ctx, 5, write(0, 9), 0); errno != 0 {
		t.Fatal(errno)
	}
	if errno := flush(f, 5); errno != 0 {
		t.Fatalf("the close = %v, want 0", errno)
	}
	g := &file{handle: &guestpb.HomeHandle{Id: 2, Node: 7, Share: proto.Uint32(0)}, inode: f.inode, fsys: f.fsys}
	if errno := g.opened(ctx); errno != 0 {
		t.Fatal(errno)
	}
	refusedAt := len(s.sent()) - 1
	took := make(chan syscall.Errno, 1)
	go func() { took <- g.Setlk(ctx, 5, write(20, 29), 0) }()
	time.Sleep(300 * time.Millisecond)
	if n := lockCallsAfter(s, refusedAt); n != 0 {
		t.Fatalf("%d lock calls of the owner were sent while its release was pending, want none", n)
	}
	if errno := f.Release(ctx); errno != 0 {
		t.Fatalf("the Release = %v, want 0", errno)
	}
	if errno := answeredWithin(t, "the take", took); errno != 0 {
		t.Errorf("the take after the last link's Release = %v, want 0", errno)
	}
	time.Sleep(3 * busyPause)
	calls := s.sent()
	taken := slices.IndexFunc(calls, func(c fakeCall) bool { return c.method == "Lock" && c.op > calls[refusedAt].op })
	for _, c := range calls[taken:] {
		if c.method == "LockRelease" {
			t.Errorf("a LockRelease was sent after the pending release ended: %v", c.lock())
		}
	}
}

// In the table, a pending release holds its owner's later calls; a
// recovery neither takes its lock again nor fences the file for it, and it
// is still sent after; a resend answered EBADFD, the service not holding
// its handle, stays pending and is sent through the other linked handle; a
// new run, which holds none of the VM's locks, ends it, and the owner's
// calls go.
func TestPendingReleaseAcrossALossAndANewRun(t *testing.T) {
	tab := lockTableFor(t)
	id := lockID{node: 1, owner: 5}
	tab.opened(1, 0, 1)
	tab.opened(2, 0, 1)
	take(tab, id, 1, 1, 0, 9, unix.F_WRLCK)
	take(tab, id, 2, 2, 0, 9, unix.F_WRLCK)
	tab.ownerReleased(testReleasingOwner(tab, id), lockAnswer{run: lockRun, gen: 1, errno: unix.ENOLCK})
	if _, err := tab.begin(noWait(), id, 1); err == nil {
		t.Fatal("a later call of the owner began while its release was pending")
	}
	first, _ := tab.quiet(noWait(), id)
	if again, _ := tab.quiet(noWait(), id); !first || again {
		t.Fatal("quiet did not ask once for the release to be sent again")
	}
	if lost, _ := tab.heard(lockRun, 1, 2); !lost {
		t.Fatal("a lapse began no recovery")
	}
	if fence, retakes := recoverAll(t, tab); len(fence) != 0 || len(retakes) != 0 {
		t.Fatalf("the recovery fences %v and retakes %v for a closed owner, want neither", fence, retakes)
	}
	c, h, err := tab.resending(noWait(), id)
	if c == nil || h != 1 {
		t.Fatalf("resending = %v through %d, %v; want it sent again through handle 1", c, h, err)
	}
	tab.ownerReleased(c, lockAnswer{run: lockRun, gen: 2, errno: unix.EBADFD})
	if _, err = tab.begin(noWait(), id, 1); err == nil {
		t.Fatal("a later call of the owner began after a resend answered EBADFD")
	}
	if c, h, err = tab.resending(noWait(), id); c == nil || h != 2 {
		t.Fatalf("resending after EBADFD = %v through %d, %v; want it sent again through handle 2", c, h, err)
	}
	tab.newRun("run-b")
	unhold(tab)
	if c, _, err = tab.resending(noWait(), id); c != nil || err != nil {
		t.Fatalf("resending after a new run = %v, %v; want nothing pending", c, err)
	}
	if _, err = tab.begin(noWait(), id, 1); err != nil {
		t.Fatalf("a call of the owner after the new run = %v, want it begun", err)
	}
}

// Another close of the owner sends its own LockRelease while the pending
// one is sent again; the first answered ends the pending release, so the
// owner's later calls begin without waiting for the other.
func TestPendingReleaseEndsAtTheFirstAnswer(t *testing.T) {
	tab := lockTableFor(t)
	id := lockID{node: 3, owner: 7}
	tab.opened(1, 0, 3)
	take(tab, id, 1, 1, 0, 9, unix.F_WRLCK)
	tab.ownerReleased(testReleasingOwner(tab, id), lockAnswer{run: lockRun, gen: 1, errno: unix.ENOLCK})
	c, _, err := tab.resending(noWait(), id)
	if c == nil {
		t.Fatalf("resending = %v, want the release sent", err)
	}
	testReleasingOwner(tab, id)
	tab.ownerReleased(c, lockAnswer{run: lockRun, seq: 2, gen: 1})
	if _, err = tab.begin(noWait(), id, 1); err != nil {
		t.Fatalf("a call of the owner after its release was answered, the other close's still out = %v, want it begun", err)
	}
}

// A release sent again that gets no answer ends as any LockRelease without
// one: it is pending no more, and as the service may still hold the write
// lock, the recovery fences the file.
func TestPendingReleaseWithoutAnAnswerFences(t *testing.T) {
	tab := lockTableFor(t)
	id := lockID{node: 2, owner: 6}
	tab.opened(1, 0, 2)
	take(tab, id, 1, 1, 0, 9, unix.F_WRLCK)
	tab.ownerReleased(testReleasingOwner(tab, id), lockAnswer{run: lockRun, gen: 1, errno: unix.ENOLCK})
	c, _, err := tab.resending(noWait(), id)
	if c == nil {
		t.Fatalf("resending = %v, want the release sent", err)
	}
	tab.lostOwnerRelease(c)
	if fence, _ := recoverAll(t, tab); !slices.Equal(fence, []fileKey{{0, 2}}) {
		t.Errorf("the recovery after a release sent again without an answer fences %v, want file 2", fence)
	}
}
