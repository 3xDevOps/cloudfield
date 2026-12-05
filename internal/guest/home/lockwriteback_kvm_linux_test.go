//go:build kvm

package home

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc"

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// serveWith serves as Serve does, with hook outermost.
func serveWith(l net.Listener, cfg Config, hook grpc.UnaryServerInterceptor) error {
	s := newServer(cfg, Reserve{MinFree: -1})
	defer s.close()
	ticks := time.NewTicker(leaseTick)
	defer ticks.Stop()
	stop := make(chan struct{})
	defer close(stop)
	go s.lease(ticks.C, stop, time.Now)
	k := newKept()
	return newGRPC(s, k, hook, s.gate(k.service), k.intercept).Serve(l)
}

// slowWrites holds the service's Writes until release is closed, while
// release is set, and answers them errno, while that is set.
type slowWrites struct {
	mu      sync.Mutex
	release chan struct{}
	errno   syscall.Errno
	arrived chan struct{}
}

func (w *slowWrites) intercept(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	if path.Base(info.FullMethod) != "Write" {
		return handler(ctx, req)
	}
	w.mu.Lock()
	release, errno := w.release, w.errno
	w.mu.Unlock()
	if release != nil {
		w.arrived <- struct{}{}
		<-release
	}
	if errno != 0 {
		return &guestpb.HomeWriteReply{Errno: int32(errno)}, nil
	}
	return handler(ctx, req)
}

func (w *slowWrites) set(release chan struct{}, errno syscall.Errno) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.release, w.errno = release, errno
}

// lockCommands is a program that maps its file shared and runs the
// commands it reads, a lock call (LOCK_EX, LOCK_SH, LOCK_UN) or a store,
// printing ok or the error's name for each.
const lockCommands = `
import errno, fcntl, mmap, os, sys
kind, path = sys.argv[1], sys.argv[2]
lock = fcntl.flock if kind == "flock" else fcntl.lockf
fd = os.open(path, os.O_RDWR)
m = mmap.mmap(fd, 5, mmap.MAP_SHARED, mmap.PROT_READ | mmap.PROT_WRITE)
for line in sys.stdin:
    cmd = line.split()
    try:
        if cmd[0] == "store":
            m[0:5] = cmd[1].encode()
        else:
            lock(fd, getattr(fcntl, cmd[0]))
        print("ok", flush=True)
    except OSError as e:
        print(errno.errorcode[e.errno], flush=True)
`

// lockProgram is a child process running lockCommands.
type lockProgram struct {
	t       *testing.T
	in      io.Writer
	answers chan string
}

func startLockProgram(t *testing.T, kind, path string) *lockProgram {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(python, "-c", lockCommands, kind, path)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	p := &lockProgram{t: t, in: in, answers: make(chan string, 1)}
	go func() {
		lines := bufio.NewScanner(out)
		for lines.Scan() {
			p.answers <- lines.Text()
		}
		close(p.answers)
	}()
	return p
}

func (p *lockProgram) send(c string) {
	p.t.Helper()
	if _, err := io.WriteString(p.in, c+"\n"); err != nil {
		p.t.Fatal(err)
	}
}

func (p *lockProgram) answer(c string) string {
	p.t.Helper()
	select {
	case got := <-p.answers:
		return got
	case <-time.After(10 * time.Second):
		p.t.Fatalf("%s did not return within 10s", c)
		return ""
	}
}

func (p *lockProgram) run(c, want string) {
	p.t.Helper()
	p.send(c)
	if got := p.answer(c); got != want {
		p.t.Fatalf("%s = %s, want %s", c, got, want)
	}
}

// takeExclusive takes an exclusive lock of kind through f without waiting.
func takeExclusive(f *os.File, kind string) error {
	if kind == "flock" {
		return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	}
	return fcntlLock(f, unix.F_SETLK, unix.F_WRLCK)
}

