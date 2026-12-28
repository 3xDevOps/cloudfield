package home

import (
	"context"
	"errors"
	"math/rand/v2"
	"net"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

func waiting(r *guestpb.HomeLockRequest) *guestpb.HomeLockRequest {
	r.Wait = true
	return r
}

// served answers s through the service's interceptor on a socket, with a
// client whose calls carry the lock boot's operation ids in order.
func served(t *testing.T, s *server) guestpb.HomeClient {
	t.Helper()
	l, err := net.Listen("unix", filepath.Join(t.TempDir(), "home.sock"))
	if err != nil {
		t.Fatal(err)
	}
	k := newKept()
	g := newGRPC(s, k, s.gate(k.service), k.intercept)
	go func() { _ = g.Serve(l) }()
	t.Cleanup(g.Stop)
	var n atomic.Uint64
	stamp := func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		ctx = metadata.AppendToOutgoingContext(ctx, OpIDKey, lockBoot+"-"+strconv.FormatUint(n.Add(1), 10), AttemptKey, "1", DoneBelowKey, "0")
		return invoker(ctx, method, req, reply, cc, opts...)
	}
	conn, err := grpc.NewClient("unix://"+l.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithUnaryInterceptor(stamp))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return guestpb.NewHomeClient(conn)
}

func lockBy(ctx context.Context, api guestpb.HomeClient, req *guestpb.HomeLockRequest) (syscall.Errno, error) {
	r, err := api.Lock(ctx, req)
	return syscall.Errno(r.GetErrno()), err
}

// untilWaiting returns once n calls of s wait, each past a first try that
// found the lock held; a call that returns before is a failure.
func untilWaiting(t *testing.T, s *server, n int32, done <-chan syscall.Errno) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); s.waiting.Load() < n; {
		if time.Now().After(deadline) {
			t.Fatalf("%d calls wait after 30s, want %d", s.waiting.Load(), n)
		}
		select {
		case errno := <-done:
			t.Fatalf("the waiter returned %v before it waited", errno)
		case <-time.After(time.Millisecond):
		}
	}
}

func lockAsync(t *testing.T, s *server, req *guestpb.HomeLockRequest) <-chan syscall.Errno {
	done := make(chan syscall.Errno, 1)
	go func() { done <- lock(t, s, req) }()
	return done
}

// A waiting Lock takes the lock once its holder lets go: another VM, a host
// process with a classic fcntl lock or a flock, or, on a read-only share,
// another open file of the same VM.
func TestWaitTakesTheLockWhenTheHolderLetsGo(t *testing.T) {
	for _, tc := range []struct {
		name string
		hold func(t *testing.T, s, vm2 *server, p string) func()
		want *guestpb.HomeLockRequest
	}{
		{"another VM's range", func(t *testing.T, _, vm2 *server, _ string) func() {
			f := openToLock(t, vm2, 1, "0/a.txt", unix.O_RDWR)
			if errno := lock(t, vm2, f.whole(9, unix.F_WRLCK)); errno != 0 {
				t.Fatal(errno)
			}
			return func() { _ = lock(t, vm2, f.whole(9, unix.F_UNLCK)) }
		}, lockFile{handle(1, unix.O_RDWR)}.span(1, unix.F_WRLCK, 0, 0)},
		{"another VM's flock", func(t *testing.T, _, vm2 *server, _ string) func() {
			f := openToLock(t, vm2, 1, "0/a.txt", unix.O_RDWR)
			if errno := lock(t, vm2, f.flock(unix.F_WRLCK)); errno != 0 {
				t.Fatal(errno)
			}
			return func() { _ = lock(t, vm2, f.flock(unix.F_UNLCK)) }
		}, lockFile{handle(1, unix.O_RDWR)}.flock(unix.F_RDLCK)},
		{"a host process's fcntl lock", func(t *testing.T, _, _ *server, p string) func() {
			ok, release := hostLock(t, "fcntl", p)
			if !ok {
				t.Fatal("the host process did not lock")
			}
			return release
		}, lockFile{handle(1, unix.O_RDWR)}.span(1, unix.F_RDLCK, 3, 9)},
		{"a host process's flock", func(t *testing.T, _, _ *server, p string) func() {
			ok, release := hostLock(t, "flock", p)
			if !ok {
				t.Fatal("the host process did not lock")
			}
			return release
		}, lockFile{handle(1, unix.O_RDWR)}.flock(unix.F_WRLCK)},
		{"this VM's other open file on a read-only share", func(t *testing.T, s, _ *server, _ string) func() {
			f := openToLock(t, s, 2, "1/a.txt", unix.O_RDONLY)
			if errno := lock(t, s, f.flock(unix.F_WRLCK)); errno != 0 {
				t.Fatal(errno)
			}
			return func() { _ = lock(t, s, f.flock(unix.F_UNLCK)) }
		}, lockFile{handle(1, unix.O_RDONLY)}.flock(unix.F_WRLCK)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, p := lockDir(t)
			s, vm2 := lockVM(t, dir), lockVM(t, dir)
			s.waitSlice = time.Minute
			path := "0/a.txt"
			if tc.want.GetHandle().GetFlags() == unix.O_RDONLY {
				path = "1/a.txt"
			}
			openToLock(t, s, 1, path, int(tc.want.GetHandle().GetFlags()))
			release := tc.hold(t, s, vm2, p)
			done := lockAsync(t, s, waiting(tc.want))
			untilWaiting(t, s, 1, done)
			release()
			if errno := <-done; errno != 0 || len(s.locks.records)+len(s.locks.flocks) == 0 {
				t.Errorf("the waiter = %v with %d records and %d flocks, want the lock", errno, len(s.locks.records), len(s.locks.flocks))
			}
		})
	}
}

