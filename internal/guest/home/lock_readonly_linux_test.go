package home

import (
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// A read-only share is another member's files: its locks hold within the VM
// and never reach the host file.
func TestReadOnlyShareLocksStayInTheVM(t *testing.T) {
	dir, host := lockDir(t)
	vm1, vm2 := lockVM(t, dir), lockVM(t, dir)
	a := openToLock(t, vm1, 1, "1/a.txt", unix.O_RDONLY)
	b := openToLock(t, vm1, 2, "1/a.txt", unix.O_RDONLY)
	for _, step := range []struct {
		name string
		req  *guestpb.HomeLockRequest
		want syscall.Errno
	}{
		{"fcntl", a.whole(1, unix.F_RDLCK), 0},
		{"a write lock through a read-only handle", b.whole(2, unix.F_WRLCK), unix.EBADF},
		{"flock", a.flock(unix.F_WRLCK), 0},
		{"flock through another handle", b.flock(unix.F_RDLCK), unix.EAGAIN},
	} {
		if errno := lock(t, vm1, step.req); errno != step.want {
			t.Errorf("%s = %v, want %v", step.name, errno, step.want)
		}
	}
	if r, _ := vm1.Getlk(t.Context(), b.span(2, unix.F_WRLCK, 5, 5)); r.GetType() != unix.F_RDLCK || r.GetPid() != 101 {
		t.Errorf("getlk = %+v, want the read lock of pid 101", r)
	}
	for _, kind := range []string{"fcntl", "flock"} {
		locked, done := hostLock(t, kind, host)
		if !locked {
			t.Errorf("a host process could not take a %s lock: the read-only share's lock reached the host file", kind)
		}
		done()
	}
	c := openToLock(t, vm2, 1, "0/a.txt", unix.O_RDWR)
	for _, req := range []*guestpb.HomeLockRequest{c.whole(1, unix.F_WRLCK), c.flock(unix.F_WRLCK)} {
		if errno := lock(t, vm2, req); errno != 0 {
			t.Errorf("another VM's lock = %v, want the read-only share's locks invisible to it", errno)
		}
	}
	release(t, vm1, a)
	release(t, vm1, b)
	if l := &vm1.locks; l.fds != 0 || len(l.memfds) != 0 {
		t.Errorf("after the releases the service holds %d descriptors, %d memfds", l.fds, len(l.memfds))
	}
}

// One host file a VM sees through a writable and a read-only share keeps
// host locks for the one and VM-only locks for the other, whichever it
// locks first.
func TestEachShareOfOneFileKeepsItsOwnLocks(t *testing.T) {
	dir, host := lockDir(t)
	vm1, vm2 := lockVM(t, dir), lockVM(t, dir)
	ro := openToLock(t, vm1, 1, "1/a.txt", unix.O_RDONLY)
	rw := openToLock(t, vm1, 2, "0/a.txt", unix.O_RDWR)
	other := openToLock(t, vm2, 1, "0/a.txt", unix.O_RDWR)
	if errno := lock(t, vm1, ro.whole(1, unix.F_RDLCK)); errno != 0 {
		t.Fatal(errno)
	}
	if errno := lock(t, vm1, rw.whole(1, unix.F_WRLCK)); errno != 0 {
		t.Fatal(errno)
	}
	if errno := lock(t, vm2, other.whole(1, unix.F_RDLCK)); errno != unix.EAGAIN {
		t.Errorf("another VM's lock under a write lock taken through the writable share = %v, want EAGAIN", errno)
	}
	if r, _ := vm1.LockRelease(t.Context(), rw.whole(1, unix.F_UNLCK)); r.GetErrno() != 0 {
		t.Fatal(syscall.Errno(r.GetErrno()))
	}
	if locked, _ := hostLock(t, "fcntl", host); !locked {
		t.Error("a host process could not lock the file while only the read-only share held a lock")
	}
}
