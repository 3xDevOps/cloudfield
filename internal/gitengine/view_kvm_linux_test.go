//go:build kvm

package gitengine

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitview"
)

func init() {
	if len(os.Args) > 1 && os.Args[1] == gitview.Command {
		os.Exit(gitview.Main(os.Args[2:]))
	}
}

// viewCheckout is a session checkout of an engine that runs git in views
// when view is set, and a made-up file outside it holding unique content.
func viewCheckout(t *testing.T, view bool) (e *Engine, checkout, outside string, marker []byte) {
	t.Helper()
	dir := t.TempDir()
	cfg := Config{ReposDir: filepath.Join(dir, "repos"), CheckoutsDir: filepath.Join(dir, "checkouts")}
	if view {
		v, err := NewView("git", cfg.CheckoutsDir)
		if err != nil {
			t.Fatalf("NewView: %v", err)
		}
		t.Cleanup(func() { _ = v.Close() })
		cfg.View = v
	}
	e, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = e.Close() })
	seedEvidenceWorkspace(t, e, "ws-view")
	if checkout, _, err = e.CreateRunCheckout(t.Context(), "ws-view", "run-view", "main", "view", ""); err != nil {
		t.Fatal(err)
	}
	marker = []byte("made-up-outside-" + rand.Text() + "\n")
	outside = filepath.Join(t.TempDir(), "outside.txt")
	if err = os.WriteFile(outside, marker, 0o600); err != nil {
		t.Fatal(err)
	}
	return e, checkout, outside, marker
}

