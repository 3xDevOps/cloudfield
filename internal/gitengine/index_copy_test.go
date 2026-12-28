package gitengine

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/gitview"
)

// movedCheckout seeds a run checkout and copies it to new inodes, as a VM
// disk build or a restore does, so every entry of its index is stale.
func movedCheckout(t *testing.T, ws domain.WorkspaceID, run domain.RunID) (e *Engine, checkout, store, base string) {
	t.Helper()
	e, checkout = gitFilesCheckout(t, ws, run)
	if out, err := exec.Command("cp", "-a", checkout, checkout+".moved").CombinedOutput(); err != nil {
		t.Fatalf("cp -a: %v: %s", err, out)
	}
	if err := os.RemoveAll(checkout); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(checkout+".moved", checkout); err != nil {
		t.Fatal(err)
	}
	meta, err := e.readRunMeta(run)
	if err != nil {
		t.Fatal(err)
	}
	store, err = e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	return e, checkout, store, meta.Base
}

// gitIndex runs git in checkout against the index file index.
func gitIndex(t *testing.T, checkout, index string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", checkout}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_INDEX_FILE="+index)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return string(out)
}

// indexCopies lists the store's index copy directories.
func indexCopies(t *testing.T, store string) []string {
	t.Helper()
	copies, err := filepath.Glob(filepath.Join(store, checkoutIndexPrefix+"*"))
	if err != nil {
		t.Fatal(err)
	}
	return copies
}

