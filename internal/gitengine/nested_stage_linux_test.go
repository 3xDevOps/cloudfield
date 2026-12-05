package gitengine

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// stagingSession is a session whose fork point tracks files, each named
// path holding "<path>\n", and gitlinks, at the fork point's own commit,
// with ign/ and ign2/ ignored.
func stagingSession(t *testing.T, run domain.RunID, files, gitlinks []string) (*Engine, string) {
	t.Helper()
	e := newUnitEngine(t)
	ws := domain.WorkspaceID("ws-" + string(run))
	seedEvidenceWorkspace(t, e, ws)
	repo, err := e.existingRepoPath(ws)
	if err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	gitOutput(t, src, "clone", "-q", repo, ".")
	putFile(t, filepath.Join(src, ".gitignore"), "ign/\nign2/\n")
	for _, name := range files {
		putFile(t, filepath.Join(src, name), name+"\n")
	}
	gitOutput(t, src, "add", "-f", "-A")
	for _, gitlink := range gitlinks {
		gitOutput(t, src, "update-index", "--add", "--cacheinfo", "160000,"+gitOutput(t, src, "rev-parse", "HEAD")+","+gitlink)
	}
	gitOutput(t, src, "-c", "user.name=Main", "-c", "user.email=main@example.test", "commit", "-q", "-m", "files")
	gitOutput(t, src, "push", "-q", "origin", "main")
	checkout, _, err := e.CreateRunCheckout(t.Context(), ws, run, "main", "a task", "")
	if err != nil {
		t.Fatal(err)
	}
	return e, checkout
}

// makeRepo makes dir a repository with one commit and returns it.
func makeRepo(t *testing.T, dir string) string {
	t.Helper()
	putFile(t, filepath.Join(dir, "r.txt"), "r\n")
	gitOutput(t, dir, "init", "-q")
	gitOutput(t, dir, "add", "r.txt")
	gitOutput(t, dir, "-c", "user.name=In", "-c", "user.email=in@example.test", "commit", "-q", "-m", "r")
	return gitOutput(t, dir, "rev-parse", "HEAD")
}

// fileToFolder replaces the file at name with an empty folder.
func fileToFolder(t *testing.T, name string) {
	t.Helper()
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(name, 0o755); err != nil {
		t.Fatal(err)
	}
}

// fifoGitDir is the git folder of a repository outside any checkout whose
// HEAD is a FIFO, so a git that reads it blocks.
func fifoGitDir(t *testing.T) string {
	t.Helper()
	outside := t.TempDir()
	gitOutput(t, outside, "init", "-q")
	head := filepath.Join(outside, ".git", "HEAD")
	if err := os.Remove(head); err != nil {
		t.Fatal(err)
	}
	if err := makeFIFO(head); err != nil {
		t.Skipf("FIFO is unavailable: %v", err)
	}
	return filepath.Join(outside, ".git")
}

// snapshotListing stages run's checkout into a snapshot tree within 30
// seconds and returns `ls-tree -r` of it, each line ending in a newline.
func snapshotListing(t *testing.T, e *Engine, run domain.RunID, checkout string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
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
	return gitOutput(t, store, "ls-tree", "-r", tree) + "\n"
}