func TestKVMGitViewKeepsStagingInsideTheCheckout(t *testing.T) {
	e, checkout, outside, marker := viewCheckout(t, true)
	file, link := filepath.Join(checkout, "a.txt"), filepath.Join(checkout, "b.txt")
	if err := os.WriteFile(file, []byte("inside\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	stop := swapWithLink(t, file, link, len(marker))
	ctx := t.Context()
	// Each way the server stages the checkout, and what it returns.
	stages := []struct {
		name string
		run  func(n int) (string, error)
	}{
		{"snapshot", func(int) (string, error) { return e.writeSnapshotTreeLocked(ctx, "run-view", checkout) }},
		{"live patch", func(int) (string, error) {
			patch, err := e.RunPatch(ctx, "run-view", PatchRequest{})
			return patch.Text, err
		}},
		{"file diff", func(int) (string, error) {
			patch, err := e.FileDiff(ctx, "run-view", "b.txt")
			return patch.Text, err
		}},
		{"evidence", func(n int) (string, error) {
			revision, err := e.CaptureEvidence(ctx, "run-view", fmt.Sprintf("packet-%d", n))
			return revision.Commit, err
		}},
		{"commit", func(int) (string, error) { return e.CommitAll(ctx, "run-view", "work", domain.GitIdentity{}, nil) }},
	}
	staged := make([]int, len(stages))
	failed := make([]error, len(stages))
	for n, deadline := 0, time.Now().Add(30*time.Second); time.Now().Before(deadline); n++ {
		i := n % len(stages)
		out, err := stages[i].run(n)
		if err != nil {
			failed[i] = err
			continue
		}
		staged[i]++
		if strings.Contains(out, string(marker)) {
			t.Fatalf("%s read a path outside its view", stages[i].name)
		}
	}
	stop()
	store, err := e.snapshotStorePath("run-view")
	if err != nil {
		t.Fatal(err)
	}
	repo, err := e.existingRepoPath("ws-view")
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{store, repo, filepath.Join(checkout, ".git")} {
		objects, readErr := exec.Command("git", "--git-dir", dir, "cat-file", "--batch-all-objects", "--batch").Output()
		if readErr != nil {
			t.Fatalf("read the objects of %s: %v", dir, readErr)
		}
		if bytes.Contains(objects, marker) {
			t.Fatalf("staging read a path outside its view into %s", dir)
		}
	}
	for i, stage := range stages {
		if staged[i] == 0 {
			t.Fatalf("no %s succeeded: %v", stage.name, failed[i])
		}
		t.Logf("%s: %d times; the last failure: %v", stage.name, staged[i], failed[i])
	}
}

// swapWithLink keeps exchanging file and link, and rewriting file with
// size bytes, until stop is called.
func swapWithLink(t *testing.T, file, link string, size int) (stop func()) {
	done := make(chan struct{})
	var swaps sync.WaitGroup
	swaps.Go(func() {
		fresh := filepath.Join(t.TempDir(), "fresh.tmp")
		for n := 0; ; n++ {
			select {
			case <-done:
				return
			default:
			}
			_ = unix.Renameat2(unix.AT_FDCWD, file, unix.AT_FDCWD, link, unix.RENAME_EXCHANGE)
			_ = unix.Renameat2(unix.AT_FDCWD, file, unix.AT_FDCWD, link, unix.RENAME_EXCHANGE)
			if os.WriteFile(fresh, []byte(fmt.Sprintf("%0*d\n", size-1, n)), 0o644) == nil {
				_ = os.Rename(fresh, file)
			}
		}
	})
	return func() {
		close(done)
		swaps.Wait()
	}
}

// TestKVMGitViewCommitsOnlyTheCheckout commits, again and again, a checkout
// whose file keeps changing places with a link to a made-up file in the
// workspace repository's objects folder: no object anywhere holds it.
func TestKVMGitViewCommitsOnlyTheCheckout(t *testing.T) {
	e, checkout, _, _ := viewCheckout(t, true)
	repo, err := e.existingRepoPath("ws-view")
	if err != nil {
		t.Fatal(err)
	}
	marker := []byte("made-up-object-" + rand.Text() + "\n")
	planted := filepath.Join(repo, "objects", "info", "made-up")
	if err = os.WriteFile(planted, marker, 0o644); err != nil {
		t.Fatal(err)
	}
	file, link := filepath.Join(checkout, "a.txt"), filepath.Join(checkout, "b.txt")
	putFile(t, file, "inside\n")
	if err = os.Symlink(planted, link); err != nil {
		t.Fatal(err)
	}
	stop := swapWithLink(t, file, link, len(marker))
	commits := 0
	var failed error
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); {
		if _, commitErr := e.CommitAll(t.Context(), "run-view", "work", domain.GitIdentity{}, nil); commitErr != nil {
			failed = commitErr
			continue
		}
		commits++
	}
	stop()
	store, err := e.snapshotStorePath("run-view")
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{store, repo, filepath.Join(checkout, ".git")} {
		if _, statErr := os.Stat(filepath.Join(dir, "objects")); errors.Is(statErr, fs.ErrNotExist) {
			continue
		}
		objects, readErr := exec.Command("git", "--git-dir", dir, "cat-file", "--batch-all-objects", "--batch").Output()
		if readErr != nil {
			t.Fatalf("read the objects of %s: %v", dir, readErr)
		}
		if bytes.Contains(objects, marker) {
			t.Fatalf("a commit read a path outside the checkout into %s", dir)
		}
	}
	if commits == 0 {
		t.Fatalf("no commit succeeded: %v", failed)
	}
	t.Logf("%d commits; the last failure: %v", commits, failed)
}

// TestKVMGitViewRefusesACommitWhoseIndexNamesAnObjectTheCheckoutLacks
// commits a checkout whose index names, at a path git does not read from
// the work tree, a blob only the workspace repository holds, which the
// checkout lacks or holds other content under: the commit is refused, and
// neither the checkout, its history nor the workspace repository's branches
// reach that blob.
func TestKVMGitViewRefusesACommitWhoseIndexNamesAnObjectTheCheckoutLacks(t *testing.T) {
	for _, c := range []struct {
		name string
		put  func(t *testing.T, checkout, id string)
	}{
		{"absent", func(*testing.T, string, string) {}},
		{"loose", func(t *testing.T, checkout, id string) { putUnder(t, checkout, id, false) }},
		{"packed", func(t *testing.T, checkout, id string) { putUnder(t, checkout, id, true) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, checkout, _, marker := viewCheckout(t, true)
			ctx := t.Context()
			repo, err := e.existingRepoPath("ws-view")
			if err != nil {
				t.Fatal(err)
			}
			hash := exec.Command("git", "--git-dir", repo, "hash-object", "-w", "--stdin")
			hash.Stdin = bytes.NewReader(marker)
			out, err := hash.Output()
			if err != nil {
				t.Fatalf("git hash-object: %v", err)
			}
			id := strings.TrimSpace(string(out))
			c.put(t, checkout, id)
			gitOutput(t, checkout, "update-index", "--add", "--info-only", "--cacheinfo", "100644,"+id+",held.txt")
			gitOutput(t, checkout, "update-index", "--skip-worktree", "held.txt")
			head := gitOutput(t, checkout, "rev-parse", "HEAD")
			commit, err := e.CommitAll(ctx, "run-view", "work", domain.GitIdentity{}, nil)
			if err == nil {
				t.Fatalf("committed %s, whose index names an object the checkout lacks", commit)
			}
			t.Logf("commit: %v", err)
			if got := gitOutput(t, checkout, "rev-parse", "HEAD"); got != head {
				t.Fatalf("HEAD moved from %s to %s", head, got)
			}
			if _, err = e.PublishRunBranch(ctx, "run-view"); err != nil {
				t.Fatalf("publish: %v", err)
			}
			if reached := gitOutput(t, repo, "rev-list", "--objects", "--all"); strings.Contains(reached, id) {
				t.Fatalf("a branch of the workspace repository reaches %s", id)
			}
			store, err := e.snapshotStorePath("run-view")
			if err != nil {
				t.Fatal(err)
			}
			for _, dir := range []string{store, filepath.Join(checkout, ".git")} {
				if _, statErr := os.Stat(filepath.Join(dir, "objects")); errors.Is(statErr, fs.ErrNotExist) {
					continue
				}
				objects, readErr := exec.Command("git", "--git-dir", dir, "cat-file", "--batch-all-objects", "--batch").Output()
				if readErr != nil {
					t.Fatalf("read the objects of %s: %v", dir, readErr)
				}
				if bytes.Contains(objects, marker) {
					t.Fatalf("the commit put the workspace repository's object into %s", dir)
				}
			}
		})
	}
}

// TestKVMGitViewKeepsLinksInTheCheckout reads, stages and commits a
// checkout with links in it: each is a link, its target its content, and a
// git that opens a path through one is refused.
func TestKVMGitViewKeepsLinksInTheCheckout(t *testing.T) {
	e, checkout, outside, _ := viewCheckout(t, true)
	const run = domain.RunID("run-view")
	putFile(t, filepath.Join(checkout, "sub", "s.txt"), "s\n")
	links := map[string]string{"to-file": "file.txt", "to-dir": "sub", "to-outside": outside, "dangling": "nowhere"}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(checkout, name)); err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	meta, err := e.readRunMeta(run)
	if err != nil {
		t.Fatal(err)
	}
	files, _, err := e.diffStats(ctx, run, checkout, meta.Base)
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	status, err := e.gitCheckout(ctx, run, checkout, "status", "--porcelain")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	listed, err := e.gitCheckout(ctx, run, checkout, "ls-files", "--others", "--exclude-standard")
	if err != nil {
		t.Fatalf("ls-files: %v", err)
	}
	patch, err := e.RunPatch(ctx, run, PatchRequest{})
	if err != nil {
		t.Fatalf("live patch: %v", err)
	}
	fileDiff, err := e.FileDiff(ctx, run, "to-outside")
	if err != nil {
		t.Fatalf("file diff: %v", err)
	}
	lock := e.snapshotLock(run)
	lock.Lock()
	tree, err := e.writeSnapshotTreeLocked(ctx, run, checkout)
	lock.Unlock()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := gitOutput(t, store, "ls-tree", tree)
	commit, err := e.CommitAll(ctx, run, "links", domain.GitIdentity{}, nil)
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	committed := gitOutput(t, checkout, "ls-tree", commit)
	for name, target := range links {
		stat := fmt.Sprint(files)
		for what, got := range map[string]string{"stats": stat, "status": status, "ls-files": listed} {
			if !strings.Contains(got, name) {
				t.Errorf("%s = %q, want %s in it", what, got, name)
			}
		}
		if !strings.Contains(patch.Text, "diff --git a/"+name+" b/"+name+"\nnew file mode 120000\n") ||
			!strings.Contains(patch.Text, "+++ b/"+name+"\n@@ -0,0 +1 @@\n+"+target+"\n") {
			t.Errorf("live patch = %q, want %s as a link to %s", patch.Text, name, target)
		}
		for what, listing := range map[string]string{"snapshot": snapshot, "commit": committed} {
			if !strings.Contains(listing, "120000 blob ") || !strings.Contains(listing, "\t"+name) {
				t.Errorf("%s = %q, want %s as a link", what, listing, name)
			}
		}
		if got := gitOutput(t, checkout, "cat-file", "blob", commit+":"+name); got != target {
			t.Errorf("the commit holds %q for %s, want %q", got, name, target)
		}
	}
	if !strings.Contains(fileDiff.Text, "+"+outside+"\n") {
		t.Errorf("file diff = %q, want the link's target", fileDiff.Text)
	}
	if _, err = e.gitCheckout(ctx, run, checkout, "hash-object", filepath.Join(checkout, "to-file")); err == nil || !strings.Contains(err.Error(), "Too many levels of symbolic links") {
		t.Errorf("git hash-object through a link: %v; want it refused", err)
	}
}

