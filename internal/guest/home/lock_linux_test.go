package home

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// lockVM is one VM's service over dir/home: share 0 writable, 1 read-only.
func lockVM(t *testing.T, dir string) *server {
	t.Helper()
	h := filepath.Join(dir, "home")
	s := newServer(Config{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Shares: []Share{{Source: h}, {Source: h, ReadOnly: true}}}, Reserve{MinFree: -1})
	t.Cleanup(s.close)
	return s
}

type lockFile struct{ h *guestpb.HomeHandle }

func openToLock(t *testing.T, s *server, id uint64, p string, flags int) lockFile {
	t.Helper()
	h := handle(id, flags)
	if r, _ := s.Open(t.Context(), &guestpb.HomeOpenRequest{Path: p, Handle: h}); r.GetErrno() != 0 {
		t.Fatalf("open %s = %v", p, syscall.Errno(r.GetErrno()))
	}
	return lockFile{h}
}

func (f lockFile) span(owner uint64, typ int16, start, end uint64) *guestpb.HomeLockRequest {
	return &guestpb.HomeLockRequest{Handle: f.h, Owner: owner, Type: uint32(typ), Start: start, End: end, Pid: uint32(100 + owner)}
}

func (f lockFile) whole(owner uint64, typ int16) *guestpb.HomeLockRequest {
	return f.span(owner, typ, 0, offsetMax)
}

func (f lockFile) flock(typ int16) *guestpb.HomeLockRequest {
	return &guestpb.HomeLockRequest{Handle: f.h, Flock: true, Type: uint32(typ)}
}

