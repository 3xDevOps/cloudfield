package home

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// keptCall runs one call of s through its gate and k as the service does,
// with the operation's metadata unless n is 0, and counts the runs of its
// handler. heard is the service run the guest names as heard before the
// operation, and locks the LocksKey values it sends. enter, when set, runs
// in the handler before the call does.
type keptCall struct {
	t     *testing.T
	s     *server
	k     *kept
	heard string
	locks []string
	conn  uint64
	runs  int
	enter func()
}

// lockRelease, getlk, fsync and writeCut send their request to
// LockRelease, Getlk, Fsync and WriteCut rather than Lock, Release and
// Write.
type (
	lockRelease struct{ *guestpb.HomeLockRequest }
	getlk       struct{ *guestpb.HomeLockRequest }
	fsync       struct{ *guestpb.HomeHandleRequest }
	writeCut    struct{ *guestpb.HomeWriteRequest }
)

func (c *keptCall) do(boot string, n, below uint64, attempt int, req any) (any, error) {
	return c.doIn(c.t.Context(), c.conn, boot, n, below, attempt, req)
}

// doIn makes the call under ctx, as read from connection conn.
func (c *keptCall) doIn(ctx context.Context, conn uint64, boot string, n, below uint64, attempt int, req any) (any, error) {
	ctx = context.WithValue(ctx, connKey{}, conn)
	md := metadata.MD{}
	if n != 0 {
		md = metadata.Pairs(OpIDKey, boot+"-"+strconv.FormatUint(n, 10),
			AttemptKey, strconv.Itoa(attempt), DoneBelowKey, strconv.FormatUint(below, 10), ServiceKey, c.heard)
	}
	if c.locks != nil {
		md.Set(LocksKey, c.locks...)
	}
	ctx = metadata.NewIncomingContext(ctx, md)
	var method string
	var handler grpc.UnaryHandler
	switch r := req.(type) {
	case *guestpb.HomeOpenRequest:
		method, handler = "Open", func(ctx context.Context, _ any) (any, error) { return c.s.Open(ctx, r) }
	case *guestpb.HomeWriteRequest:
		method, handler = "Write", func(ctx context.Context, _ any) (any, error) { return c.s.Write(ctx, r) }
	case writeCut:
		req = r.HomeWriteRequest
		method, handler = "WriteCut", func(ctx context.Context, _ any) (any, error) { return c.s.WriteCut(ctx, r.HomeWriteRequest) }
	case *guestpb.HomeReadRequest:
		method, handler = "Read", func(ctx context.Context, _ any) (any, error) { return c.s.Read(ctx, r) }
	case *guestpb.HomeLockRenewRequest:
		method, handler = "LockRenew", func(ctx context.Context, _ any) (any, error) { return c.s.LockRenew(ctx, r) }
	case *guestpb.HomeRenameRequest:
		method, handler = "Rename", func(ctx context.Context, _ any) (any, error) { return c.s.Rename(ctx, r) }
	case *guestpb.HomeHandleRequest:
		method, handler = "Release", func(ctx context.Context, _ any) (any, error) { return c.s.Release(ctx, r) }
	case fsync:
		req = r.HomeHandleRequest
		method, handler = "Fsync", func(ctx context.Context, _ any) (any, error) { return c.s.Fsync(ctx, r.HomeHandleRequest) }
	case *guestpb.HomeSetattrRequest:
		method, handler = "Setattr", func(ctx context.Context, _ any) (any, error) { return c.s.Setattr(ctx, r) }
	case *guestpb.HomeMknodRequest:
		method, handler = "Mknod", func(ctx context.Context, _ any) (any, error) { return c.s.Mknod(ctx, r) }
	case *guestpb.HomeSymlinkRequest:
		method, handler = "Symlink", func(ctx context.Context, _ any) (any, error) { return c.s.Symlink(ctx, r) }
	case *guestpb.HomeLinkRequest:
		method, handler = "Link", func(ctx context.Context, _ any) (any, error) { return c.s.Link(ctx, r) }
	case *guestpb.HomeRemoveRequest:
		method, handler = "Remove", func(ctx context.Context, _ any) (any, error) { return c.s.Remove(ctx, r) }
	case *guestpb.HomeLockRequest:
		method, handler = "Lock", func(ctx context.Context, _ any) (any, error) { return c.s.Lock(ctx, r) }
	case lockRelease:
		req = r.HomeLockRequest
		method, handler = "LockRelease", func(ctx context.Context, _ any) (any, error) { return c.s.LockRelease(ctx, r.HomeLockRequest) }
	case getlk:
		req = r.HomeLockRequest
		method, handler = "Getlk", func(ctx context.Context, _ any) (any, error) { return c.s.Getlk(ctx, r.HomeLockRequest) }
	default:
		c.t.Fatalf("no handler for %T", req)
	}
	counted := func(ctx context.Context, req any) (any, error) {
		c.runs++
		if c.enter != nil {
			c.enter()
		}
		return handler(ctx, req)
	}
	info := &grpc.UnaryServerInfo{FullMethod: "/guestpb.Home/" + method}
	return c.s.gate(c.k.service)(ctx, req, info, func(ctx context.Context, req any) (any, error) {
		return c.k.intercept(ctx, req, info, counted)
	})
}

