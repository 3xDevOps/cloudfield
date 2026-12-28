package home

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// openIn opens a.txt through share sh of s as handle id, as the guest
// does, which sends the node the Open answered with and the share in every
// later call naming the handle.
func openIn(t *testing.T, s *server, id uint64, sh uint32) lockFile {
	t.Helper()
	h := handle(id, unix.O_RDWR)
	h.Share = &sh
	r, _ := s.Open(t.Context(), &guestpb.HomeOpenRequest{Path: strconv.Itoa(int(sh)) + "/a.txt", Handle: h})
	if r.GetErrno() != 0 {
		t.Fatalf("open a.txt in share %d = %v", sh, syscall.Errno(r.GetErrno()))
	}
	h.Node = r.GetAttr().GetNode()
	return lockFile{h}
}

// twoShares serves dir's home as two writable shares, 0 and 1, as a home
// and a login pinned over a file in it expose one host file twice.
func twoShares(t *testing.T, dir string) *server {
	t.Helper()
	home := filepath.Join(dir, "home")
	s := newServer(Config{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Shares: []Share{{Source: home}, {Source: home}}}, Reserve{MinFree: -1})
	t.Cleanup(s.close)
	return s
}

// Every call naming a handle whose id the service now holds for another
// file than the handle's node is refused and changes nothing: the lock
// calls with EBADFD and lock_seq or lock_gen 0, the others with ESTALE.
func TestCallsOnAHandleGivenAnotherFileAreRefused(t *testing.T) {
	dir, _ := lockDir(t)
	s, other := lockVM(t, dir), lockVM(t, dir)
	f := openIn(t, s, 1, 0)
	openToLock(t, s, 1, "0/dir/login.json", unix.O_RDWR)
	ctx, h, size := t.Context(), f.h, uint64(0)
	seq := s.lockSeq
	for _, c := range []struct {
		name string
		call func() (int32, uint64)
		want syscall.Errno
	}{
		{"Read", func() (int32, uint64) {
			r, _ := s.Read(ctx, &guestpb.HomeReadRequest{Path: "0/a.txt", Handle: h, Size: 64})
			return r.GetErrno(), 0
		}, unix.ESTALE},
		{"Write", func() (int32, uint64) {
			r, _ := s.Write(ctx, &guestpb.HomeWriteRequest{Path: "0/a.txt", Handle: h, Data: []byte("X")})
			return r.GetErrno(), 0
		}, unix.ESTALE},
		{"Fsync", func() (int32, uint64) {
			r, _ := s.Fsync(ctx, &guestpb.HomeHandleRequest{Path: "0/a.txt", Handle: h})
			return r.GetErrno(), 0
		}, unix.ESTALE},
		{"Getattr", func() (int32, uint64) {
			r, _ := s.Getattr(ctx, &guestpb.HomeNodeRequest{Path: "0/a.txt", Handle: h})
			return r.GetErrno(), 0
		}, unix.ESTALE},
		{"Getattr without a path", func() (int32, uint64) {
			r, _ := s.Getattr(ctx, &guestpb.HomeNodeRequest{Handle: h})
			return r.GetErrno(), 0
		}, unix.ESTALE},
		{"Setattr", func() (int32, uint64) {
			r, _ := s.Setattr(ctx, &guestpb.HomeSetattrRequest{Path: "0/a.txt", Handle: h, Size: &size})
			return r.GetErrno(), 0
		}, unix.ESTALE},
		{"Lock", func() (int32, uint64) {
			r, _ := s.Lock(ctx, f.whole(1, unix.F_WRLCK))
			return r.GetErrno(), r.GetLockSeq()
		}, unix.EBADFD},
		{"waiting Lock", func() (int32, uint64) {
			r, _ := s.Lock(ctx, waiting(f.whole(1, unix.F_WRLCK)))
			return r.GetErrno(), r.GetLockSeq()
		}, unix.EBADFD},
		{"flock", func() (int32, uint64) {
			r, _ := s.Lock(ctx, f.flock(unix.F_WRLCK))
			return r.GetErrno(), r.GetLockSeq()
		}, unix.EBADFD},
		{"LockRelease", func() (int32, uint64) {
			r, _ := s.LockRelease(ctx, f.whole(1, unix.F_UNLCK))
			return r.GetErrno(), r.GetLockSeq()
		}, unix.EBADFD},
		{"Getlk", func() (int32, uint64) {
			r, _ := s.Getlk(ctx, f.whole(1, unix.F_WRLCK))
			return r.GetErrno(), r.GetLockGen()
		}, unix.EBADFD},
		{"Release", func() (int32, uint64) {
			r, _ := s.Release(ctx, &guestpb.HomeHandleRequest{Handle: h})
			return r.GetErrno(), r.GetLockSeq()
		}, unix.ESTALE},
	} {
		if errno, n := c.call(); syscall.Errno(errno) != c.want || n != 0 {
			t.Errorf("%s = %v with lock_seq or lock_gen %d, want %v with 0", c.name, syscall.Errno(errno), n, c.want)
		}
	}
	login, _ := os.ReadFile(filepath.Join(dir, "home/dir/login.json"))
	still, _ := s.known(&guestpb.HomeHandle{Id: 1})
	peer := openToLock(t, other, 1, "0/dir/login.json", unix.O_RDWR)
	if string(login) != "token-1" || s.lockSeq != seq || still == nil || lock(t, other, peer.whole(9, unix.F_WRLCK)) != 0 {
		t.Errorf("after the calls: login.json %q, lock_seq moved %v, handle id 1 open %v; want token-1, false, true, and login.json free to lock", login, s.lockSeq != seq, still != nil)
	}
}

