//go:build kvm

package vm

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// pinnedRel is the made-up login the tests pin, at a path an agent's is.
const pinnedRel = ".claude/.credentials.json"

const pinnedPath = "/root/" + pinnedRel

// pinnedContent is rewrite n of the pinned login: every byte names its
// version, and the two versions have different lengths, one the size of a
// large login.
func pinnedContent(n int) []byte {
	if n%2 == 0 {
		return bytes.Repeat([]byte{'a'}, 182160)
	}
	return bytes.Repeat([]byte{'b'}, 120000)
}

// pinnedReads counts reads of the pinned login by what they held.
type pinnedReads struct {
	reads, whole, empty, short, mixed, other int
	// shapes are the first mixed and other reads, as runs of one byte;
	// shorts counts the short reads by their shape.
	shapes []string
	shorts map[string]int
}

func (r *pinnedReads) add(data []byte) {
	r.reads++
	switch {
	case len(data) == 0:
		r.empty++
		return
	case bytes.Equal(data, pinnedContent(0)) || bytes.Equal(data, pinnedContent(1)):
		r.whole++
		return
	case bytes.Count(data, data[:1]) == len(data) && len(data) < len(pinnedContent(0)):
		r.short++
		if r.shorts == nil {
			r.shorts = map[string]int{}
		}
		r.shorts[fmt.Sprintf("%q*%d", data[0], len(data))]++
		return
	case bytes.HasPrefix(data, pinnedContent(1)) && bytes.Count(data[len(pinnedContent(1)):], []byte{'a'}) == len(data)-len(pinnedContent(1)):
		// The shorter version's bytes, then the longer one's tail: between
		// the service's write and its cut.
		r.mixed++
	default:
		r.other++
	}
	if len(r.shapes) < 10 {
		var runs []string
		for rest := data; len(rest) > 0; {
			n := len(rest) - len(bytes.TrimLeft(rest, string(rest[:1])))
			runs = append(runs, fmt.Sprintf("%q*%d", rest[0], n))
			rest = rest[n:]
		}
		r.shapes = append(r.shapes, strings.Join(runs, ","))
	}
}

func (r pinnedReads) String() string {
	return fmt.Sprintf("reads=%d whole=%d empty=%d short=%d mixed=%d other=%d shapes=%v shorts=%v", r.reads, r.whole, r.empty, r.short, r.mixed, r.other, r.shapes, r.shorts)
}

