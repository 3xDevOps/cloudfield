package home

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// recoveryService answers as one run of the file service: each lock call
// 0 under its lock_gen, numbered, or what lock answers a Lock; a lock call
// naming a handle in unknown, which the run does not hold, EBADFD until a
// Getattr naming it reopens it, answered getattr.
type recoveryService struct {
	mu      sync.Mutex
	seq     uint64
	gen     uint64
	unknown map[uint64]bool
	getattr syscall.Errno
	lock    func(ctx context.Context, c fakeCall) (syscall.Errno, error)
}

func newRecoveryService() *recoveryService {
	return &recoveryService{gen: 1, unknown: map[uint64]bool{}}
}

func (r *recoveryService) answer(ctx context.Context, c fakeCall) (proto.Message, error) {
	r.mu.Lock()
	lock := r.lock
	switch {
	case c.method == "Getattr":
		defer r.mu.Unlock()
		if r.getattr != 0 {
			return &guestpb.HomeEntryReply{Errno: int32(r.getattr)}, nil
		}
		delete(r.unknown, c.req.(*guestpb.HomeNodeRequest).GetHandle().GetId())
		return &guestpb.HomeEntryReply{Attr: &guestpb.HomeAttr{Node: 7, Mode: syscall.S_IFREG | 0o644}}, nil
	case c.method == "Statfs":
		r.mu.Unlock()
		return &guestpb.HomeStatfsReply{}, nil
	case c.method == "Read":
		r.mu.Unlock()
		return &guestpb.HomeReadReply{}, nil
	case c.lock() != nil && r.unknown[c.lock().GetHandle().GetId()]:
		r.mu.Unlock()
		return &guestpb.HomeErrnoReply{Errno: int32(unix.EBADFD)}, nil
	}
	r.mu.Unlock()
	var errno syscall.Errno
	if c.method == "Lock" && lock != nil {
		var err error
		if errno, err = lock(ctx, c); err != nil {
			return nil, err
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	return &guestpb.HomeErrnoReply{Errno: int32(errno), LockSeq: r.seq, LockGen: r.gen}, nil
}

// lapse makes the lease lapse: answers carry lock_gen 2, and the guest
// hears it, as from a renewal's answer.
func (r *recoveryService) lapse(t *testing.T, f *file) {
	t.Helper()
	r.mu.Lock()
	r.gen = 2
	r.mu.Unlock()
	if lost, _ := f.fsys.locks.heard("run-1", 0, 2); !lost {
		t.Fatal("the lapse began no recovery")
	}
}

// restart makes s a new run holding none of handles, and the guest hears
// it from a Statfs, as a program's statfs(2) makes it.
func (r *recoveryService) restart(t *testing.T, s *fakeService, f *file, handles ...uint64) {
	t.Helper()
	r.mu.Lock()
	r.seq, r.gen = 0, 1
	for _, h := range handles {
		r.unknown[h] = true
	}
	r.mu.Unlock()
	s.restart("run-2")
	ctx, _ := fuseCtx()
	var out fuse.StatfsOut
	if errno := f.inode.Root().Operations().(*node).Statfs(ctx, &out); errno != 0 {
		t.Fatal(errno)
	}
	if !f.recovering() {
		t.Fatal("the new run began no recovery")
	}
}

// otherFile opens 0/<name>, host node host, as handle id of f's mount.
func otherFile(t *testing.T, f *file, name string, host, id uint64) *file {
	t.Helper()
	dir := f.inode.Root().GetChild("0")
	n := &node{fsys: f.fsys, share: 0, opened: version{node: host}}
	dir.AddChild(name, dir.NewPersistentInode(t.Context(), n, fs.StableAttr{Mode: syscall.S_IFREG, Ino: ino(0, host)}), false)
	g := &file{handle: &guestpb.HomeHandle{Id: id, Node: host, Share: proto.Uint32(0)}, inode: n.EmbeddedInode(), fsys: f.fsys}
	if errno := g.opened(t.Context()); errno != 0 {
		t.Fatal(errno)
	}
	return g
}

// logBuffer keeps what slog writes while a test runs.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) lines(match string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for line := range strings.Lines(l.b.String()) {
		if strings.Contains(line, match) {
			out = append(out, strings.TrimSpace(line))
		}
	}
	return out
}