// A wait whose slice ended with nothing taken is followed by a new
// operation, with no pin from the first. It names the handle's node, so
// when the handle id was given another file in between it answers EBADFD
// and takes nothing on that file.
func TestWaitsNextOperationTakesNothingOnAHandleGivenAnotherFile(t *testing.T) {
	dir, _ := lockDir(t)
	s, other := lockVM(t, dir), lockVM(t, dir)
	f := openIn(t, s, 1, 0)
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if errno := lockIn(ended, t, s, waiting(f.whole(1, unix.F_WRLCK))); errno != unix.EAGAIN {
		t.Fatalf("the slice = %v, want EAGAIN", errno)
	}
	openToLock(t, s, 1, "0/dir/login.json", unix.O_RDWR)
	if errno := lock(t, s, waiting(f.whole(1, unix.F_WRLCK))); errno != unix.EBADFD {
		t.Errorf("the next operation = %v, want EBADFD", errno)
	}
	peer := openToLock(t, other, 1, "0/dir/login.json", unix.O_RDWR)
	if errno := lock(t, other, peer.whole(9, unix.F_WRLCK)); errno != 0 {
		t.Errorf("another VM's lock on the handle's new file = %v, want 0", errno)
	}
}

// A kept Open answer is not given to a repeat once another Open gave its
// handle id another file (#1748): the repeat gets EIO, so the program's
// open fails rather than the guest write through the handle into the other
// file, and Linux does not run the open again as after ESTALE.
func TestKeptOpenIsNotAnsweredOnceItsHandleNamesAnotherFile(t *testing.T) {
	c := newBootCase(t)
	c.heard = c.k.service
	c.want(lockBoot, 1, 1, c.f.span(1, unix.F_WRLCK, 0, 0), unix.EBADFD)
	open := &guestpb.HomeOpenRequest{Path: "0/a.txt", Handle: handle(5, unix.O_RDWR)}
	c.want(lockBoot, 2, 1, open, 0)
	runs := c.runs
	c.want(lockBoot, 2, 2, open, 0)
	c.want(otherBoot, 1, 1, &guestpb.HomeOpenRequest{Path: "0/dir/login.json", Handle: handle(5, unix.O_RDWR)}, 0)
	c.want(lockBoot, 2, 3, open, unix.EIO)
	if c.runs != runs+1 {
		t.Errorf("%d runs of the repeats and the other Open, want only the other Open's", c.runs-runs)
	}
}