// rewriteLikeClaudeCode rewrites p in place with the calls Claude Code makes
// when a rename over the file fails: open without O_TRUNC, fstat,
// ftruncate to 0, one write, fchmod, fsync, close.
func rewriteLikeClaudeCode(p string, data []byte) error {
	fd, err := unix.Open(p, unix.O_WRONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err != nil {
		return err
	}
	if err = unix.Ftruncate(fd, 0); err != nil {
		return err
	}
	n, err := unix.Write(fd, data)
	if err == nil && n != len(data) {
		err = fmt.Errorf("wrote %d of %d bytes", n, len(data))
	}
	if err != nil {
		return err
	}
	if err = unix.Fchmod(fd, 0o600); err != nil {
		return err
	}
	if err = unix.Fsync(fd); err != nil {
		return err
	}
	return unix.Close(fd)
}

// TestKVMPinnedLoginNow runs inside a guest, from the test binary, as the
// session user. CLOUDFIELD_VM_TEST_PINNED is one of:
//   - rewrite:<first>:<count>:<per second>: rewrites pinnedPath count times,
//     as Claude Code does, with pinnedContent from first on.
//   - read:<seconds>: reads pinnedPath as Node does until then, or until
//     /tmp/pinned-stop exists, and counts what the reads held.
//   - hold:<tag>: truncates pinnedPath to 0 through an open handle, reports
//     the size fstat then gives, waits for /tmp/pinned-go-<tag>, writes a
//     shorter content and closes.
//   - drop: truncates pinnedPath to 0 and closes with no write.
//   - replace: renames a file over pinnedPath and removes it.
func TestKVMPinnedLoginNow(t *testing.T) {
	mode, arg, _ := strings.Cut(os.Getenv("CLOUDFIELD_VM_TEST_PINNED"), ":")
	switch mode {
	case "rewrite":
		f := strings.Split(arg, ":")
		first, _ := strconv.Atoi(f[0])
		count, _ := strconv.Atoi(f[1])
		rate, _ := strconv.Atoi(f[2])
		start, failed := time.Now(), 0
		for i := range count {
			time.Sleep(time.Until(start.Add(time.Duration(i) * time.Second / time.Duration(rate))))
			if err := rewriteLikeClaudeCode(pinnedPath, pinnedContent(first+i)); err != nil {
				failed++
				fmt.Printf("pinned-writer: rewrite %d: %v\n", i, err)
			}
		}
		fmt.Printf("pinned-writer: rewrites=%d failed=%d seconds=%.1f\n", count, failed, time.Since(start).Seconds())
	case "read":
		seconds, _ := strconv.Atoi(arg)
		var r pinnedReads
		for deadline := time.Now().Add(time.Duration(seconds) * time.Second); time.Now().Before(deadline); {
			if _, err := os.Stat("/tmp/pinned-stop"); err == nil {
				break
			}
			data, err := readLikeNode(pinnedPath)
			// Emptied between fstat and the read.
			if errors.Is(err, io.EOF) {
				data, err = nil, nil
			}
			if err != nil {
				t.Fatal(err)
			}
			r.add(data)
		}
		fmt.Printf("pinned-reader: %s\n", r)
	case "hold":
		fd, err := unix.Open(pinnedPath, unix.O_WRONLY|unix.O_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		if err = unix.Ftruncate(fd, 0); err != nil {
			t.Fatal(err)
		}
		var st unix.Stat_t
		if err = unix.Fstat(fd, &st); err != nil {
			t.Fatal(err)
		}
		fmt.Printf("pinned-hold: size while held=%d\n", st.Size)
		if err = os.WriteFile("/tmp/pinned-held-"+arg, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		for {
			if _, err = os.Stat("/tmp/pinned-go-" + arg); err == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		n, err := unix.Write(fd, []byte("held-"+arg))
		fmt.Printf("pinned-hold: wrote=%d err=%v close=%v\n", n, err, unix.Close(fd))
	case "drop":
		fd, err := unix.Open(pinnedPath, unix.O_WRONLY|unix.O_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		if err = unix.Ftruncate(fd, 0); err != nil {
			t.Fatal(err)
		}
		fmt.Printf("pinned-drop: close=%v\n", unix.Close(fd))
	case "replace":
		tmp := pinnedPath + ".new"
		if err := os.WriteFile(tmp, []byte("replacement"), 0o600); err != nil {
			t.Fatal(err)
		}
		fmt.Printf("pinned-replace: rename=%v unlink=%v\n", unix.Rename(tmp, pinnedPath), unix.Unlink(pinnedPath))
		_ = os.Remove(tmp)
	default:
		t.Skip("runs inside a guest only")
	}
}

// pinnedVMs boots, as session VMs pin a login, two VMs of the account's
// owner that pin the owner's file over itself and one of another member
// that borrows it, and returns the host file.
func pinnedVMs(t *testing.T, e *engine, name string) (string, []string) {
	t.Helper()
	src := filepath.Join(e.root, "..", "src-"+name)
	t.Cleanup(func() { _ = os.RemoveAll(src) })
	owner, borrower := filepath.Join(src, "owner"), filepath.Join(src, "borrower")
	writeHome(t, owner, map[string]string{pinnedRel: string(pinnedContent(1))})
	writeHome(t, borrower, map[string]string{pinnedRel: "{}"})
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := runtime.Mount{HostPath: self, ContainerPath: "/opt/cloudfield-vmtest", ReadOnly: true}
	pin := runtime.Mount{HostPath: owner, Subpath: pinnedRel, ContainerPath: pinnedPath, Kind: runtime.MountPinned}
	keys := []string{"run-" + name + "-own1", "run-" + name + "-own2", "run-" + name + "-borrow"}
	for i, key := range keys {
		home := owner
		if i == 2 {
			home = borrower
		}
		kvmUserSession(t, e, key, runtime.Mount{HostPath: home, ContainerPath: "/root"}, pin, bin)
	}
	return filepath.Join(owner, pinnedRel), keys
}

func pinnedHelper(t *testing.T, e *engine, key, env string) string {
	t.Helper()
	out, code := vmRun(t, e, key, "CLOUDFIELD_VM_TEST_PINNED="+env+" /opt/cloudfield-vmtest -test.run '^TestKVMPinnedLoginNow$' -test.v 2>&1")
	if code != 0 {
		t.Fatalf("%s in %s: %d %s", env, key, code, out)
	}
	return out
}

// readHostWhile reads the host file as Node does until stop is closed.
func readHostWhile(t *testing.T, p string, stop <-chan struct{}) <-chan pinnedReads {
	done := make(chan pinnedReads, 1)
	go func() {
		var r pinnedReads
		for {
			select {
			case <-stop:
				done <- r
				return
			default:
			}
			data, err := readLikeNode(p)
			if errors.Is(err, io.EOF) {
				data, err = nil, nil
			}
			if err != nil {
				t.Error(err)
				done <- r
				return
			}
			r.add(data)
		}
	}()
	return done
}

// TestKVMAPinnedLoginRewriteIsNeverEmpty rewrites a pinned login as Claude
// Code does, 52 times a second, in each VM that pins it, while another VM
// and the host read it. No read finds it empty, the host file keeps its
// inode, and every VM keeps the pin, which a rename or removal still
// cannot take away.
func TestKVMAPinnedLoginRewriteIsNeverEmpty(t *testing.T) {
	e := kvmEngine(t)
	host, keys := pinnedVMs(t, e, "pinrw")
	ino := inode(t, host)
	const rewrites, rate = 1000, 52
	for i, writer := range keys {
		reader := keys[(i+2)%len(keys)]
		stop := make(chan struct{})
		hostReads := readHostWhile(t, host, stop)
		vmReads := make(chan string, 1)
		go func() {
			_, out, errOut, err := e.exec(t.Context(), reader, []string{"/bin/sh", "-c", "rm -f /tmp/pinned-stop; CLOUDFIELD_VM_TEST_PINNED=read:120 /opt/cloudfield-vmtest -test.run '^TestKVMPinnedLoginNow$' -test.v 2>&1"}, "")
			vmReads <- fmt.Sprint(out, errOut, err)
		}()
		out := pinnedHelper(t, e, writer, fmt.Sprintf("rewrite:%d:%d:%d", i, rewrites, rate))
		if _, code := vmRun(t, e, reader, "touch /tmp/pinned-stop"); code != 0 {
			t.Fatal("stop the reader")
		}
		close(stop)
		h, v := <-hostReads, <-vmReads
		t.Logf("%s rewrote: %s", writer, strings.TrimSpace(out))
		t.Logf("host reads: %s", h)
		at := strings.Index(v, "pinned-reader: ")
		if at < 0 {
			t.Fatalf("%s reported nothing: %s", reader, v)
		}
		t.Logf("%s reads: %s", reader, strings.TrimSpace(v[at:]))
		var r pinnedReads
		if _, err := fmt.Sscanf(v[at:], "pinned-reader: reads=%d whole=%d empty=%d short=%d mixed=%d other=%d", &r.reads, &r.whole, &r.empty, &r.short, &r.mixed, &r.other); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, "failed=0") || h.empty > 0 || r.empty > 0 || h.whole == 0 || r.whole == 0 {
			t.Errorf("%s rewriting %s: the host read %s, %s read %s", writer, out, h, reader, r)
		}
		// Past the 1 s a guest trusts a name and its attributes.
		time.Sleep(1500 * time.Millisecond)
	}
	for _, key := range keys {
		if out, _ := vmRun(t, e, key, "grep -c ' "+pinnedPath+" ' /proc/mounts"); strings.TrimSpace(out) != "1" {
			t.Errorf("%s no longer pins the login: %q", key, out)
		}
		if out := pinnedHelper(t, e, key, "replace"); !strings.Contains(out, "rename=device or resource busy unlink=device or resource busy") {
			t.Errorf("%s replaced or removed the pinned login: %s", key, out)
		}
	}
	if got := inode(t, host); got != ino {
		t.Errorf("the host file is inode %d, was %d", got, ino)
	}
	if data, err := os.ReadFile(host); err != nil || !bytes.Equal(data, pinnedContent(2+rewrites-1)) {
		t.Errorf("the host file holds %d bytes, %v; want the last rewrite", len(data), err)
	}
}

// TestKVMAHeldTruncateOutlivesASaveAndRestore saves and restores a VM whose
// program truncated a pinned login and has not written yet: its shorter
// write afterwards leaves exactly the new content in the host file, which
// was whole throughout and keeps its inode.
func TestKVMAHeldTruncateOutlivesASaveAndRestore(t *testing.T) {
	e := kvmEngine(t)
	host, keys := pinnedVMs(t, e, "pinhold")
	ino := inode(t, host)
	key := keys[0]
	for round := range 2 {
		tag := strconv.Itoa(round)
		before, err := os.ReadFile(host)
		if err != nil {
			t.Fatal(err)
		}
		if out, code := vmRun(t, e, key, "CLOUDFIELD_VM_TEST_PINNED=hold:"+tag+" setsid /opt/cloudfield-vmtest -test.run '^TestKVMPinnedLoginNow$' -test.v </dev/null >/tmp/pinned-hold-"+tag+" 2>&1 &"); code != 0 {
			t.Fatalf("start the holder: %d %s", code, out)
		}
		eventually(t, e, key, "ls /tmp/pinned-held-"+tag+" && echo held", "held")
		if data, _ := os.ReadFile(host); !bytes.Equal(data, before) {
			t.Fatalf("round %d: the host file changed while the truncate was held: %d bytes", round, len(data))
		}
		if err = e.save(t.Context(), key); err != nil {
			t.Fatal(err)
		}
		if err = e.restore(t.Context(), key); err != nil {
			t.Fatal(err)
		}
		if _, code := vmRun(t, e, key, "touch /tmp/pinned-go-"+tag); code != 0 {
			t.Fatal("let the holder write")
		}
		eventually(t, e, key, "cat /tmp/pinned-hold-"+tag, "pinned-hold: wrote=")
		log, _ := vmRun(t, e, key, "cat /tmp/pinned-hold-"+tag)
		if data, _ := os.ReadFile(host); string(data) != "held-"+tag || !strings.Contains(log, "size while held=0") || !strings.Contains(log, "err=<nil> close=<nil>") {
			t.Errorf("round %d: the host file holds %q; the holder: %s", round, data, log)
		}
		if got := inode(t, host); got != ino {
			t.Errorf("round %d: the host file is inode %d, was %d", round, got, ino)
		}
	}
}
