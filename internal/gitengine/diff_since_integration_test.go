//go:build integration

package gitengine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/events"
)

// checkpoint snapshots the run and resumes its watch, so the next one starts
// from the snapshot it recorded.
func (r *upstreamRun) checkpoint(t *testing.T) (tree, head, subject string) {
	t.Helper()
	d := r.finalDiff(t)
	if err := r.e.StartDiffWatch(t.Context(), "ws1", r.run); err != nil {
		t.Fatal(err)
	}
	return d.Tree, d.Head, d.HeadSubject
}

func TestRunPatchSinceCheckpoint(t *testing.T) {
	r := newUpstreamRun(t)
	r.commitOwn(t, "before.txt")
	tree, head, subject := r.checkpoint(t)
	if want := gitc(t, r.checkout, "rev-parse", "HEAD"); head != want {
		t.Errorf("run.diff head = %q, want %q", head, want)
	}
	if subject != "own before.txt" {
		t.Errorf("run.diff head_subject = %q, want %q", subject, "own before.txt")
	}

	writeFile(t, filepath.Join(r.checkout, "seed1.txt"), "edited\n")
	writeFile(t, filepath.Join(r.checkout, "untracked.txt"), "new\n")
	live, err := r.e.RunPatch(t.Context(), r.run, PatchRequest{From: tree})
	if err != nil {
		t.Fatal(err)
	}
	if live.Recorded || live.Base != tree || live.ForkTree != "" {
		t.Errorf("live from-only patch = recorded %v base %s fork_tree %q", live.Recorded, live.Base, live.ForkTree)
	}
	if !strings.Contains(live.Text, "seed1.txt") || !strings.Contains(live.Text, "untracked.txt") || strings.Contains(live.Text, "before.txt") {
		t.Errorf("live patch should list only changes since the checkpoint:\n%s", live.Text)
	}

	cumulative, err := r.e.RunPatch(t.Context(), r.run, PatchRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if want := gitc(t, r.checkout, "rev-parse", r.fork+"^{tree}"); cumulative.ForkTree != want {
		t.Errorf("fork_tree = %q, want %q", cumulative.ForkTree, want)
	}
	r.checkpoint(t)
	sinceStart, err := r.e.RunPatch(t.Context(), r.run, PatchRequest{From: cumulative.ForkTree})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sinceStart.Text, "before.txt") || !strings.Contains(sinceStart.Text, "untracked.txt") {
		t.Errorf("since the session started should list every change:\n%s", sinceStart.Text)
	}

	r.e.StopDiffWatch(r.run)
	if err = r.e.RemoveRunCheckout(t.Context(), r.run); err != nil {
		t.Fatal(err)
	}
	recorded, err := r.e.RunPatch(t.Context(), r.run, PatchRequest{From: tree})
	if err != nil {
		t.Fatal(err)
	}
	if !recorded.Recorded || recorded.Base != tree || recorded.ForkTree != "" ||
		!strings.Contains(recorded.Text, "seed1.txt") || !strings.Contains(recorded.Text, "untracked.txt") || strings.Contains(recorded.Text, "before.txt") {
		t.Errorf("recorded from-only patch = %+v", recorded)
	}
	recordedStart, err := r.e.RunPatch(t.Context(), r.run, PatchRequest{From: cumulative.ForkTree})
	if err != nil {
		t.Fatal(err)
	}
	if !recordedStart.Recorded || !strings.Contains(recordedStart.Text, "before.txt") {
		t.Errorf("recorded since-start patch = %+v", recordedStart)
	}
	whole, err := r.e.RunPatch(t.Context(), r.run, PatchRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if whole.ForkTree != cumulative.ForkTree {
		t.Errorf("recorded fork_tree = %q, want %q", whole.ForkTree, cumulative.ForkTree)
	}
}

func TestRunPatchRejectsUnrecordedFrom(t *testing.T) {
	r := newUpstreamRun(t)
	r.commitOwn(t, "own.txt")
	r.checkpoint(t)
	unrecorded := gitc(t, r.checkout, "rev-parse", r.fork+"^^{tree}")
	for _, tc := range []struct {
		name string
		req  PatchRequest
		want error
	}{
		{"commit", PatchRequest{From: r.fork}, ErrInvalidObjectID},
		{"garbage", PatchRequest{From: "not-an-object"}, ErrInvalidObjectID},
		{"to alone", PatchRequest{To: unrecorded}, ErrInvalidObjectID},
		{"unrecorded tree", PatchRequest{From: unrecorded}, ErrSnapshotTreeMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := r.e.RunPatch(t.Context(), r.run, tc.req); !errors.Is(err, tc.want) {
				t.Errorf("RunPatch(%+v) error = %v, want %v", tc.req, err, tc.want)
			}
		})
	}
}