func captureLog(t *testing.T) *logBuffer {
	l := &logBuffer{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(l, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return l
}

// recoverNow runs the driver's rounds until the recovery ended.
func recoverNow(t *testing.T, fsys *filesystem) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !fsys.recoverRound(); {
		if time.Now().After(deadline) {
			t.Fatal("the recovery did not end within 10s")
		}
	}
}

func fenceLines(l *logBuffer) []string { return l.lines("home file fenced") }

// After a lapse, the driver takes the shared lock again through its handle,
// fences the file whose lock was exclusive, with one console line naming
// its path and the cause, and ends the recovery.
func TestRecoveryRetakesSharedAndFencesExclusive(t *testing.T) {
	svc := newRecoveryService()
	f, s := lockMount(t, svc.answer)
	x := otherFile(t, f, "x", 8, 2)
	log := captureLog(t)
	ctx, _ := fuseCtx()
	if errno := f.Setlk(ctx, 5, read(0, 9), 0); errno != 0 {
		t.Fatal(errno)
	}
	if errno := x.Setlk(ctx, 6, write(0, 9), 0); errno != 0 {
		t.Fatal(errno)
	}
	svc.lapse(t, f)
	before := len(s.sent())
	recoverNow(t, f.fsys)
	calls := s.sent()[before:]
	want := &guestpb.HomeLockRequest{Handle: f.handle, Owner: 5, Type: unix.F_RDLCK, Start: 0, End: 9, Pid: 42}
	if len(calls) != 1 || calls[0].method != "Lock" || !proto.Equal(calls[0].lock(), want) {
		t.Fatalf("the recovery sent %v, want one Lock %v", calls, want)
	}
	if !x.fenced() || f.fenced() {
		t.Errorf("fenced: 0/x %v, 0/f %v; want 0/x only", x.fenced(), f.fenced())
	}
	if r := f.believes(5); !slices.Equal(r, []lockRange{{0, 9, unix.F_RDLCK}}) {
		t.Errorf("owner 5 believes %v, want the read lock taken again", r)
	}
	if r := x.believes(6); r != nil {
		t.Errorf("owner 6 believes %v on the fenced file, want nothing", r)
	}
	if lines := fenceLines(log); len(lines) != 1 || !strings.Contains(lines[0], "path=0/x") || !strings.Contains(lines[0], `cause="lease lapse"`) {
		t.Errorf("console lines %q, want one naming 0/x and the lease lapse", lines)
	}
	if f.recovering() {
		t.Error("the recovery did not end")
	}
}

// After a new run of the service, which holds none of the guest's handles,
// a retake answered EBADFD reopens its handle with a Getattr naming its
// path and the handle, and is sent again as a new operation.
func TestRetakeAnsweredEBADFDIsReopenedAndSentAgain(t *testing.T) {
	svc := newRecoveryService()
	f, s := lockMount(t, svc.answer)
	log := captureLog(t)
	ctx, _ := fuseCtx()
	if errno := f.Setlk(ctx, 5, read(0, 9), 0); errno != 0 {
		t.Fatal(errno)
	}
	svc.restart(t, s, f, 1)
	before := len(s.sent())
	recoverNow(t, f.fsys)
	calls := s.sent()[before:]
	if got := methods(calls); !slices.Equal(got, []string{"Lock", "Getattr", "Lock"}) {
		t.Fatalf("the recovery sent %v, want the retake, the Getattr reopen and the retake again", got)
	}
	if want := (&guestpb.HomeNodeRequest{Path: "0/f", Handle: f.handle}); !proto.Equal(calls[1].req, want) {
		t.Errorf("the reopen sent %v, want %v", calls[1].req, want)
	}
	if calls[2].op == calls[0].op {
		t.Errorf("the retake after the reopen is operation %d again, want a new one", calls[2].op)
	}
	if f.fenced() || f.recovering() {
		t.Errorf("fenced %v, recovering %v; want neither", f.fenced(), f.recovering())
	}
	if r := f.believes(5); !slices.Equal(r, []lockRange{{0, 9, unix.F_RDLCK}}) {
		t.Errorf("owner 5 believes %v, want the read lock taken again", r)
	}
	if lines := fenceLines(log); len(lines) != 0 {
		t.Errorf("console lines %q, want none", lines)
	}
}

// A retake whose handle cannot be reopened fences its file (the liaison's
// Q3): ESTALE, the path naming another file now, and ENFILE, EROFS, EACCES
// or EIO alike, each with one console line naming the path and the cause.
func TestRetakeNotReopenedFences(t *testing.T) {
	for _, errno := range []syscall.Errno{unix.ESTALE, unix.ENFILE, unix.EROFS, unix.EACCES, unix.EIO} {
		t.Run(errno.Error(), func(t *testing.T) {
			svc := newRecoveryService()
			svc.getattr = errno
			f, s := lockMount(t, svc.answer)
			log := captureLog(t)
			ctx, _ := fuseCtx()
			if got := f.Setlk(ctx, 5, read(0, 9), 0); got != 0 {
				t.Fatal(got)
			}
			svc.restart(t, s, f, 1)
			before := len(s.sent())
			recoverNow(t, f.fsys)
			if got := methods(s.sent()[before:]); !slices.Equal(got, []string{"Lock", "Getattr"}) {
				t.Fatalf("the recovery sent %v, want the retake and the Getattr reopen", got)
			}
			if !f.fenced() {
				t.Error("the file is not fenced")
			}
			if r := f.believes(5); r != nil {
				t.Errorf("owner 5 believes %v, want nothing", r)
			}
			cause := `cause="handle not reopened"`
			if errno == unix.ESTALE {
				cause = `cause="its path no longer names this file"`
			}
			if lines := fenceLines(log); len(lines) != 1 || !strings.Contains(lines[0], "path=0/f") || !strings.Contains(lines[0], cause) {
				t.Errorf("console lines %q, want one naming 0/f and %s", lines, cause)
			}
		})
	}
}

// A retake the service refuses, another session holding a conflicting
// lock, fences the file.
func TestRetakeRefusedFencesTheFile(t *testing.T) {
	svc := newRecoveryService()
	f, _ := lockMount(t, svc.answer)
	log := captureLog(t)
	ctx, _ := fuseCtx()
	if errno := f.Setlk(ctx, 5, read(0, 9), 0); errno != 0 {
		t.Fatal(errno)
	}
	svc.lock = func(context.Context, fakeCall) (syscall.Errno, error) { return unix.EAGAIN, nil }
	svc.lapse(t, f)
	recoverNow(t, f.fsys)
	if !f.fenced() || f.believes(5) != nil {
		t.Errorf("fenced %v, owner 5 believes %v; want fenced and nothing", f.fenced(), f.believes(5))
	}
	if lines := fenceLines(log); len(lines) != 1 || !strings.Contains(lines[0], `cause="refused retake"`) {
		t.Errorf("console lines %q, want one for the refused retake", lines)
	}
}

// A round whose recover waits longer than its bound for a call out ends
// with the recovery still running and program calls held; the driver calls
// recover again, which decides once the call was answered.
func TestRecoverCalledAgainAfterItsContextEnded(t *testing.T) {
	svc := newRecoveryService()
	f, _ := lockMount(t, svc.answer)
	ctx, _ := fuseCtx()
	if errno := f.Setlk(ctx, 5, read(0, 9), 0); errno != 0 {
		t.Fatal(errno)
	}
	held, answer := make(chan struct{}), make(chan struct{})
	svc.lock = func(_ context.Context, c fakeCall) (syscall.Errno, error) {
		if c.lock().GetOwner() == 6 && c.lock().GetType() != unix.F_UNLCK {
			close(held)
			<-answer
		}
		return 0, nil
	}
	took := make(chan syscall.Errno, 1)
	go func() { took <- f.Setlk(ctx, 6, read(20, 29), 0) }()
	untilClosed(t, "the take", held)
	svc.lapse(t, f)
	start := time.Now()
	if f.fsys.recoverRound() {
		t.Fatal("a round ended the recovery with a call out")
	}
	if took := time.Since(start); took < recoverCut {
		t.Errorf("the round returned after %v, want its bound %v", took, recoverCut)
	}
	if !f.recovering() {
		t.Fatal("the recovery ended with a call out")
	}
	close(answer)
	if errno := answeredWithin(t, "the take", took); errno != 0 {
		t.Fatalf("the take = %v, want 0", errno)
	}
	recoverNow(t, f.fsys)
	if f.recovering() || f.believes(6) == nil {
		t.Errorf("recovering %v, owner 6 believes %v; want the recovery ended and the take kept", f.recovering(), f.believes(6))
	}
}

// A recovery cancels the wait slice out, as an interrupt does: the service
// ends it, its repeat is answered, and the recovery ends in round trips,
// within the round's bound, not after the slice's 10 seconds. The program's
// wait goes on after.
func TestRecoveryCancelsTheWaitSliceOut(t *testing.T) {
	svc := newRecoveryService()
	f, _ := lockMount(t, svc.answer)
	ctx, _ := fuseCtx()
	if errno := f.Setlk(ctx, 5, read(0, 9), 0); errno != 0 {
		t.Fatal(errno)
	}
	waiting := make(chan struct{})
	var once sync.Once
	svc.lock = func(ctx context.Context, c fakeCall) (syscall.Errno, error) {
		switch {
		case !c.lock().GetWait():
			return 0, nil
		case c.attempt == 1 && c.op == 2:
			once.Do(func() { close(waiting) })
			<-ctx.Done()
			return 0, status.FromContextError(ctx.Err()).Err()
		case c.op == 2:
			return unix.EAGAIN, nil
		}
		return 0, nil
	}
	took := make(chan syscall.Errno, 1)
	go func() { took <- f.Setlkw(ctx, 6, write(20, 29), 0) }()
	untilClosed(t, "the wait slice", waiting)
	svc.lapse(t, f)
	start := time.Now()
	recoverNow(t, f.fsys)
	if d := time.Since(start); d >= recoverCut {
		t.Errorf("the recovery took %v, want less than %v", d, recoverCut)
	}
	if errno := answeredWithin(t, "the wait", took); errno != 0 {
		t.Errorf("the wait = %v, want 0", errno)
	}
}

// A fence outside a recovery wakes a lock call held by its owner's pending
// release (#2207): the call returns at once with the fenced error.
func TestFenceOutsideARecoveryWakesAHeldCall(t *testing.T) {
	tab := lockTableFor(t)
	id := lockID{node: 1, owner: 5}
	tab.opened(1, 0, 1)
	take(tab, id, 1, 1, 0, 9, unix.F_WRLCK)
	tab.ownerReleased(testReleasingOwner(tab, id), lockAnswer{run: lockRun, gen: 1, errno: unix.ENOLCK})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := tab.begin(ctx, id, 1)
		done <- err
	}()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		tab.mu.Lock()
		waiting := tab.wake != nil
		tab.mu.Unlock()
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the call did not wait for the pending release")
		}
	}
	tab.fence(fileKey{0, 1})
	select {
	case err := <-done:
		if !errors.Is(err, errFenced) {
			t.Errorf("the held call = %v, want the fenced error", err)
		}
	case <-time.After(time.Second):
		t.Fatal("the held call did not return within 1s of the fence")
	}
}

