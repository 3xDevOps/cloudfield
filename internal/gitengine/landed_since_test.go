package gitengine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// landedRepo is a work tree whose branches Landed reads after a push.
type landedRepo struct {
	t          *testing.T
	e          *Engine
	repo, work string
	commits    int
}

const landedWS = domain.WorkspaceID("ws-since")

func newLandedRepo(t *testing.T, files map[string]string) *landedRepo {
	t.Helper()
	e := newUnitEngine(t)
	repo, err := e.InitWorkspaceRepo(context.Background(), landedWS)
	if err != nil {
		t.Fatal(err)
	}
	r := &landedRepo{t: t, e: e, repo: repo, work: t.TempDir()}
	r.git("init", "-q", "-b", "main")
	r.git("config", "user.name", "T")
	r.git("config", "user.email", "t@example.invalid")
	r.commit(files)
	return r
}

func (r *landedRepo) git(args ...string) string {
	r.t.Helper()
	out, err := r.e.git(context.Background(), r.work, args...)
	if err != nil {
		r.t.Fatal(err)
	}
	return out
}

func (r *landedRepo) commit(files map[string]string) string {
	r.t.Helper()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(r.work, name), []byte(body), 0o644); err != nil {
			r.t.Fatal(err)
		}
	}
	r.git("add", "-A")
	// Without a message of its own, a squash made in the same second as the
	// commit it squashes is that commit.
	r.commits++
	r.git("commit", "-q", "-m", fmt.Sprintf("change %d", r.commits))
	return r.git("rev-parse", "HEAD")
}

// branch commits files on a new branch off from.
func (r *landedRepo) branch(name, from string, files map[string]string) string {
	r.t.Helper()
	r.git("switch", "-q", "-c", name, from)
	return r.commit(files)
}

func (r *landedRepo) squash(into, branch string) {
	r.t.Helper()
	r.git("switch", "-q", into)
	r.git("merge", "-q", "--squash", branch)
	r.commit(nil)
}

// landed asks main twice, the second time from what the first remembered,
// then as a server that remembers nothing, and as one whose git tries one
// commit a process.
func (r *landedRepo) landed(tip, since string, want bool, why string) {
	r.t.Helper()
	r.git("push", "-q", "--force", r.repo, "refs/heads/*:refs/heads/*")
	ask := func(how string) {
		r.t.Helper()
		got, err := r.e.Landed(context.Background(), landedWS, "main", tip, since)
		if err != nil {
			r.t.Fatal(err)
		}
		if got != want {
			r.t.Errorf("%s: landed = %v (%s), want %v", why, got, how, want)
		}
	}
	ask("remembering")
	ask("asked again")
	kept := r.e.landed.seen
	r.e.landed.seen = nil
	ask("remembering nothing")
	r.e.landed.seen = nil
	restore := refuseBatches(r.t, r.e)
	ask("remembering nothing, one by one")
	restore()
	r.e.landed.seen = kept
}

// A subsession forks from its parent's branch, so asked of main its commit
// also carries the parent's work. What it undid of that work is nothing new
// to main, and only since tells that main never took the undo.
func TestLandedSinceNeedsTheWorksOwnChange(t *testing.T) {
	t.Parallel()
	r := newLandedRepo(t, map[string]string{"a.txt": "one\n", "b.txt": "one\n"})
	parent := r.branch("parent", "main", map[string]string{"a.txt": "two\n", "b.txt": "two\n"})
	undoAll := r.branch("undo-all", parent, map[string]string{"a.txt": "one\n", "b.txt": "one\n"})
	undoOne := r.branch("undo-one", parent, map[string]string{"a.txt": "one\n"})
	adds := r.branch("adds", parent, map[string]string{"c.txt": "new\n"})
	r.landed(undoAll, parent, false, "undoing work main never had")
	r.squash("main", "parent")
	r.landed(undoOne, parent, false, "main took the parent's change and not its undo")
	r.landed(undoAll, parent, false, "main took both changes and not their undo")
	r.landed(adds, parent, false, "a file main does not have")
	r.squash("main", "adds")
	r.commit(map[string]string{"a.txt": "three\n", "c.txt": "newer\n"})
	r.landed(adds, parent, true, "squash-merged work over a squash-merged parent")
	r.git("merge", "-q", "-s", "ours", "-m", "take the history", "undo-one")
	r.landed(undoOne, parent, true, "a commit in the base branch's history")
}

// main takes the parent's work piece by piece, so it at one time reads as
// the undo does. An undo of a whole file is never told from it, even once
// main takes the undo.
func TestLandedSinceUndoOfWorkMainTakesInParts(t *testing.T) {
	t.Parallel()
	r := newLandedRepo(t, map[string]string{"a.txt": "one\n", "b.txt": "one\n"})
	parent := r.branch("parent", "main", map[string]string{"a.txt": "two\n", "b.txt": "two\n"})
	undo := r.branch("undo", parent, map[string]string{"a.txt": "one\n"})
	r.git("switch", "-q", "main")
	r.commit(map[string]string{"b.txt": "two\n"})
	r.landed(undo, parent, false, "main took only the parent's other change")
	r.commit(map[string]string{"a.txt": "two\n"})
	r.landed(undo, parent, false, "main then took the change it undid")
	r.commit(map[string]string{"a.txt": "one\n"})
	r.landed(undo, parent, false, "main then took the undo")
}

