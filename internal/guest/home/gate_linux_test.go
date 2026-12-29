package home

import (
	"context"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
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

// stamp is the LocksKey value naming generation gen of the case's run of
// the service.
func (c *leaseCase) stamp(gen uint64) []string {
	return []string{c.k.service + "." + strconv.FormatUint(gen, 10)}
}

func refused(err error) bool { return status.Code(err) == codes.FailedPrecondition }

// tree is every name under dir with its mode, and a regular file's data
// or a symlink's target.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		var data []byte
		switch {
		case info.Mode().IsRegular():
			data, err = os.ReadFile(p)
		case info.Mode()&fs.ModeSymlink != 0:
			var target string
			target, err = os.Readlink(p)
			data = []byte(target)
		}
		files[p] = info.Mode().String() + " " + string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// gatedCalls changes something through every method the gate checks,
// each with the case's handle on 0/a.txt where it takes one.
func gatedCalls(c *leaseCase) map[string]any {
	size, mode := uint64(0), uint32(0o644)
	return map[string]any{
		"Write":    &guestpb.HomeWriteRequest{Path: "0/a.txt", Handle: c.f.h, Data: []byte("stale")},
		"WriteCut": writeCut{&guestpb.HomeWriteRequest{Path: "0/a.txt", Handle: c.f.h, Data: []byte("stale")}},
		"Setattr":  &guestpb.HomeSetattrRequest{Path: "0/a.txt", Handle: c.f.h, Size: &size, Mode: &mode},
		"Open":     &guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: handle(5, unix.O_RDWR|unix.O_TRUNC)},
		"Rename":   &guestpb.HomeRenameRequest{Path: "0/a.txt", NewPath: "0/b.txt"},
		"Remove":   &guestpb.HomeRemoveRequest{Path: "0/a.txt"},
		"Link":     &guestpb.HomeLinkRequest{Path: "0/a.txt", NewPath: "0/c.txt"},
		"Mknod":    &guestpb.HomeMknodRequest{Path: "0/d", Mode: unix.S_IFDIR | 0o755},
		"Symlink":  &guestpb.HomeSymlinkRequest{Path: "0/e", Target: []byte("a.txt")},
		"Fsync":    fsync{&guestpb.HomeHandleRequest{Path: "0/a.txt", Handle: c.f.h}},
		"Release":  &guestpb.HomeHandleRequest{Path: "0/a.txt", Handle: c.f.h},
	}
}

// The gate checks every kept call but the lock calls.
func TestGateChecksEveryCallThatChangesAFile(t *testing.T) {
	var gated []string
	for m := range mutating {
		if !lockCalls[m] {
			gated = append(gated, m)
		}
	}
	if want := slices.Sorted(maps.Keys(gatedCalls(newLeaseCase(t)))); !slices.Equal(slices.Sorted(slices.Values(gated)), want) {
		t.Errorf("the gate checks %v, want %v", slices.Sorted(slices.Values(gated)), want)
	}
}

// After a lapse, while another VM holds the lock, a call stamped with the
// lapsed generation, another run of the service or a stamp not in the
// current form is refused before it runs: no file changes, the handle
// stays, and nothing is kept.
func TestStaleStampChangesNoFile(t *testing.T) {
	for _, tc := range []struct {
		name  string
		locks func(c *leaseCase) []string
	}{
		{"the lapsed generation", func(c *leaseCase) []string { return c.stamp(1) }},
		{"another run", func(*leaseCase) []string { return []string{"AAAAAAAAAAAAAAAAAAAAAAAAAA.2"} }},
		{"a padded generation", func(c *leaseCase) []string { return []string{c.k.service + ".02"} }},
		{"no generation", func(c *leaseCase) []string { return []string{c.k.service} }},
		{"an empty stamp", func(*leaseCase) []string { return []string{""} }},
		{"two stamps", func(c *leaseCase) []string { return append(c.stamp(2), c.stamp(2)...) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newLeaseCase(t)
			c.hold()
			leaseTicks(c.s, lapseTicks)
			if rng, fl := c.othersTake(); !rng || !fl {
				t.Fatalf("after the lapse the other VM took the range %v, the flock %v; want both", rng, fl)
			}
			if errno := lock(t, c.other, c.peer.whole(9, unix.F_WRLCK)); errno != 0 {
				t.Fatal(errno)
			}
			home := c.s.shares[0].Source
			before, handles, kept, below, runs := tree(t, home), len(c.s.handles), len(c.k.lockTable.results), c.k.lockTable.below, c.runs
			c.locks = tc.locks(c)
			for method, req := range gatedCalls(c) {
				c.n++
				if _, err := c.do(lockBoot, c.n, c.n, 1, req); !refused(err) {
					t.Errorf("%s = %v, want FailedPrecondition", method, err)
				}
			}
			if after := tree(t, home); !maps.Equal(after, before) || c.runs != runs {
				t.Errorf("the refused calls ran %d times and changed the home from %v to %v; want neither", c.runs-runs, before, after)
			}
			if len(c.s.handles) != handles || len(c.k.lockTable.results) != kept || c.k.lockTable.below != below {
				t.Errorf("after the refused calls: %d handles, %d kept results, done-below %d; want %d, %d, %d",
					len(c.s.handles), len(c.k.lockTable.results), c.k.lockTable.below, handles, kept, below)
			}
		})
	}
}

