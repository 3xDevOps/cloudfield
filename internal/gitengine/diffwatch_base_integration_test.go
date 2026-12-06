//go:build integration

package gitengine

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/events"
)

// syncedUpstreamRun is an upstreamRun with a commit of its own merged with
// a newer upstream commit, which it returns: the run's effective base.
func syncedUpstreamRun(t *testing.T, quiet time.Duration) (*upstreamRun, string) {
	t.Helper()
	r := newUpstreamRunEvery(t, quiet)
	r.commitOwn(t, "own.txt")
	tip := r.upstreamCommit(t, "up1.txt")
	gitc(t, r.checkout, "fetch", "origin")
	gitc(t, r.checkout, "merge", "-m", "sync", "origin/main")
	return r, tip
}

// hideCommit commits twice on HEAD without changing the tree and removes
// the first commit's object, so git cannot walk from HEAD to the base. It
// returns what puts the object back.
func hideCommit(t *testing.T, checkout string) (restore func()) {
	t.Helper()
	gitc(t, checkout, "commit", "--allow-empty", "-m", "hidden")
	hidden := gitc(t, checkout, "rev-parse", "HEAD")
	gitc(t, checkout, "commit", "--allow-empty", "-m", "after hidden")
	object := filepath.Join(checkout, ".git", "objects", hidden[:2], hidden[2:])
	data, err := os.ReadFile(object)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(object); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := os.WriteFile(object, data, 0o444); err != nil {
			t.Fatal(err)
		}
	}
}

// TestDiffWatchSkipsACheckWhoseBaseCannotBeRead has a check find a commit
// between HEAD and the upstream commit unreadable, then makes it readable
// and changes the checkout again.
func TestDiffWatchSkipsACheckWhoseBaseCannotBeRead(t *testing.T) {
	const quiet = 100 * time.Millisecond
	r, tip := syncedUpstreamRun(t, quiet)
	writeFile(t, filepath.Join(r.checkout, "wip.txt"), "one\n")
	for {
		ev, ok := nextEvent(t, r.diffs, 50*quiet)
		if !ok {
			t.Fatalf("no run.diff measured against the upstream commit %s", tip)
		}
		if ev.Payload.(events.RunDiffPayload).Base == tip {
			break
		}
	}
	restore := hideCommit(t, r.checkout)
	writeFile(t, filepath.Join(r.checkout, "wip.txt"), "two\n")
	if ev, ok := nextEvent(t, r.diffs, 20*quiet); ok {
		t.Fatalf("a check that could not read the history published base %s", ev.Payload.(events.RunDiffPayload).Base)
	}
	restore()
	writeFile(t, filepath.Join(r.checkout, "wip.txt"), "three\n")
	ev, ok := nextEvent(t, r.diffs, 50*quiet)
	if !ok {
		t.Fatal("the watch published nothing for the next change")
	}
	if base := ev.Payload.(events.RunDiffPayload).Base; base != tip {
		t.Fatalf("run.diff base = %s, want the upstream commit %s", base, tip)
	}
	if extra, more := nextEvent(t, r.diffs, 20*quiet); more {
		t.Fatalf("one change published twice: base %s", extra.Payload.(events.RunDiffPayload).Base)
	}
}

// TestRestartedWatchRepublishesWhenItsBaseCannotBeRead restarts a watch
// over an unchanged tree while a commit between HEAD and the upstream
// commit cannot be read, and stops it once it can.
func TestRestartedWatchRepublishesWhenItsBaseCannotBeRead(t *testing.T) {
	r, tip := syncedUpstreamRun(t, time.Hour)
	if base := r.finalDiff(t).Base; base != tip {
		t.Fatalf("first run.diff base = %s, want %s", base, tip)
	}
	restore := hideCommit(t, r.checkout)
	if err := r.e.StartDiffWatch(t.Context(), "ws1", r.run); err != nil {
		t.Fatal(err)
	}
	restore()
	if base := r.finalDiff(t).Base; base != tip {
		t.Fatalf("run.diff after the restart = base %s, want %s", base, tip)
	}
}
