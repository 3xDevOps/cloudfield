package helper

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
)

// applying is a session checkout as its fork point left it, and a tree of
// other files that the checkout holds the objects of.
type applying struct {
	*gitPair
	t *testing.T
	// head is the checkout's commit and tree the tree to apply.
	head, tree string
	// source is a clone the tree was staged in, and commit a commit of
	// the tree that the checkout holds.
	source, commit string
	synced         chan string
}

// newApplying seeds a fork point with files to change, remove and keep, and
// stages a tree that adds, edits and removes files, sets a mode and adds a
// link. stage, when set, changes what that tree holds before it is
// written.
func newApplying(t *testing.T, stage func(a *applying)) *applying {
	t.Helper()
	return newApplyingOn(t, nil, stage)
}

// newApplyingOn is newApplying whose fork point seed adds to.
func newApplyingOn(t *testing.T, seed func(dir string), stage func(a *applying)) *applying {
	t.Helper()
	a := &applying{t: t, synced: make(chan string, 8)}
	a.gitPair = newGitPairOn(t, nil, func(dir string) {
		for name, content := range map[string]string{
			"old.txt": "to remove\n", "run.sh": "#!/bin/sh\n", "dir/keep.txt": "kept\n", ".gitignore": "build/\n",
		} {
			if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if seed != nil {
			seed(dir)
		}
	})
	a.git.syncFS = func(dir string) error {
		a.synced <- dir
		return nil
	}
	a.head = runGit(t, a.checkout, "rev-parse", "HEAD")

	a.source = filepath.Join(t.TempDir(), "source")
	runGit(t, filepath.Dir(a.source), "clone", "--quiet", a.repo, a.source)
	runGit(t, a.source, "checkout", "--quiet", a.head)
	a.write("README", "edited\n")
	a.write("new.txt", "new\n")
	a.write("a/b/c.txt", "nested\n")
	if err := os.Remove(filepath.Join(a.source, "old.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(a.source, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("README", filepath.Join(a.source, "link")); err != nil {
		t.Fatal(err)
	}
	if stage != nil {
		stage(a)
	}
	runGit(t, a.source, "add", "-A")
	a.tree = runGit(t, a.source, "write-tree")
	// The objects reach the checkout as a pack Install brought would:
	// nothing of the checkout's own moves.
	a.commit = runGit(t, a.source, "commit-tree", a.tree, "-p", a.head, "-m", "files")
	runGit(t, a.source, "update-ref", "refs/heads/files", a.commit)
	runGit(t, a.checkout, "fetch", "--quiet", a.source, "refs/heads/files")
	return a
}

func (a *applying) write(name, content string) {
	a.t.Helper()
	path := filepath.Join(a.source, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		a.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		a.t.Fatal(err)
	}
}

// ignored writes build/out.txt in the checkout, which its fork point
// ignores.
func (a *applying) ignored() {
	a.t.Helper()
	path := filepath.Join(a.checkout, "build", "out.txt")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		a.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("built\n"), 0o644); err != nil {
		a.t.Fatal(err)
	}
}

func (a *applying) apply(head, tree string) error {
	_, err := a.git.ApplyTree(testContext(a.t), &guestpb.ApplyTreeRequest{Key: string(testRun), Head: head, Tree: tree})
	return err
}

// state is all of the checkout that an apply may not change, and the tree
// of its files.
type applyState struct {
	head, refs, indexTree, files string
	index                        []byte
}

func (a *applying) state() applyState {
	a.t.Helper()
	files, head, before, err := a.git.engine.StageCommit(testContext(a.t), testRun)
	if err != nil || before.Problem != "" {
		a.t.Fatalf("stage: %v, %s", err, before.Problem)
	}
	index, err := os.ReadFile(filepath.Join(a.checkout, ".git", "index"))
	if err != nil {
		a.t.Fatal(err)
	}
	return applyState{
		head: head, refs: runGit(a.t, a.checkout, "for-each-ref") + "\n" + runGit(a.t, a.checkout, "symbolic-ref", "HEAD"),
		indexTree: before.Tree, files: files, index: index,
	}
}

// kept fails the test unless the checkout's HEAD, refs and index are as
// before, and nothing of the apply is left in its git directory.
func (a *applying) kept(what string, before applyState) applyState {
	a.t.Helper()
	after := a.state()
	if after.head != before.head || after.refs != before.refs || after.indexTree != before.indexTree || !bytes.Equal(after.index, before.index) {
		a.t.Errorf("%s: the checkout's HEAD, refs or index changed", what)
	}
	left, err := filepath.Glob(filepath.Join(a.checkout, ".git", applyIndexName+"*"))
	if err != nil || len(left) != 0 {
		a.t.Errorf("%s: the apply left %v in the git directory (%v)", what, left, err)
	}
	return after
}

func (a *applying) syncs() int {
	n := 0
	for {
		select {
		case <-a.synced:
			n++
		default:
			return n
		}
	}
}

func TestApplyTreeWritesATreesFilesAndKeepsHeadAndIndex(t *testing.T) {
	a := newApplying(t, nil)
	before := a.state()
	headTree := runGit(t, a.checkout, "rev-parse", a.head+"^{tree}")
	if before.files != headTree || before.indexTree != headTree {
		t.Fatalf("the checkout does not start as its head has it: %+v", before)
	}
	if err := a.apply(a.head, a.tree); err != nil {
		t.Fatal(err)
	}
	after := a.kept("apply", before)
	if after.files != a.tree {
		t.Fatalf("the checkout's files are tree %s, want %s", after.files, a.tree)
	}
	for name, want := range map[string]string{"README": "edited\n", "new.txt": "new\n", "a/b/c.txt": "nested\n", "dir/keep.txt": "kept\n"} {
		if got, err := os.ReadFile(filepath.Join(a.checkout, name)); err != nil || string(got) != want {
			t.Errorf("%s holds %q, %v", name, got, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(a.checkout, "old.txt")); !os.IsNotExist(err) {
		t.Errorf("old.txt is still there: %v", err)
	}
	if info, err := os.Stat(filepath.Join(a.checkout, "run.sh")); err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Errorf("run.sh is not executable: %v", err)
	}
	if target, err := os.Readlink(filepath.Join(a.checkout, "link")); err != nil || target != "README" {
		t.Errorf("link names %q, %v", target, err)
	}
	if n := a.syncs(); n != 1 {
		t.Errorf("the checkout was synced %d times", n)
	}

	// The same call again changes nothing, and syncs again.
	if err := a.apply(a.head, a.tree); err != nil {
		t.Fatalf("the same apply again: %v", err)
	}
	if again := a.kept("replay", after); again.files != a.tree {
		t.Errorf("a replay left the files as tree %s", again.files)
	}
	if n := a.syncs(); n != 1 {
		t.Errorf("a replay synced the checkout %d times", n)
	}
	// No other tree is applied over the one that is there.
	if err := a.apply(a.head, headTree); err == nil {
		t.Error("the head's tree was applied over another tree's files")
	}
	a.kept("another tree", after)
}

func TestApplyTreeGoesThroughTheGuestsGitService(t *testing.T) {
	a := newApplying(t, nil)
	// An ignored file the tree has nothing near stays, and is no bar.
	a.ignored()
	client, err := guest.DialGit(a.socket)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	before := a.state()
	if err = client.ApplyTree(testContext(t), string(testRun), a.head, a.tree); err != nil {
		t.Fatal(err)
	}
	if after := a.kept("apply", before); after.files != a.tree {
		t.Errorf("the checkout's files are tree %s, want %s", after.files, a.tree)
	}
	if got, readErr := os.ReadFile(filepath.Join(a.checkout, "build", "out.txt")); readErr != nil || string(got) != "built\n" {
		t.Errorf("the ignored file holds %q, %v", got, readErr)
	}
	if err = client.ApplyTree(testContext(t), "no-such-checkout", a.head, a.tree); err == nil {
		t.Error("a checkout no setup reached was applied to")
	}
}

// A tree can hold a path the checkout ignores: one added by force under a
// rule of the head's, or one a rule of the tree's own names. No stage over
// the head's index holds such a path, and its file is written all the same.
func TestApplyTreeWritesAFileTheCheckoutIgnores(t *testing.T) {
	cases := map[string]struct {
		name  string
		stage func(a *applying)
	}{
		"under a rule of the head's": {name: "build/out.txt", stage: func(a *applying) {
			a.write("build/out.txt", "tracked in the tree\n")
			runGit(a.t, a.source, "add", "-f", "build/out.txt")
		}},
		"under a rule of the tree's": {name: "notes.txt", stage: func(a *applying) {
			a.write("notes.txt", "tracked in the tree\n")
			runGit(a.t, a.source, "add", "notes.txt")
			a.write(".gitignore", "build/\nnotes.txt\n")
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			a := newApplying(t, c.stage)
			before := a.state()
			if err := a.apply(a.head, a.tree); err != nil {
				t.Fatal(err)
			}
			after := a.kept("apply", before)
			if after.files == a.tree {
				t.Fatalf("a stage over the head's index holds %s", c.name)
			}
			written := map[string]os.FileInfo{}
			for file, want := range map[string]string{c.name: "tracked in the tree\n", "new.txt": "new\n"} {
				path := filepath.Join(a.checkout, file)
				if got, err := os.ReadFile(path); err != nil || string(got) != want {
					t.Fatalf("%s holds %q, %v", file, got, err)
				}
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				written[file] = info
			}
			if _, err := os.Lstat(filepath.Join(a.checkout, "old.txt")); !os.IsNotExist(err) {
				t.Errorf("old.txt is still there: %v", err)
			}
			if n := a.syncs(); n != 1 {
				t.Errorf("the checkout was synced %d times", n)
			}

			// The same call again writes nothing, and syncs again.
			if err := a.apply(a.head, a.tree); err != nil {
				t.Fatalf("the same apply again: %v", err)
			}
			if again := a.kept("replay", after); again.files != after.files {
				t.Errorf("a replay changed the files from tree %s to %s", after.files, again.files)
			}
			for file, was := range written {
				info, err := os.Stat(filepath.Join(a.checkout, file))
				if err != nil || !info.ModTime().Equal(was.ModTime()) || info.Size() != was.Size() {
					t.Errorf("a replay wrote %s again: %v", file, err)
				}
			}
			if n := a.syncs(); n != 1 {
				t.Errorf("a replay synced the checkout %d times", n)
			}

			// Other content at the ignored path is not the tree's.
			if err := os.WriteFile(filepath.Join(a.checkout, c.name), []byte("written since\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := a.apply(a.head, a.tree); err == nil {
				t.Error("files that are not the tree's were answered as the tree's")
			}
			if n := a.syncs(); n != 0 {
				t.Errorf("a refused apply synced the checkout %d times", n)
			}
		})
	}
}

// A head can track a path its own rule ignores. A tree without the path is
// the checkout's only once the file is gone: no stage over the tree's index
// holds a file the checkout ignores.
func TestApplyTreeRemovesAFileTheHeadTracksAndIgnores(t *testing.T) {
	const name = "build/out.txt"
	fixture := func(t *testing.T) *applying {
		t.Helper()
		return newApplyingOn(t, func(dir string) {
			if err := os.Mkdir(filepath.Join(dir, "build"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, name), []byte("built\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			runGit(t, dir, "add", "-f", name)
		}, func(a *applying) {
			if err := os.Remove(filepath.Join(a.source, name)); err != nil {
				t.Fatal(err)
			}
		})
	}

	t.Run("the tree's only change", func(t *testing.T) {
		a := fixture(t)
		runGit(t, a.source, "read-tree", a.head)
		runGit(t, a.source, "rm", "--quiet", "--cached", name)
		alone := runGit(t, a.source, "write-tree")
		commit := runGit(t, a.source, "commit-tree", alone, "-p", a.head, "-m", "less")
		runGit(t, a.source, "update-ref", "refs/heads/less", commit)
		runGit(t, a.checkout, "fetch", "--quiet", a.source, "refs/heads/less")

		before := a.state()
		if err := a.apply(a.head, alone); err != nil {
			t.Fatal(err)
		}
		after := a.kept("apply", before)
		if after.files != alone {
			t.Errorf("the checkout's files are tree %s, want %s", after.files, alone)
		}
		if _, err := os.Lstat(filepath.Join(a.checkout, name)); !os.IsNotExist(err) {
			t.Errorf("%s is still there: %v", name, err)
		}
		if n := a.syncs(); n != 1 {
			t.Errorf("the checkout was synced %d times", n)
		}
		if err := a.apply(a.head, alone); err != nil {
			t.Fatalf("the same apply again: %v", err)
		}
		if again := a.kept("replay", after); again.files != alone {
			t.Errorf("a replay left the files as tree %s", again.files)
		}
	})

	t.Run("left by a write that stopped", func(t *testing.T) {
		a := fixture(t)
		if err := a.apply(a.head, a.tree); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(filepath.Join(a.checkout, name)); !os.IsNotExist(err) {
			t.Fatalf("%s is still there: %v", name, err)
		}
		a.syncs()
		// The tree's other files are there, and the file it lacks is too.
		a.ignored()
		before := a.state()
		if err := a.apply(a.head, a.tree); err == nil {
			t.Error("files written in part were answered as the tree's")
		}
		if after := a.kept("a write that stopped", before); after.files != before.files {
			t.Errorf("the checkout's files changed from tree %s to %s", before.files, after.files)
		}
		if _, err := os.Lstat(filepath.Join(a.checkout, name)); err != nil {
			t.Errorf("the refused apply changed %s: %v", name, err)
		}
		if n := a.syncs(); n != 0 {
			t.Errorf("a refused apply synced the checkout %d times", n)
		}
	})
}

func TestApplyTreeReachesOnlyACheckoutSetupReached(t *testing.T) {
	a := newApplying(t, nil)
	other := filepath.Join(a.guestDir, "ses9")
	runGit(t, a.guestDir, "clone", "--quiet", "--no-hardlinks", a.repo, other)
	runGit(t, other, "checkout", "--quiet", a.head)
	runGit(t, other, "fetch", "--quiet", a.source, "refs/heads/files")
	_, err := a.git.ApplyTree(testContext(t), &guestpb.ApplyTreeRequest{Key: "ses9", Head: a.head, Tree: a.tree})
	if err == nil {
		t.Fatal("a checkout no setup reached was applied to")
	}
	if _, statErr := os.Lstat(filepath.Join(other, "new.txt")); !os.IsNotExist(statErr) {
		t.Errorf("a file of the tree was written there: %v", statErr)
	}
}

func TestApplyTreeRefusesWhatIsNotTheCheckoutAsItsHeadHasIt(t *testing.T) {
	cases := map[string]struct {
		stage  func(a *applying)
		change func(a *applying) (head, tree string)
	}{
		"another head": {change: func(a *applying) (string, string) {
			return runGit(a.t, a.source, "commit-tree", a.tree, "-m", "another"), a.tree
		}},
		"a changed file": {change: func(a *applying) (string, string) {
			if err := os.WriteFile(filepath.Join(a.checkout, "README"), []byte("written since\n"), 0o644); err != nil {
				a.t.Fatal(err)
			}
			return a.head, a.tree
		}},
		"a removed file": {change: func(a *applying) (string, string) {
			if err := os.Remove(filepath.Join(a.checkout, "old.txt")); err != nil {
				a.t.Fatal(err)
			}
			return a.head, a.tree
		}},
		"an untracked file": {change: func(a *applying) (string, string) {
			if err := os.WriteFile(filepath.Join(a.checkout, "untracked.txt"), []byte("new\n"), 0o644); err != nil {
				a.t.Fatal(err)
			}
			return a.head, a.tree
		}},
		"a staged change": {change: func(a *applying) (string, string) {
			runGit(a.t, a.checkout, "rm", "--quiet", "--cached", "old.txt")
			return a.head, a.tree
		}},
		"a tree the checkout does not hold": {change: func(a *applying) (string, string) {
			return a.head, strings.Repeat("1", len(a.tree))
		}},
		"a commit in place of a tree": {change: func(a *applying) (string, string) { return a.head, a.commit }},
		"another commit of the head's tree": {change: func(a *applying) (string, string) {
			return runGit(a.t, a.checkout, "commit-tree", a.head+"^{tree}", "-p", a.head, "-m", "another"), a.tree
		}},
		"a short tree": {change: func(a *applying) (string, string) { return a.head, a.tree[:12] }},
		"a short head": {change: func(a *applying) (string, string) { return a.head[:12], a.tree }},
		"a tree with a submodule": {stage: func(a *applying) {
			if err := os.Mkdir(filepath.Join(a.source, "sub"), 0o755); err != nil {
				a.t.Fatal(err)
			}
			runGit(a.t, a.source, "update-index", "--add", "--cacheinfo", "160000,"+a.head+",sub")
		}, change: func(a *applying) (string, string) { return a.head, a.tree }},
		"an ignored directory where the tree has a file": {stage: func(a *applying) {
			a.write("build", "a file of that name\n")
		}, change: func(a *applying) (string, string) {
			a.ignored()
			return a.head, a.tree
		}},
		"an ignored file where the tree has one": {stage: func(a *applying) {
			a.write("build/out.txt", "tracked in the tree\n")
			runGit(a.t, a.source, "add", "-f", "build/out.txt")
		}, change: func(a *applying) (string, string) {
			a.ignored()
			return a.head, a.tree
		}},
		"an ignored directory where the tree has files": {stage: func(a *applying) {
			a.write("build/deep/in.txt", "tracked in the tree\n")
			runGit(a.t, a.source, "add", "-f", "build/deep/in.txt")
		}, change: func(a *applying) (string, string) {
			a.ignored()
			return a.head, a.tree
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			a := newApplying(t, c.stage)
			head, tree := c.change(a)
			before := a.state()
			if err := a.apply(head, tree); err == nil {
				t.Fatal("the tree was applied")
			}
			if after := a.kept(name, before); after.files != before.files {
				t.Errorf("the checkout's files changed from tree %s to %s", before.files, after.files)
			}
			if _, err := os.Lstat(filepath.Join(a.checkout, "new.txt")); !os.IsNotExist(err) {
				t.Errorf("a file of the tree was written: %v", err)
			}
			if n := a.syncs(); n != 0 {
				t.Errorf("a refused apply synced the checkout %d times", n)
			}
		})
	}
}