// The rule table: only a call that changes a file meets the gate, and only
// a stamp other than the current one is refused. An unstamped call runs as
// before any lock was taken.
func TestStampRules(t *testing.T) {
	c := newLeaseCase(t)
	c.hold()
	leaseTicks(c.s, lapseTicks)
	stamps := map[string][]string{
		"none": nil, "current": c.stamp(2), "the lapsed generation": c.stamp(1),
		"another run": {"AAAAAAAAAAAAAAAAAAAAAAAAAA.2"}, "malformed": {c.k.service + ".2 "},
	}
	calls := map[string]any{
		"a lock call":  c.f.span(3, unix.F_RDLCK, 5, 5),
		"a gated call": &guestpb.HomeWriteRequest{Path: "0/a.txt", Handle: c.f.h, Data: []byte("x")},
		"a read":       &guestpb.HomeReadRequest{Path: "0/a.txt", Handle: c.f.h, Size: 5},
	}
	for stamp, locks := range stamps {
		for call, req := range calls {
			c.locks = locks
			runs := c.runs
			c.n++
			_, err := c.do(lockBoot, c.n, c.n, 1, req)
			wantRefused := call == "a gated call" && stamp != "none" && stamp != "current"
			if refused(err) != wantRefused || !wantRefused && (err != nil || c.runs != runs+1) {
				t.Errorf("stamp %s, %s: %v, ran %v; want refused %v", stamp, call, err, c.runs != runs, wantRefused)
			}
		}
	}
}

// A refused call takes no operation's place: done-below it carried is not
// followed, so an earlier kept result still answers its repeat, and its
// own repeat under the current stamp runs once, as a call that never
// reached the service does.
func TestRefusedCallLeavesItsOperation(t *testing.T) {
	c := newLeaseCase(t)
	c.heard = c.k.service
	c.hold()
	c.locks = c.stamp(1)
	write := &guestpb.HomeWriteRequest{Path: "0/a.txt", Handle: c.f.h, Data: []byte("W")}
	c.n++
	wrote := c.n
	if errno := c.errno(lockBoot, wrote, wrote, 1, write); errno != 0 {
		t.Fatal(errno)
	}
	leaseTicks(c.s, lapseTicks)
	rename := &guestpb.HomeRenameRequest{Path: "0/a.txt", NewPath: "0/b.txt"}
	if _, err := c.do(lockBoot, wrote+1, wrote+2, 1, rename); !refused(err) {
		t.Fatalf("the stale rename = %v, want FailedPrecondition", err)
	}
	c.locks = c.stamp(2)
	runs := c.runs
	if errno := c.errno(lockBoot, wrote, wrote, 2, write); errno != 0 || c.runs != runs {
		t.Errorf("the write's repeat = %v, ran again %v; want its kept answer", errno, c.runs != runs)
	}
	if errno := c.errno(lockBoot, wrote+1, wrote, 2, rename); errno != 0 || c.runs != runs+1 {
		t.Errorf("the rename's repeat under the new stamp = %v after %d runs, want 0 after one", errno, c.runs-runs)
	}
	if _, err := os.Stat(filepath.Join(c.s.shares[0].Source, "b.txt")); err != nil {
		t.Error(err)
	}
}