func (c *keptCall) errno(boot string, n, below uint64, attempt int, req any) syscall.Errno {
	c.t.Helper()
	r, err := c.do(boot, n, below, attempt, req)
	return errnoOfReply(c.t, r, err)
}

func errnoOfReply(t *testing.T, r any, err error) syscall.Errno {
	t.Helper()
	if err != nil {
		t.Fatalf("call failed: %v", err)
	}
	return syscall.Errno(r.(reply).GetErrno())
}

func lost(err error) bool {
	return status.Code(err) == codes.DataLoss && strings.Contains(err.Error(), "its result is lost, so it is not run again")
}

func TestRepeatIsAnsweredFromItsFirstRun(t *testing.T) {
	dir, s := fixture(t)
	c := &keptCall{t: t, s: s, k: newKept()}
	appendTo := &guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: handle(1, unix.O_WRONLY|unix.O_APPEND)}
	if errno := c.errno("00000000000000b1", 1, 1, 1, appendTo); errno != 0 {
		t.Fatalf("open = %v", errno)
	}
	for _, step := range []struct {
		name string
		req  any
	}{
		{"an append", &guestpb.HomeWriteRequest{Path: "0/a.txt", Handle: appendTo.Handle, Data: []byte("x")}},
		{"a rename", &guestpb.HomeRenameRequest{Path: "0/a.txt", NewPath: "0/b.txt"}},
		{"an exclusive create", &guestpb.HomeOpenRequest{Path: "0/new.txt", Handle: handle(2, unix.O_WRONLY|unix.O_EXCL), Create: true, Mode: 0o600}},
	} {
		n := uint64(c.runs + 1)
		first, err := c.do("00000000000000b1", n, n, 1, step.req)
		if errnoOfReply(t, first, err) != 0 {
			t.Fatalf("%s = %v", step.name, err)
		}
		runs := c.runs
		again, err := c.do("00000000000000b1", n, n, 2, step.req)
		if errno := errnoOfReply(t, again, err); errno != 0 || again != first || c.runs != runs {
			t.Errorf("%s repeated: errno %v, same reply %v, ran again %v", step.name, errno, again == first, c.runs != runs)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "home/b.txt")); string(data) != "hellox" {
		t.Errorf("the file after a repeated append = %q, want hellox", data)
	}
}