func TestRunDiffHeadSubjectIsBounded(t *testing.T) {
	r := newUpstreamRun(t)
	writeFile(t, filepath.Join(r.checkout, "long.txt"), "x\n")
	gitc(t, r.checkout, "add", "-A")
	gitc(t, r.checkout, "commit", "-m", strings.Repeat("€", 70))
	if _, _, subject := r.checkpoint(t); subject != strings.Repeat("€", 66) {
		t.Errorf("head_subject = %q, want 66 euro signs", subject)
	}
}

// startFlooredWatch watches run1 with a MinInterval long enough that no timed
// snapshot can record a change made right after the first one, and returns
// once that first one, of a.txt, is published.
func startFlooredWatch(t *testing.T, quiet time.Duration, types ...events.Type) (*Engine, events.Bus, string, events.Subscription) {
	t.Helper()
	bus, err := events.NewInProc(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	e := newTestEngine(t, bus)
	e.cfg.QuietPeriod = quiet
	e.cfg.MinInterval = 3 * time.Second
	e.cfg.MaxInterval = 30 * time.Second
	seedWorkspace(t, e, serveTransport(t, e), "ws1")
	checkout, _, err := e.CreateRunCheckout(t.Context(), "ws1", "run1", "main", "watch me", "")
	if err != nil {
		t.Fatal(err)
	}
	sub := subscribeTypes(t, bus, append(types, events.TypeRunDiff)...)
	if err := e.StartDiffWatch(t.Context(), "ws1", "run1"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(checkout, "a.txt"), "a\n")
	for {
		ev, ok := nextEvent(t, sub, 5*time.Second)
		if !ok {
			t.Fatal("no run.diff holding a.txt")
		}
		if p, isDiff := ev.Payload.(events.RunDiffPayload); isDiff && holds(p, "a.txt") {
			return e, bus, checkout, sub
		}
	}
}

// writeSeen writes path and returns once run1's watch has seen it: a
// SnapshotNow sent while the change waits behind a snapshot the watch is
// still taking may be answered first.
func writeSeen(t *testing.T, e *Engine, path string) {
	t.Helper()
	written := time.Now()
	writeFile(t, path, "seen\n")
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if changed, ok := e.LastFileChange("run1"); ok && !changed.Before(written) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the watch never saw %s", path)
		}
	}
}

// A diff since a commit starts at the last snapshot before its git.branch,
// which must hold the files the commit added even within MinInterval, also
// when PublishRunBranch publishes the commit, as a subsession's start does,
// before the watch has seen HEAD move.
func TestDiffWatchRecordsACommitsFilesBeforeItsBranch(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		t.Run(fmt.Sprintf("PublishRunBranch=%t", explicit), func(t *testing.T) {
			// PublishRunBranch must publish the commit before the watch sees
			// HEAD move.
			quiet := 200 * time.Millisecond
			if explicit {
				quiet = 2 * time.Second
			}
			e, _, checkout, sub := startFlooredWatch(t, quiet, events.TypeGitBranch)
			writeSeen(t, e, filepath.Join(checkout, "b.txt"))
			gitc(t, checkout, "add", "-A")
			gitc(t, checkout, "commit", "-qm", "add b")
			if explicit {
				if _, err := e.PublishRunBranch(t.Context(), "run1"); err != nil {
					t.Fatal(err)
				}
			}
			recorded := false
			for {
				ev, ok := nextEvent(t, sub, 5*time.Second)
				if !ok {
					t.Fatal("no git.branch for the commit")
				}
				if p, isDiff := ev.Payload.(events.RunDiffPayload); isDiff {
					recorded = holds(p, "b.txt")
					continue
				}
				if !recorded {
					t.Error("no run.diff holding b.txt came right before the commit's git.branch")
				}
				return
			}
		})
	}
}

