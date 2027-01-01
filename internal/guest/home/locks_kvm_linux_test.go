//go:build kvm

package home

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
)

// lockMounts mounts one home twice with locks, as two VMs' helpers do,
// each on a service of its own, and returns the host file 0/a.txt names
// and its path in each mount. It needs no VM, only root for the FUSE
// mounts, so it runs in make test-kvm.
func lockMounts(t *testing.T) (host, a, b string) {
	t.Helper()
	return lockMountsWith(t, nil)
}

// lockMountsWith is lockMounts with hook, if not nil, outermost on the
// service of mount a.
func lockMountsWith(t *testing.T, hook grpc.UnaryServerInterceptor) (host, a, b string) {
	t.Helper()
	dir := t.TempDir()
	share := filepath.Join(dir, "home")
	if err := os.Mkdir(share, 0o755); err != nil {
		t.Fatal(err)
	}
	host = filepath.Join(share, "a.txt")
	if err := os.WriteFile(host, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	var mnts []string
	for _, vm := range []string{"a", "b"} {
		socket, mnt := filepath.Join(dir, vm+".sock"), filepath.Join(dir, vm)
		if err := os.Mkdir(mnt, 0o755); err != nil {
			t.Fatal(err)
		}
		l, err := net.Listen("unix", socket)
		if err != nil {
			t.Fatal(err)
		}
		served := make(chan error, 1)
		cfg := Config{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Shares: []Share{{Source: share}}}
		go func() {
			if vm == "a" && hook != nil {
				served <- serveWith(l, cfg, hook)
				return
			}
			served <- Serve(l, cfg, Reserve{MinFree: -1}, "")
		}()
		t.Cleanup(func() { _ = l.Close(); <-served })
		if err = mount(mnt, func(ctx context.Context) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}, true, nil, nil); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = unix.Unmount(mnt, unix.MNT_DETACH) })
		mnts = append(mnts, filepath.Join(mnt, "0", "a.txt"))
	}
	return host, mnts[0], mnts[1]
}

func openRW(t *testing.T, p string) *os.File {
	t.Helper()
	f, err := os.OpenFile(p, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func fcntlLock(f *os.File, cmd int, typ int16) error {
	return unix.FcntlFlock(f.Fd(), cmd, &unix.Flock_t{Type: typ})
}

// inThread runs fn on a locked thread of its own, as a program blocked in
// a lock call is.
func inThread(fn func() error) <-chan error {
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		done <- fn()
	}()
	return done
}

func waitDone(t *testing.T, name string, done <-chan error, within time.Duration) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	case <-time.After(within):
		t.Fatalf("%s did not return within %v", name, within)
	}
}

func notDone(t *testing.T, name string, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		t.Fatalf("%s returned %v while the other mount held the lock", name, err)
	case <-time.After(300 * time.Millisecond):
	}
}