func TestKVMGitViewReadsObjectsOnlyFromTheCheckout(t *testing.T) {
	for _, view := range []bool{false, true} {
		t.Run(map[bool]string{false: "without a view", true: "in a view"}[view], func(t *testing.T) {
			e, checkout, outside, marker := viewCheckout(t, view)
			repo := filepath.Join(filepath.Dir(outside), "repo")
			if out, err := exec.Command("git", "init", "-q", "--bare", repo).CombinedOutput(); err != nil {
				t.Fatalf("git init: %v: %s", err, out)
			}
			hash := exec.Command("git", "--git-dir", repo, "hash-object", "-w", outside)
			out, err := hash.Output()
			if err != nil {
				t.Fatalf("git hash-object: %v", err)
			}
			id := strings.TrimSpace(string(out))
			folder := filepath.Join(checkout, ".git", "objects", id[:2])
			if err = os.MkdirAll(folder, 0o755); err != nil {
				t.Fatal(err)
			}
			if err = os.Symlink(filepath.Join(repo, "objects", id[:2], id[2:]), filepath.Join(folder, id[2:])); err != nil {
				t.Fatal(err)
			}
			store, err := e.snapshotStorePath("run-view")
			if err != nil {
				t.Fatal(err)
			}
			// Through the checkout's work tree, then through the store that
			// borrows its objects, then in a counted pack of the store.
			for _, read := range []func() (string, error){
				func() (string, error) {
					return e.gitCheckout(t.Context(), "run-view", checkout, "cat-file", "blob", id)
				},
				func() (string, error) { return e.git(t.Context(), store, "cat-file", "blob", id) },
				func() (string, error) {
					var pack bytes.Buffer
					missing := func(_ context.Context, ids []string) ([]string, error) { return ids, nil }
					if packErr := e.PackNewObjects(t.Context(), "run-view", []string{id}, nil, missing, &pack); packErr != nil {
						return "", packErr
					}
					into := filepath.Join(t.TempDir(), "into")
					gitOutput(t, filepath.Dir(into), "init", "-q", "--bare", into)
					index := exec.Command("git", "--git-dir", into, "index-pack", "--stdin")
					index.Stdin = &pack
					if out, indexErr := index.CombinedOutput(); indexErr != nil {
						return "", fmt.Errorf("index the pack: %w: %s", indexErr, out)
					}
					got, catErr := exec.Command("git", "--git-dir", into, "cat-file", "blob", id).Output()
					return strings.TrimSuffix(string(got), "\n"), catErr
				},
			} {
				got, readErr := read()
				if readErr == nil || got+"\n" == string(marker) {
					t.Fatalf("read an object the checkout only links to: %q, %v", got, readErr)
				}
				t.Logf("cat-file: %v", readErr)
			}
		})
	}
}

