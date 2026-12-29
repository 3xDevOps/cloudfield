package home

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// The pull request's table has one test per cell: who calls (the lock
// boot, another boot, a call without operation metadata) and what (lock
// calls, other calls). Every call goes through the service's interceptor.
const lockBoot, otherBoot = "00000000000000a1", "00000000000000b2"

type bootCase struct {
	*keptCall
	f     lockFile
	other *server
	peer  lockFile
	home  string
}

func newBootCase(t *testing.T) *bootCase {
	t.Helper()
	dir, _ := lockDir(t)
	c := &bootCase{keptCall: &keptCall{t: t, s: lockVM(t, dir), k: newKept()}, f: lockFile{handle(1, unix.O_RDWR)}, other: lockVM(t, dir), home: filepath.Join(dir, "home")}
	c.peer = openToLock(t, c.other, 1, "0/a.txt", unix.O_RDWR)
	return c
}

func (c *bootCase) want(boot string, n uint64, attempt int, req any, want syscall.Errno) {
	c.t.Helper()
	if errno := c.errno(boot, n, 1, attempt, req); errno != want {
		c.t.Fatalf("%T of boot %q, operation %d attempt %d = %v, want %v", req, boot, n, attempt, errno, want)
	}
}

// held reports whether another VM's write lock on byte 0 is refused.
func (c *bootCase) held() bool {
	r, _ := c.other.Getlk(c.t.Context(), c.peer.span(9, unix.F_WRLCK, 0, 0))
	return r.GetType() != unix.F_UNLCK
}

func (c *bootCase) open(boot string, n uint64) {
	c.t.Helper()
	c.want(boot, n, 1, &guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: c.f.h}, 0)
}

// A lock call of the lock boot whose answer was lost is answered from its
// first run after another boot's call reset the other results, so a take
// never lands again after the owner's newer unlock.
func TestLockBootsLockCallsKeepTheirResults(t *testing.T) {
	c := newBootCase(t)
	c.heard = c.k.service
	c.open(lockBoot, 1)
	c.want(lockBoot, 2, 1, c.f.span(1, unix.F_WRLCK, 0, 0), 0)
	c.want(lockBoot, 3, 1, c.f.span(1, unix.F_UNLCK, 0, 0), 0)
	c.want(otherBoot, 1, 1, &guestpb.HomeRenameRequest{Path: "0/a.txt", NewPath: "0/b.txt"}, 0)
	runs := c.runs
	c.want(lockBoot, 2, 2, c.f.span(1, unix.F_WRLCK, 0, 0), 0)
	if c.runs != runs || c.held() {
		t.Errorf("the lost take's repeat ran again %v, byte 0 held %v; want neither", c.runs != runs, c.held())
	}
}

// Another boot's lock calls are refused before they reach the lock table or
// the kept results.
func TestOtherBootsLockCallsAreRefused(t *testing.T) {
	c := newBootCase(t)
	c.open(lockBoot, 1)
	c.want(lockBoot, 2, 1, c.f.span(1, unix.F_WRLCK, 0, 0), 0)
	for i, req := range []any{c.f.span(2, unix.F_WRLCK, 5, 5), getlk{c.f.span(2, unix.F_WRLCK, 0, 0)}, lockRelease{c.f.whole(1, unix.F_UNLCK)}} {
		c.want(otherBoot, uint64(i+1), 1, req, unix.ENOLCK)
	}
	runs := c.runs
	c.want(lockBoot, 1, 2, &guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: c.f.h}, 0)
	if l := &c.s.locks; c.runs != runs || !c.held() || l.ranges != 1 {
		t.Errorf("after the refused calls: the lock boot's repeat ran again %v, byte 0 held %v, %d ranges; want false, true, 1", c.runs != runs, c.held(), l.ranges)
	}
}

// A lock call without operation metadata is refused, before and after a
// boot claims the locks.
func TestUnstampedLockCallsAreRefused(t *testing.T) {
	c := newBootCase(t)
	c.open(lockBoot, 1)
	for _, claimed := range []bool{false, true} {
		if claimed {
			c.want(lockBoot, 2, 1, c.f.span(1, unix.F_WRLCK, 0, 0), 0)
		}
		for _, req := range []any{c.f.span(2, unix.F_WRLCK, 5, 5), getlk{c.f.span(2, unix.F_WRLCK, 5, 5)}, lockRelease{c.f.whole(1, unix.F_UNLCK)}} {
			c.want("", 0, 1, req, unix.ENOLCK)
		}
	}
	if l := &c.s.locks; !c.held() || l.ranges != 1 {
		t.Errorf("after the refused calls byte 0 held %v with %d ranges; want true, 1", c.held(), l.ranges)
	}
}

// The lock boot's other calls run as on main: an Open it sends that gives
// a handle id another file ends the locks taken through the old one.
func TestLockBootsOtherCallsRunAsBefore(t *testing.T) {
	c := newBootCase(t)
	c.open(lockBoot, 1)
	c.want(lockBoot, 2, 1, c.f.span(1, unix.F_WRLCK, 0, 0), 0)
	c.open(lockBoot, 3)
	if c.held() {
		t.Error("the lock taken through the replaced open file is held")
	}
}

// Other boots' other calls run as on main, for any handle id, and share
// main's kept results, which a call of a third boot resets.
func TestOtherBootsOtherCallsRunAsBefore(t *testing.T) {
	c := newBootCase(t)
	c.open(lockBoot, 1)
	c.want(lockBoot, 2, 1, c.f.span(1, unix.F_WRLCK, 0, 0), 0)
	c.open(otherBoot, 1)
	if c.held() {
		t.Error("another boot's Open of the lock boot's handle id left the old file's lock held")
	}
	rename := &guestpb.HomeRenameRequest{Path: "0/a.txt", NewPath: "0/c.txt"}
	c.want(otherBoot, 2, 1, rename, 0)
	c.want("00000000000000c3", 1, 1, &guestpb.HomeOpenRequest{Path: "0/c.txt", Handle: handle(2, unix.O_RDONLY)}, 0)
	if _, err := c.do(otherBoot, 2, 1, 2, rename); !lost(err) {
		t.Errorf("a repeat of another boot's Rename after a third boot's call = %v, want it refused as on main", err)
	}
}

