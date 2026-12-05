package gitview

import (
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

// TestGitViewStopsInItsParentsMountNamespace starts the helper the way the
// server does but without a new mount namespace: it must stop before it
// changes any mount.
func TestGitViewStopsInItsParentsMountNamespace(t *testing.T) {
	root := t.TempDir()
	shown := t.TempDir()
	out, err := exec.Command(os.Args[0], Command, "--root", root, "--ro", shown, shown, "--", "/bin/true").CombinedOutput()
	if err == nil {
		t.Fatalf("the helper ran in its parent's mount namespace: %s", out)
	}
	if !strings.HasPrefix(string(out), "git view: check namespace /proc/") {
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