// A slice that ends without the lock answers EAGAIN, not before the slice
// is over, and leaves no descriptor, range or link of the waiter, so the
// next locker gets the lock as soon as the holder lets go.
func TestWaitSliceEndsWithNothingTaken(t *testing.T) {
	for _, flock := range []bool{false, true} {
		t.Run("flock "+strconv.FormatBool(flock), func(t *testing.T) {
			dir, p := lockDir(t)
			s := lockVM(t, dir)
			s.waitSlice = 300 * time.Millisecond
			f := openToLock(t, s, 1, "0/a.txt", unix.O_RDWR)
			kind, req := "fcntl", f.whole(1, unix.F_WRLCK)
			if flock {
				kind, req = "flock", f.flock(unix.F_WRLCK)
			}
			ok, release := hostLock(t, kind, p)
			if !ok {
				t.Fatal("the host process did not lock")
			}
			closes := watchCloseWrite(t, p)
			// The bound stands for "the slice ends", far past any runner's delay.
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			start := time.Now()
			errno := lockIn(ctx, t, s, waiting(req))
			took := time.Since(start)
			cancel()
			if n := closes(); n != 0 {
				t.Errorf("the waiter's tries raised IN_CLOSE_WRITE on the file (%d events after merging), want none", n)
			}
			release()
			if l := &s.locks; errno != unix.EAGAIN || took < s.waitSlice || took > 15*time.Second || l.fds+l.ranges+l.links != 0 {
				t.Errorf("the slice = %v after %v, %d descriptors, %d ranges, %d links; want EAGAIN after 300ms and well before 30s, nothing held", errno, took, l.fds, l.ranges, l.links)
			}
			if ok, _ := hostLock(t, kind, p); !ok {
				t.Error("after the slice, a host process could not take the lock")
			}
		})
	}
}

// watchCloseWrite counts the IN_CLOSE_WRITE events of p, which a watcher
// of the host file would see, until the returned function is called.
func watchCloseWrite(t *testing.T, p string) func() int {
	t.Helper()
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(fd) })
	if _, err := unix.InotifyAddWatch(fd, p, unix.IN_CLOSE_WRITE); err != nil {
		t.Fatal(err)
	}
	return func() int {
		buf := make([]byte, 64<<10)
		n, err := unix.Read(fd, buf)
		if errors.Is(err, unix.EAGAIN) {
			return 0
		}
		if err != nil {
			t.Fatal(err)
		}
		return n / unix.SizeofInotifyEvent
	}
}

// A wait stays with the open file it started on: once its handle id is
// released, or names another file or a directory, the wait ends with
// EBADFD and nothing taken, though that other file is free.
func TestWaitEndsWhenItsHandleNoLongerNamesItsFile(t *testing.T) {
	for _, state := range []string{"released", "given another file", "given a directory"} {
		t.Run(state, func(t *testing.T) {
			dir, p := lockDir(t)
			s := lockVM(t, dir)
			s.waitSlice = time.Minute
			f := openToLock(t, s, 1, "0/a.txt", unix.O_RDWR)
			ok, letGo := hostLock(t, "fcntl", p)
			if !ok {
				t.Fatal("the host process did not lock")
			}
			done := lockAsync(t, s, waiting(f.whole(1, unix.F_WRLCK)))
			untilWaiting(t, s, 1, done)
			switch state {
			case "released":
				release(t, s, f)
			case "given another file":
				openToLock(t, s, 1, "0/dir/login.json", unix.O_RDWR)
			default:
				openToLock(t, s, 1, "0/dir", unix.O_RDONLY)
			}
			if errno := <-done; errno != unix.EBADFD {
				t.Errorf("the waiter = %v, want EBADFD", errno)
			}
			letGo()
			if l := &s.locks; l.fds+l.ranges+l.links != 0 {
				t.Errorf("%d descriptors, %d ranges, %d links held, want none", l.fds, l.ranges, l.links)
			}
		})
	}
}