// The lock boot's calls reset the other boots' kept results as any other
// boot's call does on main: another boot's lost Open, repeated after the
// lock boot gave its handle id another file, opens its file again.
func TestLockBootsCallsResetOtherBootsResults(t *testing.T) {
	c := newBootCase(t)
	c.heard = c.k.service
	c.want(lockBoot, 1, 1, c.f.span(1, unix.F_WRLCK, 0, 0), unix.EBADFD)
	h := handle(5, unix.O_RDWR)
	open := &guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: h}
	c.want(otherBoot, 1, 1, open, 0)
	c.want(lockBoot, 2, 1, &guestpb.HomeOpenRequest{Path: "0/dir/login.json", Handle: h}, 0)
	c.want(otherBoot, 1, 2, open, 0)
	c.want(otherBoot, 2, 1, &guestpb.HomeWriteRequest{Path: "0/a.txt", Handle: h, Data: []byte("Z")}, 0)
	a, _ := os.ReadFile(filepath.Join(c.home, "a.txt"))
	login, _ := os.ReadFile(filepath.Join(c.home, "dir/login.json"))
	if string(a) != "Zello" || string(login) != "token-1" {
		t.Errorf("after the repeated Open and a Write: a.txt %q, login.json %q; want \"Zello\", \"token-1\"", a, login)
	}
}

// Another boot's call does not let the lock boot's lost append run again.
func TestLockBootsAppendRunsOnce(t *testing.T) {
	c := newBootCase(t)
	c.heard = c.k.service
	c.want(lockBoot, 1, 1, c.f.span(1, unix.F_WRLCK, 0, 0), unix.EBADFD)
	h := handle(1, unix.O_WRONLY|unix.O_APPEND)
	c.want(lockBoot, 2, 1, &guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: h}, 0)
	write := &guestpb.HomeWriteRequest{Path: "0/a.txt", Handle: h, Data: []byte("X")}
	c.want(lockBoot, 3, 1, write, 0)
	c.want(otherBoot, 1, 1, &guestpb.HomeRenameRequest{Path: "0/a.txt", NewPath: "0/a.txt"}, 0)
	runs := c.runs
	c.want(lockBoot, 3, 2, write, 0)
	if c.runs != runs {
		t.Error("the lock boot's lost append ran again after another boot's call")
	}
}

// The lock boot keeps one history for all its calls: a first Lock read late
// from a connection older than one its other calls came on is stale, as on
// main.
func TestLockBootsDelayedFirstLockIsStale(t *testing.T) {
	c := newBootCase(t)
	c.conn = 2
	c.open(lockBoot, 1)
	c.conn = 1
	if _, err := c.do(lockBoot, 2, 1, 1, c.f.span(1, unix.F_WRLCK, 0, 0)); !lost(err) || c.held() {
		t.Errorf("a first Lock from an older connection = %v, byte 0 held %v; want it refused", err, c.held())
	}
}

// A call repeating the id of a kept lock call with another request is
// refused, as on main.
func TestLockBootsChangedRepeatIsRefused(t *testing.T) {
	c := newBootCase(t)
	c.heard = c.k.service
	c.open(lockBoot, 1)
	c.want(lockBoot, 2, 1, c.f.span(1, unix.F_WRLCK, 0, 0), 0)
	write := &guestpb.HomeWriteRequest{Path: "0/a.txt", Handle: c.f.h, Data: []byte("X")}
	if _, err := c.do(lockBoot, 2, 1, 2, write); !lost(err) {
		t.Errorf("a Write repeating a Lock's id = %v, want it refused", err)
	}
}

// The lock boot's lock calls and other calls share one bound of kept
// results, as on main.
func TestLockBootsCallsShareOneBound(t *testing.T) {
	c := newBootCase(t)
	c.heard = c.k.service
	c.want(lockBoot, 1, 1, c.f.span(1, unix.F_WRLCK, 0, 0), unix.EBADFD)
	info := &grpc.UnaryServerInfo{FullMethod: "/guestpb.Home/Fsync"}
	handler := func(context.Context, any) (any, error) { return &guestpb.HomeErrnoReply{}, nil }
	call := func(n, attempt int) error {
		ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs(OpIDKey, lockBoot+"-"+strconv.Itoa(n),
			AttemptKey, strconv.Itoa(attempt), DoneBelowKey, "1", ServiceKey, c.k.service))
		_, err := c.k.intercept(ctx, &guestpb.HomeHandleRequest{}, info, handler)
		return err
	}
	for n := 2; n <= maxKept+1; n++ {
		if err := call(n, 1); err != nil {
			t.Fatal(err)
		}
	}
	if err := call(maxKept+1, 2); !lost(err) {
		t.Errorf("the repeat of the call past the bound = %v, want its result lost", err)
	}
}

// Calls without operation metadata, other than lock calls, run as on main.
func TestUnstampedOtherCallsRunAsBefore(t *testing.T) {
	c := newBootCase(t)
	c.open(lockBoot, 1)
	c.want(lockBoot, 2, 1, c.f.span(1, unix.F_WRLCK, 0, 0), 0)
	c.want("", 0, 1, &guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: c.f.h}, 0)
	if c.held() {
		t.Error("an unstamped Open of the lock boot's handle id left the old file's lock held")
	}
}
