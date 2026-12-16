package home

import (
	"context"
	"net"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// startRenewer runs the renewer of fsys on the ticks the test sends, until
// the test ends, and returns once its claim at mount was answered.
func startRenewer(t *testing.T, fsys *filesystem) chan<- time.Time {
	t.Helper()
	fsys.ops.claims = make(chan struct{}, 1)
	ticks := make(chan time.Time)
	ctx, cancel := context.WithCancel(context.Background())
	claimed, done := make(chan struct{}), make(chan struct{})
	go func() {
		fsys.renewer(ctx, ticks, claimed)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	untilClosed(t, "the claim at mount", claimed)
	return ticks
}

func renewals(s *fakeService) int {
	return countSent(s, func(c fakeCall) bool { return c.method == "LockRenew" })
}

// untilRenewals waits until the fake service got n LockRenew calls, then
// a while longer, and fails unless it got exactly n.
func untilRenewals(t *testing.T, s *fakeService, n int) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); renewals(s) < n; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d LockRenew after 10s, want %d", renewals(s), n)
		}
	}
	settle()
	if got := renewals(s); got != n {
		t.Fatalf("%d LockRenew, want %d", got, n)
	}
}

// Every tick, while the guest holds or waits for a lock, sends one
// LockRenew, whatever other lock calls went out since.
func TestRenewalEveryIntervalWhileHolding(t *testing.T) {
	release := make(chan struct{})
	f, s := lockMount(t, heldAnswers(release))
	ticks := startRenewer(t, f.fsys)
	ctx, _ := fuseCtx()
	for i := range 3 {
		if errno := f.Setlk(ctx, 5, write(0, 9), 0); errno != 0 {
			t.Fatal(errno)
		}
		ticks <- time.Time{}
		untilRenewals(t, s, 2+i)
	}
	if errno := f.Setlk(ctx, 5, unlock(0, 9), 0); errno != 0 {
		t.Fatal(errno)
	}
	wait := make(chan syscall.Errno, 1)
	go func() { wait <- f.Setlkw(ctx, 6, write(0, 9), 0) }()
	untilSent(t, s, len(s.sent())+1)
	for i := range 2 {
		ticks <- time.Time{}
		untilRenewals(t, s, 5+i)
	}
	close(release)
	if errno := answeredWithin(t, "the wait", wait); errno != 0 {
		t.Errorf("the wait = %v", errno)
	}
}

// With nothing held or waited for, a tick sends nothing, before the first
// lock and after the last unlock.
func TestNoRenewalWithNothingHeld(t *testing.T) {
	f, s := lockMount(t, numbered(func(fakeCall) (syscall.Errno, error) { return 0, nil }))
	ticks := startRenewer(t, f.fsys)
	for range 3 {
		ticks <- time.Time{}
	}
	ctx, _ := fuseCtx()
	if errno := f.Setlk(ctx, 5, write(0, 9), 0); errno != 0 {
		t.Fatal(errno)
	}
	if errno := f.Setlk(ctx, 5, unlock(0, 9), 0); errno != 0 {
		t.Fatal(errno)
	}
	for range 3 {
		ticks <- time.Time{}
	}
	untilRenewals(t, s, 1)
}