// A guest with no operation ids, as before them, gets every call run.
func TestCallWithoutAnOperationIDRunsEveryTime(t *testing.T) {
	dir, s := fixture(t)
	c := &keptCall{t: t, s: s, k: newKept()}
	h := handle(1, unix.O_WRONLY|unix.O_APPEND)
	if errno := c.errno("", 0, 0, 0, &guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: h}); errno != 0 {
		t.Fatalf("open = %v", errno)
	}
	write := &guestpb.HomeWriteRequest{Path: "0/a.txt", Handle: h, Data: []byte("x")}
	for range 2 {
		if errno := c.errno("", 0, 0, 0, write); errno != 0 {
			t.Fatalf("write = %v", errno)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "home/a.txt")); string(data) != "helloxx" {
		t.Errorf("the file = %q, want helloxx", data)
	}
}

// An id the guest would not make is no id: the call runs as before and
// nothing is kept, so a VM cannot grow the service or its errors with ids.
func TestMalformedOperationIDIsNoID(t *testing.T) {
	for _, boot := range []string{"b1", strings.Repeat("a", 1<<20), "00000000000000B1", "00000000000000g1"} {
		ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs(OpIDKey, boot+"-1", AttemptKey, "2", DoneBelowKey, "1"))
		if _, ok := operationOf(ctx); ok {
			t.Errorf("boot id %.20q was taken", boot)
		}
	}
}

// A repeat of a call the service never got, as when the connection dropped
// before the call reached it, runs; one that differs from the call kept under
// its number fails.
func TestRepeatWithoutAResultRunsAndOneThatDiffersIsRefused(t *testing.T) {
	_, s := fixture(t)
	c := &keptCall{t: t, s: s, k: newKept()}
	write := func(n uint64, data string) *guestpb.HomeWriteRequest {
		return &guestpb.HomeWriteRequest{Path: "0/a.txt", Handle: handle(n, unix.O_WRONLY), Data: []byte(data)}
	}
	if _, err := c.do("00000000000000b1", 5, 5, 1, write(5, "a")); err != nil {
		t.Fatal(err)
	}
	if _, err := c.do("00000000000000b1", 6, 5, 2, write(6, "b")); err != nil || c.runs != 2 {
		t.Errorf("a repeat of a call this service never got = %v, runs %d, want it run", err, c.runs)
	}
	if _, err := c.do("00000000000000b1", 5, 5, 2, write(5, "other")); !lost(err) || c.runs != 2 {
		t.Errorf("a repeat that differs from the call under its number = %v, ran %v", err, c.runs != 2)
	}
	if _, err := c.do("00000000000000b1", 9, 8, 1, write(9, "c")); err != nil {
		t.Fatal(err)
	}
	if len(c.k.results) != 1 {
		t.Errorf("%d results kept, want 1: those below done-below are dropped", len(c.k.results))
	}
}

// A local VM's service runs in its monitor, which a save and restore starts
// anew. A call cut by the save may have run on the earlier service, so the
// new one refuses the repeat of an append rather than append twice.
func TestRepeatOfAnAppendAfterASaveAndRestoreFails(t *testing.T) {
	dir, s := fixture(t)
	saved := &keptCall{t: t, s: s, k: newKept()}
	h := handle(1, unix.O_WRONLY|unix.O_APPEND)
	if errno := saved.errno("00000000000000b1", 1, 1, 1, &guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: h}); errno != 0 {
		t.Fatalf("open = %v", errno)
	}
	write := &guestpb.HomeWriteRequest{Path: "0/a.txt", Handle: h, Data: []byte("x")}
	if errno := saved.errno("00000000000000b1", 2, 1, 1, write); errno != 0 {
		t.Fatalf("write = %v", errno)
	}

	restored := &keptCall{t: t, s: newServer(Config{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Shares: []Share{{Source: filepath.Join(dir, "home")}}}, Reserve{MinFree: -1}), k: newKept()}
	t.Cleanup(restored.s.close)
	restored.heard = saved.k.service
	if _, err := restored.do("00000000000000b1", 2, 2, 2, write); !lost(err) || restored.runs != 0 {
		t.Errorf("the repeat of an append cut by the save = %v, runs %d, want its result lost", err, restored.runs)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "home/a.txt")); string(data) != "hellox" {
		t.Errorf("the file = %q, want hellox: the append ran once", data)
	}
	read := &guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: handle(12, unix.O_RDONLY)}
	if errno := restored.errno("00000000000000b2", 1, 1, 1, read); errno != 0 || len(restored.k.results) != 1 {
		t.Errorf("a new boot's first call = %v with %d results kept, want only its own", errno, len(restored.k.results))
	}
}

