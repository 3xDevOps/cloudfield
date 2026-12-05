package gitengine

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// sessionUID is the user a session's git runs as when the tests run as root.
const sessionUID = 65534

// gitSession creates the checkout of a new session and returns it with the
// session's ref folder. Run as root, the checkout belongs to sessionUID and
// the folders the test made above it are open to that user.
func gitSession(t *testing.T, run domain.RunID) (*Engine, string, string) {
	t.Helper()
	e := newUnitEngine(t)
	e.cfg.QuietPeriod = 50 * time.Millisecond
	seedEvidenceWorkspace(t, e, "ws-watch")
	checkout, branch, err := e.CreateRunCheckout(t.Context(), "ws-watch", run, "main", "a task", "")
	if err != nil {
		t.Fatal(err)
	}
	if os.Getuid() == 0 {
		root := filepath.Dir(e.cfg.CheckoutsDir)
		for _, dir := range []string{filepath.Dir(root), root, e.cfg.CheckoutsDir} {
			if err = os.Chmod(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		err = filepath.Walk(checkout, func(path string, _ os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			return os.Lchown(path, sessionUID, sessionUID)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return e, checkout, filepath.Dir(filepath.Join(checkout, ".git", "refs", "heads", branch))
}

// sessionGit runs git in dir, as sessionUID when the test runs as root.
func sessionGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.test"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "HOME=/nonexistent")
	if os.Getuid() == 0 {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: sessionUID, Gid: sessionUID}}
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// startedDiffWatch starts the session's diff watch and returns it.
func startedDiffWatch(t *testing.T, e *Engine, run domain.RunID) *diffWatch {
	t.Helper()
	if err := e.StartDiffWatch(t.Context(), "ws-watch", run); err != nil {
		t.Fatalf("StartDiffWatch: %v", err)
	}
	t.Cleanup(func() { e.StopDiffWatch(run) })
	e.mu.Lock()
	w, _ := e.watches[run].(*diffWatch)
	e.mu.Unlock()
	if w == nil {
		t.Fatal("no watch started")
	}
	return w
}

func TestDiffWatchCreatesNothingThroughALinkedGitFolder(t *testing.T) {
	for _, part := range []string{".git", ".git/refs"} {
		t.Run(part, func(t *testing.T) {
			run := domain.RunID("run-watch-linked")
			e, checkout, refDir := gitSession(t, run)
			rel, err := filepath.Rel(filepath.Join(checkout, part), refDir)
			if err != nil {
				t.Fatal(err)
			}
			moved := filepath.Join(t.TempDir(), "moved")
			if err = os.Rename(filepath.Join(checkout, part), moved); err != nil {
				t.Fatal(err)
			}
			if err = os.Symlink(moved, filepath.Join(checkout, part)); err != nil {
				t.Fatal(err)
			}
			if err = os.RemoveAll(filepath.Join(moved, rel)); err != nil {
				t.Fatal(err)
			}
			startedDiffWatch(t, e, run)
			e.StopDiffWatch(run)
			if _, err = os.Lstat(filepath.Join(moved, rel)); !os.IsNotExist(err) {
				t.Fatalf("the watch made %s through the link: %v", rel, err)
			}
		})
	}
}

func TestDiffWatchWatchesTheRefFolderGitMakesAfterPackRefs(t *testing.T) {
	run := domain.RunID("run-watch-packed")
	e, checkout, refDir := gitSession(t, run)
	// Keeps the reconcile away, so only git's event can add the watch.
	e.cfg.QuietPeriod = time.Hour
	sessionGit(t, checkout, "pack-refs", "--all")
	if _, err := os.Lstat(refDir); !os.IsNotExist(err) {
		t.Fatalf("pack-refs left the ref folder: %v", err)
	}
	w := startedDiffWatch(t, e, run)
	if _, err := os.Lstat(refDir); !os.IsNotExist(err) {
		t.Fatalf("the watch made the ref folder: %v", err)
	}
	sessionGit(t, checkout, "commit", "-q", "--allow-empty", "-m", "next")
	time.Sleep(500 * time.Millisecond)
	e.StopDiffWatch(run)
	if _, ok := w.watchedDirs[refDir]; !ok || w.polls() {
		t.Fatalf("ref folder watched = %t, polling = %t; want watched without polling", ok, w.polls())
	}
}

func TestDiffWatchLeavesARemovedGitFolderRemoved(t *testing.T) {
	run := domain.RunID("run-watch-removed")
	e, checkout, _ := gitSession(t, run)
	if err := os.RemoveAll(filepath.Join(checkout, ".git")); err != nil {
		t.Fatal(err)
	}
	w := startedDiffWatch(t, e, run)
	time.Sleep(500 * time.Millisecond)
	e.StopDiffWatch(run)
	if _, err := os.Lstat(filepath.Join(checkout, ".git")); !os.IsNotExist(err) {
		t.Fatalf("the watch made .git: %v", err)
	}
	if !w.polls() {
		t.Fatal("the watch does not poll without .git")
	}
}

func TestDiffWatchPollsOnlyWhileRefsHeadsIsMissing(t *testing.T) {
	e, checkout, refDir := gitSession(t, "run-watch-heads")
	gitDir := filepath.Join(checkout, ".git")
	heads := filepath.Join(gitDir, "refs", "heads")
	w := &diffWatch{e: e, run: "run-watch-heads", checkout: checkout,
		watchedDirs: map[string]struct{}{}, metadataDirs: map[string]struct{}{},
		gitDirs: []string{gitDir, filepath.Join(gitDir, "refs"), heads, refDir}}
	if err := w.watchCheckout(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.watcher.Close() }()
	if err := os.Rename(heads, heads+".old"); err != nil {
		t.Fatal(err)
	}
	// As the watch's loop does on the rename's event.
	w.removeWatch(heads)
	w.removeWatch(refDir)
	if err := w.reconcileWatches(); err != nil {
		t.Fatal(err)
	}
	if !w.polls() {
		t.Fatal("the watch does not poll without refs/heads")
	}
	if _, err := os.Lstat(heads); !os.IsNotExist(err) {
		t.Fatalf("the watch made refs/heads: %v", err)
	}
	if err := os.Rename(heads+".old", heads); err != nil {
		t.Fatal(err)
	}
	if err := w.reconcileWatches(); err != nil {
		t.Fatal(err)
	}
	if _, ok := w.watchedDirs[refDir]; !ok || w.polls() {
		t.Fatalf("ref folder watched = %t, polling = %t; want watched without polling", ok, w.polls())
	}
}

func TestDiffWatchKeepsPollingAfterTheKernelRefusedAGitFolder(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root's watches are not refused for permissions")
	}
	e, checkout, refDir := gitSession(t, "run-watch-refused")
	gitDir := filepath.Join(checkout, ".git")
	heads := filepath.Join(gitDir, "refs", "heads")
	w := &diffWatch{e: e, run: "run-watch-refused", checkout: checkout,
		watchedDirs: map[string]struct{}{}, metadataDirs: map[string]struct{}{},
		gitDirs: []string{gitDir, filepath.Join(gitDir, "refs"), heads, refDir}}
	if err := os.Chmod(heads, 0); err != nil {
		t.Fatal(err)
	}
	if err := w.watchCheckout(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.watcher.Close() }()
	if err := os.Chmod(heads, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := w.reconcileWatches(); err != nil {
		t.Fatal(err)
	}
	if _, ok := w.watchedDirs[heads]; !ok || !w.polls() {
		t.Fatalf("refs/heads watched = %t, polling = %t; want watched and still polling", ok, w.polls())
	}
}

func TestDiffWatchWatchesAGitFolderBackWithoutAnEvent(t *testing.T) {
	run := domain.RunID("run-watch-restored")
	e, checkout, _ := gitSession(t, run)
	e.cfg.MinInterval = 10 * time.Millisecond
	e.cfg.MaxInterval = 100 * time.Millisecond
	heads := filepath.Join(checkout, ".git", "refs", "heads")
	outside := filepath.Join(t.TempDir(), "heads")
	if err := os.Rename(heads, outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, heads); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(outside, outside+".away"); err != nil {
		t.Fatal(err)
	}
	w := startedDiffWatch(t, e, run)
	if err := os.Rename(outside+".away", outside); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	e.StopDiffWatch(run)
	if _, ok := w.watchedDirs[heads]; !ok || w.polls() {
		t.Fatalf("refs/heads watched = %t, polling = %t; want watched without polling", ok, w.polls())
	}
}

func TestDiffWatchKeepsRefsHeadsWatchedAfterABranchSwitch(t *testing.T) {
	e, checkout, refDir := gitSession(t, "run-watch-switch")
	gitDir := filepath.Join(checkout, ".git")
	heads := filepath.Join(gitDir, "refs", "heads")
	w := &diffWatch{e: e, run: "run-watch-switch", checkout: checkout,
		watchedDirs: map[string]struct{}{}, metadataDirs: map[string]struct{}{},
		gitDirs: []string{gitDir, filepath.Join(gitDir, "refs"), heads}}
	if err := w.watchCheckout(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.watcher.Close() }()
	w.watchRef("refs/heads/main")
	w.watchRef(strings.TrimPrefix(refDir, gitDir+"/") + "/branch")
	if _, ok := w.watchedDirs[heads]; !ok {
		t.Fatal("refs/heads is not watched after switching from a branch in it to one below it")
	}
	if _, ok := w.watchedDirs[refDir]; !ok {
		t.Fatal("the new branch's ref folder is not watched")
	}
}