// TestKVMGitViewReadsTheCheckout runs each read of a checkout in a view, over
// one checkout with an edit, an untracked file, a .gitmodules and a nested
// repository; once its history borrows the workspace repository's objects,
// a read over the checkout is refused.
func TestKVMGitViewReadsTheCheckout(t *testing.T) {
	e, checkout, _, _ := viewCheckout(t, true)
	const run = domain.RunID("run-view")
	nested := filepath.Join(checkout, "nested")
	putFile(t, filepath.Join(nested, "f.txt"), "one\n")
	gitOutput(t, nested, "init", "-q")
	gitOutput(t, nested, "add", "f.txt")
	commit := []string{"-c", "user.name=In", "-c", "user.email=in@example.test", "commit", "-q", "--allow-empty", "-m", "nested"}
	gitOutput(t, nested, commit...)
	gitOutput(t, checkout, "update-index", "--add", "--cacheinfo", "160000,"+gitOutput(t, nested, "rev-parse", "HEAD")+",nested")
	gitOutput(t, nested, commit...)
	head := gitOutput(t, nested, "rev-parse", "HEAD")
	putFile(t, filepath.Join(checkout, ".gitmodules"), "[submodule \"nested\"]\n\tpath = nested\n")
	gitOutput(t, checkout, "add", ".gitmodules")
	putFile(t, filepath.Join(checkout, "file.txt"), "one\nchanged\n")
	putFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	meta, err := e.readRunMeta(run)
	if err != nil {
		t.Fatal(err)
	}
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	stats := func() string {
		files, _, statsErr := e.diffStats(t.Context(), run, checkout, meta.Base)
		if statsErr != nil {
			t.Fatalf("stats: %v", statsErr)
		}
		var paths []string
		for _, file := range files {
			paths = append(paths, file.Path)
		}
		return strings.Join(paths, " ")
	}
	patch := func(req PatchRequest) string {
		got, patchErr := e.RunPatch(t.Context(), run, req)
		if patchErr != nil {
			t.Fatalf("patch %+v: %v", req, patchErr)
		}
		return got.Text
	}
	var tree string
	for _, step := range []struct {
		name string
		read func() string
		want []string
	}{
		{"stats", stats, []string{".gitmodules", "file.txt", "nested", "new.txt"}},
		{"snapshot", func() string {
			lock := e.snapshotLock(run)
			lock.Lock()
			defer lock.Unlock()
			if tree, err = e.writeSnapshotTreeLocked(t.Context(), run, checkout); err != nil {
				t.Fatalf("snapshot: %v", err)
			}
			putFile(t, filepath.Join(checkout, "file.txt"), "one\nchanged\nagain\n")
			return gitOutput(t, store, "ls-tree", tree)
		}, []string{"160000 commit " + head + "\tnested", "\tnew.txt"}},
		{"live patch", func() string { return patch(PatchRequest{}) }, []string{"+changed", "+again", "+new"}},
		{"patch from a snapshot", func() string { return patch(PatchRequest{From: tree}) }, []string{"+again"}},
		{"file diff", func() string {
			got, diffErr := e.FileDiff(t.Context(), run, "file.txt")
			if diffErr != nil {
				t.Fatalf("file diff: %v", diffErr)
			}
			return got.Text
		}, []string{"+changed", "+again"}},
		{"listing", func() string {
			entries, listErr := e.FilesTree(t.Context(), "ws-view", run, "", "")
			if listErr != nil {
				t.Fatalf("listing: %v", listErr)
			}
			return fmt.Sprint(entries)
		}, []string{"{file.txt file ", "{new.txt file "}},
		{"history that borrows the workspace's objects", func() string {
			release, detachErr := e.detachSnapshotStore(t.Context(), run, checkout)
			release()
			if detachErr != nil {
				t.Fatalf("detach: %v", detachErr)
			}
			if repo, borrowErr := e.borrowedRepo(store); borrowErr != nil || repo == "" {
				t.Fatalf("the history borrows %q, %v; want the workspace repository", repo, borrowErr)
			}
			_, _, statsErr := e.diffStats(t.Context(), run, checkout, meta.Base)
			_, patchErr := e.RunPatch(t.Context(), run, PatchRequest{From: tree})
			return fmt.Sprint(statsErr, "\n", patchErr)
		}, []string{"which are not the session's\n", "which are not the session's"}},
	} {
		got := step.read()
		for _, want := range step.want {
			if !strings.Contains(got, want) {
				t.Fatalf("%s = %q, want %q in it", step.name, got, want)
			}
		}
	}
}