// untilBlocked returns once a goroutine inside fn waits for an RWMutex:
// for its write side when write is set, otherwise its read side.
func untilBlocked(t *testing.T, fn string, write bool) {
	t.Helper()
	wait := "sync.runtime_SemacquireRWMutexR("
	if write {
		wait = "sync.runtime_SemacquireRWMutex("
	}
	buf := make([]byte, 1<<20)
	for deadline := time.Now().Add(30 * time.Second); ; {
		for g := range strings.SplitSeq(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
			if strings.Contains(g, wait) && strings.Contains(g, fn) {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no goroutine in %s waits for the lock after 30s", fn)
		}
		runtime.Gosched()
	}
}

func (c *leaseCase) writeInFlight(data string) func() error {
	return c.inFlight(&guestpb.HomeWriteRequest{Path: "0/a.txt", Handle: c.f.h, Data: []byte(data)})
}

// inFlight starts req stamped with generation 1 and returns once its
// handler is entered, with a func that lets it go on and returns its
// error. Later calls of c enter their handlers at once.
func (c *leaseCase) inFlight(req any) func() error {
	entered, goOn, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	var first atomic.Bool
	c.enter = func() {
		if first.CompareAndSwap(false, true) {
			close(entered)
			<-goOn
		}
	}
	c.locks = c.stamp(1)
	c.n++
	go func(n uint64) {
		_, err := c.do(lockBoot, n, n, 1, req)
		done <- err
	}(c.n)
	<-entered
	return func() error { close(goOn); return <-done }
}

// lapseWaiting counts the tick that lapses the lease and returns once it
// waits for the calls in flight; the channel closes when the tick returns.
// The tick reads the clock as a tick a leaseTick after the last, or, with
// times, reads each of them in turn and then the last again.
func (c *leaseCase) lapseWaiting(times ...time.Time) <-chan struct{} {
	if len(times) == 0 {
		times = []time.Time{lastTick(c.s).Add(leaseTick)}
	}
	next := 0
	now := func() time.Time {
		at := times[min(next, len(times)-1)]
		next++
		return at
	}
	lapsed := make(chan struct{})
	go func() { runLease(c.s, 1, now); close(lapsed) }()
	untilBlocked(c.t, "(*server).tick", true)
	return lapsed
}

func (c *leaseCase) lockGen() uint64 {
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	return c.s.lockGen
}

// A Write the gate let through before the lapse ends before anyone sees
// the lapse: the other VM cannot take the lock while it runs, and the
// VM's unstamped calls go on meanwhile. A stamped call that arrives while
// the lapse waits waits behind it and meets the new generation, so a
// stream of them cannot hold the lapse off.
func TestLapseWaitsForAWriteInFlight(t *testing.T) {
	c := newLeaseCase(t)
	c.hold()
	leaseTicks(c.s, lapseTicks-1)
	finish := c.writeInFlight("first")
	lapsed := c.lapseWaiting()
	if rng, fl := c.othersTake(); rng || fl || c.lockGen() != 1 {
		t.Fatalf("while the write runs the other VM took the range %v, the flock %v, under generation %d; want neither, under 1", rng, fl, c.lockGen())
	}
	c.locks = nil
	c.n++
	if errno := c.errno(lockBoot, c.n, c.n, 1, &guestpb.HomeReadRequest{Path: "0/a.txt", Handle: c.f.h, Size: 5}); errno != 0 {
		t.Fatalf("an unstamped read while the lapse waits = %v", errno)
	}
	c.locks = c.stamp(1)
	c.n++
	later := make(chan error, 1)
	go func(n uint64) {
		_, err := c.do(lockBoot, n, n, 1, &guestpb.HomeWriteRequest{Path: "0/a.txt", Handle: c.f.h, Data: []byte("later")})
		later <- err
	}(c.n)
	untilBlocked(t, "(*server).gate", false)
	if err := finish(); err != nil {
		t.Fatalf("the write in flight = %v", err)
	}
	<-lapsed
	if err := <-later; !refused(err) {
		t.Errorf("the write that arrived while the lapse waited = %v, want FailedPrecondition", err)
	}
	if rng, fl := c.othersTake(); !rng || !fl {
		t.Errorf("after the write the other VM took the range %v, the flock %v; want both", rng, fl)
	}
	if data, _ := os.ReadFile(filepath.Join(c.s.shares[0].Source, "a.txt")); string(data) != "first" {
		t.Errorf("a.txt = %q, want first", data)
	}
}

// A lock call is not gated, so a renewal while the lapse waits runs, and
// the lapse, finding the guest heard from, does not come.
func TestRenewalWhileTheLapseWaitsKeepsTheLocks(t *testing.T) {
	c := newLeaseCase(t)
	c.hold()
	leaseTicks(c.s, lapseTicks-1)
	finish := c.writeInFlight("first")
	lapsed := c.lapseWaiting()
	if errno, gen, _ := c.call(&guestpb.HomeLockRenewRequest{}); errno != 0 || gen != 1 {
		t.Fatalf("the renewal = %v under generation %d, want 0 under 1", errno, gen)
	}
	if err := finish(); err != nil {
		t.Fatal(err)
	}
	<-lapsed
	if rng, fl := c.othersTake(); rng || fl || c.lockGen() != 1 {
		t.Errorf("the other VM took the range %v, the flock %v, under generation %d; want neither, under 1", rng, fl, c.lockGen())
	}
}

// A take answered before a lapse and repeated after it gets its first
// answer, 0 under generation 1, though the lock is gone; the guest's next
// write under that generation is refused, and its next renewal tells it of
// generation 2.
func TestReplayedTakeAfterTheLapseWritesNothing(t *testing.T) {
	c := newLeaseCase(t)
	take := c.f.span(1, unix.F_WRLCK, 0, 0)
	c.n++
	first, err := c.do(lockBoot, c.n, c.n, 1, take)
	if errno := errnoOfReply(t, first, err); errno != 0 {
		t.Fatalf("the take = %v", errno)
	}
	leaseTicks(c.s, lapseTicks)
	if rng, _ := c.othersTake(); !rng {
		t.Fatal("after the lapse the other VM could not take the range")
	}
	again, err := c.do(lockBoot, c.n, c.n, 2, take)
	if a, f := again.(*guestpb.HomeErrnoReply), first.(*guestpb.HomeErrnoReply); err != nil || a.GetErrno() != 0 || a.GetLockGen() != 1 || a.GetLockSeq() != f.GetLockSeq() {
		t.Fatalf("the replayed take = %v, %v; want its first answer %v", again, err, first)
	}
	c.locks = c.stamp(1)
	c.n++
	if _, err := c.do(lockBoot, c.n, c.n, 1, &guestpb.HomeWriteRequest{Path: "0/a.txt", Handle: c.f.h, Data: []byte("stale")}); !refused(err) {
		t.Errorf("a write under the replayed take = %v, want FailedPrecondition", err)
	}
	if data, _ := os.ReadFile(filepath.Join(c.s.shares[0].Source, "a.txt")); string(data) != "hello" {
		t.Errorf("a.txt = %q, want hello", data)
	}
	if errno, gen, _ := c.call(&guestpb.HomeLockRenewRequest{}); errno != 0 || gen != 2 {
		t.Errorf("the renewal = %v under generation %d, want 0 under 2", errno, gen)
	}
}

// Over a connection, the refusal is FailedPrecondition with the current
// stamp and the run in its header, and a call with that stamp runs.
func TestRefusalNamesTheCurrentStamp(t *testing.T) {
	dir, _ := lockDir(t)
	s := lockVM(t, dir)
	api := served(t, s)
	h := handle(1, unix.O_RDWR)
	var md metadata.MD
	if r, err := api.Open(t.Context(), &guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: h}, grpc.Header(&md)); err != nil || r.GetErrno() != 0 {
		t.Fatal(r, err)
	}
	service := md.Get(ServiceKey)[0]
	if errno, err := lockBy(t.Context(), api, lockFile{h}.span(1, unix.F_WRLCK, 0, 0)); errno != 0 || err != nil {
		t.Fatal(errno, err)
	}
	leaseTicks(s, lapseTicks)
	write := &guestpb.HomeWriteRequest{Path: "0/a.txt", Handle: h, Data: []byte("x")}
	md = nil
	_, err := api.Write(metadata.AppendToOutgoingContext(t.Context(), LocksKey, service+".1"), write, grpc.Header(&md))
	if current := service + ".2"; !refused(err) || !slices.Equal(md.Get(LocksKey), []string{current}) || !slices.Equal(md.Get(ServiceKey), []string{service}) {
		t.Fatalf("the stale write = %v with header %v; want FailedPrecondition with %s %s and %s %s", err, md, LocksKey, current, ServiceKey, service)
	}
	if r, err := api.Write(metadata.AppendToOutgoingContext(t.Context(), LocksKey, service+".2"), write); err != nil || r.GetWritten() != 1 {
		t.Errorf("the write under the current stamp = %v, %v; want 1 byte written", r, err)
	}
}