func TestStagingLeavesNestedRepositoriesOut(t *testing.T) {
	run := domain.RunID("run-stage-nested")
	e, checkout := stagingSession(t, run,
		[]string{"lib/x.txt", "lib/y.txt", "mods/m.txt", "keep/k.txt", "keep/o.txt", "app", "gone.txt", "ign/t", "ign2/f"},
		[]string{"mods/g"})
	at := func(name string) string { return filepath.Join(checkout, name) }
	fifo := fifoGitDir(t)

	libHead := makeRepo(t, at("lib"))
	modsHead := makeRepo(t, at("mods"))
	if err := os.RemoveAll(at("mods/g")); err != nil {
		t.Fatal(err)
	}
	putFile(t, at("mods/g"), "g\n")
	gitOutput(t, checkout, "update-index", "--assume-unchanged", "keep/k.txt", "app")
	makeRepo(t, at("keep"))
	fileToFolder(t, at("app"))
	makeRepo(t, at("app"))
	fileToFolder(t, at("gone.txt"))
	if err := os.Symlink(fifo, at("gone.txt/.git")); err != nil {
		t.Fatal(err)
	}
	fileToFolder(t, at("ign/t"))
	if err := os.Symlink(fifo, at("ign/t/.git")); err != nil {
		t.Fatal(err)
	}
	ign2Head := makeRepo(t, at("ign2"))
	insideHead := makeRepo(t, at("inside"))
	putFile(t, at("linked/l.txt"), "l\n")
	if err := os.Symlink(fifo, at("linked/.git")); err != nil {
		t.Fatal(err)
	}
	// A gitdir file names a git folder with a trailing space, which git
	// keeps as part of the path, so it names nothing.
	odd := at("odd")
	if err := os.MkdirAll(at(".git/modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, checkout, "init", "-q", "--separate-git-dir", at(".git/modules/odd"), odd)
	putFile(t, filepath.Join(odd, "o.txt"), "o\n")
	gitOutput(t, odd, "add", "o.txt")
	gitOutput(t, odd, "-c", "user.name=In", "-c", "user.email=in@example.test", "commit", "-q", "-m", "odd")
	putFile(t, filepath.Join(odd, ".git"), "gitdir: ../.git/modules/odd \n")

	listing := snapshotListing(t, e, run, checkout)
	for _, want := range []string{
		"160000 commit " + libHead + "\tlib\n",
		"160000 commit " + modsHead + "\tmods\n",
		"\tkeep/k.txt\n",
		"\tapp\n",
		"160000 commit " + ign2Head + "\tign2\n",
		"160000 commit " + insideHead + "\tinside\n",
	} {
		if !strings.Contains(listing, want) {
			t.Errorf("snapshot lacks %q:\n%s", want, listing)
		}
	}
	for _, absent := range []string{"\tlib/", "\tmods/", "\tkeep/o.txt", "\tkeep\n", "\tapp/", "\tgone.txt",
		"\tign/", "\tign2/", "\tinside/", "\tlinked", "\todd"} {
		if strings.Contains(listing, absent) {
			t.Errorf("snapshot holds %q:\n%s", absent, listing)
		}
	}
}

func TestStagingKeepsNoGitlinkMadeWhileItRuns(t *testing.T) {
	run := domain.RunID("run-stage-late")
	e, checkout := stagingSession(t, run, []string{"a.txt"}, nil)
	outside := t.TempDir()
	lateHead := makeRepo(t, outside)
	putFile(t, filepath.Join(checkout, "late", "f.txt"), "f\n")
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	late := filepath.Join(checkout, "late", ".git")
	wrapper := filepath.Join(t.TempDir(), "git")
	script := "#!/bin/sh\ncase \" $* \" in *\" add \"*) [ -e '" + late + "' ] || /bin/ln -s '" +
		filepath.Join(outside, ".git") + "' '" + late + "';; esac\nexec '" + gitBin + "' \"$@\"\n"
	if err = os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e.cfg.GitPath = wrapper
	listing := snapshotListing(t, e, run, checkout)
	if _, err = os.Lstat(late); err != nil {
		t.Fatalf("the wrapper made no .git while staging ran: %v", err)
	}
	if strings.Contains(listing, lateHead) || strings.Contains(listing, "\tlate\n") {
		t.Fatalf("the snapshot kept a gitlink for a repository made while staging ran:\n%s", listing)
	}
}

func TestIndexListingsKeepMarkedFilesInARepository(t *testing.T) {
	run := domain.RunID("run-stage-marked")
	e, checkout := stagingSession(t, run, []string{"keep/k.txt", "keep/o.txt"}, nil)
	gitOutput(t, checkout, "update-index", "--skip-worktree", "keep/k.txt")
	makeRepo(t, filepath.Join(checkout, "keep"))
	staged, err := e.gitCheckout(t.Context(), run, checkout, "ls-files", "--stage")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(staged, "\tkeep/k.txt") || !strings.Contains(staged, "\tkeep/o.txt") {
		t.Fatalf("ls-files --stage = %q, want both files the index holds", staged)
	}
}

func TestCapturePreflightChargesOnlyWhatStagingStages(t *testing.T) {
	run := domain.RunID("run-stage-charge")
	e, checkout := stagingSession(t, run, []string{"lib/a.txt"}, nil)
	if err := e.writeSnapshotTreeOnce(t, run, checkout); err != nil {
		t.Fatal(err)
	}
	randomTestFile(t, filepath.Join(checkout, "lib", "a.txt"), 2<<20)
	makeRepo(t, filepath.Join(checkout, "lib"))
	if err := e.stage(t.Context(), run, checkout); err != nil {
		t.Fatalf("capture of a repository that holds a file over the limit = %v, want it staged as a gitlink", err)
	}
}

func TestStagingAFolderOfManyFilesThatBecameARepository(t *testing.T) {
	const count = 50000
	files := make([]string, count)
	for i := range files {
		files[i] = fmt.Sprintf("vendor/a-folder-name-long-enough-to-pass-the-argument-limit/file-%05d.txt", i)
	}
	run := domain.RunID("run-stage-many")
	e, checkout := stagingSession(t, run, files, nil)
	head := makeRepo(t, filepath.Join(checkout, "vendor"))
	listing := snapshotListing(t, e, run, checkout)
	if !strings.Contains(listing, "160000 commit "+head+"\tvendor\n") || strings.Contains(listing, "\tvendor/") {
		t.Fatalf("snapshot of a folder of %d files that became a repository:\n%.2000s", count, listing)
	}
}