// TestKVMGitViewRemovesACheckoutKeptElsewhere removes a session's checkout
// where the checkouts folder alone is a link to a deeper folder elsewhere:
// its history then borrows the workspace repository's objects.
func TestKVMGitViewRemovesACheckoutKeptElsewhere(t *testing.T) {
	dir := t.TempDir()
	elsewhere := filepath.Join(t.TempDir(), "disk", "data", "checkouts")
	if err := errors.Join(os.MkdirAll(elsewhere, 0o755), os.Symlink(elsewhere, filepath.Join(dir, "checkouts"))); err != nil {
		t.Fatal(err)
	}
	v, err := NewView("git", filepath.Join(dir, "checkouts"))
	if err != nil {
		t.Fatalf("NewView: %v", err)
	}
	t.Cleanup(func() { _ = v.Close() })
	e, err := New(Config{ReposDir: filepath.Join(dir, "repos"), CheckoutsDir: filepath.Join(dir, "checkouts"), View: v})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = e.Close() })
	seedEvidenceWorkspace(t, e, "ws-view")
	ctx := t.Context()
	checkout, _, err := e.CreateRunCheckout(ctx, "ws-view", "run-view", "main", "view", "")
	if err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(checkout, "new.txt"), "new\n")
	lock := e.snapshotLock("run-view")
	lock.Lock()
	tree, err := e.writeSnapshotTreeLocked(ctx, "run-view", checkout)
	lock.Unlock()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if err = e.RemoveRunCheckout(ctx, "run-view"); err != nil {
		t.Fatalf("remove the checkout: %v", err)
	}
	store, err := e.snapshotStorePath("run-view")
	if err != nil {
		t.Fatal(err)
	}
	repo, err := e.existingRepoPath("ws-view")
	if err != nil {
		t.Fatal(err)
	}
	if got, borrowErr := e.borrowedRepo(store); borrowErr != nil || got != repo {
		t.Fatalf("the history borrows %q, %v; want %s", got, borrowErr, repo)
	}
	if got := gitOutput(t, store, "ls-tree", "-r", "--name-only", tree); !strings.Contains(got, "new.txt") {
		t.Fatalf("the snapshot lists %q", got)
	}
}