// A stamped call whose caller gave up while it waited behind a lapse does
// not run. Here a renewal reaches the service while the lapse waits for a
// slow Fsync, so the lapse does not come and the Rename's stamp stays
// current, but the Rename's context ended first.
func TestCallGivenUpBehindALapseDoesNotRun(t *testing.T) {
	c := newLeaseCase(t)
	c.hold()
	leaseTicks(c.s, lapseTicks-1)
	finish := c.inFlight(fsync{&guestpb.HomeHandleRequest{Path: "0/a.txt", Handle: c.f.h}})
	lapsed := c.lapseWaiting()
	ctx, cancel := context.WithCancel(t.Context())
	c.n++
	renamed := make(chan error, 1)
	go func(n uint64) {
		_, err := c.doIn(ctx, 0, lockBoot, n, n, 1, &guestpb.HomeRenameRequest{Path: "0/a.txt", NewPath: "0/b.txt"})
		renamed <- err
	}(c.n)
	untilBlocked(t, "(*server).gate", false)
	if errno, gen, _ := c.call(&guestpb.HomeLockRenewRequest{}); errno != 0 || gen != 1 {
		t.Fatalf("the renewal = %v under generation %d, want 0 under 1", errno, gen)
	}
	cancel()
	if err := finish(); err != nil {
		t.Fatalf("the fsync = %v", err)
	}
	<-lapsed
	if err := <-renamed; status.Code(err) != codes.Canceled {
		t.Errorf("the rename given up behind the lapse = %v, want Canceled", err)
	}
	if _, err := os.Stat(filepath.Join(c.s.shares[0].Source, "a.txt")); err != nil || c.lockGen() != 1 {
		t.Errorf("after the rename: a.txt %v, generation %d; want a.txt under 1", err, c.lockGen())
	}
}