// At most maxWaiters calls of a VM wait; the next is answered EBUSY at once
// while a call whose lock is free still takes it. The waiters hold no lock
// resource, and the VM's ordinary calls are answered meanwhile.
func TestWaitersAreBoundedAndBlockNothing(t *testing.T) {
	dir, _ := lockDir(t)
	s, vm2 := lockVM(t, dir), lockVM(t, dir)
	s.waitSlice = time.Minute
	api := served(t, s)
	held := openToLock(t, vm2, 1, "0/a.txt", unix.O_RDWR)
	if errno := lock(t, vm2, held.span(9, unix.F_WRLCK, 0, 0)); errno != 0 {
		t.Fatal(errno)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f := lockFile{handle(1, unix.O_RDWR)}
	if r, err := api.Open(ctx, &guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: f.h}); err != nil || r.GetErrno() != 0 {
		t.Fatalf("open = %v, %v", r, err)
	}
	var wg sync.WaitGroup
	for owner := range uint64(maxWaiters) {
		wg.Go(func() { _, _ = lockBy(ctx, api, waiting(f.span(owner+1, unix.F_WRLCK, 0, 0))) })
	}
	untilWaiting(t, s, maxWaiters, nil)
	s.mu.Lock()
	fds, ranges, links := s.locks.fds, s.locks.ranges, s.locks.links
	s.mu.Unlock()
	if fds+ranges+links != 0 {
		t.Errorf("with %d waiters: %d descriptors, %d ranges, %d links held, want none", maxWaiters, fds, ranges, links)
	}
	start := time.Now()
	if errno, err := lockBy(ctx, api, waiting(f.span(40, unix.F_WRLCK, 0, 0))); errno != unix.EBUSY || err != nil || time.Since(start) > s.waitSlice/2 {
		t.Errorf("waiter %d = %v, %v after %v, want EBUSY without waiting", maxWaiters+1, errno, err, time.Since(start))
	}
	if n := s.waiting.Load(); n != maxWaiters {
		t.Errorf("%d waiters counted after a refusal, want %d", n, maxWaiters)
	}
	ended, end := context.WithCancel(t.Context())
	end()
	if errno := lockIn(ended, t, s, waiting(f.span(43, unix.F_WRLCK, 0, 0))); errno != unix.EAGAIN {
		t.Errorf("a waiting call whose context had ended, with every place taken = %v, want EAGAIN", errno)
	}
	if errno, err := lockBy(ctx, api, waiting(f.span(41, unix.F_WRLCK, 5, 5))); errno != 0 || err != nil {
		t.Errorf("a waiting call on a free range = %v, %v, want the lock", errno, err)
	}
	var slowest time.Duration
	for i := range 100 {
		start := time.Now()
		var errno syscall.Errno
		var err error
		switch i % 3 {
		case 0:
			var r *guestpb.HomeEntryReply
			r, err = api.Getattr(ctx, &guestpb.HomeNodeRequest{Path: "0/a.txt", Handle: f.h})
			errno = syscall.Errno(r.GetErrno())
		case 1:
			errno, err = lockBy(ctx, api, f.span(42, unix.F_WRLCK, 6, 6))
		default:
			errno, err = lockBy(ctx, api, f.span(42, unix.F_UNLCK, 6, 6))
		}
		if err != nil || errno != 0 {
			t.Fatalf("ordinary call %d = %v, %v", i, errno, err)
		}
		slowest = max(slowest, time.Since(start))
	}
	t.Logf("slowest of 100 ordinary calls with %d waiters: %v", maxWaiters, slowest)
	// A wait that held a mutex ordinary calls need would hold it for its
	// slice, a minute here.
	if slowest > 5*time.Second {
		t.Errorf("an ordinary call took %v while %d calls waited", slowest, maxWaiters)
	}
	cancel()
	wg.Wait()
}

