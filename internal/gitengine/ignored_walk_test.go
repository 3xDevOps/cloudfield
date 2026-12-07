package gitengine

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// ignoredSession is a session checkout with ignored files and folders at
// several depths: a folder of only ignored files, a mixed one, an ignored
// folder holding a tracked file, a re-included file, a nested repository,
// an empty folder, names that read as pathspec magic, tracked files
// replaced by folders, and a sparse .gitignore absent from the disk.
func ignoredSession(t *testing.T, run domain.RunID) (*Engine, string) {
	t.Helper()
	e := newUnitEngine(t)
	seedEvidenceWorkspace(t, e, "ws-ignored")
	repo, err := e.existingRepoPath("ws-ignored")
	if err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	gitOutput(t, src, "clone", "-q", repo, ".")
	putFile(t, filepath.Join(src, ".gitignore"), "*.log\nnode_modules/\nign/\n!keep.log\nbuild\n:memory:\n")
	putFile(t, filepath.Join(src, "app"), "a file\n")
	putFile(t, filepath.Join(src, "app2"), "a file\n")
	putFile(t, filepath.Join(src, "gone.log"), "a file\n")
	putFile(t, filepath.Join(src, "trk", "t"), "t\n")
	putFile(t, filepath.Join(src, "ign", "t"), "t\n")
	putFile(t, filepath.Join(src, "sparse", ".gitignore"), "*.tmp\n")
	putFile(t, filepath.Join(src, "sparse", "t"), "t\n")
	putFile(t, filepath.Join(src, "sparse", "b.tmp"), "t\n")
	putFile(t, filepath.Join(src, "sparse", "c.tmp"), "t\n")
	gitOutput(t, src, "add", ".gitignore", "trk/t", "app", "app2", "sparse")
	gitOutput(t, src, "add", "-f", "ign/t", "gone.log", "sparse/b.tmp", "sparse/c.tmp")
	gitOutput(t, src, "-c", "user.name=Main", "-c", "user.email=main@example.test", "commit", "-q", "-m", "ignores")
	gitOutput(t, src, "push", "-q", "origin", "main")
	checkout, _, err := e.CreateRunCheckout(t.Context(), "ws-ignored", run, "main", "a task", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"onlylogs/1.log", "onlylogs/2.log", "mixed/1.log", "mixed/f",
		"a/node_modules/x/y", "ign/sub/z", "trk/1.log", "keep.log", "top.log", "build/x/y",
		"plain/inner/f", "allig/d/1.log", "allig/2.log", "nested/1.log", ":!x", ":memory:", ":notes",
		"sparse/a.tmp", "sparse/b", "sparse/[ab].tmp", "sparse/sub/d.tmp", "sparse/sub/e"} {
		putFile(t, filepath.Join(checkout, name), "x\n")
	}
	if err = os.MkdirAll(filepath.Join(checkout, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, filepath.Join(checkout, "nested"), "init", "-q")
	for _, name := range []string{"app", "app2", "gone.log", "sparse/c.tmp"} {
		if err = os.Remove(filepath.Join(checkout, name)); err != nil {
			t.Fatal(err)
		}
	}
	putFile(t, filepath.Join(checkout, "app", "src", "f"), "f\n")
	putFile(t, filepath.Join(checkout, "app", "node_modules", "x"), "x\n")
	putFile(t, filepath.Join(checkout, "app2", "1.log"), "x\n")
	putFile(t, filepath.Join(checkout, "gone.log", "f"), "x\n")
	putFile(t, filepath.Join(checkout, "sparse", "c.tmp", "f"), "x\n")
	gitOutput(t, checkout, "update-index", "--skip-worktree", "sparse/.gitignore")
	if err = os.Remove(filepath.Join(checkout, "sparse", ".gitignore")); err != nil {
		t.Fatal(err)
	}
	return e, checkout
}

// gitRecords is what git ls-files prints for the checkout, sorted, once
// for each path.
func gitRecords(t *testing.T, e *Engine, run domain.RunID, checkout, dir string, args ...string) []string {
	t.Helper()
	args = append([]string{"ls-files", "-z"}, args...)
	args = append(args, "--")
	if dir != "." {
		args = append(args, dir+"/")
	}
	out, _, err := e.gitCheckoutBounded(t.Context(), run, checkout, -1, args...)
	if err != nil {
		t.Fatal(err)
	}
	if out == "" {
		return nil
	}
	records := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	slices.Sort(records)
	return slices.Compact(records)
}

func TestTheCheckoutListingMatchesGit(t *testing.T) {
	run := domain.RunID("run-ignored")
	e, checkout := ignoredSession(t, run)
	putFile(t, filepath.Join(checkout, "fifos", "1.log"), "x\n")
	if err := makeFIFO(filepath.Join(checkout, "fifos", "p")); err != nil {
		t.Logf("FIFO is unavailable: %v", err)
	}
	for _, dir := range []string{".", "a", "ign", "onlylogs", "trk", "allig/d", "missing", "nested", "app",
		"app2", "gone.log", "sparse", "fifos"} {
		listing, err := e.checkoutPaths(t.Context(), run, checkout, dir)
		if err != nil {
			t.Fatalf("%s: %v", dir, err)
		}
		for _, side := range []struct {
			name string
			got  []string
			args []string
		}{
			{"tracked", listing.tracked, []string{"--cached"}},
			{"untracked", listing.untracked, []string{"--others", "--exclude-standard"}},
			{"ignored", listing.ignored, []string{"--others", "--ignored", "--exclude-standard", "--directory"}},
		} {
			want := gitRecords(t, e, run, checkout, dir, side.args...)
			slices.Sort(side.got)
			if !slices.Equal(side.got, want) {
				t.Errorf("%s: %s = %q, git lists %q", dir, side.name, side.got, want)
			}
		}
	}
}

func TestTheCheckoutListingReadsNoNestedGit(t *testing.T) {
	run := domain.RunID("run-ignored-fifo")
	e, checkout := ignoredSession(t, run)
	outside := t.TempDir()
	gitOutput(t, outside, "init", "-q")
	head := filepath.Join(outside, ".git", "HEAD")
	if err := os.Remove(head); err != nil {
		t.Fatal(err)
	}
	if err := makeFIFO(head); err != nil {
		t.Skipf("FIFO is unavailable: %v", err)
	}
	for _, dir := range []string{"build", "ign/sub"} {
		if err := os.Symlink(filepath.Join(outside, ".git"), filepath.Join(checkout, dir, ".git")); err != nil {
			t.Fatal(err)
		}
	}
	putFile(t, filepath.Join(checkout, "clone", "f"), "x\n")
	gitOutput(t, filepath.Join(checkout, "clone"), "init", "-q")
	cloneHead := filepath.Join(checkout, "clone", ".git", "HEAD")
	if err := os.Remove(cloneHead); err != nil {
		t.Fatal(err)
	}
	if err := makeFIFO(cloneHead); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	entries, err := e.ListTree(ctx, checkout, "", "")
	if err != nil {
		t.Fatalf("ListTree: %v", err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name)
	}
	if !slices.Contains(names, "top.log") || !slices.Contains(names, "clone") || slices.Contains(names, "build") {
		t.Fatalf("ListTree = %q", names)
	}
	w := &diffWatch{e: e, run: run, checkout: checkout}
	if err = w.loadIgnoreState(ctx); err != nil {
		t.Fatalf("loadIgnoreState: %v", err)
	}
	for _, dir := range []string{"build", "ign/sub", "a/node_modules"} {
		if _, ok := w.gitIgnoredDirs[dir]; !ok {
			t.Errorf("ignored folders %v lack %s", w.gitIgnoredDirs, dir)
		}
	}
	if _, ok := w.visibleFiles["clone"]; !ok {
		t.Errorf("visible paths %v lack clone", w.visibleFiles)
	}
}

func TestAListingOfAFIFOReturns(t *testing.T) {
	e, checkout := ignoredSession(t, "run-ignored-pipe")
	if err := makeFIFO(filepath.Join(checkout, "pipe")); err != nil {
		t.Skipf("FIFO is unavailable: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := e.ListTree(t.Context(), checkout, "", "pipe")
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ListTree of a FIFO: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("ListTree of a FIFO did not return")
	}
}

func TestAListingInsideANestedRepositoryIsEmpty(t *testing.T) {
	e, checkout := ignoredSession(t, "run-ignored-inside")
	entries, err := e.ListTree(t.Context(), checkout, "", "nested")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("ListTree inside a nested repository = %+v, want nothing", entries)
	}
}

func TestAListingBelowALinkIsEmpty(t *testing.T) {
	run := domain.RunID("run-ignored-link")
	e, checkout := ignoredSession(t, run)
	target := t.TempDir()
	putFile(t, filepath.Join(target, "sub", "x.log"), "x\n")
	if err := os.Symlink(target, filepath.Join(checkout, "lnk")); err != nil {
		t.Fatal(err)
	}
	listing, err := e.checkoutPaths(t.Context(), run, checkout, "lnk/sub")
	if err != nil || len(listing.untracked)+len(listing.ignored) != 0 {
		t.Fatalf("listing below a link = %+v, %v; want nothing", listing, err)
	}
}

func TestAnUnreadableFolderIsAnError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every folder")
	}
	run := domain.RunID("run-ignored-locked")
	e, checkout := ignoredSession(t, run)
	locked := filepath.Join(checkout, "plain", "inner")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	for _, dir := range []string{"plain/inner", "plain", "."} {
		if listing, err := e.checkoutPaths(t.Context(), run, checkout, dir); err == nil {
			t.Errorf("listing of %s, which holds or is an unreadable folder = %+v, want an error", dir, listing)
		}
	}
}