// A renewal takes neither an others nor a waiting slot: with every one of
// them taken by a call the service holds, it still goes out, on the one
// stream of the service's maxStreams they leave.
func TestRenewalFindsAStreamWith95CallsHeld(t *testing.T) {
	if otherCalls+maxWaiters+1 != maxStreams {
		t.Fatalf("%d others and %d waiters leave %d of %d streams, want 1", otherCalls, maxWaiters, maxStreams-otherCalls-maxWaiters, maxStreams)
	}
	release := make(chan struct{})
	f, s := lockMount(t, heldAnswers(release))
	ticks := startRenewer(t, f.fsys)
	ctx, _ := fuseCtx()
	if errno := f.Setlk(ctx, 5, write(0, 9), 0); errno != 0 {
		t.Fatal(errno)
	}
	reads, waits := make(chan syscall.Errno, otherCalls), make(chan syscall.Errno, maxWaiters)
	for range otherCalls {
		go func() { _, errno := f.Read(ctx, make([]byte, 4), 0); reads <- errno }()
	}
	for i := range maxWaiters {
		go func() { waits <- f.Setlkw(ctx, uint64(10+i), write(uint64(20+i), uint64(20+i)), 0) }()
	}
	held := 2 + otherCalls + maxWaiters
	untilSent(t, s, held)
	ticks <- time.Time{}
	untilSent(t, s, held+1)
	if c := s.sent()[held]; c.method != "LockRenew" {
		t.Errorf("sent %s, want the renewal", c.method)
	}
	close(release)
	for range otherCalls {
		answeredWithin(t, "a read", reads)
	}
	for range maxWaiters {
		answeredWithin(t, "a wait", waits)
	}
}

// A renewal answered under a newer lock_gen begins a recovery; one under
// that generation while the recovery runs reports no new loss.
func TestRenewalWithNewerGenerationStartsRecovery(t *testing.T) {
	answer := numbered(func(fakeCall) (syscall.Errno, error) { return 0, nil })
	f, s := lockMount(t, func(ctx context.Context, c fakeCall) (proto.Message, error) {
		r, err := answer(ctx, c)
		if c.method == "LockRenew" && c.op > 2 {
			r.(*guestpb.HomeErrnoReply).LockGen = 2
		}
		return r, err
	})
	ticks := startRenewer(t, f.fsys)
	ctx, _ := fuseCtx()
	if errno := f.Setlk(ctx, 5, write(0, 9), 0); errno != 0 {
		t.Fatal(errno)
	}
	ticks <- time.Time{}
	untilRenewals(t, s, 2)
	if !f.recovering() {
		t.Fatal("no recovery after a renewal answered under a newer lock_gen")
	}
	select {
	case <-f.fsys.locks.losses:
	default:
		t.Fatal("the recovery driver was not told of the loss")
	}
	ticks <- time.Time{}
	untilRenewals(t, s, 3)
	select {
	case <-f.fsys.locks.losses:
		t.Error("a renewal answered under the generation the recovery began at was taken for a new loss")
	default:
	}
}

// The renewer claims the service before the mount returns, with nothing
// held, and again when a reply to a call that is not a lock call names a
// new run; a lock call's reply needs none, as the call claimed that run.
func TestClaimAtMountAndOnANewRun(t *testing.T) {
	answer := numbered(func(fakeCall) (syscall.Errno, error) { return 0, nil })
	f, s := lockMount(t, func(ctx context.Context, c fakeCall) (proto.Message, error) {
		if c.method == "Getattr" {
			return &guestpb.HomeEntryReply{}, nil
		}
		return answer(ctx, c)
	})
	startRenewer(t, f.fsys)
	if calls := s.sent(); len(calls) != 1 || calls[0].method != "LockRenew" {
		t.Fatalf("sent %v before the mount returned, want one LockRenew", calls)
	}
	s.restart("run-2")
	ctx, _ := fuseCtx()
	if errno := f.getattr(ctx); errno != 0 {
		t.Fatal(errno)
	}
	untilRenewals(t, s, 2)
	if c := s.sent()[2]; c.method != "LockRenew" || c.heard != "run-2" {
		t.Errorf("sent %s to %s after the new run's first reply, want LockRenew to run-2", c.method, c.heard)
	}
	s.restart("run-3")
	var out fuse.FileLock
	if errno := f.Getlk(ctx, 5, write(0, 9), 0, &out); errno != 0 {
		t.Fatal(errno)
	}
	untilRenewals(t, s, 2)
}

