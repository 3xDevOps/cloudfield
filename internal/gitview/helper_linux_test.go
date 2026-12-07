package gitview

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func init() {
	if len(os.Args) > 1 && os.Args[1] == Command {
		os.Exit(Main(os.Args[2:]))
	}
}

// TestGitViewStopsInItsParentsMountNamespace starts the helper without a
// new mount namespace and without the right to make one: it must stop
// before it changes any mount. TestKVMGitViewMakesItsOwnMountNamespace
// covers root.
func TestGitViewStopsInItsParentsMountNamespace(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may make a mount namespace; TestKVMGitViewMakesItsOwnMountNamespace covers it")
	}
	root := t.TempDir()
	shown := t.TempDir()
	parent, err := os.Readlink("/proc/self/ns/mnt")
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(os.Args[0], Command, "--root", root, "--parent-ns", parent, "--ro", shown, shown, "--", "/bin/true").CombinedOutput()
	if exitErr, ok := errors.AsType[*exec.ExitError](err); !ok || exitErr.ExitCode() != Failed {
		t.Fatalf("the helper exited with %v, want status %d: %s", err, Failed, out)
	}
	if !strings.HasPrefix(string(out), "git view: unshare the mount namespace: ") {
		t.Fatalf("the helper failed at another step: %s", out)
	}
	if entries, readErr := os.ReadDir(root); readErr != nil || len(entries) > 0 {
		t.Fatalf("the view root changed: %v %v", entries, readErr)
	}
	mounts, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(mounts), root) {
		t.Fatalf("a mount names the view root:\n%s", mounts)
	}
}

// TestGitViewNeedsItsStartersMountNamespace starts the helper without the
// mount namespace of the process that started it: it must stop before it
// does anything else.
func TestGitViewNeedsItsStartersMountNamespace(t *testing.T) {
	root := t.TempDir()
	out, err := exec.Command(os.Args[0], Command, "--root", root, "--", "/bin/true").CombinedOutput()
	if exitErr, ok := errors.AsType[*exec.ExitError](err); !ok || exitErr.ExitCode() != Failed {
		t.Fatalf("the helper exited with %v, want status %d: %s", err, Failed, out)
	}
	if !strings.HasPrefix(string(out), "git view: parse --parent-ns: ") {
		t.Fatalf("the helper failed at another step: %s", out)
	}
	if entries, readErr := os.ReadDir(root); readErr != nil || len(entries) > 0 {
		t.Fatalf("the view root changed: %v %v", entries, readErr)
	}
}