// The guest learns how an interrupted wait ended by repeating its
// operation: the first attempt ends with its cancelled call, and the
// repeat answers 0 exactly when the lock is held and EAGAIN otherwise,
// whatever the order of the cancel and the holder's release. A repeat sent
// while the first attempt still runs is told so at once, without waiting.
func TestInterruptedWaitIsLearnedFromItsRepeat(t *testing.T) {
	c := newBootCase(t)
	c.s.waitSlice = time.Minute
	c.heard = c.k.service
	c.open(lockBoot, 1)
	ended, end := context.WithCancel(t.Context())
	end()
	if r, err := c.doIn(ended, 0, lockBoot, 2, 1, 1, waiting(c.f.span(1, unix.F_WRLCK, 0, 0))); errnoOfReply(t, r, err) != unix.EAGAIN || c.held() || c.s.waiting.Load() != 0 {
		t.Fatalf("a waiting call whose context had ended = %v, byte 0 held %v; want EAGAIN, nothing taken, not counted", r, c.held())
	}
	want := waiting(c.f.span(1, unix.F_WRLCK, 0, 0))
	// The holder keeps the lock until the cancelled waiter has answered.
	if errno := lock(t, c.other, c.peer.span(9, unix.F_WRLCK, 0, 0)); errno != 0 {
		t.Fatal(errno)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan syscall.Errno, 1)
	go func() { r, err := c.doIn(ctx, 0, lockBoot, 3, 1, 1, want); done <- errnoOfReply(t, r, err) }()
	untilWaiting(t, c.s, 1, done)
	cancel()
	select {
	case errno := <-done:
		if errno != unix.EAGAIN || c.s.waiting.Load() != 0 {
			t.Fatalf("the cancelled waiter = %v with %d waiting, want EAGAIN and its place free", errno, c.s.waiting.Load())
		}
	case <-time.After(c.s.waitSlice / 4):
		t.Fatalf("the cancelled waiter had not answered %v after its cancel, a quarter of its slice", c.s.waitSlice/4)
	}
	c.want(lockBoot, 3, 2, want, unix.EAGAIN)
	_ = lock(t, c.other, c.peer.span(9, unix.F_UNLCK, 0, 0))
	if c.held() {
		t.Fatal("the cancelled waiter took the lock after its holder let go")
	}
	var slowest time.Duration
	for i := range 40 {
		n := uint64(10 + 2*i)
		if errno := lock(t, c.other, c.peer.span(9, unix.F_WRLCK, 0, 0)); errno != 0 {
			t.Fatal(errno)
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan syscall.Errno, 1)
		go func() { r, err := c.doIn(ctx, 0, lockBoot, n, 1, 1, want); done <- errnoOfReply(t, r, err) }()
		untilWaiting(t, c.s, 1, done)
		letGo := make(chan struct{})
		go func() {
			time.Sleep(time.Duration(rand.IntN(10)) * time.Millisecond)
			_ = lock(t, c.other, c.peer.span(9, unix.F_UNLCK, 0, 0))
			close(letGo)
		}()
		time.Sleep(time.Duration(rand.IntN(10)) * time.Millisecond)
		cancel()
		start := time.Now()
		answer := unix.EINPROGRESS
		for attempt := 2; answer == unix.EINPROGRESS; attempt++ {
			if attempt > 2 {
				time.Sleep(time.Millisecond)
			}
			answer = c.errno(lockBoot, n, 1, attempt, want)
		}
		slowest = max(slowest, time.Since(start))
		<-done
		<-letGo
		if taken := c.held(); taken && answer != 0 || !taken && answer != unix.EAGAIN {
			t.Fatalf("round %d: the repeat answered %v while byte 0 held %v; want 0 if held, else EAGAIN", i, answer, taken)
		}
		// The program got the lock and, later, lets it go.
		c.want(lockBoot, n+1, 1, c.f.span(1, unix.F_UNLCK, 0, 0), 0)
	}
	t.Logf("slowest answer to a repeat after the cancel: %v", slowest)
	if slowest > c.s.waitSlice/2 {
		t.Errorf("a repeat took %v to answer: the first attempt outlived its cancel", slowest)
	}
}

// A wait whose guest has since called on a newer connection, as after the
// guest found the old one dead before the service did, takes nothing after
// an unlock of its owner admitted on that connection: s.mu orders a try
// already running before the unlock, and every later try sees the newer
// connection and ends.
func TestWaitTakesNothingAfterAnUnlockOnANewerConnection(t *testing.T) {
	c := newBootCase(t)
	c.s.waitSlice = time.Minute
	c.heard = c.k.service
	c.conn = 1
	c.open(lockBoot, 1)
	if errno := lock(t, c.other, c.peer.span(9, unix.F_WRLCK, 0, 0)); errno != 0 {
		t.Fatal(errno)
	}
	want := waiting(c.f.span(1, unix.F_WRLCK, 0, 0))
	done := make(chan syscall.Errno, 1)
	go func() { r, err := c.doIn(t.Context(), 1, lockBoot, 2, 1, 1, want); done <- errnoOfReply(t, r, err) }()
	untilWaiting(t, c.s, 1, done)
	c.conn = 2
	c.want(lockBoot, 3, 1, c.f.span(1, unix.F_UNLCK, 0, 0), 0)
	_ = lock(t, c.other, c.peer.span(9, unix.F_UNLCK, 0, 0))
	if errno := <-done; errno != unix.EAGAIN || c.held() {
		t.Errorf("the wait from the older connection = %v, byte 0 held %v; want EAGAIN and nothing taken", errno, c.held())
	}
	c.want(lockBoot, 2, 2, want, unix.EAGAIN)
}

