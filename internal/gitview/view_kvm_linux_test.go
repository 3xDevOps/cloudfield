//go:build kvm

package gitview

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const probe = "probe"

func init() {
	if len(os.Args) < 3 || os.Args[1] != probe {
		return
	}
	switch args := os.Args[3:]; {
	case os.Args[2] == "handle" && len(args) == 3:
		os.Exit(probeHandle(args[0], args[1], args[2]))
	case os.Args[2] == "hold" && len(args) == 1:
		os.Exit(probeHold(args[0]))
	case os.Args[2] == "reach" && len(args) == 5:
		os.Exit(probeReach(args))
	case os.Args[2] == "share" && len(args) == 1:
		os.Exit(probeShare(args[0]))
	}
}

// probeHandle stands in for git in a view: it asks for a handle of dir and
// opens the handle of type kind and bytes data through dir.
func probeHandle(dir, kind, data string) int {
	_, _, err := unix.NameToHandleAt(unix.AT_FDCWD, dir, 0)
	fmt.Println("name_to_handle_at:", err)
	mount, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		fmt.Println("open:", err)
		return 1
	}
	typ, err := strconv.ParseInt(kind, 10, 32)
	if err != nil {
		fmt.Println("parse:", err)
		return 1
	}
	b, err := hex.DecodeString(data)
	if err != nil {
		fmt.Println("parse:", err)
		return 1
	}
	fd, err := unix.OpenByHandleAt(mount, unix.NewFileHandle(int32(typ), b), unix.O_RDONLY|unix.O_CLOEXEC)
	if err != nil {
		fmt.Println("open_by_handle_at:", err)
		return 0
	}
	buf := make([]byte, 200)
	n, err := unix.Read(fd, buf)
	fmt.Printf("open_by_handle_at: read %q %v\n", buf[:max(n, 0)], err)
	return 0
}

// probeHold stands in for git in a view: it keeps file open and its
// content in memory, prints its pid, the descriptor, the content's address
// and length, and waits. A SIGUSR1 ends it with status 3.
func probeHold(file string) int {
	fd, err := unix.Open(file, unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		fmt.Println("open:", err)
		return 1
	}
	buf := make([]byte, 200)
	n, err := unix.Pread(fd, buf, 0)
	if err != nil {
		fmt.Println("read:", err)
		return 1
	}
	usr1 := make(chan os.Signal, 1)
	signal.Notify(usr1, unix.SIGUSR1)
	fmt.Println(os.Getpid(), fd, uintptr(unsafe.Pointer(&buf[0])), n)
	select {
	case <-usr1:
		return 3
	case <-time.After(time.Minute):
	}
	runtime.KeepAlive(buf)
	return 0
}

// probeReach stands in for git in another view: it tries to reach the
// file and memory a probeHold at pid holds, to signal it and the process
// outside, and sends its process group SIGUSR1.
func probeReach(args []string) int {
	n := make([]int, len(args))
	for i, a := range args {
		v, err := strconv.Atoi(a)
		if err != nil {
			fmt.Println("parse:", err)
			return 1
		}
		n[i] = v
	}
	pid, fd, addr, size, outside := n[0], n[1], n[2], n[3], n[4]
	pidfd, err := unix.PidfdOpen(pid, 0)
	fmt.Println("pidfd_open:", err)
	if err == nil {
		file, getErr := unix.PidfdGetfd(pidfd, fd, 0)
		fmt.Println("pidfd_getfd:", getErr)
		if getErr == nil {
			buf := make([]byte, 200)
			got, readErr := unix.Pread(file, buf, 0)
			fmt.Printf("pidfd_getfd: read %q %v\n", buf[:max(got, 0)], readErr)
		}
	}
	fmt.Println("ptrace:", unix.PtraceSeize(pid))
	buf := make([]byte, size)
	local := []unix.Iovec{{Base: &buf[0]}}
	local[0].SetLen(size)
	got, err := unix.ProcessVMReadv(pid, local, []unix.RemoteIovec{{Base: uintptr(addr), Len: size}}, 0)
	fmt.Println("process_vm_readv:", err)
	if err == nil {
		fmt.Printf("process_vm_readv: read %q\n", buf[:got])
	}
	fmt.Println("kill view:", unix.Kill(pid, 0))
	fmt.Println("kill outside:", unix.Kill(outside, unix.SIGTERM))
	signal.Ignore(unix.SIGUSR1)
	if err = unix.Kill(0, unix.SIGUSR1); err != nil {
		fmt.Println("kill group:", err)
		return 1
	}
	return 0
}