// A HEAD whose publish keeps being refused is snapshotted early once, not on
// every later .git write, such as git add.
func TestDiffWatchSnapshotsARefusedHeadOnce(t *testing.T) {
	e, _, checkout, sub := startFlooredWatch(t, 200*time.Millisecond)
	repo, err := e.repoPath("ws1")
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, repo, "config", boundKey, "20000")
	commitRandom(t, checkout, "big.bin", 100_000)
	for {
		ev, ok := nextEvent(t, sub, 5*time.Second)
		if !ok {
			t.Fatal("no run.diff holding big.bin")
		}
		if holds(ev.Payload.(events.RunDiffPayload), "big.bin") {
			break
		}
	}
	for i := range 6 {
		writeFile(t, filepath.Join(checkout, fmt.Sprintf("f%d.txt", i)), "f\n")
		gitc(t, checkout, "add", "-A")
		time.Sleep(500 * time.Millisecond)
	}
	snapshots := 0
	for {
		if _, ok := nextEvent(t, sub, 100*time.Millisecond); !ok {
			break
		}
		snapshots++
	}
	// The MinInterval floor allows one, 3 seconds after big.bin's.
	if snapshots > 1 {
		t.Errorf("%d run.diff events in 3 seconds of git add after a refused HEAD, want at most 1", snapshots)
	}
}

// recordedBeforeMessage publishes a message after SnapshotNow, as the
// scheduler does, and fails unless the run.diff holding path came before it.
func recordedBeforeMessage(t *testing.T, e *Engine, bus events.Bus, sub events.Subscription, path string) {
	t.Helper()
	e.SnapshotNow(t.Context(), "run1")
	steer, err := bus.Publish(t.Context(), events.Event{WorkspaceID: "ws1", RunID: "run1",
		Payload: events.TimelinePayload{Kind: events.TimelineSteer, Message: "go on"}})
	if err != nil {
		t.Fatal(err)
	}
	for {
		ev, ok := nextEvent(t, sub, 5*time.Second)
		if !ok {
			t.Fatalf("no run.diff holding %s", path)
		}
		if holds(ev.Payload.(events.RunDiffPayload), path) {
			if ev.Seq > steer.Seq {
				t.Errorf("%s was recorded at seq %d, after the message at seq %d", path, ev.Seq, steer.Seq)
			}
			return
		}
	}
}

// A file changed just before a message is recorded before it, even within
// MinInterval.
func TestSnapshotNowRecordsChangesBeforeAMessage(t *testing.T) {
	e, bus, checkout, sub := startFlooredWatch(t, 200*time.Millisecond)
	writeSeen(t, e, filepath.Join(checkout, "before.txt"))
	recordedBeforeMessage(t, e, bus, sub, "before.txt")
}

// A file already in a folder when the folder appears, as when it was written
// before the watch added the folder, makes no event of its own.
func TestSnapshotNowRecordsANewFoldersFilesBeforeAMessage(t *testing.T) {
	e, bus, checkout, sub := startFlooredWatch(t, 200*time.Millisecond)
	staging := t.TempDir()
	writeFiles(t, staging, map[string]string{"pkg/new.go": "package pkg\n"})
	pkg := filepath.Join(checkout, "pkg")
	if err := os.Rename(filepath.Join(staging, "pkg"), pkg); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	w := e.watches["run1"].(*diffWatch)
	e.mu.Unlock()
	// Once the folder is watched its event was handled, and the ignore
	// refresh it set off, which would mark the change, is QuietPeriod away.
	for deadline := time.Now().Add(5 * time.Second); !slices.Contains(w.watcher.WatchList(), pkg); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the watch never added pkg")
		}
	}
	recordedBeforeMessage(t, e, bus, sub, "pkg/new.go")
}