// A downgrade or unlock with a dirty shared page returns only once the
// service answered the page's Write, which it delays, and the host has
// the bytes; meanwhile other programs' calls on the mount are answered.
// With the Write failing, the unlock fails with its errno and the lock is
// still held.
func TestKVMSlowWriteBackBeforeAnUnlock(t *testing.T) {
	for _, kind := range []string{"flock", "fcntl"} {
		t.Run(kind, func(t *testing.T) {
			writes := &slowWrites{arrived: make(chan struct{}, 16)}
			host, a, b := lockMountsWith(t, writes.intercept)
			if err := os.WriteFile(filepath.Join(filepath.Dir(host), "other.txt"), []byte("other"), 0o644); err != nil {
				t.Fatal(err)
			}
			other := filepath.Join(filepath.Dir(a), "other.txt")
			fb := openRW(t, b)
			takeInB := func() error { return takeExclusive(fb, kind) }
			p := startLockProgram(t, kind, a)
			send, answer, run := p.send, p.answer, p.run

			run("LOCK_EX", "ok")
			run("store AAAAA", "ok")
			if got := hostBytes(t, host); got != "hello" {
				t.Fatalf("the host file holds %q before the downgrade, want it unchanged", got)
			}
			release := make(chan struct{})
			let := sync.OnceFunc(func() { close(release) })
			t.Cleanup(let)
			writes.set(release, 0)
			send("LOCK_SH")
			select {
			case <-writes.arrived:
			case <-time.After(10 * time.Second):
				t.Fatal("no Write of the stored page reached the service within 10s of the downgrade")
			}
			select {
			case got := <-p.answers:
				t.Fatalf("the downgrade returned %s while its page's Write was held", got)
			case <-time.After(300 * time.Millisecond):
			}
			for name, call := range map[string]func() error{
				"a read of another file": func() error {
					got, rerr := os.ReadFile(other)
					if rerr == nil && string(got) != "other" {
						rerr = fmt.Errorf("read %q", got)
					}
					return rerr
				},
				"a flock of another file": func() error {
					f, oerr := os.Open(other)
					if oerr != nil {
						return oerr
					}
					defer func() { _ = f.Close() }()
					if ferr := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); ferr != nil {
						return ferr
					}
					return unix.Flock(int(f.Fd()), unix.LOCK_UN)
				},
				"a stat of the file": func() error { _, serr := os.Stat(a); return serr },
			} {
				waitDone(t, name+" during the held Write", inThread(call), 5*time.Second)
			}
			if got := hostBytes(t, host); got != "hello" {
				t.Errorf("the host file holds %q while the Write is held, want it unchanged", got)
			}
			writes.set(nil, 0)
			let()
			if got := answer("LOCK_SH"); got != "ok" {
				t.Fatalf("the downgrade = %s, want ok", got)
			}
			if got := hostBytes(t, host); got != "AAAAA" {
				t.Errorf("the host file holds %q once the downgrade returned, want the stored bytes", got)
			}

			run("LOCK_EX", "ok")
			run("store CCCCC", "ok")
			writes.set(nil, unix.ENOSPC)
			run("LOCK_UN", "ENOSPC")
			if err := takeInB(); !errors.Is(err, unix.EAGAIN) {
				t.Errorf("an exclusive lock in B after the failed unlock = %v, want EAGAIN: A still holds it", err)
			}
			writes.set(nil, 0)
			run("LOCK_UN", "ok")
			if err := takeInB(); err != nil {
				t.Errorf("an exclusive lock in B after A's unlock = %v", err)
			}
			t.Logf("the host file holds %q after the failed Write and the unlock", hostBytes(t, host))
		})
	}
}

// Past the cap of lock calls waiting for their file's writeback, lowered
// to one here, an unlock that needs a writeback answers ENOLCK at once,
// writes nothing back and keeps its lock, while the first waits for its
// held Write and a read of the mount is answered; once the Write is
// answered, both unlock.
func TestKVMWriteBacksAreCapped(t *testing.T) {
	old := maxWritingBack
	t.Cleanup(func() { maxWritingBack = old })
	maxWritingBack = 1
	for _, kind := range []string{"flock", "fcntl"} {
		t.Run(kind, func(t *testing.T) {
			writes := &slowWrites{arrived: make(chan struct{}, 16)}
			host, a, b := lockMountsWith(t, writes.intercept)
			second := filepath.Join(filepath.Dir(host), "c.txt")
			if err := os.WriteFile(second, []byte("world"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(filepath.Dir(host), "other.txt"), []byte("other"), 0o644); err != nil {
				t.Fatal(err)
			}
			fb := openRW(t, filepath.Join(filepath.Dir(b), "c.txt"))
			p1, p2 := startLockProgram(t, kind, a), startLockProgram(t, kind, filepath.Join(filepath.Dir(a), "c.txt"))
			for _, p := range []*lockProgram{p1, p2} {
				p.run("LOCK_EX", "ok")
				p.run("store AAAAA", "ok")
			}
			release := make(chan struct{})
			let := sync.OnceFunc(func() { close(release) })
			t.Cleanup(let)
			writes.set(release, 0)
			p1.send("LOCK_UN")
			select {
			case <-writes.arrived:
			case <-time.After(10 * time.Second):
				t.Fatal("no Write of the first file's page reached the service within 10s of its unlock")
			}
			p2.run("LOCK_UN", "ENOLCK")
			if got := hostBytes(t, second); got != "world" {
				t.Errorf("the second host file holds %q after the refused unlock, want it unchanged", got)
			}
			if err := takeExclusive(fb, kind); !errors.Is(err, unix.EAGAIN) {
				t.Errorf("an exclusive lock in B after the refused unlock = %v, want EAGAIN: A still holds it", err)
			}
			waitDone(t, "a read of another file during the held Write", inThread(func() error {
				got, err := os.ReadFile(filepath.Join(filepath.Dir(a), "other.txt"))
				if err == nil && string(got) != "other" {
					err = fmt.Errorf("read %q", got)
				}
				return err
			}), 5*time.Second)
			writes.set(nil, 0)
			let()
			if got := p1.answer("LOCK_UN"); got != "ok" {
				t.Fatalf("the first unlock = %s, want ok", got)
			}
			p2.run("LOCK_UN", "ok")
			if got := hostBytes(t, second); got != "AAAAA" {
				t.Errorf("the second host file holds %q after its unlock, want the stored bytes", got)
			}
			if err := takeExclusive(fb, kind); err != nil {
				t.Errorf("an exclusive lock in B after both unlocks = %v", err)
			}
		})
	}
}