// Calls with no handle answer as before and never stop the service: an
// absent handle is compared with nothing. With id 0 held they reach its
// open file, as on main, and Release with none releases it.
func TestCallsWithoutAHandleAreAnswered(t *testing.T) {
	dir, _ := lockDir(t)
	s := lockVM(t, dir)
	openToLock(t, s, 0, "0/a.txt", unix.O_RDWR)
	ctx := t.Context()
	read, _ := s.Read(ctx, &guestpb.HomeReadRequest{Path: "0/a.txt", Size: 64})
	write, _ := s.Write(ctx, &guestpb.HomeWriteRequest{Path: "0/a.txt", Data: []byte("h")})
	fsync, _ := s.Fsync(ctx, &guestpb.HomeHandleRequest{Path: "0/a.txt"})
	attr, _ := s.Getattr(ctx, &guestpb.HomeNodeRequest{Path: "0/a.txt"})
	set, _ := s.Setattr(ctx, &guestpb.HomeSetattrRequest{Path: "0/a.txt"})
	closed, _ := s.Release(ctx, &guestpb.HomeHandleRequest{})
	for name, errno := range map[string]int32{
		"Read": read.GetErrno(), "Write": write.GetErrno(), "Fsync": fsync.GetErrno(), "Getattr": attr.GetErrno(), "Setattr": set.GetErrno(), "Release": closed.GetErrno(),
	} {
		if errno != 0 {
			t.Errorf("%s with no handle = %v, want 0", name, syscall.Errno(errno))
		}
	}
	taken, _ := s.Lock(ctx, &guestpb.HomeLockRequest{Type: unix.F_WRLCK})
	probed, _ := s.Getlk(ctx, &guestpb.HomeLockRequest{Type: unix.F_WRLCK})
	released, _ := s.LockRelease(ctx, &guestpb.HomeLockRequest{})
	for name, errno := range map[string]int32{"Lock": taken.GetErrno(), "Getlk": probed.GetErrno(), "LockRelease": released.GetErrno()} {
		if syscall.Errno(errno) != unix.EBADFD {
			t.Errorf("%s with no handle = %v, want EBADFD", name, syscall.Errno(errno))
		}
	}
}

// The reopen that recovers a handle after a restart answers ESTALE, the
// guest's sign to fence, whatever now stands at its path in place of the
// file whose node it names, a running program included, which a write
// handle cannot open again.
func TestRecoveryOfAHandleWhosePathHoldsAnotherKindOfFileIsStale(t *testing.T) {
	for _, kind := range []string{"symlink", "directory", "FIFO", "running program"} {
		t.Run(kind, func(t *testing.T) {
			dir, p := lockDir(t)
			f := openIn(t, lockVM(t, dir), 1, 0)
			restarted := lockVM(t, dir)
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			var err error
			switch kind {
			case "symlink":
				err = os.Symlink("dir/login.json", p)
			case "directory":
				err = os.Mkdir(p, 0o700)
			case "FIFO":
				err = unix.Mkfifo(p, 0o600)
			default:
				err = runAt(t, p)
			}
			if err != nil {
				t.Fatal(err)
			}
			r, _ := restarted.Getattr(t.Context(), &guestpb.HomeNodeRequest{Path: "0/a.txt", Handle: f.h})
			if syscall.Errno(r.GetErrno()) != unix.ESTALE {
				t.Errorf("the reopen = %v, want ESTALE", syscall.Errno(r.GetErrno()))
			}
		})
	}
}

// runAt starts a copy of sleep at p, renamed there while it runs.
func runAt(t *testing.T, p string) error {
	t.Helper()
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		return err
	}
	data, err := os.ReadFile(sleep)
	if err != nil {
		return err
	}
	prog := filepath.Join(filepath.Dir(p), "prog")
	if err := os.WriteFile(prog, data, 0o700); err != nil {
		return err
	}
	cmd := exec.Command(prog, "60")
	if err := cmd.Start(); err != nil {
		return err
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return os.Rename(prog, p)
}

// A pinned file's share whose path now leads out of it, through an
// absolute symlink, does not hold the handle's file: its reopen is stale.
func TestRecoveryOfAPinnedFileWhosePathLeadsOutIsStale(t *testing.T) {
	dir, p := lockDir(t)
	pinned := func() *server {
		s := newServer(Config{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Shares: []Share{{Source: filepath.Join(dir, "home"), Subpath: "a.txt"}}}, Reserve{MinFree: -1})
		t.Cleanup(s.close)
		return s
	}
	h := handle(1, unix.O_RDWR)
	r, _ := pinned().Open(t.Context(), &guestpb.HomeOpenRequest{Path: "0", Handle: h})
	if r.GetErrno() != 0 {
		t.Fatalf("open the pinned file = %v", syscall.Errno(r.GetErrno()))
	}
	h.Node = r.GetAttr().GetNode()
	restarted := pinned()
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "outside/secret"), p); err != nil {
		t.Fatal(err)
	}
	if a, _ := restarted.Getattr(t.Context(), &guestpb.HomeNodeRequest{Path: "0", Handle: h}); syscall.Errno(a.GetErrno()) != unix.ESTALE {
		t.Errorf("the reopen = %v, want ESTALE", syscall.Errno(a.GetErrno()))
	}
}