// freshInode reports whether index's entry for file.txt holds file.txt's
// current inode, so git takes it as unchanged without reading it.
func freshInode(t *testing.T, checkout, index string) bool {
	t.Helper()
	info, err := os.Stat(filepath.Join(checkout, "file.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Contains(gitIndex(t, checkout, index, "ls-files", "--debug", "file.txt"),
		fmt.Sprintf("ino: %d\n", info.Sys().(*syscall.Stat_t).Ino))
}

// wrapGit puts a git in front of the engine's. It keeps the index every
// `add` starts from as a new dir/seeded-*, and fails it while dir/fail-add
// exists. While dir/hold exists the next `diff` takes it, creates
// dir/started and waits for dir/release.
func wrapGit(t *testing.T, e *Engine) string {
	t.Helper()
	dir := t.TempDir()
	useGitWrapper(t, e, filepath.Join(dir, "git"), fmt.Sprintf(`d=%q
for a in "$@"; do
	case "$a" in
	add) PATH=/usr/bin:/bin cp "$GIT_INDEX_FILE" "$(PATH=/usr/bin:/bin mktemp "$d/seeded-XXXXXX")" 2>/dev/null
		[ -e "$d/fail-add" ] && exit 1 ;;
	diff) if PATH=/usr/bin:/bin mv "$d/hold" "$d/held" 2>/dev/null; then
		PATH=/usr/bin:/bin touch "$d/started"
		while [ ! -e "$d/release" ]; do PATH=/usr/bin:/bin sleep 0.05; done
	fi ;;
	esac
done`, dir))
	return dir
}

// useGitWrapper makes e start git through a shell script at path that runs
// before first. A git in a view starts through it as the view's helper, so
// before runs outside the view.
func useGitWrapper(t *testing.T, e *Engine, path, before string) {
	t.Helper()
	real, err := exec.LookPath(e.cfg.GitPath)
	if err != nil {
		t.Fatal(err)
	}
	self, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/sh\n%s\n[ \"$1\" = %s ] && exec %q \"$@\"\nexec %q \"$@\"\n", before, gitview.Command, self, real)
	if err = os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e.cfg.GitPath = path
	e.viewWrapper = path
}

func TestDiffsKeepTheIndexRefreshInTheStore(t *testing.T) {
	e, checkout, store, base := movedCheckout(t, "ws-refresh", "run-refresh")
	own := filepath.Join(checkout, ".git", "index")
	ownBefore, err := os.Stat(own)
	if err != nil {
		t.Fatal(err)
	}
	diff := func() os.FileInfo {
		t.Helper()
		if _, _, diffErr := e.diffStats(t.Context(), "run-refresh", checkout, base); diffErr != nil {
			t.Fatal(diffErr)
		}
		copies := indexCopies(t, store)
		if len(copies) != 1 {
			t.Fatalf("index copies in the store = %v, want one", copies)
		}
		info, statErr := os.Stat(filepath.Join(copies[0], "index"))
		if statErr != nil {
			t.Fatal(statErr)
		}
		return info
	}
	first := diff()
	if !freshInode(t, checkout, filepath.Join(indexCopies(t, store)[0], "index")) {
		t.Fatal("the store's copy after the first diff does not hold file.txt's new inode")
	}
	second := diff()
	if !os.SameFile(first, second) || !second.ModTime().Equal(first.ModTime()) {
		t.Fatal("the second diff wrote the store's copy again; want it reused as the first diff left it")
	}
	if ownAfter, statErr := os.Stat(own); statErr != nil || !os.SameFile(ownBefore, ownAfter) || !ownAfter.ModTime().Equal(ownBefore.ModTime()) {
		t.Fatalf("a diff wrote the checkout's own .git/index: %v", statErr)
	}
	writeGitFile(t, filepath.Join(checkout, "added.txt"), "added\n")
	gitIndex(t, checkout, own, "add", "added.txt")
	diff()
	if copied := filepath.Join(indexCopies(t, store)[0], "index"); !strings.Contains(gitIndex(t, checkout, copied, "ls-files"), "added.txt") {
		t.Fatal("after the checkout's index changed the store's copy does not hold added.txt")
	}
}

func TestPatchesAndFileDiffsStartFromTheRefreshedCopy(t *testing.T) {
	e, checkout, _, base := movedCheckout(t, "ws-seeded", "run-seeded")
	if _, _, err := e.diffStats(t.Context(), "run-seeded", checkout, base); err != nil {
		t.Fatal(err)
	}
	dir := wrapGit(t, e)
	writeGitFile(t, filepath.Join(checkout, "file.txt"), "changed\n")
	if _, err := e.livePatch(t.Context(), "run-seeded", checkout, base, "", MaxPatchBytes); err != nil {
		t.Fatal(err)
	}
	if _, err := e.FileDiff(t.Context(), "run-seeded", "file.txt"); err != nil {
		t.Fatal(err)
	}
	seeded, err := filepath.Glob(filepath.Join(dir, "seeded-*"))
	if err != nil || len(seeded) != 2 {
		t.Fatalf("indexes staged from = %v, %v; want the live patch's and the file diff's", seeded, err)
	}
	for _, index := range seeded {
		if !freshInode(t, checkout, index) {
			t.Errorf("%s started from an index without file.txt's new inode", filepath.Base(index))
		}
	}
}

// twoSharedIndexes gives the checkout's index two split forms with
// different shared indexes and returns both.
func twoSharedIndexes(t *testing.T, checkout string) (first, second []byte) {
	t.Helper()
	own := filepath.Join(checkout, ".git", "index")
	gitIndex(t, checkout, own, "update-index", "--split-index")
	first, err := os.ReadFile(own)
	if err != nil {
		t.Fatal(err)
	}
	writeGitFile(t, filepath.Join(checkout, "added.txt"), "added\n")
	gitIndex(t, checkout, own, "-c", "splitIndex.maxPercentChange=0", "add", "added.txt")
	second, err = os.ReadFile(own)
	if err != nil {
		t.Fatal(err)
	}
	if shared, _ := filepath.Glob(filepath.Join(checkout, ".git", "sharedindex.*")); len(shared) != 2 {
		t.Fatalf("shared indexes = %v, want two", shared)
	}
	return first, second
}

func TestAlternatingSharedIndexesKeepOneCopy(t *testing.T) {
	e, checkout, store, base := movedCheckout(t, "ws-shared", "run-shared")
	own := filepath.Join(checkout, ".git", "index")
	first, second := twoSharedIndexes(t, checkout)
	for range 3 {
		for _, data := range [][]byte{first, second} {
			if err := os.WriteFile(own, data, 0o644); err != nil {
				t.Fatal(err)
			}
			if _, _, err := e.diffStats(t.Context(), "run-shared", checkout, base); err != nil {
				t.Fatal(err)
			}
			if copies := indexCopies(t, store); len(copies) != 1 {
				t.Fatalf("index copies in the store = %v, want one", copies)
			}
			if root, _ := filepath.Glob(filepath.Join(store, "sharedindex.*")); len(root) != 0 {
				t.Fatalf("shared indexes in the store's root = %v, want none", root)
			}
		}
	}
}

func TestFailedStagingLeavesNoSharedIndexInTheStore(t *testing.T) {
	e, checkout, store, _ := movedCheckout(t, "ws-failing", "run-failing")
	own := filepath.Join(checkout, ".git", "index")
	first, second := twoSharedIndexes(t, checkout)
	dir := wrapGit(t, e)
	writeGitFile(t, filepath.Join(dir, "fail-add"), "")
	for range 3 {
		for _, data := range [][]byte{first, second} {
			if err := os.WriteFile(own, data, 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := e.writeSnapshotTreeLocked(t.Context(), "run-failing", checkout); err == nil {
				t.Fatal("staging succeeded; want the wrapper's add to fail it")
			}
			if root, _ := filepath.Glob(filepath.Join(store, "sharedindex.*")); len(root) != 0 {
				t.Fatalf("shared indexes in the store's root = %v, want none", root)
			}
		}
	}
}

type diffResult struct {
	files []events.FileDiffStat
	err   error
}

// holdADiff lists the run's checkout, so its store exists, then starts a
// diff whose git the wrapper holds, and returns once that git has started
// with the wrapper's directory and the diff's result to come.
func holdADiff(t *testing.T, e *Engine, ws domain.WorkspaceID, run domain.RunID, checkout, base string) (string, <-chan diffResult) {
	t.Helper()
	if _, err := e.FilesTree(t.Context(), ws, run, "", ""); err != nil {
		t.Fatal(err)
	}
	dir := wrapGit(t, e)
	writeGitFile(t, filepath.Join(dir, "hold"), "")
	held := make(chan diffResult, 1)
	go func() {
		files, _, err := e.diffStats(t.Context(), run, checkout, base)
		held <- diffResult{files, err}
	}()
	for start := time.Now(); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(dir, "started")); err == nil {
			return dir, held
		}
		if time.Since(start) > 30*time.Second {
			t.Fatal("the held diff never started")
		}
	}
}