// fcntl and flock locks taken through one mount hold against the other
// mount and a host process; a waiter in the other mount takes the lock
// once it is let go.
func TestKVMLocksHoldAcrossTwoMounts(t *testing.T) {
	host, a, b := lockMounts(t)
	hostLocks := startHostLocker(t, host)
	fa, fb := openRW(t, a), openRW(t, b)

	if err := fcntlLock(fa, unix.F_SETLK, unix.F_WRLCK); err != nil {
		t.Fatalf("fcntl write lock in A: %v", err)
	}
	if err := fcntlLock(fb, unix.F_SETLK, unix.F_RDLCK); !errors.Is(err, unix.EAGAIN) {
		t.Errorf("fcntl read lock in B while A holds = %v, want EAGAIN", err)
	}
	got := unix.Flock_t{Type: unix.F_RDLCK}
	if err := unix.FcntlFlock(fb.Fd(), unix.F_GETLK, &got); err != nil || got.Type != unix.F_WRLCK {
		t.Errorf("F_GETLK in B = %+v, %v; want A's write lock", got, err)
	}
	if hostLocks.took("fcntl") {
		t.Error("a host process took the fcntl lock A holds")
	}
	waiter := inThread(func() error { return fcntlLock(fb, unix.F_SETLKW, unix.F_WRLCK) })
	notDone(t, "fcntl wait in B", waiter)
	if err := fcntlLock(fa, unix.F_SETLK, unix.F_UNLCK); err != nil {
		t.Fatal(err)
	}
	waitDone(t, "fcntl wait in B after A's unlock", waiter, 5*time.Second)
	if err := fcntlLock(fa, unix.F_SETLK, unix.F_RDLCK); !errors.Is(err, unix.EAGAIN) {
		t.Errorf("fcntl read lock in A while B holds = %v, want EAGAIN", err)
	}
	if err := fcntlLock(fb, unix.F_SETLK, unix.F_UNLCK); err != nil {
		t.Fatal(err)
	}

	if err := unix.Flock(int(fa.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatalf("flock in A: %v", err)
	}
	if err := unix.Flock(int(fb.Fd()), unix.LOCK_SH|unix.LOCK_NB); !errors.Is(err, unix.EWOULDBLOCK) {
		t.Errorf("flock in B while A holds = %v, want EWOULDBLOCK", err)
	}
	if hostLocks.took("flock") {
		t.Error("a host process took the flock A holds")
	}
	waiter = inThread(func() error { return unix.Flock(int(fb.Fd()), unix.LOCK_SH) })
	notDone(t, "shared flock wait in B", waiter)
	if err := unix.Flock(int(fa.Fd()), unix.LOCK_SH); err != nil {
		t.Fatalf("flock conversion to shared in A: %v", err)
	}
	waitDone(t, "shared flock wait in B once A holds it shared", waiter, 5*time.Second)
	waiter = inThread(func() error { return unix.Flock(int(fa.Fd()), unix.LOCK_EX) })
	notDone(t, "flock conversion to exclusive in A", waiter)
	if err := unix.Flock(int(fb.Fd()), unix.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	waitDone(t, "flock conversion to exclusive in A after B's unlock", waiter, 5*time.Second)
	if err := unix.Flock(int(fb.Fd()), unix.LOCK_SH|unix.LOCK_NB); !errors.Is(err, unix.EWOULDBLOCK) {
		t.Errorf("flock in B while A holds it exclusive = %v, want EWOULDBLOCK", err)
	}
}

// eventually retries take until it succeeds or 5 seconds pass: a Release
// reaches the service after close(2) returned.
func eventually(take func() error) error {
	err := take()
	for deadline := time.Now().Add(5 * time.Second); err != nil && time.Now().Before(deadline); err = take() {
		time.Sleep(20 * time.Millisecond)
	}
	return err
}

// Closing any descriptor of the file ends its process's fcntl locks on it,
// as in Linux; a flock lasts until its own open file is closed.
func TestKVMCloseEndsTheOwnersLocks(t *testing.T) {
	_, a, b := lockMounts(t)
	fa, fb := openRW(t, a), openRW(t, b)
	other, err := os.OpenFile(a, os.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err = fcntlLock(fa, unix.F_SETLK, unix.F_WRLCK); err != nil {
		t.Fatal(err)
	}
	if err = unix.Flock(int(fa.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if err = other.Close(); err != nil {
		t.Fatal(err)
	}
	if err = fcntlLock(fb, unix.F_SETLK, unix.F_WRLCK); err != nil {
		t.Errorf("fcntl lock in B after A closed another descriptor = %v, want it taken", err)
	}
	if err = unix.Flock(int(fb.Fd()), unix.LOCK_EX|unix.LOCK_NB); !errors.Is(err, unix.EWOULDBLOCK) {
		t.Errorf("flock in B = %v, want EWOULDBLOCK: A's open file still holds it", err)
	}
	if err = fa.Close(); err != nil {
		t.Fatal(err)
	}
	if err = eventually(func() error { return unix.Flock(int(fb.Fd()), unix.LOCK_EX|unix.LOCK_NB) }); err != nil {
		t.Errorf("flock in B after A closed its open file = %v, want it taken", err)
	}
}

// waitInterrupted is a program in mount B whose blocking lock of kind,
// made once it reads a line, is interrupted by SIGALRM after a second; its
// handler ends the program with status 3, so the call must return EINTR
// rather than restart.
const waitInterrupted = `import fcntl, signal, sys
signal.signal(signal.SIGALRM, lambda *_: sys.exit(3))
f = open(sys.argv[2], "r+")
sys.stdin.readline()
signal.alarm(1)
(fcntl.flock if sys.argv[1] == "flock" else fcntl.lockf)(f, fcntl.LOCK_EX)
`

// A program whose wait is interrupted gets EINTR from it, and its repeat
// left nothing taken: the holder keeps the lock, and once it lets go a host
// process takes it.
func TestKVMInterruptedWaiterTakesNothing(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"fcntl", "flock"} {
		t.Run(kind, func(t *testing.T) {
			host, a, b := lockMounts(t)
			hostLocks := startHostLocker(t, host)
			waiter := exec.Command(python, "-c", waitInterrupted, kind, b)
			wait, err := waiter.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			startChild(t, waiter)
			t.Cleanup(func() { _ = waiter.Process.Kill(); _ = waiter.Wait() })
			fa := openRW(t, a)
			take, let := func() error { return fcntlLock(fa, unix.F_SETLK, unix.F_WRLCK) }, func() error { return fcntlLock(fa, unix.F_SETLK, unix.F_UNLCK) }
			if kind == "flock" {
				take, let = func() error { return unix.Flock(int(fa.Fd()), unix.LOCK_EX|unix.LOCK_NB) }, func() error { return unix.Flock(int(fa.Fd()), unix.LOCK_UN) }
			}
			if err = take(); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			if _, err = io.WriteString(wait, "\n"); err != nil {
				t.Fatal(err)
			}
			err = waiter.Wait()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 3 {
				t.Fatalf("the interrupted waiter ended with %v, want status 3 from its handler", err)
			}
			if d := time.Since(start); d > 9*time.Second {
				t.Errorf("the interrupted waiter took %v, want it ended within its slice", d)
			}
			if hostLocks.took(kind) {
				t.Fatal("a host process took the lock A still holds")
			}
			if err = let(); err != nil {
				t.Fatal(err)
			}
			if !hostLocks.took(kind) {
				t.Error("a host process could not take the lock after A let go: the interrupted waiter left one")
			}
		})
	}
}