func TestLandedSinceUndoOfPartOfAFile(t *testing.T) {
	t.Parallel()
	for _, between := range []string{"", "x\nx\nx\nx\n"} {
		r := newLandedRepo(t, map[string]string{"a.txt": "1\n" + between + "1\n"})
		parent := r.branch("parent", "main", map[string]string{"a.txt": "2\n" + between + "2\n"})
		undo := r.branch("undo", parent, map[string]string{"a.txt": "1\n" + between + "2\n"})
		r.git("switch", "-q", "main")
		r.commit(map[string]string{"a.txt": "2\n" + between + "2\n"})
		r.landed(undo, parent, false, "main took both lines")
	}
}

func TestLandedSinceUndoOfWorkMainMerged(t *testing.T) {
	t.Parallel()
	r := newLandedRepo(t, map[string]string{"a.txt": "one\n", "b.txt": "one\n"})
	first := r.branch("parent", "main", map[string]string{"a.txt": "two\n"})
	second := r.commit(map[string]string{"b.txt": "two\n"})
	undo := r.branch("undo", second, map[string]string{"a.txt": "one\n"})
	r.git("switch", "-q", "main")
	r.commit(map[string]string{"a.txt": "one\n", "c.txt": "main\n"})
	r.commit(map[string]string{"a.txt": "zero\n"})
	r.commit(map[string]string{"a.txt": "one\n"})
	r.git("merge", "-q", "--no-ff", "-m", "merge the first", first)
	r.landed(undo, second, false, "main merged the first of the parent's commits")
	r.git("merge", "-q", "--no-ff", "-m", "merge the parent", "parent")
	r.landed(undo, second, false, "main merged all of the parent's commits")
}

// main had the line as the child restores it, but only before it merged the
// parent's work.
func TestLandedSinceUndoMainHadBeforeTheMerge(t *testing.T) {
	t.Parallel()
	r := newLandedRepo(t, map[string]string{"a.txt": "one\n"})
	parent := r.branch("parent", "main", map[string]string{"a.txt": "two\n"})
	child := r.branch("child", parent, map[string]string{"a.txt": "one\n", "c.txt": "new\n"})
	r.git("switch", "-q", "main")
	r.commit(map[string]string{"a.txt": "zero\n"})
	r.commit(map[string]string{"a.txt": "one\n", "c.txt": "new\n"})
	r.git("merge", "-q", "--no-ff", "-m", "merge the parent", "parent")
	r.landed(child, parent, false, "main merged the parent's line")
	r.squash("main", "child")
	r.landed(child, parent, true, "main then took the child's")
}

// The child merged main before main merged the parent, so the two have two
// merge bases, and only one of them is the parent's work.
func TestLandedSinceUndoWithTwoMergeBases(t *testing.T) {
	t.Parallel()
	r := newLandedRepo(t, map[string]string{"a.txt": "one\n"})
	parent := r.branch("parent", "main", map[string]string{"a.txt": "two\n"})
	// Git names the newer merge base first, by the second.
	time.Sleep(1100 * time.Millisecond)
	r.git("switch", "-q", "main")
	r.commit(map[string]string{"m.txt": "main\n"})
	r.git("switch", "-q", "-c", "child", parent)
	r.git("merge", "-q", "--no-edit", "main")
	child := r.commit(map[string]string{"a.txt": "one\n", "c.txt": "new\n"})
	r.git("switch", "-q", "main")
	r.commit(map[string]string{"a.txt": "zero\n"})
	r.commit(map[string]string{"a.txt": "one\n", "c.txt": "new\n"})
	r.git("merge", "-q", "--no-ff", "-m", "merge the parent", "parent")
	if bases := strings.Fields(r.git("merge-base", "--all", child, "main")); len(bases) != 2 {
		t.Fatalf("%d merge bases, want 2", len(bases))
	}
	r.landed(child, parent, false, "main merged the parent's line")
	r.commit(map[string]string{"a.txt": "one\n"})
	r.landed(child, parent, true, "main then took the child's")
}

// The child takes main's change in and undoes that, which its parent, still
// at the old line, does not show.
func TestLandedSinceUndoOfMainsOwnChange(t *testing.T) {
	t.Parallel()
	for _, update := range []string{"merge", "rebase"} {
		t.Run(update, func(t *testing.T) {
			t.Parallel()
			r := newLandedRepo(t, map[string]string{"a.txt": "one\n", "b.txt": "one\n"})
			parent := r.branch("parent", "main", map[string]string{"b.txt": "two\n"})
			r.git("switch", "-q", "main")
			r.commit(map[string]string{"a.txt": "two\n", "c.txt": "main\n"})
			r.git("switch", "-q", "-c", "child", parent)
			if update == "merge" {
				r.git("merge", "-q", "--no-edit", "main")
			} else {
				r.git("rebase", "-q", "--onto", "main", parent)
			}
			child := r.commit(map[string]string{"a.txt": "one\n"})
			r.landed(child, parent, false, "main still has the line the child undid")
		})
	}
}

