//go:build kvm

package home

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// startChild starts cmd, failing t first if this process holds a file open
// on a home mount it serves. os/exec starts a child with vfork, and since
// Linux 7.3, 6.18.53 and Ubuntu's 7.0.0-1020 the child closes its
// close-on-exec files before the kernel lets the starting thread go. Closing a file on the mount sends a
// FLUSH that only this process answers, while that thread keeps its P: a
// garbage collection, or a single P, then stops the whole process.
func startChild(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	mountinfo, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		t.Fatal(err)
	}
	var roots []string
	for line := range strings.Lines(string(mountinfo)) {
		mount, fsys, _ := strings.Cut(line, " - ")
		if strings.HasPrefix(fsys, "fuse.cloudfield ") {
			roots = append(roots, strings.Fields(mount)[4])
		}
	}
	held, err := heldUnder(roots)
	if err != nil {
		t.Fatal(err)
	}
	if len(held) > 0 {
		t.Fatalf("starting %s while this process holds %s open on a home mount it serves can deadlock it: start children before opening files there", cmd.Path, strings.Join(held, ", "))
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
}

// combinedOutput is cmd.CombinedOutput, started by startChild.
func combinedOutput(t *testing.T, cmd *exec.Cmd) ([]byte, error) {
	t.Helper()
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	startChild(t, cmd)
	err := cmd.Wait()
	return out.Bytes(), err
}

// TestHostLockTries is not a test: startHostLocker runs it as a host
// process that, for each kind it reads, takes takeExclusive's lock of the
// file HOME_LOCK_TRIES names, prints "locked" or why not, and drops it.
func TestHostLockTries(t *testing.T) {
	p := os.Getenv("HOME_LOCK_TRIES")
	if p == "" {
		t.Skip("a helper process of startHostLocker")
	}
	kinds := bufio.NewScanner(os.Stdin)
	for kinds.Scan() {
		f, err := os.OpenFile(p, os.O_RDWR, 0)
		if err == nil {
			err = takeExclusive(f, kinds.Text())
			_ = f.Close()
		}
		if err == nil {
			fmt.Println("locked")
		} else {
			fmt.Println(err)
		}
	}
}

// hostLocker is a host process, started before the test opens a file on
// its mounts, that tries locks of one host file.
type hostLocker struct {
	t   *testing.T
	in  io.Writer
	out *bufio.Reader
}

func startHostLocker(t *testing.T, host string) *hostLocker {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHostLockTries$")
	cmd.Env = append(os.Environ(), "HOME_LOCK_TRIES="+host)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	startChild(t, cmd)
	t.Cleanup(func() { _ = in.Close(); _ = cmd.Wait() })
	return &hostLocker{t: t, in: in, out: bufio.NewReader(out)}
}

// took reports whether the host process could take an exclusive lock of
// kind, "fcntl" or "flock", which it lets go at once.
func (h *hostLocker) took(kind string) bool {
	h.t.Helper()
	if _, err := io.WriteString(h.in, kind+"\n"); err != nil {
		h.t.Fatal(err)
	}
	line, err := h.out.ReadString('\n')
	if err != nil {
		h.t.Fatal(err)
	}
	return strings.TrimSpace(line) == "locked"
}