// Operations end in any order; done-below never passes one in flight.
func TestDoneBelowWaitsForTheOldestOperation(t *testing.T) {
	o, err := newOps()
	if err != nil {
		t.Fatal(err)
	}
	a, _ := o.begin()
	b, _ := o.begin()
	c, _ := o.begin()
	for _, step := range []struct {
		end  uint64
		want uint64
	}{{b, a}, {a, c}, {c, c + 1}} {
		o.end(step.end)
		if got := o.doneBelow(); got != step.want {
			t.Errorf("after %d ended, done-below = %d, want %d", step.end, got, step.want)
		}
	}
}

// done-below arrives out of order, as concurrent calls do; an older, lower
// one does not bring back what a higher one dropped, and its call, numbered
// at or above the highest, runs.
func TestKeptResultsFollowTheHighestDoneBelow(t *testing.T) {
	k := newKept()
	info := &grpc.UnaryServerInfo{FullMethod: "/guestpb.Home/Fsync"}
	runs := 0
	handler := func(context.Context, any) (any, error) { runs++; return &guestpb.HomeErrnoReply{}, nil }
	for _, op := range []struct{ n, below string }{{"1", "1"}, {"2", "1"}, {"3", "3"}, {"4", "2"}} {
		ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs(OpIDKey, "00000000000000b1-"+op.n, AttemptKey, "1", DoneBelowKey, op.below))
		if _, err := k.intercept(ctx, &guestpb.HomeHandleRequest{}, info, handler); err != nil {
			t.Fatal(err)
		}
	}
	if _, one := k.results[1]; one || len(k.results) != 2 || k.below != 3 || runs != 4 {
		t.Errorf("kept %d results below %d after %d runs, want 3 and 4 below 3 after 4", len(k.results), k.below, runs)
	}
}

// The first attempt of a call can reach the service after its repeat, when
// the dropped connection that carried it is read late; it is answered from
// the repeat's run.
func TestLateFirstAttemptIsAnsweredFromItsRepeat(t *testing.T) {
	dir, s := fixture(t)
	c := &keptCall{t: t, s: s, k: newKept()}
	c.heard = c.k.service
	h := handle(1, unix.O_WRONLY|unix.O_APPEND)
	if errno := c.errno("00000000000000b1", 1, 1, 1, &guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: h}); errno != 0 {
		t.Fatalf("open = %v", errno)
	}
	write := &guestpb.HomeWriteRequest{Path: "0/a.txt", Handle: h, Data: []byte("x")}
	for _, attempt := range []int{2, 1} {
		if errno := c.errno("00000000000000b1", 2, 2, attempt, write); errno != 0 {
			t.Fatalf("attempt %d = %v", attempt, errno)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "home/a.txt")); string(data) != "hellox" || c.runs != 2 {
		t.Errorf("the file = %q after %d runs, want hellox: the append ran once", data, c.runs)
	}
}

