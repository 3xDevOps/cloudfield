package home

import (
	"testing"

	"golang.org/x/sys/unix"
)

// A repeated take never lands after the owner's newer unlock.
func TestRepeatedLockIsAnsweredFromItsFirstRun(t *testing.T) {
	dir, _ := lockDir(t)
	c := &keptCall{t: t, s: lockVM(t, dir), k: newKept()}
	vm2 := lockVM(t, dir)
	other := openToLock(t, vm2, 1, "0/a.txt", unix.O_RDWR)
	f := openToLock(t, c.s, 1, "0/a.txt", unix.O_RDWR)
	take, unlock := f.whole(1, unix.F_WRLCK), f.whole(1, unix.F_UNLCK)
	ops := []any{take, unlock, take, lockRelease{unlock}}
	const boot = "00000000000000b1"
	for i, req := range ops {
		if errno := c.errno(boot, uint64(i+1), 1, 1, req); errno != 0 {
			t.Fatalf("op %d = %v", i+1, errno)
		}
	}
	if errno := lock(t, vm2, other.whole(1, unix.F_WRLCK)); errno != 0 {
		t.Fatalf("another VM's lock = %v", errno)
	}
	runs := c.runs
	for i, req := range ops {
		if errno := c.errno(boot, uint64(i+1), 1, 2, req); errno != 0 || c.runs != runs {
			t.Errorf("repeat of op %d = %v, ran again %v; want its kept result", i+1, errno, c.runs != runs)
		}
	}
	if r, _ := vm2.Getlk(t.Context(), other.whole(1, unix.F_WRLCK)); r.GetType() != unix.F_UNLCK || len(c.s.locks.records) != 0 {
		t.Errorf("after the repeats the other VM's owner meets %+v and the service holds %d records, want neither", r, len(c.s.locks.records))
	}
}
