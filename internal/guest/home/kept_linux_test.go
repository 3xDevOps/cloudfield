package home

import (
	"context"
	"net"
	"os"
	"path/filepath"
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

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// keptCall runs one call of s through k as the service does, with the
// operation's metadata unless n is 0, and counts the runs of its handler.
type keptCall struct {
	t    *testing.T
	s    *server
	k    *kept
	runs int
}

func (c *keptCall) do(boot string, n, below uint64, attempt int, req any) (any, error) {
	ctx := c.t.Context()
	if n != 0 {
		ctx = metadata.NewIncomingContext(ctx, metadata.Pairs(OpIDKey, boot+"-"+strconv.FormatUint(n, 10),
			AttemptKey, strconv.Itoa(attempt), DoneBelowKey, strconv.FormatUint(below, 10)))
	}
	var method string
	var handler grpc.UnaryHandler
	switch r := req.(type) {
	case *guestpb.HomeOpenRequest:
		method, handler = "Open", func(ctx context.Context, _ any) (any, error) { return c.s.Open(ctx, r) }
	case *guestpb.HomeWriteRequest:
		method, handler = "Write", func(ctx context.Context, _ any) (any, error) { return c.s.Write(ctx, r) }
	case *guestpb.HomeRenameRequest:
		method, handler = "Rename", func(ctx context.Context, _ any) (any, error) { return c.s.Rename(ctx, r) }
	default:
		c.t.Fatalf("no handler for %T", req)
	}
	counted := func(ctx context.Context, req any) (any, error) { c.runs++; return handler(ctx, req) }
	return c.k.intercept(ctx, req, &grpc.UnaryServerInfo{FullMethod: "/guestpb.Home/" + method}, counted)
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
	if errno := c.errno("b1", 1, 1, 1, appendTo); errno != 0 {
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
		first, err := c.do("b1", n, n, 1, step.req)
		if errnoOfReply(t, first, err) != 0 {
			t.Fatalf("%s = %v", step.name, err)
		}
		runs := c.runs
		again, err := c.do("b1", n, n, 2, step.req)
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

func TestRepeatWithoutItsResultIsRefused(t *testing.T) {
	_, s := fixture(t)
	c := &keptCall{t: t, s: s, k: newKept()}
	write := func(n uint64, data string) *guestpb.HomeWriteRequest {
		return &guestpb.HomeWriteRequest{Path: "0/a.txt", Handle: handle(n, unix.O_WRONLY), Data: []byte(data)}
	}
	if _, err := c.do("b1", 5, 5, 1, write(5, "a")); err != nil {
		t.Fatal(err)
	}
	runs := c.runs
	if _, err := c.do("b1", 6, 5, 2, write(6, "b")); !lost(err) || c.runs != runs {
		t.Errorf("a repeat of a call this service never saw, after an earlier one = %v, ran %v", err, c.runs != runs)
	}
	if _, err := c.do("b1", 5, 5, 2, write(5, "other")); !lost(err) || c.runs != runs {
		t.Errorf("a repeat that differs from the call under its number = %v, ran %v", err, c.runs != runs)
	}
	if _, err := c.do("b1", 9, 8, 1, write(9, "c")); err != nil {
		t.Fatal(err)
	}
	if _, err := c.do("b1", 5, 8, 2, write(5, "a")); !lost(err) {
		t.Errorf("a repeat below done-below = %v, want its result lost", err)
	}
	if len(c.k.results) != 1 {
		t.Errorf("%d results kept, want 1: those below done-below are dropped", len(c.k.results))
	}
}

// A local VM's service runs in its monitor, which a save and restore starts
// anew. A call cut by the save reached the earlier service, so the new one
// runs its repeat, as before operation ids: it may run twice, as on NFS.
func TestRepeatAfterASaveAndRestoreRunsAgain(t *testing.T) {
	dir, s := fixture(t)
	saved := &keptCall{t: t, s: s, k: newKept()}
	h := handle(1, unix.O_WRONLY|unix.O_APPEND)
	if errno := saved.errno("b1", 1, 1, 1, &guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: h}); errno != 0 {
		t.Fatalf("open = %v", errno)
	}
	write := &guestpb.HomeWriteRequest{Path: "0/a.txt", Handle: h, Data: []byte("x")}
	if errno := saved.errno("b1", 2, 1, 1, write); errno != 0 {
		t.Fatalf("write = %v", errno)
	}

	restored := &keptCall{t: t, s: newServer(Config{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Shares: []Share{{Source: filepath.Join(dir, "home")}}}, Reserve{MinFree: -1}), k: newKept()}
	t.Cleanup(restored.s.close)
	if errno := restored.errno("b1", 2, 2, 2, write); errno != 0 || restored.runs != 1 {
		t.Errorf("the repeat of a write cut by the save = %v, runs %d, want it run", errno, restored.runs)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "home/a.txt")); string(data) != "helloxx" {
		t.Errorf("the file = %q, want helloxx", data)
	}
	read := func(id uint64) *guestpb.HomeOpenRequest {
		return &guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: handle(id, unix.O_RDONLY)}
	}
	if errno := restored.errno("b1", 10, 3, 1, read(10)); errno != 0 {
		t.Fatal(errno)
	}
	if errno := restored.errno("b1", 3, 3, 2, read(3)); errno != 0 || restored.runs != 3 {
		t.Errorf("a repeat numbered before the new service's first call = %v, runs %d, want it run", errno, restored.runs)
	}
	if _, err := restored.do("b1", 11, 3, 2, read(11)); !lost(err) {
		t.Errorf("a repeat numbered after the new service's first call = %v, want its result lost", err)
	}
	if errno := restored.errno("b2", 1, 1, 2, read(12)); errno != 0 || len(restored.k.results) != 1 {
		t.Errorf("a new boot's first call = %v with %d results kept, want only its own", errno, len(restored.k.results))
	}
}