// A write whose data ends where another's encoded path begins is still
// another call.
func TestRepeatWithOtherDataIsRefused(t *testing.T) {
	_, s := fixture(t)
	c := &keptCall{t: t, s: s, k: newKept()}
	if _, err := c.do("00000000000000b1", 1, 1, 1, &guestpb.HomeWriteRequest{Path: "x", Data: []byte("q")}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.do("00000000000000b1", 1, 1, 2, &guestpb.HomeWriteRequest{Data: []byte("q\x0a\x01x")}); !lost(err) {
		t.Errorf("a repeat with other data = %v, want its result lost", err)
	}
}

// done-below on a call that changes nothing drops results too, so a VM that
// only reads after a stalled call does not pin them.
func TestReadsDropFinishedResults(t *testing.T) {
	k := newKept()
	handler := func(context.Context, any) (any, error) { return &guestpb.HomeErrnoReply{}, nil }
	for _, call := range []struct{ method, n, below string }{{"Fsync", "1", "1"}, {"Fsync", "2", "1"}, {"Read", "3", "3"}} {
		ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs(OpIDKey, "00000000000000b1-"+call.n, AttemptKey, "1", DoneBelowKey, call.below))
		if _, err := k.intercept(ctx, &guestpb.HomeHandleRequest{}, &grpc.UnaryServerInfo{FullMethod: "/guestpb.Home/" + call.method}, handler); err != nil {
			t.Fatal(err)
		}
	}
	if len(k.results) != 0 {
		t.Errorf("%d results kept after a read reported them finished, want 0", len(k.results))
	}
}

func TestRepeatWaitsForItsFirstRun(t *testing.T) {
	k := newKept()
	release, started := make(chan struct{}), make(chan struct{})
	runs := 0
	var handler grpc.UnaryHandler = func(context.Context, any) (any, error) {
		runs++
		close(started)
		<-release
		return &guestpb.HomeErrnoReply{}, nil
	}
	info := &grpc.UnaryServerInfo{FullMethod: "/guestpb.Home/Fsync"}
	ctx := func(attempt string) context.Context {
		return metadata.NewIncomingContext(t.Context(), metadata.Pairs(OpIDKey, "00000000000000b1-1", AttemptKey, attempt, DoneBelowKey, "1"))
	}
	req := &guestpb.HomeHandleRequest{Handle: handle(1, unix.O_RDONLY)}
	first := make(chan any)
	go func() { r, _ := k.intercept(ctx("1"), req, info, handler); first <- r }()
	<-started
	again := make(chan any)
	go func() { r, _ := k.intercept(ctx("2"), req, info, handler); again <- r }()
	select {
	case <-again:
		t.Fatal("the repeat was answered before its first run ended")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if a, b := <-first, <-again; a != b || runs != 1 {
		t.Errorf("same reply %v, runs %d", a == b, runs)
	}
}

func TestKeptResultsAreBounded(t *testing.T) {
	k := newKept()
	info := &grpc.UnaryServerInfo{FullMethod: "/guestpb.Home/Fsync"}
	handler := func(context.Context, any) (any, error) { return &guestpb.HomeErrnoReply{}, nil }
	for n := 1; n <= maxKept+1; n++ {
		ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs(OpIDKey, "00000000000000b1-"+strconv.Itoa(n), AttemptKey, "1", DoneBelowKey, "1"))
		if _, err := k.intercept(ctx, &guestpb.HomeHandleRequest{}, info, handler); err != nil {
			t.Fatal(err)
		}
	}
	if len(k.results) != maxKept {
		t.Errorf("%d results kept, want %d", len(k.results), maxKept)
	}
	ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs(OpIDKey, "00000000000000b1-"+strconv.Itoa(maxKept+1), AttemptKey, "2", DoneBelowKey, "1"))
	if _, err := k.intercept(ctx, &guestpb.HomeHandleRequest{}, info, handler); !lost(err) {
		t.Errorf("the repeat of a call past the bound = %v, want its result lost", err)
	}
	ctx = metadata.NewIncomingContext(t.Context(), metadata.Pairs(OpIDKey, "00000000000000b1-"+strconv.Itoa(maxKept+1), AttemptKey, "2", DoneBelowKey, "1", ServiceKey, k.service))
	if _, err := k.intercept(ctx, &guestpb.HomeHandleRequest{}, info, handler); !lost(err) {
		t.Errorf("the repeat of a call past the bound naming this service = %v, want its result lost", err)
	}
	ctx = metadata.NewIncomingContext(t.Context(), metadata.Pairs(OpIDKey, "00000000000000b1-"+strconv.Itoa(maxKept+3), AttemptKey, "2", DoneBelowKey, strconv.Itoa(maxKept+2)))
	if _, err := k.intercept(ctx, &guestpb.HomeHandleRequest{}, info, handler); err != nil || k.unkeptHigh != 0 {
		t.Errorf("once done-below passes the calls not kept, a repeat = %v with %d..%d not kept, want it run", err, k.unkeptLow, k.unkeptHigh)
	}
}

