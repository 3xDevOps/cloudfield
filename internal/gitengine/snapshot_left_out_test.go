package gitengine

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
)

// publishNothing is a writeWatchSnapshot publish that delivers nothing.
func publishNothing(string, string, []events.DiffLeftOut) error { return nil }

// runDiffs subscribes to run.diff on a bus the engine publishes to and
// returns the next one, or false after wait.
func runDiffs(t *testing.T, e *Engine) func(wait time.Duration) (events.RunDiffPayload, bool) {
	t.Helper()
	bus, err := events.NewInProc(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	e.cfg.Bus = bus
	sub, err := bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeRunDiff}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })
	return func(wait time.Duration) (events.RunDiffPayload, bool) {
		select {
		case ev := <-sub.Events():
			return ev.Payload.(events.RunDiffPayload), true
		case <-time.After(wait):
			return events.RunDiffPayload{}, false
		}
	}
}

func sparseFile(t *testing.T, path string, size int64) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, size); err != nil {
		t.Fatal(err)
	}
}

// treeFiles lists the paths of tree in run's snapshot store.
func treeFiles(t *testing.T, e *Engine, run domain.RunID, tree string) []string {
	t.Helper()
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	out, _, err := e.gitBareBounded(t.Context(), store, -1, "ls-tree", "-r", "-z", "--name-only", tree)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
}