// claimingMount is a mount with locks of lockBoot, before the kernel, on a
// real service over a socket, holding handle 1 of 0/a.txt; other is a
// client of another boot on the same service.
func claimingMount(t *testing.T) (f *file, s *server, other guestpb.HomeClient) {
	t.Helper()
	_, s = fixture(t)
	socket := filepath.Join(t.TempDir(), "home.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	k := newKept()
	g := newGRPC(s, k, s.gate(k.service), k.intercept)
	go func() { _ = g.Serve(l) }()
	t.Cleanup(g.Stop)
	dial := func(stamp grpc.UnaryClientInterceptor) *grpc.ClientConn {
		conn, err := grpc.NewClient("unix://"+socket, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithUnaryInterceptor(stamp))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}
	o := &ops{boot: lockBoot, flying: map[uint64]struct{}{}, locks: newLockTable(), runs: map[string]bool{}}
	fsys := &filesystem{api: guestpb.NewHomeClient(dial(o.hear)), ops: o}
	fsys.lockOn(o.locks)
	fsys.writeBack = func(*file) syscall.Errno { return 0 }
	var n uint64
	other = guestpb.NewHomeClient(dial(func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		n++
		ctx = metadata.AppendToOutgoingContext(ctx, OpIDKey, otherBoot+"-"+strconv.FormatUint(n, 10), AttemptKey, "1", DoneBelowKey, "1")
		return invoker(ctx, method, req, reply, cc, opts...)
	}))
	root := &node{fsys: fsys, share: -1}
	fs.NewNodeFS(root, &fs.Options{})
	dir := root.NewPersistentInode(t.Context(), &node{fsys: fsys, share: 0}, fs.StableAttr{Mode: syscall.S_IFDIR, Ino: 2})
	root.AddChild("0", dir, false)
	a := &node{fsys: fsys, share: 0}
	dir.AddChild("a.txt", dir.NewPersistentInode(t.Context(), a, fs.StableAttr{Mode: syscall.S_IFREG, Ino: 3}), false)
	h := &guestpb.HomeHandle{Id: 1, Flags: unix.O_RDWR}
	r, errno := call(t.Context(), fsys, func(ctx context.Context) (*guestpb.HomeEntryReply, error) {
		return fsys.api.Open(ctx, &guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: h})
	})
	if errno != 0 {
		t.Fatal(errno)
	}
	h.Node = r.GetAttr().GetNode()
	f = &file{handle: h, inode: a.EmbeddedInode(), fsys: fsys}
	h.Share = &f.share
	if errno = f.opened(t.Context()); errno != 0 {
		t.Fatal(errno)
	}
	return f, s, other
}

// Two boots of the guest call one service. The first claims it at mount,
// with nothing held, so the other's lock calls are refused, and every lock
// call of the first runs: its take, and its close's LockRelease, which is
// never refused for the claim and so never left pending (#2207).
func TestForeignClaimCannotMakeACloseReleasePending(t *testing.T) {
	f, s, other := claimingMount(t)
	startRenewer(t, f.fsys)
	r, err := other.LockRenew(t.Context(), &guestpb.HomeLockRenewRequest{})
	if err != nil || r.GetErrno() != int32(unix.ENOLCK) {
		t.Fatalf("the other boot's LockRenew = %v, %v, want ENOLCK", syscall.Errno(r.GetErrno()), err)
	}
	ctx, _ := fuseCtx()
	if errno := f.Setlk(ctx, 5, write(0, 9), 0); errno != 0 {
		t.Fatalf("the claiming boot's take = %v, want 0", errno)
	}
	if errno := flush(f, 5); errno != 0 {
		t.Fatalf("the close = %v, want 0", errno)
	}
	if f.fsys.locks.owned(f.lockID(5)) {
		t.Error("the table keeps the owner's record after the close: its LockRelease is pending")
	}
	s.mu.Lock()
	held := len(s.locks.records)
	s.mu.Unlock()
	if held != 0 {
		t.Errorf("the service holds %d records after the close, want none", held)
	}
}
