package helper

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
)

// treeBytes sums the sizes of the files under dir; 0 when it is missing.
func treeBytes(t *testing.T, dir string) int64 {
	t.Helper()
	var total int64
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return total
}

// diskState is what a VM session's capture could leave behind: the size of
// each object store, and the trees holding name that a store pins.
type diskState struct {
	repo, hostStore, guestStore int64
	pins                        map[string]bool
}

func (p *gitPair) stores() (hostStore, guestStore string) {
	return filepath.Join(filepath.Dir(p.repo), "..", "checkouts", string(testRun)+".diffsnap"),
		filepath.Join(p.guestDir, string(testRun)+".diffsnap")
}

func (p *gitPair) diskState(t *testing.T, name string) diskState {
	t.Helper()
	hostStore, guestStore := p.stores()
	state := diskState{
		repo:       treeBytes(t, filepath.Join(p.repo, "objects")),
		hostStore:  treeBytes(t, filepath.Join(hostStore, "objects")),
		guestStore: treeBytes(t, filepath.Join(guestStore, "objects")),
		pins:       make(map[string]bool),
	}
	for _, dir := range []string{p.repo, hostStore, guestStore} {
		if _, err := os.Stat(dir); err != nil {
			continue
		}
		for _, line := range strings.Split(runGit(t, dir, "for-each-ref", "--format=%(refname) %(objectname)", "refs/cloudfield"), "\n") {
			ref, object, _ := strings.Cut(line, " ")
			if strings.HasPrefix(ref, "refs/cloudfield/evidence") {
				state.pins[dir+" evidence "+object] = true
			}
			if object != "" && strings.Contains(runGit(t, dir, "ls-tree", "-r", "--name-only", object), name) {
				state.pins[dir+" "+runGit(t, dir, "rev-parse", object+"^{tree}")] = true
			}
		}
	}
	return state
}

// keptNothing fails when a refused capture grew a store by a large file's
// worth, kept an evidence ref, or pinned a new tree that holds name.
func (p *gitPair) keptNothing(t *testing.T, before diskState, name string) {
	t.Helper()
	after := p.diskState(t, name)
	if after.repo-before.repo > 1<<20 || after.hostStore-before.hostStore > 1<<20 || after.guestStore-before.guestStore > 1<<20 {
		t.Errorf("the refused capture stored objects: before %+v, after %+v", before, after)
	}
	for pin := range after.pins {
		if !before.pins[pin] {
			t.Errorf("the refused capture left %s", pin)
		}
	}
}

// randomFile writes size bytes that do not compress, so a store that kept
// them grows by about size.
func randomFile(t *testing.T, path string, size int) {
	t.Helper()
	data := make([]byte, size)
	_, _ = rand.Read(data)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestVMSessionsCountOnlyNewContent checks that a session in a VM counts
// only content the workspace repository lacks: a merged main reports, while
// an untracked file past the snapshot limit is left out, with no disk
// keeping a tree or an object of it, and refused once tracked.
func TestVMSessionsCountOnlyNewContent(t *testing.T) {
	t.Run("evidence of a merged main over the evidence limit reports", func(t *testing.T) {
		p := newGitPair(t, nil)
		seed := t.TempDir()
		runGit(t, seed, "clone", "--quiet", p.repo, ".")
		for i := range gitengine.MaxEvidenceInputBytes/(10<<20) + 1 {
			randomFile(t, filepath.Join(seed, fmt.Sprintf("research-%d.bin", i)), 10<<20)
		}
		runGit(t, seed, "-c", "core.compression=0", "add", "-A")
		runGit(t, seed, "commit", "--quiet", "-m", "research data lands on main")
		runGit(t, seed, "-c", "pack.compression=0", "push", "--quiet", "origin", "HEAD:main")
		runGit(t, p.checkout, "-c", "pack.compression=0", "fetch", "--quiet", "origin", "main")
		runGit(t, p.checkout, "merge", "--quiet", "--no-edit", "FETCH_HEAD")
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if _, err := p.host.CaptureEvidence(ctx, testRun, "packet-merge"); err != nil {
			t.Fatalf("capture after merging main = %v", err)
		}
	})

	t.Run("a snapshot over the snapshot limit", func(t *testing.T) {
		p := newGitPair(t, nil)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := p.host.StartDiffWatch(ctx, testWorkspace, testRun); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p.checkout, "notes.txt"), []byte("notes\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		p.nextDiff(t, hasFile("notes.txt"))
		before := p.diskState(t, "results.bin")
		// Renamed in whole, so no snapshot sees part of it.
		partial := filepath.Join(p.guestDir, "results.bin")
		randomFile(t, partial, gitengine.MaxSnapshotInputBytes+(2<<20))
		if err := os.Rename(partial, filepath.Join(p.checkout, "results.bin")); err != nil {
			t.Fatal(err)
		}
		leftOut := []events.DiffLeftOut{{Path: "results.bin", Size: gitengine.MaxSnapshotInputBytes + (2 << 20)}}
		if diff := p.nextDiff(t, func(d events.RunDiffPayload) bool { return d.LeftOut != nil }); diff.Tree == "" || !slices.Equal(diff.LeftOut, leftOut) {
			t.Fatalf("snapshot beside an untracked file over %d bytes = tree %q, left out %+v", gitengine.MaxSnapshotInputBytes, diff.Tree, diff.LeftOut)
		}
		p.keptNothing(t, before, "results.bin")

		runGit(t, p.checkout, "add", "results.bin")
		var diff events.RunDiffPayload
		for diff.NotCurrent == nil {
			select {
			case <-ctx.Done():
				t.Fatal("no run.diff event for the refused snapshot")
			case ev := <-p.diffs:
				diff, _ = ev.Payload.(events.RunDiffPayload)
			}
		}
		if diff.Tree != "" || !strings.Contains(diff.NotCurrent.Reported, "exceeds storage limit") {
			t.Fatalf("snapshot of a tracked file over %d bytes = tree %q, not current %+v", gitengine.MaxSnapshotInputBytes, diff.Tree, diff.NotCurrent)
		}
		p.host.StopDiffWatch(testRun)
	})
}

func TestGitOutputExcludesBrokenRefWarnings(t *testing.T) {
	dir := t.TempDir()
	runGit(t, dir, "init", "--bare")
	if err := os.WriteFile(filepath.Join(dir, "refs", "heads", "unfinished"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got := runGit(t, dir, "for-each-ref", "refs/heads"); got != "" {
		t.Fatalf("unexpected reference %q", got)
	}
}