// A take whose file is fenced while it is answered, outside a recovery,
// answers EIO to the program, and nothing is believed held.
func TestTakeInFlightAtAFenceAnswersEIO(t *testing.T) {
	for _, flock := range []bool{false, true} {
		var f *file
		f, _ = lockMount(t, numbered(func(c fakeCall) (syscall.Errno, error) {
			if c.method == "Lock" {
				f.fsys.locks.fence(fileKey{0, 7})
			}
			return 0, nil
		}))
		ctx, _ := fuseCtx()
		var flags uint32
		if flock {
			flags = fuse.FUSE_LK_FLOCK
		}
		if errno := f.Setlk(ctx, 5, write(0, 9), flags); errno != syscall.EIO {
			t.Errorf("flock %v: the take = %v, want EIO", flock, errno)
		}
		if r, fr := f.believes(5), f.believesFlock(); r != nil || fr != nil {
			t.Errorf("flock %v: the table believes %v and flock %v, want nothing", flock, r, fr)
		}
	}
}

// The answers to a recovery's own retakes carry the lock_gen the recovery
// began under: they are no new loss, so the first round ends it.
func TestOwnRecoveryAnswersAreNoTrigger(t *testing.T) {
	svc := newRecoveryService()
	f, _ := lockMount(t, svc.answer)
	ctx, _ := fuseCtx()
	if errno := f.Setlk(ctx, 5, read(0, 9), 0); errno != 0 {
		t.Fatal(errno)
	}
	svc.lapse(t, f)
	if !f.fsys.recoverRound() {
		t.Fatal("the first round did not end the recovery")
	}
	if why := f.fsys.locks.cause(); why != "" {
		t.Errorf("a loss %q was reported during the recovery", why)
	}
}