// A repeat of a waiting call whose answer was lost is answered from its
// first run, through the service's interceptor: "still waiting" stays
// that, though the lock is free now, and "taken" does not take the lock
// again after the owner's later unlock.
func TestRepeatsOfLostWaitAnswers(t *testing.T) {
	c := newBootCase(t)
	c.s.waitSlice = 200 * time.Millisecond
	c.heard = c.k.service
	c.open(lockBoot, 1)
	hold := func() {
		if errno := lock(t, c.other, c.peer.span(9, unix.F_WRLCK, 0, 0)); errno != 0 {
			t.Fatal(errno)
		}
	}
	letGo := func() { _ = lock(t, c.other, c.peer.span(9, unix.F_UNLCK, 0, 0)) }
	want := waiting(c.f.span(1, unix.F_WRLCK, 0, 0))

	hold()
	c.want(lockBoot, 2, 1, want, unix.EAGAIN)
	letGo()
	runs := c.runs
	c.want(lockBoot, 2, 2, want, unix.EAGAIN)
	if c.runs != runs || c.held() {
		t.Errorf("a lost \"still waiting\": the repeat ran again %v, byte 0 held %v; want neither", c.runs != runs, c.held())
	}

	c.s.waitSlice = time.Minute
	hold()
	done := make(chan syscall.Errno, 1)
	go func() { done <- c.errno(lockBoot, 3, 1, 1, want) }()
	untilWaiting(t, c.s, 1, done)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	r, err := c.doIn(ctx, 0, lockBoot, 3, 1, 2, want)
	cancel()
	if errno := errnoOfReply(t, r, err); errno != unix.EINPROGRESS || c.s.waiting.Load() != 1 {
		t.Errorf("a repeat while the first attempt waits = %v with %d waiting, want EINPROGRESS at once and one waiter", errno, c.s.waiting.Load())
	}
	letGo()
	if errno := <-done; errno != 0 {
		t.Fatalf("the wait = %v, want the lock", errno)
	}
	c.want(lockBoot, 4, 1, c.f.span(1, unix.F_UNLCK, 0, 0), 0)
	runs = c.runs
	c.want(lockBoot, 3, 2, want, 0)
	if c.runs != runs || c.held() {
		t.Errorf("a lost \"taken\" after the owner's unlock: the repeat ran again %v, byte 0 held %v; want neither", c.runs != runs, c.held())
	}
}

// A waiting flock never converts: on an open file that holds a flock of
// the other type it answers EEXIST at once and changes nothing, on a
// writable share and on a read-only one, whose flocks are on the VM's
// in-memory stand-in. One of the same type answers 0.
func TestWaitingFlockOfAnotherTypeEndsAtOnce(t *testing.T) {
	for _, tc := range []struct {
		name       string
		path       string
		flags      int
		held, want int16
	}{
		{"shared to exclusive", "0/a.txt", unix.O_RDWR, unix.F_RDLCK, unix.F_WRLCK},
		{"exclusive to shared", "0/a.txt", unix.O_RDWR, unix.F_WRLCK, unix.F_RDLCK},
		{"shared to exclusive on a read-only share", "1/a.txt", unix.O_RDONLY, unix.F_RDLCK, unix.F_WRLCK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, _ := lockDir(t)
			s, vm2 := lockVM(t, dir), lockVM(t, dir)
			s.waitSlice = time.Minute
			f := openToLock(t, s, 1, tc.path, tc.flags)
			if errno := lock(t, s, f.flock(tc.held)); errno != 0 {
				t.Fatal(errno)
			}
			// Another holder of a shared flock refuses an exclusive one.
			blocker := func() (*server, lockFile) {
				if tc.path == "1/a.txt" {
					return s, openToLock(t, s, 2, tc.path, tc.flags)
				}
				return vm2, openToLock(t, vm2, 1, tc.path, tc.flags)
			}
			bs, b := blocker()
			if tc.held == unix.F_RDLCK {
				if errno := lock(t, bs, b.flock(unix.F_RDLCK)); errno != 0 {
					t.Fatal(errno)
				}
			}
			start := time.Now()
			if errno := lock(t, s, waiting(f.flock(tc.want))); errno != unix.EEXIST || time.Since(start) > s.waitSlice/4 {
				t.Fatalf("the waiting flock = %v after %v, want EEXIST at once", errno, time.Since(start))
			}
			if h := s.locks.flocks[s.handles[1]]; h == nil || h.typ != tc.held || s.waiting.Load() != 0 {
				t.Errorf("after EEXIST the open file holds %v with %d waiting, want its flock of type %d kept", h, s.waiting.Load(), tc.held)
			}
			if errno := lock(t, s, waiting(f.flock(tc.held))); errno != 0 {
				t.Errorf("a waiting flock of the type held = %v, want 0", errno)
			}
		})
	}
}