// The stamp lets a lost repeat run only when this service run never saw its
// first attempt; any other stamp gets sameTwice's answer, here an append's.
func TestOnlyThisServicesStampRunsALostAppend(t *testing.T) {
	k := newKept()
	info := &grpc.UnaryServerInfo{FullMethod: "/guestpb.Home/Write"}
	appendX := &guestpb.HomeWriteRequest{Path: "0/a", Handle: handle(1, unix.O_WRONLY|unix.O_APPEND), Data: []byte("x")}
	runs := 0
	var handler grpc.UnaryHandler = func(context.Context, any) (any, error) { runs++; return &guestpb.HomeWriteReply{Written: 1}, nil }
	repeat := func(n, below int, heard string) error {
		ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs(OpIDKey, "00000000000000b1-"+strconv.Itoa(n),
			AttemptKey, "2", DoneBelowKey, strconv.Itoa(below), ServiceKey, heard))
		_, err := k.intercept(ctx, appendX, info, handler)
		return err
	}
	for _, c := range []struct {
		name  string
		n     int
		heard string
		runs  bool
	}{
		{"another service run's stamp", 10, newKept().service, false},
		{"no stamp", 11, "", false},
		{"this service run's stamp", 12, k.service, true},
		{"this service run's stamp below done-below", 5, k.service, false},
	} {
		before := runs
		err := repeat(c.n, 10, c.heard)
		if ran := runs > before; ran != c.runs || !c.runs && !lost(err) || c.runs && err != nil {
			t.Errorf("%s: ran %v, %v; want ran %v", c.name, ran, err, c.runs)
		}
	}
}

// Every attempt names the service run heard before the first, though a
// reply to another call names a new run in between, as after a restart.
func TestEveryAttemptNamesTheServiceHeardBeforeTheFirst(t *testing.T) {
	o, err := newOps()
	if err != nil {
		t.Fatal(err)
	}
	o.heard = "first-run"
	var sent []string
	_, errno := call(t.Context(), &filesystem{ops: o}, func(ctx context.Context) (*guestpb.HomeErrnoReply, error) {
		md, _ := metadata.FromOutgoingContext(ctx)
		sent = append(sent, md.Get(ServiceKey)...)
		if len(sent) > 1 {
			return &guestpb.HomeErrnoReply{}, nil
		}
		o.mu.Lock()
		o.heard = "restarted-run"
		o.mu.Unlock()
		return nil, status.Error(codes.Unavailable, "the connection dropped")
	})
	if errno != 0 || !slices.Equal(sent, []string{"first-run", "first-run"}) {
		t.Errorf("call = %v, service runs named %q, want first-run on both attempts", errno, sent)
	}
}

