//go:build kvm

package gitview

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

const probe = "probe"

func init() {
	if len(os.Args) == 5 && os.Args[1] == probe {
		os.Exit(runProbe(os.Args[2], os.Args[3], os.Args[4]))
	}
}

// runProbe stands in for git in a view: it asks for a handle of dir and
// opens the handle of type kind and bytes data through dir.
func runProbe(dir, kind, data string) int {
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
// a new mount namespace from its parent: it makes its own, git runs, and
// the host's mounts stay as they were.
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
	cmd := g.Command(t.Context(), View{Binds: []Bind{{Target: shown, Source: shown}}}, "--version")
	cmd.SysProcAttr = nil
	if out, runErr := cmd.CombinedOutput(); runErr != nil || !strings.HasPrefix(string(out), "git version ") {
		t.Fatalf("git in a view the helper made: %v: %s", runErr, out)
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
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	files, err := gitFiles(self)
	if err != nil {
		t.Fatal(err)
	}
	g := &Git{root: t.TempDir(), path: self, files: files}
	dir := t.TempDir()
	checkout := filepath.Join(dir, "checkout")
	if err = os.Mkdir(checkout, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(dir, "outside.txt")
	marker := "made-up-" + rand.Text()
	if err = os.WriteFile(outside, []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}
	handle, _, err := unix.NameToHandleAt(unix.AT_FDCWD, outside, 0)
	if err != nil {
		t.Skipf("this file system gives no handles: %v", err)
	}
	cmd := g.Command(t.Context(), View{Binds: []Bind{{Target: checkout, Source: checkout}}},
		probe, checkout, strconv.Itoa(int(handle.Type())), hex.EncodeToString(handle.Bytes()))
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
