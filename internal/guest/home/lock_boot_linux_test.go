package home

import (
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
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
}

func newBootCase(t *testing.T) *bootCase {
	t.Helper()
	dir, _ := lockDir(t)
	c := &bootCase{keptCall: &keptCall{t: t, s: lockVM(t, dir), k: newKept()}, f: lockFile{handle(1, unix.O_RDWR)}, other: lockVM(t, dir)}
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

// Another boot's other calls run as on main, for any handle id, and reset
// the kept results of the calls other than lock calls.
func TestOtherBootsOtherCallsRunAsBefore(t *testing.T) {
	c := newBootCase(t)
	c.open(lockBoot, 1)
	c.want(lockBoot, 2, 1, c.f.span(1, unix.F_WRLCK, 0, 0), 0)
	c.open(otherBoot, 1)
	if c.held() {
		t.Error("another boot's Open of the lock boot's handle id left the old file's lock held")
	}
	rename := &guestpb.HomeRenameRequest{Path: "0/a.txt", NewPath: "0/c.txt"}
	c.want(lockBoot, 3, 1, rename, 0)
	c.want(otherBoot, 2, 1, &guestpb.HomeOpenRequest{Path: "0/c.txt", Handle: handle(2, unix.O_RDONLY)}, 0)
	if _, err := c.do(lockBoot, 3, 1, 2, rename); !lost(err) {
		t.Errorf("a repeat of the lock boot's Rename after another boot's call = %v, want it refused as on main", err)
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