// TestDiffWatchLeavesOutUntrackedFilesOverTheLimit grows a snapshotted file
// over the snapshot limit and adds another beside a small change. Both are
// left out of the tree, by literal path, and named; the rest of the diff
// stays current. Deleting them, with no other change, publishes again.
func TestDiffWatchLeavesOutUntrackedFilesOverTheLimit(t *testing.T) {
	const run domain.RunID = "run-left"
	e := newUnitEngine(t)
	seedEvidenceWorkspace(t, e, "ws-left")
	checkout, _, err := e.CreateRunCheckout(t.Context(), "ws-left", run, "main", "a task", "")
	if err != nil {
		t.Fatal(err)
	}
	next := runDiffs(t, e)
	meta, err := e.readRunMeta(run)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.registerWatch("ws-left", run, meta); err != nil {
		t.Fatal(err)
	}
	head, err := e.checkoutHead(t.Context(), run, checkout)
	if err != nil {
		t.Fatal(err)
	}
	w := &diffWatch{e: e, ctx: t.Context(), run: run, checkout: checkout, base: meta.Base, lastHead: head}
	snapshot := func(what string) events.RunDiffPayload {
		t.Helper()
		w.snapshot()
		got, ok := next(10 * time.Second)
		if !ok || got.Tree == "" {
			t.Fatalf("%s published %+v, %t; want a tree", what, got, ok)
		}
		return got
	}
	grown, added, small := filepath.Join(checkout, "big file[1].bin"), filepath.Join(checkout, ":big*.bin"), filepath.Join(checkout, "big file1.bin")
	if err = os.WriteFile(grown, []byte("was small\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(small, []byte("small\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if first := snapshot("the first snapshot"); !slices.Contains(treeFiles(t, e, run, first.Tree), "big file[1].bin") {
		t.Fatalf("the first snapshot left out the small file: %v", treeFiles(t, e, run, first.Tree))
	}

	sparseFile(t, grown, MaxSnapshotInputBytes+1)
	sparseFile(t, added, MaxSnapshotInputBytes+2)
	if err = os.WriteFile(small, []byte("small change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := snapshot("a snapshot with two files over the limit")
	files := treeFiles(t, e, run, got.Tree)
	if slices.Contains(files, "big file[1].bin") || slices.Contains(files, ":big*.bin") {
		t.Fatalf("tree holds %q, want no file over the limit", files)
	}
	store, err := e.snapshotStorePath(run)
	if err != nil {
		t.Fatal(err)
	}
	if content, _, catErr := e.gitBareBounded(t.Context(), store, -1, "cat-file", "blob", got.Tree+":big file1.bin"); catErr != nil || content != "small change\n" {
		t.Fatalf("tree holds big file1.bin as %q, %v; want its new content", content, catErr)
	}
	want := []events.DiffLeftOut{{Path: ":big*.bin", Size: MaxSnapshotInputBytes + 2}, {Path: "big file[1].bin", Size: MaxSnapshotInputBytes + 1}}
	if !slices.Equal(got.LeftOut, want) || got.SnapshotError != "" {
		t.Fatalf("left out %+v with error %q, want %+v", got.LeftOut, got.SnapshotError, want)
	}
	w.snapshot()
	if again, ok := next(2 * time.Second); ok {
		t.Fatalf("an unchanged checkout published %+v", again)
	}

	patch, err := e.RunPatch(t.Context(), run, PatchRequest{})
	if err != nil || !strings.Contains(patch.Text, "+small change") || strings.Contains(patch.Text, "big*") || strings.Contains(patch.Text, "[1]") {
		t.Fatalf("live patch = %q, %v; want the small change alone", patch.Text, err)
	}
	if patch, err = e.FileDiff(t.Context(), run, "big file1.bin"); err != nil || !strings.Contains(patch.Text, "+small change") {
		t.Fatalf("file diff = %q, %v; want the small change", patch.Text, err)
	}
	if _, err = e.CaptureEvidence(t.Context(), run, "packet-left"); !errors.Is(err, ErrEvidenceStorageLimit) {
		t.Fatalf("evidence capture = %v, want ErrEvidenceStorageLimit", err)
	}

	if err = os.Remove(grown); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(added); err != nil {
		t.Fatal(err)
	}
	if cleared := snapshot("a snapshot after the files over the limit went"); cleared.Tree != got.Tree || cleared.LeftOut != nil {
		t.Fatalf("cleared snapshot = tree %s, left out %+v; want tree %s and nothing left out", cleared.Tree, cleared.LeftOut, got.Tree)
	}
}

// TestRestartedDiffWatchPublishesThatNothingIsLeftOut deletes a file the
// diff watch left out after the watch restarted: the tree stays the same,
// and the run.diff still says nothing is left out.
func TestRestartedDiffWatchPublishesThatNothingIsLeftOut(t *testing.T) {
	const run domain.RunID = "run-left-restart"
	e := newUnitEngine(t)
	seedEvidenceWorkspace(t, e, "ws-left")
	checkout, _, err := e.CreateRunCheckout(t.Context(), "ws-left", run, "main", "a task", "")
	if err != nil {
		t.Fatal(err)
	}
	next := runDiffs(t, e)
	if err = e.StartDiffWatch(t.Context(), "ws-left", run); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.StopDiffWatch(run) })
	big := filepath.Join(checkout, "model.bin")
	sparseFile(t, big, MaxSnapshotInputBytes+1)
	got, ok := next(15 * time.Second)
	if !ok || len(got.LeftOut) != 1 {
		t.Fatalf("published %+v, %t; want model.bin left out", got, ok)
	}

	e.StopDiffWatch(run)
	if err = e.StartDiffWatch(t.Context(), "ws-left", run); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(big); err != nil {
		t.Fatal(err)
	}
	if cleared, ok := next(15 * time.Second); !ok || cleared.Tree != got.Tree || cleared.LeftOut != nil {
		t.Fatalf("published %+v, %t; want tree %s and nothing left out", cleared, ok, got.Tree)
	}
}

// TestCaptureLeavesOutOnlyUntrackedFilesAtTheSnapshotLimit stages a session
// with a 1 MiB limit: only a snapshot leaves out a file alone over it, and
// only one the checkout does not track, even when the workspace holds it.
func TestCaptureLeavesOutOnlyUntrackedFilesAtTheSnapshotLimit(t *testing.T) {
	for _, tc := range []struct {
		name     string
		prepare  func(t *testing.T, repo, checkout string)
		limitErr error
		want     string
	}{
		{"untracked", func(*testing.T, string, string) {}, ErrSnapshotStorageLimit, "left out"},
		{"tracked", func(t *testing.T, _, checkout string) { gitOutput(t, checkout, "add", "new.bin") }, ErrSnapshotStorageLimit, "refused"},
		{"evidence", func(*testing.T, string, string) {}, ErrEvidenceStorageLimit, "refused"},
		{"held by the workspace", func(t *testing.T, repo, checkout string) {
			gitOutput(t, repo, "hash-object", "-w", filepath.Join(checkout, "new.bin"))
		}, ErrSnapshotStorageLimit, "left out"},
		{"beside smaller files over the limit together", func(t *testing.T, _, checkout string) {
			randomTestFile(t, filepath.Join(checkout, "a.bin"), 600<<10)
			randomTestFile(t, filepath.Join(checkout, "b.bin"), 600<<10)
		}, ErrSnapshotStorageLimit, "refused"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, repo, checkout := newContentSession(t, "ws-cases", "run-cases", 0)
			randomTestFile(t, filepath.Join(checkout, "new.bin"), 2<<20)
			tc.prepare(t, repo, checkout)
			lock := e.snapshotLock("run-cases")
			lock.Lock()
			tree, _, leftOut, err := e.stageSnapshotTreeLocked(t.Context(), "run-cases", checkout, 1<<20, tc.limitErr)
			lock.Unlock()
			if tc.want == "refused" {
				if !errors.Is(err, tc.limitErr) {
					t.Fatalf("capture = %v, want %v", err, tc.limitErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("capture = %v", err)
			}
			named := len(leftOut) == 1 && leftOut[0].path == "new.bin"
			if named != (tc.want == "left out") || named == slices.Contains(treeFiles(t, e, "run-cases", tree), "new.bin") {
				t.Fatalf("left out %+v, tree %v; want new.bin %s", leftOut, treeFiles(t, e, "run-cases", tree), tc.want)
			}
		})
	}
}

// TestAVMReportsWhatItLeftOut records a VM's snapshot as it leaves a file
// out, again unchanged, and once the file went with the tree unchanged.
func TestAVMReportsWhatItLeftOut(t *testing.T) {
	r := newBaseReceive(t)
	next := runDiffs(t, r.e)
	if _, err := r.e.registerWatch("ws", baseRun, r.meta); err != nil {
		t.Fatal(err)
	}
	w := r.watch(t)
	tree, data := r.reportedSnapshot(t)
	var payload events.RunDiffPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatal(err)
	}
	leftOut := []events.DiffLeftOut{{Path: "model.bin", Size: MaxSnapshotInputBytes + 1}}
	for i, claim := range [][]events.DiffLeftOut{leftOut, leftOut, nil} {
		payload.LeftOut = claim
		if data, err := json.Marshal(payload); err != nil {
			t.Fatal(err)
		} else if err = w.record(data); err != nil {
			t.Fatal(err)
		}
		got, ok := next(2 * time.Second)
		switch {
		case i == 1 && ok:
			t.Fatalf("an unchanged report published %+v", got)
		case i != 1 && (!ok || got.Tree != tree || !slices.Equal(got.LeftOut, claim)):
			t.Fatalf("report %d published %+v, %t; want tree %s and left out %+v", i, got, ok, tree, claim)
		}
	}
}

func TestDecodeVMDiffBoundsLeftOut(t *testing.T) {
	data := []byte(`{"files":null,"left_out":[` +
		`{"path":"","size":1},{"path":"` + strings.Repeat("a", maxLeftOutPathBytes+1) + `","size":1},{"path":"neg","size":-1},` +
		"{\"path\":\"bad\xffname\",\"size\":4},{\"path\":\"b\",\"size\":3},{\"path\":\"c\",\"size\":0},{\"path\":\"d\",\"size\":1}]}")
	p, _, _, err := decodeVMDiff(data)
	if err != nil {
		t.Fatal(err)
	}
	want := []events.DiffLeftOut{{Path: "bad�name", Size: 4}, {Path: "b", Size: 3}, {Path: "c", Size: 0}}
	if !slices.Equal(p.LeftOut, want) || !utf8.ValidString(p.LeftOut[0].Path) {
		t.Fatalf("left out %+v, want %+v", p.LeftOut, want)
	}
}