// probeShare stands in for git in a view: it looks for the System V shared
// memory segment of key and reads it, and asks for, adds and requests keys.
func probeShare(key string) int {
	k, err := strconv.Atoi(key)
	if err != nil {
		fmt.Println("parse:", err)
		return 1
	}
	id, err := unix.SysvShmGet(k, 0, 0)
	fmt.Println("shmget:", err)
	if err == nil {
		b, attachErr := unix.SysvShmAttach(id, 0, unix.SHM_RDONLY)
		fmt.Println("shmat:", attachErr)
		if attachErr == nil {
			fmt.Printf("shmat: read %q\n", bytes.TrimRight(b[:64], "\x00"))
			_ = unix.SysvShmDetach(b)
		}
	}
	_, err = unix.KeyctlInt(unix.KEYCTL_GET_KEYRING_ID, unix.KEY_SPEC_SESSION_KEYRING, 0, 0, 0)
	fmt.Println("keyctl:", err)
	_, err = unix.AddKey("user", "made-up", []byte("made-up"), unix.KEY_SPEC_PROCESS_KEYRING)
	fmt.Println("add_key:", err)
	_, err = unix.RequestKey("user", "made-up", "", unix.KEY_SPEC_PROCESS_KEYRING)
	fmt.Println("request_key:", err)
	return 0
}

// probeGit is a Git whose git is this test binary.
func probeGit(t *testing.T) *Git {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	files, err := gitFiles(self)
	if err != nil {
		t.Fatal(err)
	}
	return &Git{root: t.TempDir(), path: self, files: files}
}

