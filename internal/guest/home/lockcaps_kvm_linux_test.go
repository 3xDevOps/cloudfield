//go:build kvm

package home

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func hostBytes(t *testing.T, host string) string {
	t.Helper()
	b, err := os.ReadFile(host)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// mapStores is a program that maps its file shared and stores bytes under
// an exclusive lock, as the test reads each step it prints and tells it to
// go on: it stores AAAAA, downgrades to shared; takes it exclusive again,
// stores CCCCC, unlocks; unmaps and closes. It is a process of its own, as
// a load or store that faults on a page of the mount waits for the helper,
// which in the test's own process the Go runtime can stop.
const mapStores = `
import fcntl, mmap, os, sys
kind, path = sys.argv[1], sys.argv[2]
lock = fcntl.flock if kind == "flock" else fcntl.lockf
fd = os.open(path, os.O_RDWR)
def step(name):
    print(name, flush=True)
    sys.stdin.readline()
lock(fd, fcntl.LOCK_EX)
m = mmap.mmap(fd, 5, mmap.MAP_SHARED, mmap.PROT_READ | mmap.PROT_WRITE)
m[0:5] = b"AAAAA"
step("stored")
lock(fd, fcntl.LOCK_SH)
step("shared")
lock(fd, fcntl.LOCK_EX)
m[0:5] = b"CCCCC"
lock(fd, fcntl.LOCK_UN)
step("unlocked")
m.close()
os.close(fd)
print("closed", flush=True)
`

// Bytes stored through a shared mapping under an exclusive lock are on the
// host as soon as a downgrade to shared, or an unlock, returns; a page
// left dirty would later overwrite what the other mount wrote under its
// own lock.
func TestKVMWriteBackBeforeADowngrade(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal(err)
	}
	flock := func(how int) func(*os.File) error {
		return func(f *os.File) error { return unix.Flock(int(f.Fd()), how) }
	}
	posix := func(typ int16) func(*os.File) error {
		return func(f *os.File) error { return fcntlLock(f, unix.F_SETLKW, typ) }
	}
	for _, tc := range []struct {
		kind          string
		excl, unlocks func(*os.File) error
	}{
		{"flock", flock(unix.LOCK_EX), flock(unix.LOCK_UN)},
		{"fcntl", posix(unix.F_WRLCK), posix(unix.F_UNLCK)},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			host, a, b := lockMounts(t)
			fb := openRW(t, b)
			cmd := exec.Command(python, "-c", mapStores, tc.kind, a)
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
			lines := bufio.NewReader(out)
			step := func(want string) {
				t.Helper()
				line, rerr := lines.ReadString('\n')
				if rerr != nil || strings.TrimSpace(line) != want {
					t.Fatalf("the program printed %q (%v), want %q", line, rerr, want)
				}
			}
			next := func() {
				t.Helper()
				if _, werr := io.WriteString(in, "\n"); werr != nil {
					t.Fatal(werr)
				}
			}
			step("stored")
			if got := hostBytes(t, host); got != "hello" {
				t.Fatalf("the host file holds %q before the downgrade, want it unchanged", got)
			}
			next()
			step("shared")
			if got := hostBytes(t, host); got != "AAAAA" {
				t.Errorf("the host file holds %q once the downgrade returned, want the stored bytes", got)
			}
			next()
			step("unlocked")
			if got := hostBytes(t, host); got != "CCCCC" {
				t.Errorf("the host file holds %q once the unlock returned, want the stored bytes", got)
			}
			if err = tc.excl(fb); err != nil {
				t.Fatalf("exclusive lock in B: %v", err)
			}
			if _, err = fb.WriteAt([]byte("BBBBB"), 0); err != nil {
				t.Fatal(err)
			}
			if err = tc.unlocks(fb); err != nil {
				t.Fatal(err)
			}
			next()
			step("closed")
			if got := hostBytes(t, host); got != "BBBBB" {
				t.Errorf("the host file holds %q after A unmapped and closed, want B's bytes", got)
			}
		})
	}
}

// inFlight is the number of requests the kernel has sent the mount at dir
// and not had answered.
func inFlight(t *testing.T, dir string) int {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Stat(dir, &st); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(fmt.Sprintf("/sys/fs/fuse/connections/%d/waiting", unix.Minor(st.Dev)))
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// Past maxBlocked blocking lock requests in one mount, the next answers
// ENOLCK at once, and the mount still reads; the blocked ones take their
// lock once the other mount lets go.
func TestKVMBlockedLockRequestsAreCapped(t *testing.T) {
	_, a, b := lockMounts(t)
	fa := openRW(t, a)
	if err := unix.Flock(int(fa.Fd()), unix.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	var waits []<-chan error
	for range maxBlocked {
		f := openRW(t, b)
		waits = append(waits, inThread(func() error { return unix.Flock(int(f.Fd()), unix.LOCK_SH) }))
	}
	mnt := filepath.Dir(filepath.Dir(b))
	for deadline := time.Now().Add(30 * time.Second); inFlight(t, mnt) < maxBlocked; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d requests in flight in B after 30s, want %d", inFlight(t, mnt), maxBlocked)
		}
	}
	past := openRW(t, b)
	over := inThread(func() error { return unix.Flock(int(past.Fd()), unix.LOCK_SH) })
	select {
	case err := <-over:
		if !errors.Is(err, unix.ENOLCK) {
			t.Errorf("a blocking flock past the cap = %v, want ENOLCK", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a blocking flock past the cap did not return within 5s")
	}
	read := inThread(func() error {
		got, err := os.ReadFile(b)
		if err == nil && string(got) != "hello" {
			err = fmt.Errorf("read %q", got)
		}
		return err
	})
	waitDone(t, "a read in B past the cap", read, 5*time.Second)
	if err := unix.Flock(int(fa.Fd()), unix.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	for i, w := range waits {
		waitDone(t, fmt.Sprintf("blocked flock %d", i), w, 60*time.Second)
	}
}