// The guest's client and the service together: a write whose answer was
// lost is repeated by call and answered from its first run.
func TestCallRepeatsAWriteWhoseAnswerWasLost(t *testing.T) {
	dir, _ := fixture(t)
	l, err := net.Listen("unix", filepath.Join(dir, "home.sock"))
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		_ = Serve(l, Config{Shares: []Share{{Source: filepath.Join(dir, "home")}}}, Reserve{MinFree: -1}, "")
	}()
	t.Cleanup(func() { _ = l.Close() })
	o, err := newOps()
	if err != nil {
		t.Fatal(err)
	}
	conn, err := grpc.NewClient("unix://"+l.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithUnaryInterceptor(o.hear))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	fsys := &filesystem{api: guestpb.NewHomeClient(conn), ops: o}
	ctx := t.Context()
	h := handle(1, unix.O_WRONLY|unix.O_APPEND)
	if _, errno := call(ctx, fsys, func(ctx context.Context) (*guestpb.HomeEntryReply, error) {
		return fsys.api.Open(ctx, &guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: h})
	}); errno != 0 {
		t.Fatalf("open = %v", errno)
	}
	var attempts []string
	for _, cut := range []struct {
		name   string
		before bool
	}{{"before the answer", false}, {"before the call reached the service", true}} {
		attempts = nil
		req := &guestpb.HomeWriteRequest{Path: "0/a.txt", Handle: h, Data: []byte("x")}
		r, errno := call(ctx, fsys, func(ctx context.Context) (*guestpb.HomeWriteReply, error) {
			md, _ := metadata.FromOutgoingContext(ctx)
			attempts = append(attempts, md.Get(OpIDKey)[0]+" "+md.Get(AttemptKey)[0])
			if len(attempts) == 1 && cut.before {
				return nil, status.Error(codes.Unavailable, "the connection dropped "+cut.name)
			}
			r, err := fsys.api.Write(ctx, req)
			if len(attempts) == 1 && err == nil {
				return nil, status.Error(codes.Unavailable, "the connection dropped "+cut.name)
			}
			return r, err
		})
		id := attempts[0][:len(attempts[0])-2]
		if errno != 0 || r.GetWritten() != 1 || len(attempts) != 2 || attempts[0] != id+" 1" || attempts[1] != id+" 2" {
			t.Errorf("a write cut %s = %v, %d written, attempts sent %q", cut.name, errno, r.GetWritten(), attempts)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "home/a.txt")); string(data) != "helloxx" {
		t.Errorf("the file = %q, want helloxx: each write ran once", data)
	}
	var below []string
	if _, errno := call(ctx, fsys, func(ctx context.Context) (*guestpb.HomeErrnoReply, error) {
		md, _ := metadata.FromOutgoingContext(ctx)
		below = append(below, md.Get(OpIDKey)[0]+" "+md.Get(DoneBelowKey)[0])
		return fsys.api.Fsync(ctx, &guestpb.HomeHandleRequest{Path: "0/a.txt", Handle: h})
	}); errno != 0 || len(below) != 1 || below[0] != o.boot+"-4 4" {
		t.Errorf("fsync = %v, id and done-below sent %q, want %q", errno, below, o.boot+"-4 4")
	}
}

