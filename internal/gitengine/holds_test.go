package gitengine

import (
	"context"
	"testing"
	"time"
)

// holds asks twice, the second time from what the first remembered, and once
// as a server whose git tries one commit a process.
func (r *landedRepo) holds(holder, tip, since string, want bool, why string) {
	r.t.Helper()
	r.git("push", "-q", "--force", r.repo, "refs/heads/*:refs/heads/*")
	for _, how := range []string{"asked", "asked again", "one by one"} {
		if how == "one by one" {
			kept := r.e.landed.seen
			r.e.landed.seen = nil
			restore := refuseBatches(r.t, r.e)
			defer func() {
				restore()
				r.e.landed.seen = kept
			}()
		}
		got, err := r.e.Holds(context.Background(), landedWS, holder, tip, since)
		if err != nil {
			r.t.Fatal(err)
		}
		if got != want {
			r.t.Errorf("%s: holds = %v (%s), want %v", why, got, how, want)
		}
	}
}

func TestHolds(t *testing.T) {
	t.Parallel()
	r := newLandedRepo(t, map[string]string{"a.txt": "one\n"})
	start := r.branch("parent", "main", map[string]string{"a.txt": "two\n"})
	merged := r.branch("merged", start, map[string]string{"b.txt": "new\n"})
	squashed := r.branch("squashed", start, map[string]string{"c.txt": "new\n"})
	undo := r.branch("undo", start, map[string]string{"a.txt": "one\n"})
	lost := r.branch("lost", start, map[string]string{"d.txt": "new\n"})
	clash := r.branch("clash", start, map[string]string{"c.txt": "other\n"})
	r.holds(start, merged, start, false, "a parent that never moved on")

	r.git("switch", "-q", "parent")
	r.git("merge", "-q", "--no-ff", "-m", "merge", "merged")
	r.squash("parent", "squashed")
	parent := r.git("rev-parse", "HEAD")
	r.holds(parent, merged, start, true, "a commit in the parent's history")
	r.holds(parent, squashed, start, true, "a squash into the parent")
	r.holds(parent, undo, start, false, "the parent still has what the subsession undid")
	r.holds(parent, lost, start, false, "work the parent never took")
	r.holds(parent, clash, start, false, "a conflict with the parent")
	r.holds(parent, squashed, "", false, "work whose start is not known")

	revised := r.commit(map[string]string{"b.txt": "newer\n", "c.txt": "newer\n"})
	r.holds(revised, merged, start, true, "history holds a commit whatever came after")
	r.holds(revised, squashed, start, false, "the parent revised what it squashed, and the check reads its last commit only")
}

// A parent rebased onto main no longer has its subsession's start, so the
// subsession's undo of the parent's old work would show nowhere.
func TestHoldsUnderARebasedParent(t *testing.T) {
	t.Parallel()
	r := newLandedRepo(t, map[string]string{"a.txt": "one\n"})
	start := r.branch("parent", "main", map[string]string{"a.txt": "two\n"})
	undo := r.branch("undo", start, map[string]string{"a.txt": "one\n", "b.txt": "new\n"})
	parent := r.branch("again", "main", map[string]string{"a.txt": "two\n", "b.txt": "new\n"})
	r.holds(parent, undo, start, false, "the parent has the line the subsession undid")
}

// What the server cannot read proves nothing, and is asked again.
func TestHoldsRemembersOnlyWhatItRead(t *testing.T) {
	t.Parallel()
	r := newLandedRepo(t, map[string]string{"a.txt": "one\n"})
	start := r.git("rev-parse", "main")
	r.git("push", "-q", r.repo, "main")
	parent := r.branch("parent", "main", map[string]string{"b.txt": "new\n"})
	ctx := context.Background()
	if got, err := r.e.Holds(ctx, landedWS, parent, parent, start); err != nil || got {
		t.Fatalf("a commit the server does not have = %v, %v, want not held", got, err)
	}
	r.git("push", "-q", r.repo, "parent")
	spent, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	if got, err := r.e.Holds(spent, landedWS, parent, start, start); err != nil || got {
		t.Fatalf("past its time = %v, %v, want not held and no error", got, err)
	}
	r.holds(parent, parent, start, true, "the commit the server has by now")
	if got, err := r.e.Holds(spent, landedWS, parent, parent, start); err != nil || !got {
		t.Fatalf("a remembered answer past its time = %v, %v, want held", got, err)
	}
	if got, err := r.e.Holds(ctx, "ws-none", parent, parent, start); err != nil || got {
		t.Fatalf("a workspace with no repository = %v, %v, want not held", got, err)
	}
}

// A member can push refs/replace; only the commits as made count.
func TestHoldsReadsNoReplacement(t *testing.T) {
	t.Parallel()
	r := newLandedRepo(t, map[string]string{"a.txt": "one\n"})
	start := r.git("rev-parse", "main")
	child := r.branch("child", start, map[string]string{"b.txt": "new\n"})
	parent := r.branch("parent", start, map[string]string{"c.txt": "new\n"})
	forged := r.git("commit-tree", "-p", child, "-m", "forged", child+"^{tree}")
	r.git("branch", "forged", forged)
	r.git("push", "-q", r.repo, "refs/heads/*:refs/heads/*")
	if _, err := r.e.git(context.Background(), r.repo, "replace", parent, forged); err != nil {
		t.Fatal(err)
	}
	r.holds(parent, child, start, false, "a replacement of the parent's commit holds it")
}