func TestAnOlderCopyStaysWhileAGitReadsIt(t *testing.T) {
	e, checkout, store, base := movedCheckout(t, "ws-reader", "run-reader")
	dir, held := holdADiff(t, e, "ws-reader", "run-reader", checkout, base)
	writeGitFile(t, filepath.Join(checkout, "added.txt"), "added\n")
	gitIndex(t, checkout, filepath.Join(checkout, ".git", "index"), "add", "added.txt")
	if _, err := e.FilesTree(t.Context(), "ws-reader", "run-reader", "", ""); err != nil {
		t.Fatal(err)
	}
	copies := indexCopies(t, store)
	writeGitFile(t, filepath.Join(dir, "release"), "")
	got := <-held
	if got.err != nil {
		t.Fatal(got.err)
	}
	for _, file := range got.files {
		if file.Path == "file.txt" {
			t.Errorf("the held diff reported file.txt as %q; its index copy went while it ran", file.Status)
		}
	}
	if len(copies) != 2 {
		t.Errorf("index copies while the held diff ran = %v, want the older and the new", copies)
	}
	if _, err := e.FilesTree(t.Context(), "ws-reader", "run-reader", "", ""); err != nil {
		t.Fatal(err)
	}
	if copies = indexCopies(t, store); len(copies) != 1 {
		t.Errorf("index copies after the held diff = %v, want one", copies)
	}
}