// A repeat that finds no kept result, as after a restart of the service,
// runs again only when a second run leaves what one run leaves.
func TestRepeatWithoutAResultRunsOnlyWhatGivesTheSameResultTwice(t *testing.T) {
	size, mode, mtime := uint64(3), uint32(0o600), int64(1)
	for _, c := range []struct {
		method string
		req    any
		runs   bool
	}{
		{"Read", &guestpb.HomeReadRequest{Path: "0/a", Handle: handle(1, unix.O_RDONLY)}, true},
		{"Write", &guestpb.HomeWriteRequest{Path: "0/a", Handle: handle(1, unix.O_WRONLY), Data: []byte("x")}, true},
		{"Open", &guestpb.HomeOpenRequest{Path: "0/a", Handle: handle(1, unix.O_RDONLY)}, true},
		{"Open", &guestpb.HomeOpenRequest{Path: "0/a", Handle: handle(1, unix.O_WRONLY|unix.O_CREAT|unix.O_TRUNC), Create: true}, true},
		{"Setattr", &guestpb.HomeSetattrRequest{Path: "0/a", Size: &size}, true},
		{"Setattr", &guestpb.HomeSetattrRequest{Path: "0/a", MtimeNs: &mtime}, true},
		{"Setattr", &guestpb.HomeSetattrRequest{Path: "0/a", AtimeNow: true, MtimeNow: true}, true},
		{"Fsync", &guestpb.HomeHandleRequest{Path: "0/a", Handle: handle(1, unix.O_WRONLY)}, true},
		{"Release", &guestpb.HomeHandleRequest{Handle: handle(1, unix.O_WRONLY)}, true},
		{"Write", &guestpb.HomeWriteRequest{Path: "0/a", Handle: handle(1, unix.O_WRONLY|unix.O_APPEND), Data: []byte("x")}, false},
		{"Open", &guestpb.HomeOpenRequest{Path: "0/a", Handle: handle(1, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL), Create: true}, false},
		{"Open", &guestpb.HomeOpenRequest{Path: "0/a", Handle: handle(1, unix.O_WRONLY|unix.O_APPEND)}, false},
		{"Setattr", &guestpb.HomeSetattrRequest{Path: "0/a", Mode: &mode}, false},
		{"Mknod", &guestpb.HomeMknodRequest{Path: "0/d", Mode: unix.S_IFDIR | 0o755}, false},
		{"Mknod", &guestpb.HomeMknodRequest{Path: "0/f", Mode: unix.S_IFREG | 0o644}, false},
		{"Symlink", &guestpb.HomeSymlinkRequest{Path: "0/l", Target: []byte("a")}, false},
		{"Link", &guestpb.HomeLinkRequest{Path: "0/a", NewPath: "0/b"}, false},
		{"Remove", &guestpb.HomeRemoveRequest{Path: "0/a"}, false},
		{"Remove", &guestpb.HomeRemoveRequest{Path: "0/d", Dir: true}, false},
		{"Rename", &guestpb.HomeRenameRequest{Path: "0/a", NewPath: "0/b"}, false},
		{"Getlk", &guestpb.HomeLockRequest{Handle: handle(1, unix.O_RDWR), Owner: 1, Type: unix.F_WRLCK, End: offsetMax}, true},
		{"Lock", &guestpb.HomeLockRequest{Handle: handle(1, unix.O_RDWR), Owner: 1, Type: unix.F_WRLCK, End: offsetMax}, false},
		{"Lock", &guestpb.HomeLockRequest{Handle: handle(1, unix.O_RDWR), Owner: 1, Type: unix.F_UNLCK, End: offsetMax}, false},
		{"Lock", &guestpb.HomeLockRequest{Handle: handle(1, unix.O_RDWR), Flock: true, Type: unix.F_WRLCK}, false},
		{"Lock", &guestpb.HomeLockRequest{Handle: handle(1, unix.O_RDWR), Flock: true, Type: unix.F_UNLCK}, false},
		{"LockRelease", &guestpb.HomeLockRequest{Handle: handle(1, unix.O_RDWR), Owner: 1}, false},
	} {
		runs := 0
		handler := func(context.Context, any) (any, error) { runs++; return &guestpb.HomeErrnoReply{}, nil }
		info := &grpc.UnaryServerInfo{FullMethod: "/guestpb.Home/" + c.method}
		for attempt, k := range []*kept{newKept(), newKept()} {
			ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs(OpIDKey, "00000000000000b1-7", AttemptKey, strconv.Itoa(attempt+1), DoneBelowKey, "7"))
			if _, err := k.intercept(ctx, c.req, info, handler); err != nil && (attempt == 0 || c.runs || !lost(err)) {
				t.Errorf("%s %v attempt %d: %v", c.method, c.req, attempt+1, err)
			}
		}
		if want := map[bool]int{true: 2, false: 1}[c.runs]; runs != want {
			t.Errorf("%s %v: ran %d times across a restart of the service, want %d", c.method, c.req, runs, want)
		}
	}
}

func TestLateReleaseDoesNotLoseAnUnseenRepeat(t *testing.T) {
	k := newKept()
	for n := uint64(3); n <= maxKept+3; n++ {
		if _, run := k.admit(operation{n: n, below: 2, attempt: 1}, n, true, false, 0); !run {
			t.Fatalf("operation %d refused", n)
		}
	}
	if _, run := k.admit(operation{n: 1, below: 1, attempt: 1}, 1, true, true, 0); !run {
		t.Fatal("late release refused")
	}
	if _, run := k.admit(operation{n: 2, below: 2, attempt: 2}, 2, true, false, 0); !run {
		t.Fatal("lost operation 2 although its first attempt never arrived")
	}
}