func lockIn(ctx context.Context, t *testing.T, s *server, req *guestpb.HomeLockRequest) syscall.Errno {
	t.Helper()
	r, err := s.Lock(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	return syscall.Errno(r.GetErrno())
}

func lock(t *testing.T, s *server, req *guestpb.HomeLockRequest) syscall.Errno {
	t.Helper()
	return lockIn(t.Context(), t, s, req)
}

func release(t *testing.T, s *server, f lockFile) {
	t.Helper()
	if r, _ := s.Release(t.Context(), &guestpb.HomeHandleRequest{Handle: f.h}); r.GetErrno() != 0 {
		t.Fatalf("release = %v", syscall.Errno(r.GetErrno()))
	}
}

// TestHostLockHolder is not a test: hostLock runs it as a host process, as
// a container's would be, that takes the classic lock HOME_LOCK_HOLDER
// names (an fcntl or flock write lock of the whole file, or an fcntl read
// lock of bytes 0 to 10), prints "locked" or why not, and holds it until its
// standard input closes; "fcntl-flicker" takes and drops that read lock
// over and over instead.
func TestHostLockHolder(t *testing.T) {
	kind, p, ok := strings.Cut(os.Getenv("HOME_LOCK_HOLDER"), ":")
	if !ok {
		t.Skip("a helper process of hostLock")
	}
	f, err := os.OpenFile(p, os.O_RDWR, 0)
	switch {
	case err != nil:
	case kind == "fcntl":
		err = unix.FcntlFlock(f.Fd(), unix.F_SETLK, &unix.Flock_t{Type: unix.F_WRLCK})
	case kind == "fcntl-read":
		err = unix.FcntlFlock(f.Fd(), unix.F_SETLK, &unix.Flock_t{Type: unix.F_RDLCK, Len: 11})
	case kind == "fcntl-flicker":
		go func() { _, _ = io.Copy(io.Discard, os.Stdin); os.Exit(0) }()
		fmt.Println("locked")
		for {
			_ = unix.FcntlFlock(f.Fd(), unix.F_SETLK, &unix.Flock_t{Type: unix.F_RDLCK, Len: 11})
			_ = unix.FcntlFlock(f.Fd(), unix.F_SETLK, &unix.Flock_t{Type: unix.F_UNLCK, Len: 11})
		}
	default:
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	}
	if err == nil {
		fmt.Println("locked")
	} else {
		fmt.Println(err)
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
}

func hostLock(t *testing.T, kind, p string) (bool, func()) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHostLockHolder$")
	cmd.Env = append(os.Environ(), "HOME_LOCK_HOLDER="+kind+":"+p)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(out).ReadString('\n')
	release := sync.OnceFunc(func() { _ = in.Close(); _ = cmd.Wait() })
	t.Cleanup(release)
	return strings.TrimSpace(line) == "locked", release
}

func lockDir(t *testing.T) (string, string) {
	t.Helper()
	dir, _ := fixture(t)
	return dir, filepath.Join(dir, "home/a.txt")
}

// With process-owned locks, the service closing any descriptor of a file
// would drop every lock it holds on it.
func TestLockOutlivesAnotherDescriptorOfItsFile(t *testing.T) {
	dir, host := lockDir(t)
	s := lockVM(t, dir)
	f := openToLock(t, s, 1, "0/a.txt", unix.O_RDWR)
	if errno := lock(t, s, f.whole(1, unix.F_WRLCK)); errno != 0 {
		t.Fatalf("lock = %v", errno)
	}
	release(t, s, openToLock(t, s, 2, "0/a.txt", unix.O_RDONLY))
	other, err := os.Open(host)
	if err != nil {
		t.Fatal(err)
	}
	_ = other.Close()
	if locked, _ := hostLock(t, "fcntl", host); locked {
		t.Error("the lock was gone after the service closed another descriptor of its file")
	}
}

// A container shares the home's host files, and so their locks.
func TestLocksConflictWithAHostProcess(t *testing.T) {
	dir, host := lockDir(t)
	s := lockVM(t, dir)
	f := openToLock(t, s, 1, "0/a.txt", unix.O_RDWR)
	for _, kind := range []struct {
		name         string
		take, giveUp *guestpb.HomeLockRequest
	}{
		{"fcntl", f.whole(1, unix.F_RDLCK), f.whole(1, unix.F_UNLCK)},
		{"flock", f.flock(unix.F_RDLCK), f.flock(unix.F_UNLCK)},
	} {
		if errno := lock(t, s, kind.take); errno != 0 {
			t.Fatalf("%s through the service = %v", kind.name, errno)
		}
		if locked, _ := hostLock(t, kind.name, host); locked {
			t.Errorf("a host process took a %s write lock while the service held a read lock", kind.name)
		}
		if errno := lock(t, s, kind.giveUp); errno != 0 {
			t.Fatalf("%s unlock = %v", kind.name, errno)
		}
		locked, done := hostLock(t, kind.name, host)
		if !locked {
			t.Fatalf("a host process could not take a %s lock after the service's unlock", kind.name)
		}
		if errno := lock(t, s, kind.take); errno != unix.EAGAIN {
			t.Errorf("%s through the service while a host process holds it = %v, want EAGAIN", kind.name, errno)
		}
		done()
		if errno := lock(t, s, kind.take); errno != 0 {
			t.Errorf("%s through the service after the host process ended = %v", kind.name, errno)
		}
		_ = lock(t, s, kind.giveUp)
	}
}

func TestLocksConflictAcrossTwoServicesOfOneHome(t *testing.T) {
	dir, _ := lockDir(t)
	vm1, vm2 := lockVM(t, dir), lockVM(t, dir)
	a := openToLock(t, vm1, 1, "0/a.txt", unix.O_RDWR)
	b := openToLock(t, vm1, 2, "0/a.txt", unix.O_RDWR)
	c := openToLock(t, vm2, 1, "0/a.txt", unix.O_RDWR)
	for _, step := range []struct {
		name string
		s    *server
		req  *guestpb.HomeLockRequest
		want syscall.Errno
	}{
		{"an owner in one VM", vm1, a.span(1, unix.F_WRLCK, 0, 9), 0},
		{"the same owner number in another VM", vm2, c.span(1, unix.F_WRLCK, 0, 0), unix.EAGAIN},
		{"the same owner through its second handle", vm1, b.span(1, unix.F_WRLCK, 5, 20), 0},
		{"another owner in the same VM", vm1, b.span(2, unix.F_RDLCK, 20, 20), unix.EAGAIN},
		{"another owner past the ranges held", vm1, b.span(2, unix.F_WRLCK, 21, 30), 0},
		{"flock in one VM", vm1, a.flock(unix.F_WRLCK), 0},
		{"flock in another VM", vm2, c.flock(unix.F_RDLCK), unix.EAGAIN},
		{"flock through another handle in the same VM", vm1, b.flock(unix.F_RDLCK), unix.EAGAIN},
	} {
		if errno := lock(t, step.s, step.req); errno != step.want {
			t.Errorf("%s = %v, want %v", step.name, errno, step.want)
		}
	}
	for _, q := range []struct {
		name string
		s    *server
		req  *guestpb.HomeLockRequest
		pid  uint32
	}{{"in the holder's VM", vm1, b.span(3, unix.F_RDLCK, 6, 6), 101}, {"in another VM", vm2, c.span(1, unix.F_RDLCK, 6, 6), 0}} {
		r, _ := q.s.Getlk(t.Context(), q.req)
		if r.GetErrno() != 0 || r.GetType() != unix.F_WRLCK || r.GetStart() != 0 || r.GetEnd() != 20 || r.GetPid() != q.pid {
			t.Errorf("getlk %s = %+v, want a write lock on 0-20 by pid %d", q.name, r, q.pid)
		}
	}
	if r, _ := vm1.Getlk(t.Context(), a.span(1, unix.F_WRLCK, 0, 0)); r.GetType() != unix.F_UNLCK {
		t.Errorf("getlk by the holder = %+v, want none: its own locks never conflict", r)
	}
}

func TestLocksEndWithTheirOwnerOrHandle(t *testing.T) {
	dir, _ := lockDir(t)
	vm1, vm2 := lockVM(t, dir), lockVM(t, dir)
	a := openToLock(t, vm1, 1, "0/a.txt", unix.O_RDWR)
	other := openToLock(t, vm2, 1, "0/a.txt", unix.O_RDWR)
	for _, r := range []*guestpb.HomeLockRequest{a.span(1, unix.F_RDLCK, 0, 0), a.span(1, unix.F_WRLCK, 10, 20), a.span(1, unix.F_WRLCK, 30, 40)} {
		if errno := lock(t, vm1, r); errno != 0 {
			t.Fatalf("lock = %v", errno)
		}
	}
	if r, _ := vm1.LockRelease(t.Context(), a.whole(1, unix.F_UNLCK)); r.GetErrno() != 0 {
		t.Fatalf("lock release = %v", syscall.Errno(r.GetErrno()))
	}
	if errno := lock(t, vm2, other.whole(1, unix.F_WRLCK)); errno != 0 {
		t.Errorf("another VM's lock after the owner's release = %v, want every range gone", errno)
	}
	_ = lock(t, vm2, other.whole(1, unix.F_UNLCK))

	if errno := lock(t, vm1, a.whole(7, unix.F_WRLCK)); errno != 0 {
		t.Fatalf("lock = %v", errno)
	}
	if errno := lock(t, vm1, a.flock(unix.F_WRLCK)); errno != 0 {
		t.Fatalf("flock = %v", errno)
	}
	if r, _ := vm1.LockRelease(t.Context(), a.whole(2, unix.F_UNLCK)); r.GetErrno() != 0 {
		t.Fatalf("lock release = %v", syscall.Errno(r.GetErrno()))
	}
	if errno := lock(t, vm2, other.flock(unix.F_RDLCK)); errno != unix.EAGAIN {
		t.Errorf("flock in another VM after an owner's release = %v, want EAGAIN: a flock lasts until its handle's release", errno)
	}
	release(t, vm1, a)
	for _, r := range []*guestpb.HomeLockRequest{other.whole(1, unix.F_WRLCK), other.flock(unix.F_WRLCK)} {
		if errno := lock(t, vm2, r); errno != 0 {
			t.Errorf("lock in another VM after the handle's release = %v, want the handle's locks gone", errno)
		}
	}
	if l := &vm1.locks; l.fds != 0 || l.ranges != 0 || len(l.records)+len(l.flocks)+len(l.memfds) != 0 {
		t.Errorf("after every release the service holds %d descriptors, %d ranges", l.fds, l.ranges)
	}
}

func TestLockLimitsAnswerENOLCK(t *testing.T) {
	dir, _ := lockDir(t)
	s := lockVM(t, dir)
	f := openToLock(t, s, 1, "0/a.txt", unix.O_RDWR)
	for owner := uint64(1); owner <= maxLockFDs; owner++ {
		if errno := lock(t, s, f.span(owner, unix.F_RDLCK, 0, 0)); errno != 0 {
			t.Fatalf("owner %d = %v", owner, errno)
		}
	}
	ro := openToLock(t, s, 2, "1/a.txt", unix.O_RDONLY)
	for _, req := range []*guestpb.HomeLockRequest{f.span(maxLockFDs+1, unix.F_RDLCK, 0, 0), f.flock(unix.F_RDLCK), ro.whole(1, unix.F_RDLCK), ro.flock(unix.F_RDLCK)} {
		if errno := lock(t, s, req); errno != unix.ENOLCK {
			t.Errorf("a lock past %d descriptors = %v, want ENOLCK", maxLockFDs, errno)
		}
	}
	for owner := uint64(1); owner <= maxLockFDs; owner++ {
		_ = lock(t, s, f.span(owner, unix.F_UNLCK, 0, 0))
	}
	for i := range uint64(maxLockRanges) {
		if errno := lock(t, s, f.span(1, unix.F_WRLCK, 2*i, 2*i)); errno != 0 {
			t.Fatalf("range %d = %v", i, errno)
		}
	}
	if errno := lock(t, s, f.span(2, unix.F_RDLCK, 1, 1)); errno != unix.ENOLCK {
		t.Errorf("a range past %d = %v, want ENOLCK", maxLockRanges, errno)
	}
	if errno := lock(t, s, f.span(1, unix.F_WRLCK, 3, 3)); errno != 0 {
		t.Errorf("a range that merges two = %v", errno)
	}
	if errno := lock(t, s, f.span(2, unix.F_RDLCK, 3, 3)); errno != unix.EAGAIN {
		t.Errorf("a range past the limit once two merged = %v, want EAGAIN from the holder", errno)
	}
	_ = lock(t, s, f.whole(1, unix.F_UNLCK))

	files := make([]lockFile, maxLockFDs+1)
	for i := range files {
		files[i] = openToLock(t, s, uint64(10+i), "0/a.txt", unix.O_RDONLY)
	}
	for i, h := range files {
		want := syscall.Errno(0)
		if i == maxLockFDs {
			want = unix.ENOLCK
		}
		if errno := lock(t, s, h.flock(unix.F_RDLCK)); errno != want {
			t.Fatalf("flock %d = %v, want %v", i+1, errno, want)
		}
	}
	release(t, s, files[0])
	if errno := lock(t, s, files[maxLockFDs].flock(unix.F_RDLCK)); errno != 0 {
		t.Errorf("a flock once another handle was released = %v", errno)
	}
	for _, h := range files {
		_ = lock(t, s, h.flock(unix.F_UNLCK))
	}
	if l := &s.locks; l.fds != 0 || l.ranges != 0 || len(l.flocks) != 0 {
		t.Errorf("after the unlocks the service holds %d descriptors, %d ranges, %d flocks", l.fds, l.ranges, len(l.flocks))
	}
}

// Open can give a handle id another open file; locks stay with the file
// they were taken through.
func TestLocksBelongToTheOpenFileNotItsID(t *testing.T) {
	dir, host := lockDir(t)
	s := lockVM(t, dir)
	rw := openToLock(t, s, 1, "0/a.txt", unix.O_RDWR)
	for _, req := range []*guestpb.HomeLockRequest{rw.whole(1, unix.F_WRLCK), rw.flock(unix.F_WRLCK)} {
		if errno := lock(t, s, req); errno != 0 {
			t.Fatal(errno)
		}
	}
	ro := openToLock(t, s, 1, "1/a.txt", unix.O_RDONLY)
	if errno := lock(t, s, ro.flock(unix.F_WRLCK)); errno != 0 {
		t.Fatalf("flock through the new file = %v", errno)
	}
	for _, kind := range []string{"fcntl", "flock"} {
		locked, done := hostLock(t, kind, host)
		if !locked {
			t.Errorf("a host process could not take a %s lock after the handle id was opened on a read-only share", kind)
		}
		done()
	}
	if l := &s.locks; len(l.records) != 0 || len(l.flocks) != 1 {
		t.Errorf("the service holds %d records and %d flocks, want only the new file's flock", len(l.records), len(l.flocks))
	}
}

// Getlk names a guest process only for a lock of its own VM that the
// kernel reported.
func TestGetlkNamesOnlyTheHolderThatBlocks(t *testing.T) {
	dir, host := lockDir(t)
	vm1, vm2 := lockVM(t, dir), lockVM(t, dir)
	a := openToLock(t, vm1, 1, "0/a.txt", unix.O_RDWR)
	b := openToLock(t, vm2, 1, "0/a.txt", unix.O_RDWR)
	if errno := lock(t, vm1, a.span(2, unix.F_RDLCK, 8, 12)); errno != 0 {
		t.Fatal(errno)
	}
	want := func(name string, at, start, end uint64, pid uint32) {
		t.Helper()
		r, _ := vm1.Getlk(t.Context(), a.span(3, unix.F_WRLCK, at, at))
		if r.GetErrno() != 0 || r.GetType() != unix.F_RDLCK || r.GetStart() != start || r.GetEnd() != end || r.GetPid() != pid {
			t.Errorf("getlk at %d with %s = %+v, want a read lock on %d-%d by pid %d", at, name, r, start, end, pid)
		}
	}
	locked, done := hostLock(t, "fcntl-read", host)
	if !locked {
		t.Fatal("the host process could not lock")
	}
	want("a host process's read lock on 0-10", 0, 0, 10, 0)
	done()
	if errno := lock(t, vm2, b.span(1, unix.F_RDLCK, 0, 10)); errno != 0 {
		t.Fatal(errno)
	}
	want("another VM's read lock on 0-10", 0, 0, 10, 0)
	want("this VM's read lock on 8-12", 12, 8, 12, 102)
}

// A read lock opens the host file for reading only, so the lock keeps no
// program from executing it, and only a handle opened for writing takes a
// write lock, as fcntl does.
func TestLockOpensTheHostFileWithTheLeastAccess(t *testing.T) {
	dir, _ := lockDir(t)
	tool := filepath.Join(dir, "home/tool.sh")
	if err := os.WriteFile(tool, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	vm1, vm2 := lockVM(t, dir), lockVM(t, dir)
	r := openToLock(t, vm1, 1, "0/tool.sh", unix.O_RDONLY)
	if errno := lock(t, vm1, r.span(1, unix.F_RDLCK, 0, 0)); errno != 0 {
		t.Fatal(errno)
	}
	if err := exec.Command(tool).Run(); err != nil {
		t.Errorf("running a file under a read lock: %v", err)
	}
	w := openToLock(t, vm1, 2, "0/tool.sh", unix.O_RDWR)
	if errno := lock(t, vm1, r.span(1, unix.F_WRLCK, 5, 5)); errno != unix.EBADF {
		t.Errorf("a write lock through a handle opened for reading = %v, want EBADF", errno)
	}
	if errno := lock(t, vm1, w.span(1, unix.F_WRLCK, 5, 5)); errno != 0 {
		t.Errorf("a write lock through a handle opened for writing = %v", errno)
	}
	other := openToLock(t, vm2, 1, "0/tool.sh", unix.O_RDWR)
	for _, at := range []uint64{0, 5} {
		if errno := lock(t, vm2, other.span(1, unix.F_WRLCK, at, at)); errno != unix.EAGAIN {
			t.Errorf("another VM's write lock on byte %d = %v, want EAGAIN: the owner holds it", at, errno)
		}
	}
}

func TestLocksAreOnlyOnRegularFiles(t *testing.T) {
	_, s := fixture(t)
	d := openToLock(t, s, 1, "0/dir", unix.O_RDONLY)
	if errno := lock(t, s, d.whole(1, unix.F_WRLCK)); errno != unix.EINVAL {
		t.Errorf("lock of a directory = %v, want EINVAL", errno)
	}
}

// One subtest per state of a handle, as the pull request's table has them:
// opened (no lock taken through it), bound (one was), released, unknown
// (never opened, as after the service restarted), and absent (no handle in
// the request, while id 0 is open).
func TestLockCallsInEachStateOfAHandle(t *testing.T) {
	setup := func(t *testing.T) (*server, lockFile, func() (bool, bool)) {
		dir, _ := lockDir(t)
		s, vm2 := lockVM(t, dir), lockVM(t, dir)
		a := openToLock(t, s, 1, "0/a.txt", unix.O_RDWR)
		for _, req := range []*guestpb.HomeLockRequest{a.span(1, unix.F_WRLCK, 0, 0), a.flock(unix.F_WRLCK)} {
			if errno := lock(t, s, req); errno != 0 {
				t.Fatal(errno)
			}
		}
		other := openToLock(t, vm2, 1, "0/a.txt", unix.O_RDWR)
		held := func() (rng, flk bool) {
			r, _ := vm2.Getlk(t.Context(), other.whole(9, unix.F_WRLCK))
			if flk = lock(t, vm2, other.flock(unix.F_RDLCK)) == unix.EAGAIN; !flk {
				_ = lock(t, vm2, other.flock(unix.F_UNLCK))
			}
			return r.GetType() != unix.F_UNLCK, flk
		}
		return s, a, held
	}
	t.Run("opened", func(t *testing.T) {
		s, _, held := setup(t)
		b := openToLock(t, s, 2, "0/a.txt", unix.O_RDWR)
		if r, _ := s.Getlk(t.Context(), b.span(2, unix.F_RDLCK, 0, 9)); r.GetType() != unix.F_WRLCK || r.GetPid() != 101 {
			t.Errorf("getlk through it = %+v, want the write lock of pid 101", r)
		}
		if errno := lock(t, s, b.span(1, unix.F_UNLCK, 5, 5)); errno != 0 || s.locks.links != 1 {
			t.Errorf("an unlock through it = %v with %d links, want 0 with 1: an unlock binds no handle", errno, s.locks.links)
		}
		release(t, s, b)
		if rng, flk := held(); !rng || !flk {
			t.Errorf("after releasing a handle no lock was taken through, the other handle's range held %v and flock held %v, want both", rng, flk)
		}
		c := openToLock(t, s, 3, "0/a.txt", unix.O_RDWR)
		if r, _ := s.LockRelease(t.Context(), c.whole(1, unix.F_UNLCK)); r.GetErrno() != 0 || len(s.locks.records) != 0 {
			t.Errorf("lock release through it = %v, %d records left; want the owner's record on the file ended", syscall.Errno(r.GetErrno()), len(s.locks.records))
		}
	})
	t.Run("bound", func(t *testing.T) {
		s, a, held := setup(t)
		release(t, s, a)
		if rng, flk := held(); rng || flk {
			t.Errorf("after releasing the handle locks were taken through, its range held %v and flock held %v, want neither", rng, flk)
		}
		if l := &s.locks; l.fds+l.ranges+l.links != 0 {
			t.Errorf("after releasing the handle locks were taken through: %d descriptors, %d ranges, %d links", l.fds, l.ranges, l.links)
		}
	})
	for _, state := range []string{"released", "unknown", "absent"} {
		t.Run(state, func(t *testing.T) {
			s, _, held := setup(t)
			f := lockFile{handle(7, unix.O_RDWR)}
			switch state {
			case "released":
				f = openToLock(t, s, 2, "0/a.txt", unix.O_RDWR)
				release(t, s, f)
			case "absent":
				openToLock(t, s, 0, "0/a.txt", unix.O_RDWR)
				f = lockFile{}
			}
			getlk, _ := s.Getlk(t.Context(), f.whole(2, unix.F_WRLCK))
			unlock, _ := s.LockRelease(t.Context(), f.whole(1, unix.F_UNLCK))
			for name, errno := range map[string]syscall.Errno{
				"lock": lock(t, s, f.whole(2, unix.F_WRLCK)), "getlk": syscall.Errno(getlk.GetErrno()), "lock release": syscall.Errno(unlock.GetErrno()),
			} {
				if errno != unix.EBADFD {
					t.Errorf("%s = %v, want EBADFD", name, errno)
				}
			}
			if f.h != nil {
				release(t, s, f)
			}
			rng, flk := held()
			if open, _ := s.known(f.h); open != nil || !rng || !flk || s.locks.fds != 2 {
				t.Errorf("after the calls: handle open %v, other range held %v, flock held %v, %d lock descriptors; want false, true, true, 2", open != nil, rng, flk, s.locks.fds)
			}
		})
	}
}

// At the limit of links, an unlock through a handle no lock was taken
// through still runs.
func TestUnlockNeedsNoLink(t *testing.T) {
	dir, _ := lockDir(t)
	s := lockVM(t, dir)
	for id := uint64(1); id <= maxLockLinks; id++ {
		if errno := lock(t, s, openToLock(t, s, id, "0/a.txt", unix.O_RDWR).span(1, unix.F_WRLCK, 0, 9)); errno != 0 {
			t.Fatalf("take %d = %v", id, errno)
		}
	}
	f := openToLock(t, s, maxLockLinks+1, "0/a.txt", unix.O_RDWR)
	for _, req := range []*guestpb.HomeLockRequest{f.span(1, unix.F_UNLCK, 5, 5), f.span(1, unix.F_UNLCK, 20, 30), f.whole(1, unix.F_UNLCK)} {
		if errno := lock(t, s, req); errno != 0 {
			t.Errorf("unlock %d-%d at %d links = %v", req.GetStart(), req.GetEnd(), s.locks.links, errno)
		}
	}
	if l := &s.locks; l.links+l.ranges+l.fds != 0 {
		t.Errorf("after the unlocks the service holds %d links, %d ranges, %d descriptors", l.links, l.ranges, l.fds)
	}
}

// A lock call and a change of what its handle id names never interleave,
// so once every handle is released no lock is left, whatever order they
// ran in.
func TestLockCallSeesOneBindingOfItsHandle(t *testing.T) {
	dir, host := lockDir(t)
	s := lockVM(t, dir)
	f := lockFile{handle(1, unix.O_RDWR)}
	calls := []func(){
		func() { _, _ = s.Open(t.Context(), &guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: f.h}) },
		func() { _, _ = s.Release(t.Context(), &guestpb.HomeHandleRequest{Handle: f.h}) },
		func() { _, _ = s.Lock(t.Context(), f.whole(1, unix.F_WRLCK)) },
		func() { _, _ = s.Lock(t.Context(), f.flock(unix.F_WRLCK)) },
	}
	var wg sync.WaitGroup
	for i := range 4 * len(calls) {
		wg.Go(func() {
			for range 30000 {
				calls[i%len(calls)]()
			}
		})
	}
	wg.Wait()
	calls[1]()
	if l := &s.locks; l.fds+l.ranges+l.links+len(l.records)+len(l.flocks) != 0 {
		t.Errorf("after every release the service holds %d descriptors, %d ranges, %d links", l.fds, l.ranges, l.links)
	}
	for _, kind := range []string{"fcntl", "flock"} {
		locked, done := hostLock(t, kind, host)
		if !locked {
			t.Errorf("a host process could not take a %s lock after every handle was released", kind)
		}
		done()
	}
}

// A classic fcntl owner's lock whose close sent no LockRelease, its flush
// lost, still ends once the process's descriptors of the file are gone:
// with one handle at its Release; locked through two, not at the first
// Release but at the second.
func TestLockWithoutAFlushEndsWithItsLastHandle(t *testing.T) {
	dir, _ := lockDir(t)
	vm1, vm2 := lockVM(t, dir), lockVM(t, dir)
	other := openToLock(t, vm2, 1, "0/a.txt", unix.O_RDWR)
	held := func() bool {
		r, _ := vm2.Getlk(t.Context(), other.whole(9, unix.F_WRLCK))
		return r.GetType() != unix.F_UNLCK
	}
	a := openToLock(t, vm1, 1, "0/a.txt", unix.O_RDWR)
	if errno := lock(t, vm1, a.span(1, unix.F_WRLCK, 0, 0)); errno != 0 {
		t.Fatal(errno)
	}
	release(t, vm1, a)
	if held() {
		t.Error("the owner's lock outlived the Release of the only handle it was taken through")
	}
	a = openToLock(t, vm1, 2, "0/a.txt", unix.O_RDWR)
	b := openToLock(t, vm1, 3, "0/a.txt", unix.O_RDWR)
	for _, req := range []*guestpb.HomeLockRequest{a.span(1, unix.F_WRLCK, 0, 0), b.span(1, unix.F_WRLCK, 5, 5)} {
		if errno := lock(t, vm1, req); errno != 0 {
			t.Fatal(errno)
		}
	}
	release(t, vm1, a)
	first := held()
	release(t, vm1, b)
	if !first || held() {
		t.Errorf("locked through two handles: held after the first Release %v, after the second %v; want true, false", first, held())
	}
}

// A Release ends an owner's locks on a file, though no flush reached the
// service, only when no other handle they were taken through stays open.
// An OFD owner is reused by a reopen: when the new open's take arrives
// before the old open's Release, both opens' ranges stay until the new
// one is released; when it arrives after, the old ranges are already gone.
func TestRecordEndsWithTheLastHandleItWasTakenThrough(t *testing.T) {
	for _, takeFirst := range []bool{true, false} {
		dir, _ := lockDir(t)
		vm1, vm2 := lockVM(t, dir), lockVM(t, dir)
		old := openToLock(t, vm1, 1, "0/a.txt", unix.O_RDWR)
		if errno := lock(t, vm1, old.span(1, unix.F_WRLCK, 0, 0)); errno != 0 {
			t.Fatal(errno)
		}
		reopened := openToLock(t, vm1, 2, "0/a.txt", unix.O_RDWR)
		take := func() {
			if errno := lock(t, vm1, reopened.span(1, unix.F_WRLCK, 10, 10)); errno != 0 {
				t.Fatal(errno)
			}
		}
		if takeFirst {
			take()
			release(t, vm1, old)
		} else {
			release(t, vm1, old)
			take()
		}
		other := openToLock(t, vm2, 1, "0/a.txt", unix.O_RDWR)
		held := func(b uint64) bool {
			r, _ := vm2.Getlk(t.Context(), other.span(9, unix.F_WRLCK, b, b))
			return r.GetType() != unix.F_UNLCK
		}
		if !held(10) || held(0) != takeFirst {
			t.Errorf("take before the old Release %v: byte 10 held %v, byte 0 held %v; want true, %v", takeFirst, held(10), held(0), takeFirst)
		}
		release(t, vm1, reopened)
		if errno := lock(t, vm2, other.whole(1, unix.F_WRLCK)); errno != 0 {
			t.Errorf("take before the old Release %v: another VM's lock after the last linked handle went = %v, want 0", takeFirst, errno)
		}
	}
}

// Moving an owner's read ranges to a descriptor opened for writing stays
// inside the limits, and a write lock refused at any moment, here by a host
// process that takes and drops a read lock in a loop, leaves no descriptor
// opened for writing.
func TestWriteLockAfterReadLocksLeavesNoTrace(t *testing.T) {
	dir, host := lockDir(t)
	s := lockVM(t, dir)
	r := openToLock(t, s, 1, "0/a.txt", unix.O_RDONLY)
	w := openToLock(t, s, 2, "0/a.txt", unix.O_RDWR)
	vm2 := lockVM(t, dir)
	other := openToLock(t, vm2, 1, "0/a.txt", unix.O_RDWR)
	_, done := hostLock(t, "fcntl-flicker", host)
	moved := 0
	for deadline := time.Now().Add(20 * time.Second); moved == 0 && time.Now().Before(deadline); {
		_, _ = s.LockRelease(t.Context(), r.whole(1, unix.F_UNLCK))
		if errno := lock(t, s, r.span(1, unix.F_RDLCK, 20, 20)); errno != 0 {
			t.Fatal(errno)
		}
		// The owner's descriptor is marked by its offset: one the move
		// opened again starts at 0.
		for _, rec := range s.locks.records {
			_, _ = unix.Seek(rec.fd, 1, io.SeekStart)
		}
		if errno := lock(t, s, w.span(1, unix.F_WRLCK, 5, 5)); errno != unix.EAGAIN {
			continue
		}
		if len(s.locks.records) != 1 {
			t.Fatalf("a refused write lock left %d records of the owner, want its read lock's", len(s.locks.records))
		}
		for _, rec := range s.locks.records {
			if at, _ := unix.Seek(rec.fd, 0, io.SeekCurrent); at == 0 {
				moved++
			}
			if mode, _ := unix.FcntlInt(uintptr(rec.fd), unix.F_GETFL, 0); mode&unix.O_ACCMODE != unix.O_RDONLY || rec.writable {
				t.Fatalf("a refused write lock left the owner's descriptor opened with mode %#o", mode&unix.O_ACCMODE)
			}
		}
		if g, _ := vm2.Getlk(t.Context(), other.span(1, unix.F_WRLCK, 20, 20)); g.GetType() != unix.F_RDLCK {
			t.Fatalf("after a refused write lock another VM's writer meets %+v on byte 20, want the owner's read lock", g)
		}
	}
	done()
	if moved == 0 {
		t.Fatal("no write lock was refused after the move within 20 s")
	}
	_, _ = s.LockRelease(t.Context(), r.whole(1, unix.F_UNLCK))

	for owner := uint64(2); owner <= maxLockFDs; owner++ {
		if errno := lock(t, s, r.span(owner, unix.F_RDLCK, 100, 100)); errno != 0 {
			t.Fatalf("owner %d = %v", owner, errno)
		}
	}
	if errno := lock(t, s, r.span(1, unix.F_RDLCK, 0, 0)); errno != 0 {
		t.Fatal(errno)
	}
	if errno := lock(t, s, w.span(1, unix.F_WRLCK, 0, 0)); errno != unix.ENOLCK {
		t.Errorf("a write lock needing a %dth descriptor = %v, want ENOLCK", maxLockFDs+1, errno)
	}
	for owner := uint64(2); owner <= maxLockFDs; owner++ {
		_ = lock(t, s, r.span(owner, unix.F_UNLCK, 100, 100))
	}
	for i := range uint64(maxLockRanges/2 + 1) {
		if errno := lock(t, s, r.span(1, unix.F_RDLCK, 2*i, 2*i)); errno != 0 {
			t.Fatalf("range %d = %v", i, errno)
		}
	}
	if errno := lock(t, s, w.span(1, unix.F_WRLCK, 0, 0)); errno != unix.ENOLCK {
		t.Errorf("a write lock whose move copies %d ranges = %v, want ENOLCK", maxLockRanges/2+1, errno)
	}
	if l := &s.locks; l.fds != 1 || l.ranges != maxLockRanges/2+1 {
		t.Errorf("the service holds %d descriptors and %d ranges, want 1 and %d", l.fds, l.ranges, maxLockRanges/2+1)
	}
}

// A partial unlock, which the guest sends with pid 0, keeps the pid of the
// lock that remains.
func TestPartialUnlockKeepsTheHoldersPid(t *testing.T) {
	_, s := fixture(t)
	f := openToLock(t, s, 1, "0/a.txt", unix.O_RDWR)
	take := f.span(1, unix.F_WRLCK, 0, 9)
	take.Pid = 42
	if errno := lock(t, s, take); errno != 0 {
		t.Fatal(errno)
	}
	unlock := f.span(1, unix.F_UNLCK, 5, 9)
	unlock.Pid = 0
	if errno := lock(t, s, unlock); errno != 0 {
		t.Fatal(errno)
	}
	if r, _ := s.Getlk(t.Context(), f.span(2, unix.F_RDLCK, 0, 9)); r.GetEnd() != 4 || r.GetPid() != 42 {
		t.Errorf("getlk after a partial unlock = %+v, want bytes 0-4 by pid 42", r)
	}
}

// Linux's access mode 3 opens a file for neither reading nor writing.
func TestLockNeedsTheAccessFcntlNeeds(t *testing.T) {
	_, s := fixture(t)
	f := openToLock(t, s, 1, "0/a.txt", unix.O_ACCMODE)
	for _, typ := range []int16{unix.F_RDLCK, unix.F_WRLCK} {
		if errno := lock(t, s, f.whole(1, typ)); errno != unix.EBADF {
			t.Errorf("lock type %d through a handle opened with access mode 3 = %v, want EBADF", typ, errno)
		}
	}
}

// fsAppendFL is linux/fs.h's FS_APPEND_FL, which x/sys/unix lacks.
const fsAppendFL = 0x20

func TestWriteLockOnAnAppendOnlyFile(t *testing.T) {
	dir, s := fixture(t)
	p := filepath.Join(dir, "home/log")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	g, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = unix.IoctlSetPointerInt(int(g.Fd()), unix.FS_IOC_SETFLAGS, 0)
		_ = g.Close()
	})
	if err := unix.IoctlSetPointerInt(int(g.Fd()), unix.FS_IOC_SETFLAGS, fsAppendFL); err != nil {
		t.Skipf("cannot make a file append-only here: %v", err)
	}
	f := openToLock(t, s, 1, "0/log", unix.O_WRONLY|unix.O_APPEND)
	if errno := lock(t, s, f.whole(1, unix.F_WRLCK)); errno != 0 {
		t.Errorf("a write lock on an append-only file = %v", errno)
	}
}