// TestTheIgnoredListingStopsAtEveryPossibleRepository checks which folders
// with a .git entry the listing walks into: only those reading through the
// root proves git rejects, an empty .git folder or a gitdir naming nothing
// outside another repository. A folder holding tracked files that gained a
// .git is not walked either.
func TestTheIgnoredListingStopsAtEveryPossibleRepository(t *testing.T) {
	e := newUnitEngine(t)
	seedEvidenceWorkspace(t, e, "ws-stops")
	repo, err := e.existingRepoPath("ws-stops")
	if err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	gitOutput(t, src, "clone", "-q", repo, ".")
	putFile(t, filepath.Join(src, ".gitignore"), "*.log\n")
	putFile(t, filepath.Join(src, "tracked", "t"), "t\n")
	gitOutput(t, src, "add", ".gitignore", "tracked/t")
	gitOutput(t, src, "-c", "user.name=Main", "-c", "user.email=main@example.test", "commit", "-q", "-m", "files")
	gitOutput(t, src, "push", "-q", "origin", "main")
	run := domain.RunID("run-stops")
	checkout, _, err := e.CreateRunCheckout(t.Context(), "ws-stops", run, "main", "a task", "")
	if err != nil {
		t.Fatal(err)
	}
	walked := map[string]string{"empty": "", "named-nothing": "gitdir: nothing\n", "named-nothing-crlf": "gitdir: nothing\r\n"}
	stopped := map[string]string{"through-link": "gitdir: lnk/x\n", "not-a-gitfile": "something else\n", "named-above": "gitdir: ../elsewhere\n",
		"named-present-crlf": "gitdir: present\r\n", "named-in-metadata": "gitdir: inner/.git/missing\n",
		"named-in-repo": "gitdir: inner/missing\n"}
	real, err := filepath.EvalSymlinks(checkout)
	if err != nil {
		t.Fatal(err)
	}
	stopped["named-in-own-metadata"] = "gitdir: " + filepath.Join(real, ".git", "missing") + "\n"
	for name, gitfile := range walked {
		putFile(t, filepath.Join(checkout, name, "x.log"), "x\n")
		if gitfile == "" {
			if err = os.Mkdir(filepath.Join(checkout, name, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
		} else {
			putFile(t, filepath.Join(checkout, name, ".git"), gitfile)
		}
	}
	for name, gitfile := range stopped {
		putFile(t, filepath.Join(checkout, name, "x.log"), "x\n")
		putFile(t, filepath.Join(checkout, name, ".git"), gitfile)
	}
	if err = os.Mkdir(filepath.Join(checkout, "named-present-crlf", "present"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(t.TempDir(), filepath.Join(checkout, "through-link", "lnk")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"named-in-metadata", "named-in-repo"} {
		inner := filepath.Join(checkout, name, "inner")
		if err = os.Mkdir(inner, 0o755); err != nil {
			t.Fatal(err)
		}
		gitOutput(t, inner, "init", "-q")
	}
	putFile(t, filepath.Join(checkout, "tracked", "x.log"), "x\n")
	if err = os.Symlink(t.TempDir(), filepath.Join(checkout, "tracked", ".git")); err != nil {
		t.Fatal(err)
	}
	listing, err := e.checkoutPaths(t.Context(), run, checkout, ".")
	if err != nil {
		t.Fatal(err)
	}
	records := listing.ignored
	listed := make(map[string]bool)
	for _, record := range records {
		listed[record] = true
	}
	for name := range walked {
		if !listed[name+"/x.log"] {
			t.Errorf("records %v lack %s/x.log; want %s walked", records, name, name)
		}
	}
	for name := range stopped {
		if listed[name+"/x.log"] || listed[name+"/"] {
			t.Errorf("records %v walk into %s", records, name)
		}
	}
	if listed["tracked/x.log"] {
		t.Errorf("records %v walk into tracked, a folder of tracked files that gained a .git", records)
	}
	if scoped, scopedErr := e.ListTree(t.Context(), checkout, "", "tracked"); scopedErr != nil || len(scoped) != 0 {
		t.Errorf("ListTree of tracked = %+v, %v; want nothing", scoped, scopedErr)
	}
	top, err := e.ListTree(t.Context(), checkout, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(top, func(entry TreeEntry) bool { return entry.Name == "tracked" && entry.Kind == "dir" }) {
		t.Errorf("ListTree = %+v, want the folder tracked", top)
	}
}