// A monitor frozen while the lapse waits for a call in flight has stalled:
// the lapse does not come at the thaw, and the guest has
// LockRenewInterval from then to renew.
func TestFreezeWhileTheLapseWaitsLeavesTheGuestARenewal(t *testing.T) {
	c := newLeaseCase(t)
	c.hold()
	leaseTicks(c.s, lapseTicks-1)
	finish := c.writeInFlight("first")
	due := lastTick(c.s).Add(leaseTick)
	lapsed := c.lapseWaiting(due, due.Add(time.Minute))
	if err := finish(); err != nil {
		t.Fatalf("the write = %v", err)
	}
	<-lapsed
	if rng, fl := c.othersTake(); rng || fl || c.lockGen() != 1 {
		t.Fatalf("at the thaw the other VM took the range %v, the flock %v, under generation %d; want neither, under 1", rng, fl, c.lockGen())
	}
	leaseTicks(c.s, int(LockRenewInterval/leaseTick)-1)
	if rng, fl := c.othersTake(); rng || fl {
		t.Fatalf("within %v of the thaw the other VM took the range %v, the flock %v; want neither", LockRenewInterval, rng, fl)
	}
	leaseTicks(c.s, 1)
	if rng, fl := c.othersTake(); !rng || !fl {
		t.Errorf("%v after the thaw the other VM took the range %v, the flock %v; want both", LockRenewInterval, rng, fl)
	}
}

// Serve checks the stamp before kept: a refused Rename keeps nothing, so
// its repeat under the current stamp runs. Were the gate inside kept, the
// repeat would get the kept refusal for ever.
func TestServeGatesBeforeKept(t *testing.T) {
	dir, _ := fixture(t)
	l, err := net.Listen("unix", filepath.Join(t.TempDir(), "home.sock"))
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() {
		served <- Serve(l, Config{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Shares: []Share{{Source: filepath.Join(dir, "home")}}}, Reserve{MinFree: -1}, "")
	}()
	t.Cleanup(func() { _ = l.Close(); <-served })
	conn, err := grpc.NewClient("unix://"+l.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	api := guestpb.NewHomeClient(conn)
	op := func(n, attempt int, heard string, locks ...string) context.Context {
		md := metadata.Pairs(OpIDKey, lockBoot+"-"+strconv.Itoa(n), AttemptKey, strconv.Itoa(attempt), DoneBelowKey, "1", ServiceKey, heard)
		for _, v := range locks {
			md.Append(LocksKey, v)
		}
		return metadata.NewOutgoingContext(t.Context(), md)
	}
	var md metadata.MD
	if _, err = api.Statfs(op(1, 1, ""), &guestpb.HomeNodeRequest{}, grpc.Header(&md)); err != nil {
		t.Fatal(err)
	}
	service := md.Get(ServiceKey)[0]
	rename := &guestpb.HomeRenameRequest{Path: "0/a.txt", NewPath: "0/b.txt"}
	md = nil
	if _, err = api.Rename(op(2, 1, service, "AAAAAAAAAAAAAAAAAAAAAAAAAA.1"), rename, grpc.Header(&md)); !refused(err) {
		t.Fatalf("the rename stamped with another run = %v, want FailedPrecondition", err)
	}
	r, err := api.Rename(op(2, 2, service, md.Get(LocksKey)...), rename)
	if err != nil || r.GetErrno() != 0 {
		t.Fatalf("the rename's repeat under the current stamp = %v, %v; want it run", r, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "home/b.txt")); err != nil {
		t.Error(err)
	}
}