// A waiting flock whose open file takes a flock meanwhile, as a second
// thread or a child sharing the descriptor does, ends with EEXIST and
// leaves that flock as it is, whether or not a try ran between; an unlock
// meanwhile leaves the wait to take the lock once it is free.
func TestWaitingFlockEndsWhenItsOpenFileTakesOne(t *testing.T) {
	for i := range 20 {
		settle := time.Duration(i%2) * 60 * time.Millisecond
		dir, _ := lockDir(t)
		s, vm2 := lockVM(t, dir), lockVM(t, dir)
		s.waitSlice = time.Minute
		f := openToLock(t, s, 1, "0/a.txt", unix.O_RDWR)
		peer := openToLock(t, vm2, 1, "0/a.txt", unix.O_RDWR)
		if errno := lock(t, vm2, peer.flock(unix.F_RDLCK)); errno != 0 {
			t.Fatal(errno)
		}
		done := lockAsync(t, s, waiting(f.flock(unix.F_WRLCK)))
		untilWaiting(t, s, 1, done)
		if i%4 >= 2 {
			if errno := lock(t, s, f.flock(unix.F_UNLCK)); errno != 0 {
				t.Fatal(errno)
			}
			time.Sleep(settle)
			_ = lock(t, vm2, peer.flock(unix.F_UNLCK))
			if errno := <-done; errno != 0 {
				t.Fatalf("round %d: after an unlock meanwhile, the wait = %v, want the lock", i, errno)
			}
			if h := s.locks.flocks[s.handles[1]]; h == nil || h.typ != unix.F_WRLCK || lock(t, vm2, peer.flock(unix.F_RDLCK)) != unix.EAGAIN {
				t.Fatalf("round %d: the wait answered 0 but the open file holds %v", i, h)
			}
			continue
		}
		if errno := lock(t, s, f.flock(unix.F_RDLCK)); errno != 0 {
			t.Fatal(errno)
		}
		time.Sleep(settle)
		select {
		case errno := <-done:
			if errno != unix.EEXIST {
				t.Fatalf("round %d (settle %v): the wait = %v, want EEXIST", i, settle, errno)
			}
		case <-time.After(s.waitSlice / 4):
			t.Fatalf("round %d: the wait had not ended %v after its open file took a flock", i, s.waitSlice/4)
		}
		_ = lock(t, vm2, peer.flock(unix.F_UNLCK))
		if h := s.locks.flocks[s.handles[1]]; h == nil || h.typ != unix.F_RDLCK || lock(t, vm2, peer.flock(unix.F_WRLCK)) != unix.EAGAIN {
			t.Fatalf("round %d (settle %v): the open file holds %v, want the shared flock it took", i, settle, h)
		}
	}
}

// A waiting flock call admitted from an older connection and first run
// after the guest's newer connection changed the open file's flock
// changes nothing: the newer-connection check comes before any take.
func TestWaitingFlockFromAnOlderConnectionChangesNothing(t *testing.T) {
	dir, _ := lockDir(t)
	s, vm2 := lockVM(t, dir), lockVM(t, dir)
	s.waitSlice = time.Minute
	f := openToLock(t, s, 1, "0/a.txt", unix.O_RDWR)
	peer := openToLock(t, vm2, 1, "0/a.txt", unix.O_RDWR)
	older := context.WithValue(t.Context(), supersededKey{}, func() bool { return true })

	if errno := lock(t, s, f.flock(unix.F_RDLCK)); errno != 0 {
		t.Fatal(errno)
	}
	if errno := lockIn(older, t, s, waiting(f.flock(unix.F_WRLCK))); errno != unix.EAGAIN {
		t.Errorf("the older exclusive wait = %v, want EAGAIN", errno)
	}
	if errno := lock(t, vm2, peer.flock(unix.F_WRLCK)); errno != unix.EAGAIN {
		t.Errorf("another VM's exclusive flock = %v, want EAGAIN: the newer shared flock is gone", errno)
	}

	if errno := lock(t, s, f.flock(unix.F_UNLCK)); errno != 0 {
		t.Fatal(errno)
	}
	if errno := lockIn(older, t, s, waiting(f.flock(unix.F_RDLCK))); errno != unix.EAGAIN || len(s.locks.flocks) != 0 {
		t.Errorf("the older shared wait on a free file = %v with %d flocks, want EAGAIN and none", errno, len(s.locks.flocks))
	}
}