func TestAStaleLockInTheCopyIsCleared(t *testing.T) {
	e, checkout, store, base := movedCheckout(t, "ws-lock", "run-lock")
	if _, _, err := e.diffStats(t.Context(), "run-lock", checkout, base); err != nil {
		t.Fatal(err)
	}
	copies := indexCopies(t, store)
	if len(copies) != 1 {
		t.Fatalf("index copies = %v, want one", copies)
	}
	lock := filepath.Join(copies[0], "index.lock")
	writeGitFile(t, lock, "")
	old := time.Now().Add(-2 * snapshotTimeout)
	if err := os.Chtimes(lock, old, old); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.diffStats(t.Context(), "run-lock", checkout, base); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(lock); !os.IsNotExist(err) {
		t.Fatalf("a lock older than the snapshot limit is still there: %v", err)
	}
}

func TestADetachedStoreKeepsNoCopy(t *testing.T) {
	e, checkout, store, base := movedCheckout(t, "ws-detached", "run-detached")
	snapshotRange(t, e, "run-detached", checkout)
	if _, _, err := e.diffStats(t.Context(), "run-detached", checkout, base); err != nil {
		t.Fatal(err)
	}
	if copies := indexCopies(t, store); len(copies) != 1 {
		t.Fatalf("index copies before detaching = %v, want one", copies)
	}
	release, detachErr := e.detachSnapshotStore(t.Context(), "run-detached", checkout)
	release()
	if detachErr != nil {
		t.Fatal(detachErr)
	}
	if repo, err := e.borrowedRepo(store); err != nil || repo == "" {
		t.Fatalf("store after detaching borrows %q, %v; want the workspace repository", repo, err)
	}
	if copies := indexCopies(t, store); len(copies) != 0 {
		t.Fatalf("index copies after detaching = %v, want none", copies)
	}
	// In a view, a read of the checkout over a store that borrows the
	// workspace repository is refused.
	_, _, err := e.diffStats(t.Context(), "run-detached", checkout, base)
	if refused := err != nil && strings.Contains(err.Error(), "which are not the session's"); err != nil && !refused || refused != (e.view != nil) {
		t.Fatalf("a diff of the detached store: %v", err)
	}
	if copies := indexCopies(t, store); len(copies) != 0 {
		t.Fatalf("index copies after a diff of the detached store = %v, want none", copies)
	}
}

// TestRemovingAStoreWaitsForAGitReadingIt removes a run's snapshot store,
// once as removing a checkout that recorded no snapshot does and once as
// removing the run's history does, while a diff's git reads the store's
// index copy. The removal waits for that git, and another run's listing
// does not wait for the removal.
func TestRemovingAStoreWaitsForAGitReadingIt(t *testing.T) {
	removals := map[string]func(ctx context.Context, e *Engine, run domain.RunID) error{
		"checkout": func(ctx context.Context, e *Engine, run domain.RunID) error { return e.RemoveRunCheckout(ctx, run) },
		"history":  func(ctx context.Context, e *Engine, run domain.RunID) error { return e.RemoveRunHistory(ctx, run) },
	}
	for name, remove := range removals {
		t.Run(name, func(t *testing.T) {
			ws, run, other := domain.WorkspaceID("ws-remove-"+name), domain.RunID("run-remove-"+name), domain.RunID("run-other-"+name)
			e, checkout, store, base := movedCheckout(t, ws, run)
			if _, _, err := e.CreateRunCheckout(t.Context(), ws, other, "main", "capture", ""); err != nil {
				t.Fatal(err)
			}
			dir, held := holdADiff(t, e, ws, run, checkout, base)
			released := false
			release := func() {
				if !released {
					released = true
					writeGitFile(t, filepath.Join(dir, "release"), "")
				}
			}
			t.Cleanup(release)
			removed := make(chan error, 1)
			go func() { removed <- remove(t.Context(), e, run) }()
			// A removal waiting for the git holds alternates.
			alternates := e.storeLocksOf(run).alternates
			for deadline := time.Now().Add(30 * time.Second); alternates.TryLock(); time.Sleep(10 * time.Millisecond) {
				alternates.Unlock()
				select {
				case err := <-removed:
					t.Fatalf("the removal finished while a git read the store: %v", err)
				default:
				}
				if time.Now().After(deadline) {
					t.Fatal("the removal never waited for the git reading the store")
				}
			}
			if _, err := os.Stat(filepath.Join(checkout, "file.txt")); name == "history" && err != nil {
				t.Fatalf("the checkout went while a git read its index copy: %v", err)
			}
			listed := make(chan error, 1)
			go func() {
				_, err := e.FilesTree(t.Context(), ws, other, "", "")
				listed <- err
			}()
			select {
			case err := <-listed:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("another run's listing waited for this run's removal")
			}
			release()
			select {
			case got := <-held:
				// The diff's later git calls may fail once the removal goes
				// on; a diff that finishes must not have read a removed copy.
				for _, file := range got.files {
					if got.err == nil && file.Path == "file.txt" {
						t.Errorf("the held diff reported file.txt as %q", file.Status)
					}
				}
			case <-time.After(30 * time.Second):
				t.Fatal("the held diff never finished")
			}
			select {
			case err := <-removed:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(30 * time.Second):
				t.Fatal("the removal never finished")
			}
			// The diff's next git call, after the read lock is released and
			// before the checkout goes, may set the store up again.
			if _, err := os.Lstat(store); name == "history" && !os.IsNotExist(err) {
				t.Fatalf("the store after removal: %v", err)
			}
		})
	}
}