// TestKVMGitEngineInAView runs this package's other tests again with every
// engine's view on.
func TestKVMGitEngineInAView(t *testing.T) {
	args := []string{"-test.count=1", "-test.skip=^TestKVM"}
	if deadline, ok := t.Deadline(); ok {
		args = append(args, "-test.timeout="+time.Until(deadline).Truncate(time.Second).String())
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], args...)
	cmd.Env = append(os.Environ(), "AETHER_TEST_GIT_VIEW=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("this package's tests with the view on: %v\n%s", err, out)
	}
}

// sessionOwned gives the checkout to a made-up session user, as starting a
// session does.
func sessionOwned(t *testing.T, checkout string) {
	t.Helper()
	err := filepath.WalkDir(checkout, func(path string, _ fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		return os.Lchown(path, 12345, 12345)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestKVMGitViewStagesNoCopyOfTheCheckoutsObjects stages a checkout whose
// objects folder holds every object, packed: the store gets none of them.
func TestKVMGitViewStagesNoCopyOfTheCheckoutsObjects(t *testing.T) {
	e, checkout, _, _ := viewCheckout(t, true)
	for i := range 200 {
		putFile(t, filepath.Join(checkout, fmt.Sprintf("f%03d.txt", i)), fmt.Sprintf("file %d\n", i))
	}
	gitOutput(t, checkout, "add", "-A")
	gitOutput(t, checkout, "-c", "user.name=In", "-c", "user.email=in@example.test", "commit", "-q", "-m", "files")
	gitOutput(t, checkout, "gc", "-q")
	sessionOwned(t, checkout)
	lock := e.snapshotLock("run-view")
	lock.Lock()
	_, err := e.writeSnapshotTreeLocked(t.Context(), "run-view", checkout)
	lock.Unlock()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	store, err := e.snapshotStorePath("run-view")
	if err != nil {
		t.Fatal(err)
	}
	if counts := gitOutput(t, store, "count-objects", "-v"); !strings.Contains(counts, "count: 0\n") {
		t.Fatalf("the store holds loose objects:\n%s", counts)
	}
}

// TestKVMGitViewWritesOnlyInsideTheCheckoutsObjects replaces a folder of the
// checkout's objects with a link after the view is set up, and stages a
// file whose object it held: staging works and writes nothing into the
// folder the link names. Git may refresh the time of an object there, which
// the checkout reader links.
func TestKVMGitViewWritesOnlyInsideTheCheckoutsObjects(t *testing.T) {
	for _, folder := range []string{"fan-out", "pack", "info"} {
		for _, place := range []string{"store", "scratch"} {
			t.Run(folder+" in the "+place, func(t *testing.T) {
				e, checkout, _, _ := viewCheckout(t, true)
				file := filepath.Join(checkout, "v.txt")
				putFile(t, file, "v "+rand.Text()+"\n")
				gitOutput(t, checkout, "add", "v.txt")
				gitOutput(t, checkout, "-c", "user.name=In", "-c", "user.email=in@example.test", "commit", "-q", "-m", "v")
				id := gitOutput(t, checkout, "rev-parse", "HEAD:v.txt")
				name := map[string]string{"fan-out": id[:2], "pack": "pack", "info": "info"}[folder]
				if folder == "pack" {
					gitOutput(t, checkout, "gc", "-q")
				}
				sessionOwned(t, checkout)
				call, release, err := e.checkoutGit(t.Context(), "run-view", checkout)
				if err != nil {
					t.Fatal(err)
				}
				defer release()
				store, err := e.snapshotStorePath("run-view")
				if err != nil {
					t.Fatal(err)
				}
				moved := filepath.Join(map[string]string{"store": store, "scratch": t.TempDir()}[place], "moved")
				moveAndLink(t, filepath.Join(checkout, ".git", "objects", name), moved)
				before := treeState(t, moved)
				later := time.Now().Add(time.Hour)
				if err = os.Chtimes(file, later, later); err != nil {
					t.Fatal(err)
				}
				if _, _, err = e.runGitWith(t.Context(), call, nil, 0, "add", "-A"); err != nil {
					t.Fatalf("staging: %v", err)
				}
				if after := treeState(t, moved); after != before {
					t.Fatalf("staging changed a folder outside its view:\nbefore %s\nafter  %s", before, after)
				}
			})
		}
	}
}

// TestKVMGitViewStagesWhatOnlyTheSessionUserMayRead stages a file of mode
// 0600 in a folder of mode 0700, both the session user's.
func TestKVMGitViewStagesWhatOnlyTheSessionUserMayRead(t *testing.T) {
	e, checkout, _, _ := viewCheckout(t, true)
	content := "private " + rand.Text() + "\n"
	putFile(t, filepath.Join(checkout, "private", "p.txt"), content)
	sessionOwned(t, checkout)
	if err := os.Chmod(filepath.Join(checkout, "private", "p.txt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(checkout, "private"), 0o700); err != nil {
		t.Fatal(err)
	}
	lock := e.snapshotLock("run-view")
	lock.Lock()
	tree, err := e.writeSnapshotTreeLocked(t.Context(), "run-view", checkout)
	lock.Unlock()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	store, err := e.snapshotStorePath("run-view")
	if err != nil {
		t.Fatal(err)
	}
	if got := gitOutput(t, store, "cat-file", "blob", tree+":private/p.txt"); got+"\n" != content {
		t.Fatalf("the snapshot holds %q, want %q", got, content)
	}
}

// TestKVMGitViewStagesHeldFilesUnderALimit stages, under a small
// limit, 200 changed-looking files the workspace repository already holds:
// the checkout's reader is read-write in the view, so git writes no copies
// of them into the store and the snapshot is not refused.
func TestKVMGitViewStagesHeldFilesUnderALimit(t *testing.T) {
	e, checkout, _, _ := viewCheckout(t, true)
	for i := range 200 {
		putFile(t, filepath.Join(checkout, fmt.Sprintf("f%03d.txt", i)), fmt.Sprintf("file %d\n", i))
	}
	gitOutput(t, checkout, "add", "-A")
	gitOutput(t, checkout, "-c", "user.name=In", "-c", "user.email=in@example.test", "commit", "-q", "-m", "files")
	repo, err := e.repoPath("ws-view")
	if err != nil {
		t.Fatal(err)
	}
	gitOutput(t, checkout, "push", "-q", repo, "HEAD:refs/heads/held")
	gitOutput(t, checkout, "gc", "-q")
	later := time.Now().Add(time.Hour)
	for i := range 200 {
		if err = os.Chtimes(filepath.Join(checkout, fmt.Sprintf("f%03d.txt", i)), later, later); err != nil {
			t.Fatal(err)
		}
	}
	sessionOwned(t, checkout)
	lock := e.snapshotLock("run-view")
	lock.Lock()
	_, _, err = e.stageSnapshotTreeLocked(sameContext(t.Context()), "run-view", checkout, 2000, ErrSnapshotStorageLimit)
	lock.Unlock()
	if err != nil {
		t.Fatalf("snapshot under a 2000-byte limit: %v", err)
	}
}

// TestKVMGitViewKeepsARemovedCheckoutsHistory removes checkouts, and shares
// a history that holds its own copy at start, with git in views: the history
// borrows the workspace repository's objects, or, where an object of it is
// listed under another's id or damaged, the removal or share fails and the
// history stays as it was.
func TestKVMGitViewKeepsARemovedCheckoutsHistory(t *testing.T) {
	viewHistory := func(t *testing.T) *historyCase {
		e, checkout, _, _ := viewCheckout(t, true)
		return historyCaseOf(t, e, "ws-view", "run-view", checkout)
	}
	t.Run("shared", func(t *testing.T) {
		c := viewHistory(t)
		c.snapshot(t)
		c.removed(t)
		c.reads(t)
		if c.borrows(t) != c.repo || !c.pinned(t) {
			t.Fatalf("the history borrows %q, pinned %v", c.borrows(t), c.pinned(t))
		}
	})
	for _, damaged := range []bool{false, true} {
		t.Run(fmt.Sprint("damaged=", damaged), func(t *testing.T) {
			c := viewHistory(t)
			id, _ := heldOnlyByTheRepository(t, c.repo)
			newListedPack(t, damaged).put(t, filepath.Join(c.checkout, ".git", "objects"), id)
			c.name(t, id)
			c.snapshot(t)
			alternates, packs := c.alternates(t), c.packs(t)
			if err := c.e.RemoveRunCheckout(t.Context(), c.run); err == nil {
				t.Fatal("a removal of a checkout with an object git cannot read finished")
			}
			if _, statErr := os.Stat(c.checkout); statErr != nil || c.alternates(t) != alternates || c.pinned(t) || !slices.Equal(c.packs(t), packs) {
				t.Fatalf("a failed removal changed the history: checkout %v, alternates %q, pinned %v, packs %v", statErr, c.alternates(t), c.pinned(t), c.packs(t))
			}
		})
	}
	t.Run("start", func(t *testing.T) {
		for _, planted := range []bool{false, true} {
			c := viewHistory(t)
			c.snapshot(t)
			c.oldOwnCopy(t)
			var id, content string
			var before []string
			if planted {
				id, content = heldOnlyByTheRepository(t, c.repo)
				newListedPack(t, false).put(t, filepath.Join(c.store, "objects"), id)
				c.refTo(t, id)
				before = c.packs(t)
			}
			err := c.shareAtStart(t)
			if planted != (err != nil) {
				t.Fatalf("planted %v: share: %v", planted, err)
			}
			if want := map[bool]string{false: c.repo, true: ""}[planted]; c.borrows(t) != want {
				t.Fatalf("planted %v: the history borrows %q", planted, c.borrows(t))
			}
			// A refused share keeps the history's own packs, the planted one
			// among them, so the history still reads its own content under
			// id, never the workspace repository's.
			if planted {
				if c.pinned(t) || !slices.Equal(c.packs(t), before) {
					t.Fatalf("a refused share changed the history: pinned %v, packs %v", c.pinned(t), c.packs(t))
				}
				if got := gitOutput(t, c.store, "cat-file", "-p", id); strings.Contains(got+"\n", content) {
					t.Fatalf("the history reads the workspace repository's %s", id)
				}
			}
			c.readsNew(t)
		}
	})
}