// wait with an unlock is no request a guest sends: through the
// interceptor it is EINVAL and changes no lock, for a range and for a
// flock, live or with its context ended.
func TestWaitingUnlockIsInvalid(t *testing.T) {
	c := newBootCase(t)
	c.heard = c.k.service
	c.open(lockBoot, 1)
	c.want(lockBoot, 2, 1, c.f.span(1, unix.F_WRLCK, 0, 0), 0)
	c.want(lockBoot, 3, 1, c.f.flock(unix.F_WRLCK), 0)
	ended, end := context.WithCancel(t.Context())
	end()
	n := uint64(4)
	for _, req := range []*guestpb.HomeLockRequest{c.f.span(1, unix.F_UNLCK, 0, 0), c.f.flock(unix.F_UNLCK)} {
		for _, ctx := range []context.Context{t.Context(), ended} {
			r, err := c.doIn(ctx, 0, lockBoot, n, 1, 1, waiting(req))
			if errno := errnoOfReply(t, r, err); errno != unix.EINVAL {
				t.Errorf("a waiting unlock %+v = %v, want EINVAL", req, errno)
			}
			n++
		}
	}
	if rng, flk := c.held(), lock(t, c.other, c.peer.flock(unix.F_RDLCK)) == unix.EAGAIN; !rng || !flk {
		t.Errorf("after the waiting unlocks: range held %v, flock held %v; want both held", rng, flk)
	}
}

// A waiting Lock on a service as newServer makes it, with the production
// slice, takes a free lock at once.
func TestFreeWaitTakesAtOnce(t *testing.T) {
	dir, _ := lockDir(t)
	s := lockVM(t, dir)
	f := openToLock(t, s, 1, "0/a.txt", unix.O_RDWR)
	if errno := lock(t, s, waiting(f.span(1, unix.F_WRLCK, 0, 0))); errno != 0 || len(s.locks.records) != 1 {
		t.Errorf("a free waiting lock = %v with %d records, want it taken", errno, len(s.locks.records))
	}
}

// seq makes the call and returns its errno and lock sequence number.
func (c *keptCall) seq(n uint64, attempt int, req any) (syscall.Errno, uint64) {
	c.t.Helper()
	r, err := c.do(lockBoot, n, 1, attempt, req)
	errno := errnoOfReply(c.t, r, err)
	return errno, r.(*guestpb.HomeErrnoReply).GetLockSeq()
}

// A lock call whose handle fails the checks before the lock state is
// looked at, one the service does not hold or one that names a
// directory, carries lock_seq 0, and the next lock answer's number
// follows the last one given.
func TestLockAnswersBeforeTheLockStateCarryNoNumber(t *testing.T) {
	dir, _ := lockDir(t)
	s := lockVM(t, dir)
	f := openToLock(t, s, 1, "0/a.txt", unix.O_RDWR)
	d := openToLock(t, s, 2, "0/dir", unix.O_RDONLY)
	r, _ := s.Lock(t.Context(), f.span(1, unix.F_WRLCK, 0, 0))
	last := r.GetLockSeq()
	for _, req := range []*guestpb.HomeLockRequest{d.span(1, unix.F_WRLCK, 0, 0), lockFile{handle(9, unix.O_RDWR)}.span(1, unix.F_WRLCK, 0, 0)} {
		if r, _ := s.Lock(t.Context(), req); r.GetErrno() == 0 || r.GetLockSeq() != 0 {
			t.Errorf("a lock on handle %d = errno %d with lock_seq %d, want an error with 0", req.GetHandle().GetId(), r.GetErrno(), r.GetLockSeq())
		}
	}
	if r, _ := s.Lock(t.Context(), f.span(1, unix.F_UNLCK, 0, 0)); r.GetErrno() != 0 || r.GetLockSeq() != last+1 {
		t.Errorf("the next lock answer = errno %d at %d, want 0 at %d", r.GetErrno(), r.GetLockSeq(), last+1)
	}
}