// replaceIndexBlob points the checkout index's entry for path at blob,
// keeping the entry's stat data, and seals the index again.
func replaceIndexBlob(t *testing.T, checkout, path, blob string) {
	t.Helper()
	index := filepath.Join(checkout, ".git", "index")
	data, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(gitOutput(t, checkout, "ls-files", "-s", "--", path))
	old, err := hex.DecodeString(fields[1])
	if err != nil {
		t.Fatal(err)
	}
	replacement, err := hex.DecodeString(blob)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(data, old) != 1 {
		t.Fatalf("the index names %s other than once", fields[1])
	}
	data = bytes.Replace(data, old, replacement, 1)
	sum := sha1.Sum(data[:len(data)-sha1.Size])
	copy(data[len(data)-sha1.Size:], sum[:])
	if err = os.WriteFile(index, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// Whatever the checkout's index says of a file, the live patch, the file
// diff, a snapshot, evidence and the commit all show the file as it is.
func TestEverySurfaceShowsTheFileTheCommitLands(t *testing.T) {
	const want = "one\nthree\n"
	forge := func(t *testing.T, checkout string) {
		file := filepath.Join(checkout, "file.txt")
		writeGitFile(t, file, want)
		// Older than the index, so git takes the entry's stat data as is.
		past := time.Now().Add(-time.Hour)
		if err := os.Chtimes(file, past, past); err != nil {
			t.Fatal(err)
		}
		gitOutput(t, checkout, "add", "file.txt")
		other := filepath.Join(t.TempDir(), "other")
		writeGitFile(t, other, "one\nfour\n")
		replaceIndexBlob(t, checkout, "file.txt", gitOutput(t, checkout, "hash-object", "-w", other))
	}
	for name, c := range map[string]struct {
		before, after func(t *testing.T, checkout string)
	}{
		"assume-unchanged, then not": {
			before: func(t *testing.T, checkout string) {
				gitOutput(t, checkout, "update-index", "--assume-unchanged", "file.txt")
				writeGitFile(t, filepath.Join(checkout, "file.txt"), want)
			},
			after: func(t *testing.T, checkout string) {
				gitOutput(t, checkout, "update-index", "--no-assume-unchanged", "file.txt")
			},
		},
		"another blob with the file's stat data": {before: forge, after: func(*testing.T, string) {}},
		"another blob, then the file's": {
			before: forge,
			after: func(t *testing.T, checkout string) {
				gitOutput(t, checkout, "rm", "-q", "-f", "--cached", "file.txt")
				gitOutput(t, checkout, "add", "file.txt")
			},
		},
		"a cache tree of another blob": {
			before: func(t *testing.T, checkout string) {
				file := filepath.Join(checkout, "file.txt")
				writeGitFile(t, file, want)
				past := time.Now().Add(-time.Hour)
				if err := os.Chtimes(file, past, past); err != nil {
					t.Fatal(err)
				}
				other := filepath.Join(t.TempDir(), "other")
				writeGitFile(t, other, "one\nfour\n")
				gitOutput(t, checkout, "update-index", "--cacheinfo", "100644,"+gitOutput(t, checkout, "hash-object", "-w", other)+",file.txt")
				gitOutput(t, checkout, "write-tree")
				replaceIndexBlob(t, checkout, "file.txt", gitOutput(t, checkout, "hash-object", "-w", file))
				gitOutput(t, checkout, "update-index", "-q", "--refresh")
			},
			after: func(*testing.T, string) {},
		},
	} {
		t.Run(name, func(t *testing.T) {
			e, checkout := gitFilesCheckout(t, "ws-index", "run-index")
			c.before(t, checkout)
			if err := e.writeSnapshotTreeOnce(t, "run-index", checkout); err != nil {
				t.Fatal(err)
			}
			c.after(t, checkout)

			patch, err := e.RunPatch(t.Context(), "run-index", PatchRequest{})
			if err != nil || !strings.Contains(patch.Text, "+three") {
				t.Errorf("live patch = %q, %v; want file.txt as it is", patch.Text, err)
			}
			diff, err := e.FileDiff(t.Context(), "run-index", "file.txt")
			if err != nil || !strings.Contains(diff.Text, "+three") {
				t.Errorf("file diff = %q, %v; want file.txt as it is", diff.Text, err)
			}
			if err = e.writeSnapshotTreeOnce(t, "run-index", checkout); err != nil {
				t.Fatal(err)
			}
			store, err := e.snapshotStorePath("run-index")
			if err != nil {
				t.Fatal(err)
			}
			if got := gitOutput(t, store, "show", e.lastSnapshotTree("run-index")+":file.txt"); got+"\n" != want {
				t.Errorf("snapshot holds %q, want %q", got, want)
			}
			revision, err := e.CaptureEvidence(t.Context(), "run-index", "packet-index")
			if err != nil {
				t.Fatal(err)
			}
			repo, err := e.existingRepoPath("ws-index")
			if err != nil {
				t.Fatal(err)
			}
			if got := gitOutput(t, repo, "show", revision.Tree+":file.txt"); got+"\n" != want {
				t.Errorf("evidence holds %q, want %q", got, want)
			}
			commit, err := e.CommitAll(t.Context(), "run-index", "a commit", domain.GitIdentity{}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := gitOutput(t, checkout, "show", commit+":file.txt"); got+"\n" != want {
				t.Errorf("commit holds %q, want %q", got, want)
			}
		})
	}
}

// A sparse index holds a directory outside the sparse checkout as one tree
// entry, which a copy keeps, before the store exists and after.
func TestACommitKeepsADirectoryASparseIndexFolds(t *testing.T) {
	for _, stored := range []bool{false, true} {
		t.Run(fmt.Sprint("store ", stored), func(t *testing.T) {
			e, checkout := gitFilesCheckout(t, "ws-sparse", "run-sparse")
			writeGitFile(t, filepath.Join(checkout, "a", "x.txt"), "x\n")
			writeGitFile(t, filepath.Join(checkout, "b", "y.txt"), "y\n")
			gitOutput(t, checkout, "add", "-A")
			gitOutput(t, checkout, "-c", "user.name=t", "-c", "user.email=t@example.test", "commit", "-q", "-m", "two folders")
			gitOutput(t, checkout, "sparse-checkout", "set", "--cone", "--sparse-index", "a")
			if !strings.Contains(gitOutput(t, checkout, "ls-files", "--sparse", "-s"), "040000") {
				t.Fatal("the checkout's index folds no directory")
			}
			store, err := e.snapshotStorePath("run-sparse")
			if err != nil {
				t.Fatal(err)
			}
			if stored {
				if err = e.writeSnapshotTreeOnce(t, "run-sparse", checkout); err != nil {
					t.Fatal(err)
				}
			} else if _, statErr := os.Stat(filepath.Join(store, "HEAD")); !os.IsNotExist(statErr) {
				t.Fatalf("the store exists before any snapshot: %v", statErr)
			}
			if _, err = e.CommitAll(t.Context(), "run-sparse", "a commit", domain.GitIdentity{}, nil); err != nil {
				t.Fatal(err)
			}
			if got := gitOutput(t, checkout, "ls-tree", "-r", "--name-only", "HEAD", "--", "b"); got != "b/y.txt" {
				t.Fatalf("the commit holds %q under b, want b/y.txt", got)
			}
		})
	}
}

// A folded directory whose tree the checkout lacks makes the copy's
// refresh report an error: the commit fails with it and commits nothing.
func TestACommitFailsWhenTheCopyOfASparseIndexCannotBeChecked(t *testing.T) {
	for _, stored := range []bool{false, true} {
		t.Run(fmt.Sprint("store ", stored), func(t *testing.T) {
			e, checkout := gitFilesCheckout(t, "ws-unread", "run-unread")
			writeGitFile(t, filepath.Join(checkout, "a", "x.txt"), "x\n")
			writeGitFile(t, filepath.Join(checkout, "b", "y.txt"), "y\n")
			gitOutput(t, checkout, "add", "-A")
			gitOutput(t, checkout, "-c", "user.name=t", "-c", "user.email=t@example.test", "commit", "-q", "-m", "two folders")
			gitOutput(t, checkout, "sparse-checkout", "set", "--cone", "--sparse-index", "a")
			if stored {
				if err := e.writeSnapshotTreeOnce(t, "run-unread", checkout); err != nil {
					t.Fatal(err)
				}
			}
			head := gitOutput(t, checkout, "rev-parse", "HEAD")
			folded := gitOutput(t, checkout, "rev-parse", "HEAD:b")
			if err := os.Remove(filepath.Join(checkout, ".git", "objects", folded[:2], folded[2:])); err != nil {
				t.Fatal(err)
			}
			writeGitFile(t, filepath.Join(checkout, "a", "x.txt"), "changed\n")
			commit, err := e.CommitAll(t.Context(), "run-unread", "a commit", domain.GitIdentity{}, nil)
			if err == nil || !strings.Contains(err.Error(), folded) {
				t.Fatalf("CommitAll = %q, %v; want git's error naming the unreadable tree %s", commit, err, folded)
			}
			// Without a store the copy is made for this commit, and its
			// refresh is the first git to meet the tree.
			if !stored && !strings.Contains(err.Error(), "update-index") {
				t.Fatalf("CommitAll = %v; want the refresh of the index copy to fail it", err)
			}
			if got := gitOutput(t, checkout, "rev-parse", "HEAD"); got != head {
				t.Fatalf("HEAD moved to %s, want it left at %s", got, head)
			}
		})
	}
}

// The store's index records the checkout index its seed copied, so one
// that changes between the store's look at it and the seed is seeded
// again: here it changes to one that keeps file.txt's old blob and back.
func TestTheStoreIndexRecordsTheIndexItWasSeededFrom(t *testing.T) {
	e, checkout := gitFilesCheckout(t, "ws-seed", "run-seed")
	if err := e.writeSnapshotTreeOnce(t, "run-seed", checkout); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(checkout, ".git", "index")
	writeGitFile(t, filepath.Join(checkout, "file.txt"), "one\nthree\n")
	writeGitFile(t, filepath.Join(checkout, "added.txt"), "added\n")
	gitOutput(t, checkout, "add", "added.txt")
	gitOutput(t, checkout, "update-index", "--assume-unchanged", "file.txt")
	kept, err := os.ReadFile(own)
	if err != nil {
		t.Fatal(err)
	}
	gitOutput(t, checkout, "update-index", "--no-assume-unchanged", "file.txt")
	real, err := os.ReadFile(own)
	if err != nil {
		t.Fatal(err)
	}
	e.beforeIndexSeed = func() {
		e.beforeIndexSeed = nil
		writeGitFile(t, own, string(kept))
	}
	if err = e.writeSnapshotTreeOnce(t, "run-seed", checkout); err != nil {
		t.Fatal(err)
	}
	writeGitFile(t, own, string(real))
	if err = e.writeSnapshotTreeOnce(t, "run-seed", checkout); err != nil {
		t.Fatal(err)
	}
	store, err := e.snapshotStorePath("run-seed")
	if err != nil {
		t.Fatal(err)
	}
	if got := gitOutput(t, store, "show", e.lastSnapshotTree("run-seed")+":file.txt"); got != "one\nthree" {
		t.Fatalf("snapshot holds %q, want file.txt as the checkout's index now has it", got)
	}
}

func TestRemovingAllCopiesLeavesOtherLockFiles(t *testing.T) {
	e, checkout, store, base := movedCheckout(t, "ws-sweep", "run-sweep")
	if _, _, err := e.diffStats(t.Context(), "run-sweep", checkout, base); err != nil {
		t.Fatal(err)
	}
	if copies := indexCopies(t, store); len(copies) != 1 {
		t.Fatalf("index copies = %v, want one", copies)
	}
	work := t.TempDir()
	t.Chdir(work)
	lock := filepath.Join(work, "other.lock")
	writeGitFile(t, lock, "")
	old := time.Now().Add(-2 * snapshotTimeout)
	if err := os.Chtimes(lock, old, old); err != nil {
		t.Fatal(err)
	}
	if err := e.removeIndexCopies(t.Context(), "run-sweep", store); err != nil {
		t.Fatal(err)
	}
	if copies := indexCopies(t, store); len(copies) != 0 {
		t.Fatalf("index copies after removing them = %v, want none", copies)
	}
	if _, err := os.Stat(lock); err != nil {
		t.Fatalf("a lock file in the working directory after removing the copies: %v", err)
	}
}

func TestABracketedDataDirectoryLeavesASiblingAlone(t *testing.T) {
	for _, keepOne := range []bool{true, false} {
		t.Run(fmt.Sprint("keep one ", keepOne), func(t *testing.T) {
			root := t.TempDir()
			old := time.Now().Add(-2 * snapshotTimeout)
			layout := func(data string) (store, kept, other string) {
				store = filepath.Join(root, data, "snapshots", "run")
				kept = filepath.Join(store, checkoutIndexPrefix+"checked-a")
				other = filepath.Join(store, checkoutIndexPrefix+"checked-b")
				for _, dir := range []string{kept, other} {
					writeGitFile(t, filepath.Join(dir, "index"), "")
				}
				lock := filepath.Join(kept, "index.lock")
				writeGitFile(t, lock, "")
				if err := os.Chtimes(lock, old, old); err != nil {
					t.Fatal(err)
				}
				return store, kept, other
			}
			store, kept, other := layout("data[1]")
			_, siblingKept, siblingOther := layout("data1")
			keep := ""
			if keepOne {
				keep = kept
			}
			if err := removeOlderIndexCopies(store, keep); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(other); !os.IsNotExist(err) {
				t.Fatalf("an older copy of the bracketed store after removing it: %v", err)
			}
			if _, err := os.Stat(filepath.Join(kept, "index")); keepOne != (err == nil) {
				t.Fatalf("the copy to keep after removing the others: %v, want it there only when kept", err)
			}
			if _, err := os.Stat(filepath.Join(kept, "index.lock")); !os.IsNotExist(err) {
				t.Fatalf("the stale lock of the bracketed store after removing the copies: %v", err)
			}
			for _, path := range []string{siblingOther, filepath.Join(siblingKept, "index.lock")} {
				if _, err := os.Stat(path); err != nil {
					t.Fatalf("the sibling store's %s: %v", path, err)
				}
			}
		})
	}
}