// A handle id given the same host file through another share names another
// file to the guest, with its own locks: a LockRelease or Release through
// the old binding is refused and leaves the other share's lock. A rebind
// to another open of the same file through the same share is the file the
// caller means, and a lock call through it runs.
func TestHandleReboundThroughAnotherShareOfItsFileIsRefused(t *testing.T) {
	dir, _ := lockDir(t)
	s, other := twoShares(t, dir), lockVM(t, dir)
	a, b := openIn(t, s, 1, 0), openIn(t, s, 2, 1)
	if errno := lock(t, s, b.span(1, unix.F_WRLCK, 5, 5)); errno != 0 {
		t.Fatal(errno)
	}
	openToLock(t, s, 1, "1/a.txt", unix.O_RDWR)
	released, _ := s.LockRelease(t.Context(), a.whole(1, unix.F_UNLCK))
	closed, _ := s.Release(t.Context(), &guestpb.HomeHandleRequest{Handle: a.h})
	peer := openToLock(t, other, 1, "0/a.txt", unix.O_RDWR)
	held, _ := other.Getlk(t.Context(), peer.span(9, unix.F_WRLCK, 5, 5))
	if syscall.Errno(released.GetErrno()) != unix.EBADFD || syscall.Errno(closed.GetErrno()) != unix.ESTALE || held.GetType() != unix.F_WRLCK {
		t.Errorf("through the old binding: LockRelease %v, Release %v, byte 5 %v; want EBADFD, ESTALE, F_WRLCK",
			syscall.Errno(released.GetErrno()), syscall.Errno(closed.GetErrno()), held.GetType())
	}
	openToLock(t, s, 2, "1/a.txt", unix.O_RDWR)
	if errno := lock(t, s, b.span(2, unix.F_WRLCK, 7, 7)); errno != 0 {
		t.Errorf("a lock through a handle rebound to its own file and share = %v, want 0", errno)
	}
}

// One owner's locks on one host file reached through two writable shares
// are kept apart, as the guest keeps them on two inodes: a LockRelease
// through one share leaves the range taken through the other, and the two
// conflict on the host, as two VMs' locks do.
func TestOwnersLocksThroughTwoWritableSharesAreApart(t *testing.T) {
	dir, _ := lockDir(t)
	s, other := twoShares(t, dir), lockVM(t, dir)
	a := openToLock(t, s, 1, "0/a.txt", unix.O_RDWR)
	b := openToLock(t, s, 2, "1/a.txt", unix.O_RDWR)
	for _, req := range []*guestpb.HomeLockRequest{a.span(1, unix.F_WRLCK, 0, 0), b.span(1, unix.F_WRLCK, 5, 5)} {
		if errno := lock(t, s, req); errno != 0 {
			t.Fatal(errno)
		}
	}
	if errno := lock(t, s, b.span(1, unix.F_WRLCK, 0, 0)); errno != unix.EAGAIN {
		t.Errorf("the owner's byte 0 through the second share = %v, want EAGAIN: it holds it through the first", errno)
	}
	if r, _ := s.LockRelease(t.Context(), a.whole(1, unix.F_UNLCK)); r.GetErrno() != 0 {
		t.Fatalf("lock release = %v", syscall.Errno(r.GetErrno()))
	}
	peer := openToLock(t, other, 1, "0/a.txt", unix.O_RDWR)
	first, _ := other.Getlk(t.Context(), peer.span(9, unix.F_WRLCK, 0, 0))
	second, _ := other.Getlk(t.Context(), peer.span(9, unix.F_WRLCK, 5, 5))
	if first.GetType() != unix.F_UNLCK || second.GetType() != unix.F_WRLCK {
		t.Errorf("after the release through the first share: byte 0 %v, byte 5 %v; want F_UNLCK, F_WRLCK", first.GetType(), second.GetType())
	}
}