// While a recovery is held open, 100 closes of handles that never locked
// all finish, and a read is answered meanwhile; the close of a handle that
// holds a lock waits for the recovery.
func TestReleaseOfAnUnlockedHandleSkipsTheRecovery(t *testing.T) {
	svc := newRecoveryService()
	f, _ := lockMount(t, svc.answer)
	ctx, _ := fuseCtx()
	if errno := f.Setlk(ctx, 5, read(0, 9), 0); errno != 0 {
		t.Fatal(errno)
	}
	var unlocked []*file
	for i := range uint64(100) {
		g := &file{handle: &guestpb.HomeHandle{Id: 100 + i, Node: 7, Share: proto.Uint32(0)}, inode: f.inode, fsys: f.fsys}
		if errno := g.opened(t.Context()); errno != 0 {
			t.Fatal(errno)
		}
		unlocked = append(unlocked, g)
	}
	svc.lapse(t, f)
	locked := make(chan syscall.Errno, 1)
	go func() { locked <- f.Release(ctx) }()
	closed := make(chan syscall.Errno, len(unlocked))
	start := time.Now()
	for _, g := range unlocked {
		go func() { closed <- g.Release(ctx) }()
	}
	if _, errno := f.Read(ctx, make([]byte, 1), 0); errno != 0 {
		t.Errorf("a read during the closes = %v, want it answered", errno)
	}
	for range unlocked {
		select {
		case errno := <-closed:
			if errno != 0 {
				t.Errorf("a close = %v, want 0", errno)
			}
		case <-time.After(5*time.Second - time.Since(start)):
			t.Fatal("the closes did not all finish within 5s")
		}
	}
	select {
	case errno := <-locked:
		t.Fatalf("the close of the locked handle = %v during the recovery, want it to wait", errno)
	default:
	}
	recoverNow(t, f.fsys)
	if errno := answeredWithin(t, "the locked handle's close", locked); errno != 0 {
		t.Errorf("the locked handle's close = %v, want 0", errno)
	}
}