// A wait that takes after a later operation of its owner ended the owner's
// locks, a LockRelease or a Release of another handle of the file, answers
// with a later lock sequence number, and its lost answer's repeat answers
// with the same one: applied in sequence order the guest's table says
// held, as the host does. Applied in operation order it would say free.
func TestLockAnswersCarryTheOrderTheServiceMadeThem(t *testing.T) {
	for _, end := range []string{"LockRelease", "Release"} {
		t.Run(end, func(t *testing.T) {
			c := newBootCase(t)
			c.s.waitSlice = time.Minute
			c.heard = c.k.service
			c.open(lockBoot, 1)
			second := lockFile{handle(2, unix.O_RDWR)}
			c.want(lockBoot, 2, 1, &guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: second.h}, 0)
			c.want(lockBoot, 3, 1, second.span(1, unix.F_WRLCK, 5, 5), 0)
			if errno := lock(t, c.other, c.peer.span(9, unix.F_WRLCK, 0, 0)); errno != 0 {
				t.Fatal(errno)
			}
			want := waiting(c.f.span(1, unix.F_WRLCK, 0, 0))
			type answer struct {
				errno syscall.Errno
				seq   uint64
			}
			done := make(chan answer, 1)
			go func() {
				errno, seq := c.seq(4, 1, want)
				done <- answer{errno, seq}
			}()
			untilWaiting(t, c.s, 1, nil)
			var req any = lockRelease{second.whole(1, unix.F_UNLCK)}
			if end == "Release" {
				req = &guestpb.HomeHandleRequest{Handle: second.h}
			}
			errno, endSeq := c.seq(5, 1, req)
			if errno != 0 {
				t.Fatalf("%s = %v", end, errno)
			}
			_ = lock(t, c.other, c.peer.span(9, unix.F_UNLCK, 0, 0))
			first := <-done
			errno, repeated := c.seq(4, 2, want)
			if first.errno != 0 || errno != 0 || repeated != first.seq || first.seq <= endSeq || endSeq == 0 {
				t.Errorf("the wait = %v at %d, its repeat %v at %d, the %s at %d; want 0 at one number after the %s's", first.errno, first.seq, errno, repeated, end, endSeq, end)
			}
			if !c.held() {
				t.Error("byte 0 is not held after the wait answered 0")
			}
		})
	}
}

// Two waits of one owner on one byte, a read lock and then a write lock,
// can be granted in either order once the holder lets go. Their sequence
// numbers say which: the lock held is the type of the later one.
func TestTwoWaitsOfOneOwnerAreOrderedBySequence(t *testing.T) {
	dir, _ := lockDir(t)
	s, vm2 := lockVM(t, dir), lockVM(t, dir)
	s.waitSlice = time.Minute
	api := served(t, s)
	f := lockFile{handle(1, unix.O_RDWR)}
	if r, err := api.Open(t.Context(), &guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: f.h}); err != nil || r.GetErrno() != 0 {
		t.Fatalf("open = %v, %v", r, err)
	}
	peer := openToLock(t, vm2, 1, "0/a.txt", unix.O_RDWR)
	orders := map[string]int{}
	for round := range 20 {
		if errno := lock(t, vm2, peer.span(9, unix.F_WRLCK, 0, 0)); errno != 0 {
			t.Fatal(errno)
		}
		var seqs [2]uint64
		var wg sync.WaitGroup
		for i, typ := range []int16{unix.F_RDLCK, unix.F_WRLCK} {
			wg.Go(func() {
				r, err := api.Lock(t.Context(), waiting(f.span(1, typ, 0, 0)))
				if err != nil || r.GetErrno() != 0 {
					t.Errorf("round %d: wait %d = %v, %v; want 0", round, i, r, err)
				}
				seqs[i] = r.GetLockSeq()
			})
		}
		untilWaiting(t, s, 2, nil)
		_ = lock(t, vm2, peer.span(9, unix.F_UNLCK, 0, 0))
		wg.Wait()
		r, err := vm2.Getlk(t.Context(), peer.span(9, unix.F_WRLCK, 0, 0))
		want := map[bool]uint32{true: unix.F_WRLCK, false: unix.F_RDLCK}[seqs[1] > seqs[0]]
		switch {
		case seqs[0] == seqs[1] || seqs[0] == 0 || seqs[1] == 0:
			t.Fatalf("round %d: sequence numbers %v, want two distinct", round, seqs)
		case err != nil || r.GetErrno() != 0 || r.GetType() != want:
			t.Fatalf("round %d: read at %d, write at %d; another VM's write lock meets %v (errno %d, %v), want type %d", round, seqs[0], seqs[1], r.GetType(), r.GetErrno(), err, want)
		}
		orders[map[bool]string{true: "read then write", false: "write then read"}[seqs[1] > seqs[0]]]++
		if r, err := api.Lock(t.Context(), f.span(1, unix.F_UNLCK, 0, 0)); err != nil || r.GetErrno() != 0 {
			t.Fatalf("unlock = %v, %v", r, err)
		}
	}
	t.Logf("grant orders over 20 rounds: %v", orders)
}
