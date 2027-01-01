//go:build kvm

package home

import (
	"bufio"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// holderCommands is a program that opens each file of its arguments,
// path=read or path=write, takes that lock of the whole file, prints held,
// and then runs the commands it reads: statfs of a path, read of a file by
// name, or lock, a second read lock of a file without waiting; it prints
// ok or the error's name for each.
const holderCommands = `
import errno, fcntl, os, sys
fds = {}
for arg in sys.argv[1:]:
    path, mode = arg.split("=")
    fd = os.open(path, os.O_RDWR)
    fcntl.lockf(fd, fcntl.LOCK_SH if mode == "read" else fcntl.LOCK_EX)
    fds[os.path.basename(path)] = fd
print("held", flush=True)
for line in sys.stdin:
    cmd = line.split()
    try:
        if cmd[0] == "statfs":
            os.statvfs(cmd[1])
        elif cmd[0] == "read":
            os.pread(fds[cmd[1]], 1, 0)
        else:
            fcntl.lockf(fds[cmd[1]], fcntl.LOCK_SH | fcntl.LOCK_NB, 1, 100)
        print("ok", flush=True)
    except OSError as e:
        print(errno.errorcode[e.errno], flush=True)
`

// startHolder starts holderCommands with locks, path=mode each, and
// waits until it holds them.
func startHolder(t *testing.T, locks ...string) *lockProgram {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(python, append([]string{"-c", holderCommands}, locks...)...)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	startChild(t, cmd)
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	p := &lockProgram{t: t, in: in, answers: make(chan string, 1)}
	go func() {
		lines := bufio.NewScanner(out)
		for lines.Scan() {
			p.answers <- lines.Text()
		}
		close(p.answers)
	}()
	if got := p.answer("taking the locks"); got != "held" {
		t.Fatalf("the holder printed %q, want held", got)
	}
	return p
}

// restartingMount mounts a share holding files, each "old", with locks on
// a service that serves again on its socket whenever it stops.
func restartingMount(t *testing.T, files ...string) (r *restarting, share, mnt string) {
	t.Helper()
	dir := t.TempDir()
	share, mnt = filepath.Join(dir, "home"), filepath.Join(dir, "mnt")
	for _, d := range []string{share, mnt} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range files {
		if err := os.WriteFile(filepath.Join(share, name), []byte("old"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r = &restarting{t: t, share: share, socket: filepath.Join(dir, "home.sock"), stopped: make(chan struct{}), ended: make(chan struct{})}
	go r.serve()
	t.Cleanup(func() {
		close(r.stopped)
		r.mu.Lock()
		g := r.current
		r.mu.Unlock()
		g.Stop()
		<-r.ended
	})
	if err := mount(mnt, func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", r.socket)
	}, true, nil, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Unmount(mnt, unix.MNT_DETACH) })
	return r, share, mnt
}

// restart stops the service; a new run serves the socket.
func (r *restarting) restart(t *testing.T) {
	t.Helper()
	r.mu.Lock()
	g, restarts := r.current, r.restarts
	r.mu.Unlock()
	g.Stop()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		r.mu.Lock()
		now := r.restarts
		r.mu.Unlock()
		if now > restarts {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the service did not start again within 10s")
		}
	}
}

// A new run of the file service holds none of the VM's locks. Once the
// guest hears it, from a program's statfs, it takes the shared lock again
// through the handle, reopened, so a host process cannot take the file;
// it fences the file whose lock was exclusive: a read through its handle
// answers EIO, and the console line names it and the cause.
func TestKVMNewServiceRunRetakesSharedAndFencesExclusive(t *testing.T) {
	r, share, mnt := restartingMount(t, "s.txt", "x.txt")
	log := captureLog(t)
	hostLocks := startHostLocker(t, filepath.Join(share, "s.txt"))
	p := startHolder(t, filepath.Join(mnt, "0", "s.txt")+"=read", filepath.Join(mnt, "0", "x.txt")+"=write")
	if hostLocks.took("fcntl") {
		t.Fatal("a host process took the write lock of s.txt while the holder had a read lock")
	}
	r.restart(t)
	p.run("statfs "+filepath.Join(mnt, "0"), "ok")
	// A lock call of the program waits for the recovery to end.
	p.run("lock s.txt", "ok")
	if hostLocks.took("fcntl") {
		t.Error("a host process took the write lock of s.txt after the recovery: the read lock was not taken again")
	}
	p.run("read x.txt", "EIO")
	p.run("read s.txt", "ok")
	lines := fenceLines(log)
	if len(lines) != 1 || !strings.Contains(lines[0], "path=0/x.txt") || !strings.Contains(lines[0], `cause="new service run"`) {
		t.Errorf("console lines %q, want one naming 0/x.txt and the new service run", lines)
	}
}

// A host process that takes the file's write lock between the two runs
// makes the retake of the read lock fail: the file is fenced.
func TestKVMConflictingRetakeFences(t *testing.T) {
	r, share, mnt := restartingMount(t, "s.txt")
	log := captureLog(t)
	p := startHolder(t, filepath.Join(mnt, "0", "s.txt")+"=read")
	r.restart(t)
	host, err := os.OpenFile(filepath.Join(share, "s.txt"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Close() })
	if err = unix.FcntlFlock(host.Fd(), unix.F_OFD_SETLK, &unix.Flock_t{Type: unix.F_WRLCK}); err != nil {
		t.Fatalf("the host's write lock between the runs = %v, want it taken", err)
	}
	p.run("statfs "+filepath.Join(mnt, "0"), "ok")
	p.run("lock s.txt", "EIO")
	p.run("read s.txt", "EIO")
	lines := fenceLines(log)
	if len(lines) != 1 || !strings.Contains(lines[0], "path=0/s.txt") || !strings.Contains(lines[0], `cause="refused retake"`) {
		t.Errorf("console lines %q, want one naming 0/s.txt and the refused retake", lines)
	}
}