// Closes of handles that never locked, one always out and the next begun
// before the last is answered, as a parallel build's, do not hold a
// recovery open: recover decides with them out.
func TestUnlockedReleasesDoNotHoldARecoveryOpen(t *testing.T) {
	tab := lockTableFor(t)
	tab.opened(1, 0, 7)
	take(tab, lockID{node: 7, owner: 5}, 1, 1, 0, 9, unix.F_RDLCK)
	if lost, _ := tab.heard(lockRun, 1, 2); !lost {
		t.Fatal("the lapse began no recovery")
	}
	stop, stopped := make(chan struct{}), make(chan struct{})
	var seq atomic.Uint64
	seq.Store(1)
	tab.opened(100, 0, 100)
	prev := testReleasing(tab, 100)
	go func() {
		defer close(stopped)
		for h := uint64(101); ; h++ {
			tab.opened(h, 0, h)
			c, err := tab.releasing(context.Background(), h)
			if err != nil {
				t.Error(err)
				return
			}
			time.Sleep(time.Millisecond)
			tab.released(prev, answer(seq.Add(1), 2))
			prev = c
			select {
			case <-stop:
				tab.released(prev, answer(seq.Add(1), 2))
				return
			default:
			}
		}
	}()
	defer func() {
		close(stop)
		<-stopped
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, retakes, err := tab.recover(ctx)
	if err != nil {
		t.Fatalf("recover with only Releases of unlocked handles out = %v, want it to decide", err)
	}
	if len(retakes) != 1 {
		t.Fatalf("retakes %+v, want the read", retakes)
	}
	rt := retakes[0]
	tab.ranged(rt.c, answer(seq.Add(1), 2), rt.h, rt.start, rt.end, unix.F_RDLCK, rt.pid)
	if !tab.recovered() {
		t.Error("the recovery did not end with only Releases of unlocked handles out")
	}
}

// One resender sends a pending release: one asleep while its release was
// answered and the owner's next close was refused too goes on, and no
// second one starts.
func TestOneResenderPerRecord(t *testing.T) {
	tab := lockTableFor(t)
	id := lockID{node: 1, owner: 5}
	tab.opened(1, 0, 1)
	take(tab, id, 1, 1, 0, 9, unix.F_WRLCK)
	tab.ownerReleased(testReleasingOwner(tab, id), lockAnswer{run: lockRun, gen: 1, errno: unix.ENOLCK})
	if resend, _ := tab.quiet(noWait(), id); !resend {
		t.Fatal("no resender started")
	}
	c, _, _ := tab.resending(noWait(), id)
	tab.ownerReleased(c, answer(2, 1))
	take(tab, id, 1, 3, 0, 9, unix.F_WRLCK)
	tab.ownerReleased(testReleasingOwner(tab, id), lockAnswer{run: lockRun, gen: 1, errno: unix.ENOLCK})
	if resend, _ := tab.quiet(noWait(), id); resend {
		t.Error("a second resender started for the owner's next pending release")
	}
	if c, _, err := tab.resending(noWait(), id); c == nil {
		t.Errorf("the first resender = %v, %v; want it to send the next pending release", c, err)
	}
}

// A retake whose handle was reopened is sent again only for a lock still
// believed held: a close whose LockRelease ended without an answer while
// the reopen was out gave the lock up.
func TestRetakeAfterAReopenOnlyForALockStillHeld(t *testing.T) {
	tab := lockTableFor(t)
	id := lockID{node: 1, owner: 5}
	tab.opened(1, 0, 1)
	take(tab, id, 1, 1, 0, 9, unix.F_RDLCK)
	closing := testReleasingOwner(tab, id)
	tab.newRun("run-b")
	_, retakes, err := tab.recover(noWait())
	if err != nil || len(retakes) != 1 {
		t.Fatalf("recover = retakes %+v, %v; want one", retakes, err)
	}
	again, why := tab.retook(&retakes[0], lockAnswer{run: "run-b", errno: unix.EBADFD}, false, func() syscall.Errno {
		tab.lostOwnerRelease(closing)
		return 0
	})
	if again || why != "" {
		t.Errorf("retook = again %v, fence %q; want neither for a lock given up", again, why)
	}
}

// A retake whose lock was lost again while its handle was reopened is not
// sent again at once: the next round takes it again.
func TestRetakeAfterAReopenNotForALockLostAgain(t *testing.T) {
	tab := lockTableFor(t)
	tab.opened(1, 0, 1)
	take(tab, lockID{node: 1, owner: 5}, 1, 1, 0, 9, unix.F_RDLCK)
	tab.newRun("run-b")
	_, retakes, err := tab.recover(noWait())
	if err != nil || len(retakes) != 1 {
		t.Fatalf("recover = retakes %+v, %v; want one", retakes, err)
	}
	again, why := tab.retook(&retakes[0], lockAnswer{run: "run-b", errno: unix.EBADFD}, false, func() syscall.Errno {
		if lost, _ := tab.heard("run-b", 1, 2); !lost {
			t.Error("the lapse during the reopen was not a loss")
		}
		return 0
	})
	if again || why != "" {
		t.Errorf("retook = again %v, fence %q; want neither for a lock lost again", again, why)
	}
	if _, retakes, err := tab.recover(noWait()); err != nil || len(retakes) != 1 {
		t.Errorf("the next round = retakes %+v, %v; want the lock taken again", retakes, err)
	}
}

// When a refused retake fences its file, the round sends no later retake
// of that file: it would take nothing the table holds.
func TestRetakesOfAFileFencedInTheRoundAreNotSent(t *testing.T) {
	svc := newRecoveryService()
	f, s := lockMount(t, svc.answer)
	log := captureLog(t)
	ctx, _ := fuseCtx()
	for _, owner := range []uint64{5, 6} {
		if errno := f.Setlk(ctx, owner, read(0, 9), 0); errno != 0 {
			t.Fatal(errno)
		}
	}
	svc.lock = func(context.Context, fakeCall) (syscall.Errno, error) { return unix.EAGAIN, nil }
	svc.lapse(t, f)
	before := len(s.sent())
	recoverNow(t, f.fsys)
	if got := methods(s.sent()[before:]); !slices.Equal(got, []string{"Lock"}) {
		t.Errorf("the recovery sent %v, want the first retake only", got)
	}
	if lines := fenceLines(log); !f.fenced() || len(lines) != 1 {
		t.Errorf("fenced %v, console lines %q; want fenced with one line", f.fenced(), lines)
	}
}

// A Release answered ESTALE or EBADFD loses what was held through its
// handle; the fence that follows names that cause.
func TestReleaseWithoutItsHandleNamesTheCause(t *testing.T) {
	for errno, want := range map[unix.Errno]string{unix.ESTALE: causeRebound, unix.EBADFD: causeUnbound} {
		tab := lockTableFor(t)
		tab.opened(1, 0, 7)
		take(tab, lockID{node: 7, owner: 5}, 1, 1, 0, 9, unix.F_WRLCK)
		a := answer(2, 1)
		a.errno = errno
		if lost, _ := tab.released(testReleasing(tab, 1), a); !lost {
			t.Fatalf("%v: the Release reported no loss", errno)
		}
		if fence, _ := recoverAll(t, tab); !slices.Equal(fence, []fileKey{{0, 7}}) {
			t.Errorf("%v: fenced %v, want file 7", errno, fence)
		}
		if why := tab.cause(); why != want {
			t.Errorf("%v: cause %q, want %q", errno, why, want)
		}
	}
}

// A new run forgets the Release out of a handle, which may still run: the
// recovery takes nothing again through that handle.
func TestRecoveryTakesNothingThroughAClosingHandle(t *testing.T) {
	tab := lockTableFor(t)
	tab.opened(1, 0, 1)
	take(tab, lockID{node: 1, owner: 5}, 1, 1, 0, 9, unix.F_RDLCK)
	testReleasing(tab, 1)
	tab.newRun("run-b")
	_, retakes, err := tab.recover(noWait())
	if err != nil || len(retakes) != 0 {
		t.Errorf("recover = retakes %+v, %v; want none through the closing handle", retakes, err)
	}
}