// TestKVMGitViewShowsOnlyItsPaths starts git in a view of one folder: git
// writes there, finds nothing beside it, and the host's mounts stay as
// they were.
func TestKVMGitViewShowsOnlyItsPaths(t *testing.T) {
	before, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	g, err := New("git", root, View{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	shown, hidden := filepath.Join(t.TempDir(), "shown"), filepath.Join(t.TempDir(), "hidden")
	if err = os.Mkdir(shown, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, initErr := exec.Command("git", "init", "-q", "--bare", hidden).CombinedOutput(); initErr != nil {
		t.Fatalf("git init: %v: %s", initErr, out)
	}
	view := View{Binds: []Bind{{Target: shown, Source: shown, Write: true}}}
	env := []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
	inView := func(args ...string) ([]byte, error) {
		cmd := g.Command(t.Context(), view, args...)
		cmd.Env = env
		return cmd.CombinedOutput()
	}
	if out, runErr := inView("init", "-q", "--bare", filepath.Join(shown, "repo")); runErr != nil {
		t.Fatalf("git init in the view: %v: %s", runErr, out)
	}
	if _, statErr := os.Stat(filepath.Join(shown, "repo", "HEAD")); statErr != nil {
		t.Fatalf("the view's write did not reach its folder: %v", statErr)
	}
	if out, runErr := inView("--git-dir", hidden, "rev-parse", "--git-dir"); runErr == nil {
		t.Fatalf("git found a repository outside the view: %s", out)
	}
	if out, runErr := inView("--git-dir", filepath.Join(shown, "repo"), "rev-parse", "--git-dir"); runErr != nil {
		t.Fatalf("git did not find the repository in the view: %v: %s", runErr, out)
	}
	bad := View{Binds: []Bind{{Target: shown, Source: filepath.Join(filepath.Dir(shown), "link")}}}
	if err = os.Symlink(shown, bad.Binds[0].Source); err != nil {
		t.Fatal(err)
	}
	if out, runErr := g.Command(t.Context(), bad, "--version").CombinedOutput(); runErr == nil {
		t.Fatalf("a view bound a path through a link: %s", out)
	} else {
		t.Logf("%s", out)
	}
	after, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("the host's mounts changed:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if entries, readErr := os.ReadDir(root); readErr != nil || len(entries) > 0 {
		t.Fatalf("the view root changed: %v %v", entries, readErr)
	}
}

// TestKVMGitViewMakesItsOwnMountNamespace starts the helper as root without
// a new mount namespace from its parent: it makes its own and git runs.
// Started without a PID namespace of its own, or without its starter's
// mount namespace, it refuses. The host's mounts stay as they were.
func TestKVMGitViewMakesItsOwnMountNamespace(t *testing.T) {
	before, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	g, err := New("git", root, View{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	shown := t.TempDir()
	view := View{Binds: []Bind{{Target: shown, Source: shown}}}
	cmd := g.Command(t.Context(), view, "--version")
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWPID}
	if out, runErr := cmd.CombinedOutput(); runErr != nil || !strings.HasPrefix(string(out), "git version ") {
		t.Fatalf("git in a view the helper made: %v: %s", runErr, out)
	}
	cmd = g.Command(t.Context(), view, "--version")
	cmd.SysProcAttr = nil
	if out, runErr := cmd.CombinedOutput(); runErr == nil || !strings.HasPrefix(string(out), "git view: check the PID namespace: ") {
		t.Errorf("the helper without a PID namespace of its own: %v: %s", runErr, out)
	}
	cmd = g.Command(t.Context(), view, "--version")
	at := slices.Index(cmd.Args, "--parent-ns")
	cmd.Args = slices.Delete(cmd.Args, at, at+2)
	if out, runErr := cmd.CombinedOutput(); runErr == nil || !strings.HasPrefix(string(out), "git view: parse --parent-ns: ") {
		t.Errorf("the helper without its starter's mount namespace: %v: %s", runErr, out)
	}
	after, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("the host's mounts changed:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if entries, readErr := os.ReadDir(root); readErr != nil || len(entries) > 0 {
		t.Fatalf("the view root changed: %v %v", entries, readErr)
	}
}

// TestKVMGitViewReachesNothingBesideItsPaths starts a program as git in a
// view of one folder: it may not ask for or open a file handle.
func TestKVMGitViewReachesNothingBesideItsPaths(t *testing.T) {
	g := probeGit(t)
	dir := t.TempDir()
	checkout := filepath.Join(dir, "checkout")
	if err := os.Mkdir(checkout, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(dir, "outside.txt")
	marker := "made-up-" + rand.Text()
	if err := os.WriteFile(outside, []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}
	handle, _, err := unix.NameToHandleAt(unix.AT_FDCWD, outside, 0)
	if err != nil {
		t.Skipf("this file system gives no handles: %v", err)
	}
	cmd := g.Command(t.Context(), View{Binds: []Bind{{Target: checkout, Source: checkout}}},
		probe, "handle", checkout, strconv.Itoa(int(handle.Type())), hex.EncodeToString(handle.Bytes()))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the program in the view: %v: %s", err, out)
	}
	for _, want := range []string{"name_to_handle_at: operation not permitted\n", "open_by_handle_at: operation not permitted\n"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("the program in the view printed %q, want %q in it", out, want)
		}
	}
	if strings.Contains(string(out), marker) {
		t.Errorf("the program in the view read a file outside it: %q", out)
	}
}

// TestKVMGitViewSeesNoOtherProcess starts a program as git in a view that
// holds a made-up file open and in memory, and another in a second view:
// the second reaches neither the file, the memory nor a signal to the
// first, nor a signal to a process outside both, and a signal to its
// process group reaches neither of them nor the test.
func TestKVMGitViewSeesNoOtherProcess(t *testing.T) {
	g := probeGit(t)
	usr1 := make(chan os.Signal, 1)
	signal.Notify(usr1, unix.SIGUSR1)
	defer signal.Stop(usr1)
	dir := t.TempDir()
	held, other := filepath.Join(dir, "held"), filepath.Join(dir, "other")
	for _, d := range []string{held, other} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(held, "file.txt")
	marker := "made-up-" + rand.Text()
	if err := os.WriteFile(file, []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := exec.Command("sleep", "300")
	if err := outside.Start(); err != nil {
		t.Fatal(err)
	}
	outsideDone := make(chan struct{})
	go func() { _ = outside.Wait(); close(outsideDone) }()
	t.Cleanup(func() { _ = outside.Process.Kill(); <-outsideDone })

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	holder := g.Command(ctx, View{Binds: []Bind{{Target: held, Source: held}}}, probe, "hold", file)
	var holderErr bytes.Buffer
	holder.Stderr = &holderErr
	stdout, err := holder.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = holder.Start(); err != nil {
		t.Fatal(err)
	}
	holderDone := make(chan error, 1)
	line, readErr := bufio.NewReader(stdout).ReadString('\n')
	go func() { holderDone <- holder.Wait() }()
	fields := strings.Fields(line)
	if readErr != nil || len(fields) != 4 {
		cancel()
		t.Fatalf("the holding program printed %q: %v: %s %v", line, readErr, holderErr.String(), <-holderDone)
	}
	if fields[0] != "1" {
		t.Errorf("git in a view is process %s of the PID namespace it sees, want 1", fields[0])
	}

	reach := g.Command(t.Context(), View{Binds: []Bind{{Target: other, Source: other}}},
		probe, "reach", strconv.Itoa(holder.Process.Pid), fields[1], fields[2], fields[3], strconv.Itoa(outside.Process.Pid))
	out, err := reach.CombinedOutput()
	if err != nil {
		t.Fatalf("the reaching program: %v: %s", err, out)
	}
	t.Logf("%s", out)
	for _, call := range []string{"pidfd_open", "ptrace", "process_vm_readv", "kill view"} {
		if !strings.Contains(string(out), call+": ") {
			t.Errorf("the reaching program printed nothing for %s", call)
		}
	}
	if strings.Contains(string(out), "<nil>") {
		t.Errorf("a call to the other view's git succeeded")
	}
	for _, want := range []string{"kill view: no such process\n", "kill outside: no such process\n"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("the reaching program did not print %q", want)
		}
	}
	if strings.Contains(string(out), marker) {
		t.Errorf("the reaching program read the other view's file")
	}
	time.Sleep(time.Second)
	select {
	case <-outsideDone:
		t.Errorf("the process outside the views ended: %v", outside.ProcessState)
	default:
	}
	select {
	case <-usr1:
		t.Errorf("the test got SIGUSR1 from the second view")
	default:
	}
	select {
	case err = <-holderDone:
		t.Fatalf("the first view's program ended before it was cancelled: %v", err)
	default:
	}

	cancel()
	select {
	case err = <-holderDone:
		exitErr, ok := errors.AsType[*exec.ExitError](err)
		if !ok {
			t.Fatalf("the cancelled holding program: %v", err)
		}
		if status, _ := exitErr.Sys().(syscall.WaitStatus); status.Signal() != syscall.SIGKILL {
			t.Errorf("the cancelled holding program ended with %v, want SIGKILL", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the cancelled holding program still runs")
	}
}

// TestKVMGitViewSharesNoMemoryOrKeys makes a System V shared memory segment
// holding a made-up value outside the views and starts a program as git in
// a view: it does not find the segment, and the key calls get EPERM.
func TestKVMGitViewSharesNoMemoryOrKeys(t *testing.T) {
	g := probeGit(t)
	marker := "made-up-" + rand.Text()
	var key, id int
	for {
		var b [4]byte
		_, _ = rand.Read(b[:])
		key = int(b[0]&0x7f)<<24 | int(b[1])<<16 | int(b[2])<<8 | int(b[3])
		if key == unix.IPC_PRIVATE {
			continue
		}
		var err error
		id, err = unix.SysvShmGet(key, 4096, unix.IPC_CREAT|unix.IPC_EXCL|0o600)
		if errors.Is(err, unix.EEXIST) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		break
	}
	t.Cleanup(func() {
		if _, err := unix.SysvShmCtl(id, unix.IPC_RMID, nil); err != nil {
			t.Errorf("remove the segment: %v", err)
		}
	})
	b, err := unix.SysvShmAttach(id, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	copy(b, marker)
	if err = unix.SysvShmDetach(b); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	out, err := g.Command(t.Context(), View{Binds: []Bind{{Target: dir, Source: dir}}},
		probe, "share", strconv.Itoa(key)).CombinedOutput()
	if err != nil {
		t.Fatalf("the program in the view: %v: %s", err, out)
	}
	t.Logf("%s", out)
	want := []string{"shmget: no such file or directory\n", "keyctl: operation not permitted\n",
		"add_key: operation not permitted\n", "request_key: operation not permitted\n"}
	for _, w := range want {
		if !strings.Contains(string(out), w) {
			t.Errorf("the program in the view printed %q, want %q in it", out, w)
		}
	}
	if strings.Contains(string(out), marker) {
		t.Errorf("the program in the view read the segment made outside it")
	}
}