// Operations end in any order; done-below never passes one in flight.
func TestDoneBelowWaitsForTheOldestOperation(t *testing.T) {
	o, err := newOps()
	if err != nil {
		t.Fatal(err)
	}
	a, b, c := o.begin(), o.begin(), o.begin()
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
// one does not bring back what a higher one dropped.
func TestKeptResultsFollowTheHighestDoneBelow(t *testing.T) {
	k := newKept()
	info := &grpc.UnaryServerInfo{FullMethod: "/guestpb.Home/Fsync"}
	handler := func(context.Context, any) (any, error) { return &guestpb.HomeErrnoReply{}, nil }
	for _, op := range []struct{ n, below string }{{"1", "1"}, {"2", "1"}, {"3", "3"}, {"4", "2"}} {
		ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs(OpIDKey, "b1-"+op.n, AttemptKey, "1", DoneBelowKey, op.below))
		if _, err := k.intercept(ctx, &guestpb.HomeHandleRequest{}, info, handler); err != nil {
			t.Fatal(err)
		}
	}
	if _, one := k.results[1]; one || len(k.results) != 2 || k.below != 3 {
		t.Errorf("kept %d results below %d, want 3 and 4 below 3", len(k.results), k.below)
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
		return metadata.NewIncomingContext(t.Context(), metadata.Pairs(OpIDKey, "b1-1", AttemptKey, attempt, DoneBelowKey, "1"))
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
		ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs(OpIDKey, "b1-"+strconv.Itoa(n), AttemptKey, "1", DoneBelowKey, "1"))
		if _, err := k.intercept(ctx, &guestpb.HomeHandleRequest{}, info, handler); err != nil {
			t.Fatal(err)
		}
	}
	if len(k.results) != maxKept {
		t.Errorf("%d results kept, want %d", len(k.results), maxKept)
	}
	ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs(OpIDKey, "b1-"+strconv.Itoa(maxKept+1), AttemptKey, "2", DoneBelowKey, "1"))
	if _, err := k.intercept(ctx, &guestpb.HomeHandleRequest{}, info, handler); !lost(err) {
		t.Errorf("the repeat of a call past the bound = %v, want its result lost", err)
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
		_ = Serve(l, Config{Shares: []Share{{Source: filepath.Join(dir, "home")}}}, Reserve{MinFree: -1})
	}()
	t.Cleanup(func() { _ = l.Close() })
	conn, err := grpc.NewClient("unix://"+l.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	o, err := newOps()
	if err != nil {
		t.Fatal(err)
	}
	fsys := &filesystem{api: guestpb.NewHomeClient(conn), ops: o}
	ctx := t.Context()
	h := handle(1, unix.O_WRONLY|unix.O_APPEND)
	if _, errno := call(ctx, fsys, func(ctx context.Context) (*guestpb.HomeEntryReply, error) {
		return fsys.api.Open(ctx, &guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: h})
	}); errno != 0 {
		t.Fatalf("open = %v", errno)
	}
	req := &guestpb.HomeWriteRequest{Path: "0/a.txt", Handle: h, Data: []byte("x")}
	var attempts []string
	r, errno := call(ctx, fsys, func(ctx context.Context) (*guestpb.HomeWriteReply, error) {
		md, _ := metadata.FromOutgoingContext(ctx)
		attempts = append(attempts, md.Get(OpIDKey)[0]+" "+md.Get(AttemptKey)[0]+" "+md.Get(DoneBelowKey)[0])
		r, err := fsys.api.Write(ctx, req)
		if len(attempts) == 1 && err == nil {
			return nil, status.Error(codes.Unavailable, "the connection dropped before the answer")
		}
		return r, err
	})
	if errno != 0 || r.GetWritten() != 1 {
		t.Fatalf("write = %v, %d written", errno, r.GetWritten())
	}
	if len(attempts) != 2 || attempts[0] != o.boot+"-2 1 2" || attempts[1] != o.boot+"-2 2 2" {
		t.Errorf("id, attempt and done-below sent: %q", attempts)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "home/a.txt")); string(data) != "hellox" {
		t.Errorf("the file = %q, want hellox: the write ran once", data)
	}
}