// main's history gains a branch that never had the parent's work after it
// took that work, so what an earlier check saw says nothing of its commits.
func TestLandedSinceUndoWithASiblingMergedLater(t *testing.T) {
	t.Parallel()
	r := newLandedRepo(t, map[string]string{"a.txt": "one\n", "b.txt": "one\n"})
	r.branch("side", "main", map[string]string{"b.txt": "two\n"})
	parent := r.branch("parent", "main", map[string]string{"a.txt": "two\n", "b.txt": "two\n", "d.txt": "new\n"})
	child := r.branch("child", parent, map[string]string{"a.txt": "one\n"})
	r.squash("main", "parent")
	r.landed(child, parent, false, "main took the parent's work")
	r.git("switch", "-q", "side")
	r.git("merge", "-q", "--no-edit", "main")
	r.git("switch", "-q", "main")
	r.git("merge", "-q", "--ff-only", "side")
	r.landed(child, parent, false, "main moved to a branch that merged it")
}

// main never held the parent's own line as the child has it, so the child's
// merged work still warns.
func TestLandedSinceUnderAParentRevisedLater(t *testing.T) {
	t.Parallel()
	r := newLandedRepo(t, map[string]string{"a.txt": "one\n"})
	parent := r.branch("parent", "main", map[string]string{"a.txt": "two\n"})
	child := r.branch("child", parent, map[string]string{"c.txt": "new\n"})
	r.squash("parent", "child")
	r.commit(map[string]string{"a.txt": "three\n"})
	r.squash("main", "parent")
	r.git("branch", "-f", "parent", parent)
	r.landed(child, parent, false, "the parent revised its line before main took it")
}

func TestLandedSinceUnderAParentAtMain(t *testing.T) {
	t.Parallel()
	r := newLandedRepo(t, map[string]string{"a.txt": "one\n"})
	parent := r.git("rev-parse", "main")
	child := r.branch("child", parent, map[string]string{"a.txt": "two\n", "c.txt": "new\n"})
	r.landed(child, parent, false, "nothing merged")
	r.squash("main", "child")
	r.commit(map[string]string{"a.txt": "three\n"})
	r.landed(child, parent, true, "squash-merged, then main moved on")
}

// The child takes its parent's later work and then main, so it has the lines
// the parent revised when main takes both.
func TestLandedSinceKeptUpWithItsParentAndMain(t *testing.T) {
	t.Parallel()
	r := newLandedRepo(t, map[string]string{"a.txt": "one\n"})
	parent := r.branch("parent", "main", map[string]string{"a.txt": "two\n"})
	r.branch("child", parent, map[string]string{"c.txt": "new\n"})
	for _, change := range []map[string]string{{"b.txt": "parent\n"}, {"a.txt": "three\n"}} {
		r.git("switch", "-q", "parent")
		r.commit(change)
		r.git("switch", "-q", "child")
		r.git("merge", "-q", "--no-edit", "parent")
	}
	r.squash("main", "parent")
	r.git("switch", "-q", "child")
	r.git("merge", "-q", "--no-edit", "main")
	child := r.commit(map[string]string{"c.txt": "newer\n"})
	r.landed(child, parent, false, "only the parent merged")
	r.squash("main", "child")
	r.commit(map[string]string{"a.txt": "four\n", "c.txt": "newest\n"})
	r.landed(child, parent, true, "both squash-merged, then main moved on")
}

func TestLandedSinceStackedOnTheSameFile(t *testing.T) {
	t.Parallel()
	r := newLandedRepo(t, map[string]string{"a.txt": "one\n"})
	parent := r.branch("parent", "main", map[string]string{"a.txt": "two\n"})
	child := r.branch("child", parent, map[string]string{"a.txt": "three\n"})
	r.landed(child, parent, false, "nothing merged")
	r.squash("main", "parent")
	r.landed(child, parent, false, "only the parent merged")
	r.git("switch", "-q", "main")
	r.commit(map[string]string{"a.txt": "three\n"})
	r.commit(map[string]string{"a.txt": "four\n"})
	r.landed(child, parent, true, "both merged as squash commits, then main moved on")
}

func TestLandedSinceAfterARebaseOntoMain(t *testing.T) {
	t.Parallel()
	r := newLandedRepo(t, map[string]string{"a.txt": "one\n"})
	parent := r.branch("parent", "main", map[string]string{"a.txt": "two\n"})
	r.git("switch", "-q", "main")
	r.commit(map[string]string{"b.txt": "main\n"})
	child := r.branch("child", "main", map[string]string{"c.txt": "new\n"})
	r.landed(child, parent, false, "nothing merged")
	r.squash("main", "child")
	r.landed(child, parent, true, "the rebased child merged without its parent")
}
