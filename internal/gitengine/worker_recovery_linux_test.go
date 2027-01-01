package gitengine

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
)

// recoveryCheckout consumes the controller's real packs in a fresh clone.
// Its temporary index models the guest's separate staging of working files.
type recoveryCheckout struct {
	t           *testing.T
	dir         string
	drop        bool
	changeIndex bool
}

func (g recoveryCheckout) git(index string, input io.Reader, args ...string) string {
	g.t.Helper()
	cmd := exec.CommandContext(g.t.Context(), "git", args...)
	cmd.Dir = g.dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	if index != "" {
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+index)
	}
	cmd.Stdin = input
	out, err := cmd.CombinedOutput()
	if err != nil {
		g.t.Fatalf("git %v: %v, %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (g recoveryCheckout) StageCommit(_ context.Context, key string) (guest.CommitStage, error) {
	if key != "run1" {
		g.t.Fatal(key)
	}
	tmp := filepath.Join(g.t.TempDir(), "index")
	g.git(tmp, nil, "read-tree", "HEAD")
	g.git(tmp, nil, "add", "-A")
	return guest.CommitStage{Tree: g.git(tmp, nil, "write-tree"), Head: g.git("", nil, "rev-parse", "HEAD"), Index: g.git("", nil, "write-tree")}, nil
}

func (g recoveryCheckout) Install(_ context.Context, key string, updates []guest.RefUpdate, _, index string, pack io.Reader) error {
	if key != "run1" || len(updates) != 0 || index != "" {
		g.t.Fatal("unexpected snapshot installation")
	}
	data, err := io.ReadAll(pack)
	if err != nil {
		return err
	}
	g.git("", bytes.NewReader(data), "index-pack", "--stdin", "--strict")
	return nil
}

func (g recoveryCheckout) InstallCarried(_ context.Context, key string, refs []guest.RefUpdate, stashes []guest.Stash, _ string, pack io.Reader) error {
	if key != "run1" {
		g.t.Fatal(key)
	}
	g.git("", pack, "index-pack", "--stdin", "--strict")
	if g.drop {
		return nil
	}
	if g.changeIndex {
		g.git("", nil, "add", "staged.txt")
	}
	for _, r := range refs {
		g.git("", nil, "update-ref", r.Ref, r.New, r.Old)
	}
	for _, s := range stashes {
		args := append(strings.Fields(testAuthor), "stash", "store", "-m", s.Message, s.Commit)
		g.git("", nil, args...)
	}
	return nil
}

func (g recoveryCheckout) Carry(_ context.Context, key string) (guest.CarryListing, error) {
	if key != "run1" {
		g.t.Fatal(key)
	}
	l := guest.CarryListing{Head: g.git("", nil, "rev-parse", "HEAD"), HeadRef: g.git("", nil, "symbolic-ref", "HEAD")}
	for line := range strings.SplitSeq(g.git("", nil, "for-each-ref", "--format=%(objectname) %(refname)"), "\n") {
		id, ref, ok := strings.Cut(line, " ")
		if !ok || ref == "refs/stash" || strings.HasPrefix(ref, "refs/remotes/") {
			continue
		}
		l.Refs = append(l.Refs, guest.CarriedRef{Name: strings.TrimPrefix(ref, "refs/"), ID: id})
	}
	l.Stashes = strings.Fields(g.git("", nil, "stash", "list", "--format=%H"))
	return l, nil
}

// holds reports whether the replacement's files are tree's, staged over an
// index that is tree's, where a path the checkout ignores stays.
func (g recoveryCheckout) holds(tree string) bool {
	g.t.Helper()
	tmp := filepath.Join(g.t.TempDir(), "index")
	g.git(tmp, nil, "read-tree", tree)
	g.git(tmp, nil, "add", "-A")
	return g.git(tmp, nil, "write-tree") == tree
}

// A published tree can hold a path the checkout ignores. The replacement's
// stage over its head's index never holds that path, and the session's
// files still return, also when the restore runs again.
func TestRecoverFilesTheCheckoutIgnores(t *testing.T) {
	cases := map[string]struct {
		name   string
		change func(t *testing.T, checkout string)
	}{
		"added by force under a committed rule": {name: "dist/out.js", change: func(t *testing.T, checkout string) {
			writeCarryFile(t, filepath.Join(checkout, ".gitignore"), "dist/\n")
			runCheckoutGit(t, checkout, "add", ".gitignore")
			runCheckoutGit(t, checkout, append(strings.Fields(testAuthor), "commit", "--quiet", "-m", "ignore")...)
			if err := os.Mkdir(filepath.Join(checkout, "dist"), 0o755); err != nil {
				t.Fatal(err)
			}
			writeCarryFile(t, filepath.Join(checkout, "dist", "out.js"), "kept\n")
			runCheckoutGit(t, checkout, "add", "-f", "dist/out.js")
		}},
		"ignored by a rule written after it": {name: "notes.txt", change: func(t *testing.T, checkout string) {
			writeCarryFile(t, filepath.Join(checkout, "notes.txt"), "kept\n")
			runCheckoutGit(t, checkout, "add", "notes.txt")
			writeCarryFile(t, filepath.Join(checkout, ".gitignore"), "notes.txt\n")
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			s := newCarriedSession(t)
			c.change(t, s.checkout)
			leaveUncommitted(t, s.checkout)
			const key domain.RunID = "run1"
			meta, err := s.e.readRunMeta(key)
			if err != nil {
				t.Fatal(err)
			}
			meta.Staged = gitOutput(t, s.checkout, "write-tree")
			tree, head, _, err := s.e.StageCommit(ctx, key)
			if err != nil {
				t.Fatal(err)
			}
			_, carry, err := s.e.carryCheckout(ctx, key, meta, s.repo, nil, nil)
			if err != nil || carry == nil {
				t.Fatalf("carry: %v, %v", carry, err)
			}
			store, err := s.e.snapshotStorePath(key)
			if err != nil {
				t.Fatal(err)
			}
			meta.VM = true
			if err = s.e.writeRunMeta(key, meta); err != nil {
				t.Fatal(err)
			}
			gitOutput(t, store, "fetch", "-q", s.checkout, "HEAD:refs/heads/"+meta.Branch)
			if err = recordVMHead(key, store, head); err != nil {
				t.Fatal(err)
			}
			gitOutput(t, store, "update-ref", "refs/cloudfield/base", meta.Base+"^{tree}")
			if _, err = s.e.recordWatchSnapshot(ctx, 0, key, meta.Base, head, func() (string, bool, error) {
				fresh, retainErr := s.e.retainSnapshot(ctx, store, tree)
				return tree, fresh, retainErr
			}, nil); err != nil {
				t.Fatal(err)
			}
			run := &domain.Run{ID: key, WorkspaceID: meta.Workspace, BaseCommit: meta.Base, Branch: meta.Branch, Machine: "first", VMGeneration: 3}

			gitOutput(t, s.repo, "update-ref", "-d", "refs/heads/"+meta.Branch)
			dir := filepath.Join(t.TempDir(), "replacement")
			gitOutput(t, s.checkout, "clone", "-q", "-b", "main", "--no-local", "--single-branch", "--no-tags", s.repo, dir)
			g := &recoveryCheckout{t: t, dir: dir}
			got, err := s.e.PrepareWorkerGit(ctx, run, g)
			if err != nil || got != head {
				t.Fatalf("prepare: %q, %v", got, err)
			}
			gitOutput(t, dir, "switch", "-q", "-c", meta.Branch, got)
			// The guest leaves files that are the tree's alone, and answers
			// for the files it wrote only where they are the tree's.
			written := 0
			apply := func(_ context.Context, id domain.RunID, at, files string) error {
				if id != key || at != head || files != tree {
					return fmt.Errorf("apply %s, %s, %s", id, at, files)
				}
				if g.holds(files) {
					return nil
				}
				written++
				tmp := filepath.Join(t.TempDir(), "index")
				g.git(tmp, nil, "read-tree", head)
				g.git(tmp, nil, "read-tree", "--reset", "-u", files)
				if !g.holds(files) {
					return errors.New("the files written are not the tree's")
				}
				return nil
			}
			for i := 0; i < 2; i++ {
				if err = s.e.RestoreWorkerGit(ctx, run, g, apply); err != nil {
					t.Fatalf("restore %d: %v", i, err)
				}
				stage, stageErr := g.StageCommit(ctx, string(key))
				if stageErr != nil || stage.Head != head || stage.Index != gitOutput(t, dir, "rev-parse", "HEAD^{tree}") {
					t.Fatalf("stage: %+v, %v", stage, stageErr)
				}
				if stage.Tree == tree {
					t.Fatalf("a stage over the head's index holds %s", c.name)
				}
				if !g.holds(tree) {
					t.Fatal("the replacement's files are not the published tree's")
				}
				if data, readErr := os.ReadFile(filepath.Join(dir, c.name)); readErr != nil || string(data) != "kept\n" {
					t.Fatalf("%s holds %q, %v", c.name, data, readErr)
				}
				if written != 1 {
					t.Fatalf("the files were written %d times", written)
				}
				l, listErr := g.Carry(ctx, string(key))
				if listErr != nil || !slices.Equal(l.Stashes, []string{s.stashNew, s.stashOld}) {
					t.Fatalf("stashes %v, %v", l.Stashes, listErr)
				}
			}
		})
	}
}

// A head can track a path its own rule ignores. A tree without the path is
// the checkout's only once the file is gone, also where the tree's other
// files are there already.
func TestApplyCheckoutTreeRemovesAFileTheHeadTracksAndIgnores(t *testing.T) {
	ctx := t.Context()
	s := newProofSession(t)
	const key domain.RunID = "run1"
	git := func(args ...string) string {
		t.Helper()
		return runCheckoutGit(t, s.checkout, append(strings.Fields(testAuthor), args...)...)
	}
	out, work := filepath.Join(s.checkout, "dist", "out.js"), filepath.Join(s.checkout, "work")
	writeCarryFile(t, filepath.Join(s.checkout, ".gitignore"), "dist/\n")
	if err := os.Mkdir(filepath.Dir(out), 0o755); err != nil {
		t.Fatal(err)
	}
	writeCarryFile(t, out, "built\n")
	git("add", ".gitignore")
	git("add", "-f", "dist/out.js")
	git("commit", "--quiet", "-m", "built")
	head := git("rev-parse", "HEAD")
	git("rm", "--quiet", "--cached", "dist/out.js")
	alone := git("write-tree")
	writeCarryFile(t, work, "edited\n")
	git("add", "work")
	edited := git("write-tree")
	git("reset", "--quiet", "--hard", head)

	wrote := 0
	for i := range 2 {
		err := s.e.ApplyCheckoutTree(ctx, key, head, alone, func() error {
			wrote++
			return os.Remove(out)
		})
		if err != nil {
			t.Fatalf("apply %d: %v", i, err)
		}
		if _, statErr := os.Lstat(out); !os.IsNotExist(statErr) || wrote != 1 {
			t.Fatalf("apply %d: %d writes, and the file: %v", i, wrote, statErr)
		}
	}

	unwritten := func() error {
		t.Error("files that are not the head's were written over")
		return nil
	}
	writeCarryFile(t, out, "built\n")
	writeCarryFile(t, work, "edited\n")
	if err := s.e.ApplyCheckoutTree(ctx, key, head, edited, unwritten); err == nil {
		t.Fatal("files written in part were answered as the tree's")
	}
	if err := os.Remove(out); err != nil {
		t.Fatal(err)
	}
	if err := s.e.ApplyCheckoutTree(ctx, key, head, edited, unwritten); err != nil {
		t.Fatalf("the tree's files were not answered as the tree's: %v", err)
	}
}

func TestRecoverPublishedFilesAndGitWork(t *testing.T) {
	ctx := t.Context()
	s := newCarriedSession(t)
	leaveUncommitted(t, s.checkout)
	const key domain.RunID = "run1"
	meta, err := s.e.readRunMeta(key)
	if err != nil {
		t.Fatal(err)
	}
	meta.Staged = gitOutput(t, s.checkout, "write-tree")
	tree, head, _, err := s.e.StageCommit(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	_, carry, err := s.e.carryCheckout(ctx, key, meta, s.repo, nil, nil)
	if err != nil || carry == nil {
		t.Fatalf("carry: %v, %v", carry, err)
	}
	store, err := s.e.snapshotStorePath(key)
	if err != nil {
		t.Fatal(err)
	}
	meta.VM = true
	if err = s.e.writeRunMeta(key, meta); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, store, "fetch", "-q", s.checkout, "HEAD:refs/heads/"+meta.Branch)
	if err = recordVMHead(key, store, head); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, store, "update-ref", "refs/cloudfield/base", meta.Base+"^{tree}")
	record := func(at, files string, publish func(string, string) error) error {
		t.Helper()
		_, recordErr := s.e.recordWatchSnapshot(ctx, 0, key, meta.Base, at, func() (string, bool, error) {
			fresh, retainErr := s.e.retainSnapshot(ctx, store, files)
			return files, fresh, retainErr
		}, publish)
		return recordErr
	}
	interrupted := errors.New("interrupted publication")
	if err = record(head, tree, func(string, string) error { return interrupted }); !errors.Is(err, interrupted) {
		t.Fatal(err)
	}
	// The new request must finish the earlier pair before staging its own.
	if err = record(meta.Base, gitOutput(t, store, "rev-parse", meta.Base+"^{tree}"), func(files, observed string) error {
		if files != tree || observed != head {
			t.Fatalf("retried %s at %s, want %s at %s", files, observed, tree, head)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if gotHead := gitOutput(t, store, "rev-parse", snapshotPublishedHeadRef); gotHead != head {
		t.Fatalf("published head: %s", gotHead)
	}
	run := &domain.Run{ID: key, WorkspaceID: meta.Workspace, BaseCommit: meta.Base, Branch: meta.Branch, Machine: "first", VMGeneration: 3}

	gitOutput(t, s.repo, "update-ref", "-d", "refs/heads/"+meta.Branch)
	dir := filepath.Join(t.TempDir(), "replacement")
	gitOutput(t, s.checkout, "clone", "-q", "-b", "main", "--no-local", "--single-branch", "--no-tags", s.repo, dir)
	if s.e.hasObject(ctx, s.repo, head) || gitOutput(t, dir, "rev-parse", "HEAD") != meta.Base {
		t.Fatal("expected only the fork point in the workspace")
	}
	g := &recoveryCheckout{t: t, dir: dir}
	got, err := s.e.PrepareWorkerGit(ctx, run, g)
	if err != nil || got != head {
		t.Fatalf("prepare: %q, %v", got, err)
	}
	gitOutput(t, dir, "switch", "-q", "-c", meta.Branch, got)
	apply := func(_ context.Context, id domain.RunID, at, files string) error {
		if id != key || at != head || files != tree {
			return fmt.Errorf("apply %s, %s, %s", id, at, files)
		}
		tmp := filepath.Join(t.TempDir(), "index")
		g.git(tmp, nil, "read-tree", head)
		g.git(tmp, nil, "read-tree", "--reset", "-u", files)
		return nil
	}
	// A commit can reach the controller before the next file snapshot.
	newer := gitOutput(t, store, append(strings.Fields(testAuthor), "commit-tree", gitOutput(t, store, "rev-parse", meta.Base+"^{tree}"), "-p", head, "-m", "new commit")...)
	setHead := func(id string) {
		t.Helper()
		gitOutput(t, store, "update-ref", "refs/heads/"+meta.Branch, id)
		if recordErr := recordVMHead(key, store, id); recordErr != nil {
			t.Fatal(recordErr)
		}
		prepared, prepareErr := s.e.PrepareWorkerGit(ctx, run, g)
		if prepareErr != nil || prepared != id {
			t.Fatalf("prepare %s: %s, %v", id, prepared, prepareErr)
		}
		gitOutput(t, dir, "reset", "--hard", prepared)
	}
	setHead(newer)
	if err = record(newer, gitOutput(t, store, "rev-parse", newer+"^{tree}"), func(string, string) error { return ErrSnapshotStorageLimit }); !errors.Is(err, ErrSnapshotStorageLimit) {
		t.Fatal(err)
	}
	if present, refErr := s.e.refExists(ctx, store, snapshotInflightHeadRef); refErr != nil || present {
		t.Fatalf("pending head after refusal: %v, %v", present, refErr)
	}
	if err = s.e.RestoreWorkerGit(ctx, run, g, func(context.Context, domain.RunID, string, string) error {
		t.Fatal("replayed an older snapshot over a newer commit")
		return nil
	}); err == nil {
		t.Fatal("accepted stale published files")
	}
	setHead(head)
	recoverGit := func() error { return s.e.RestoreWorkerGit(ctx, run, g, apply) }
	gitOutput(t, store, "update-ref", "-d", snapshotPublishedHeadRef)
	if err = recoverGit(); err == nil {
		t.Fatal("accepted files without a recorded head")
	}
	if err = record(head, tree, nil); err != nil {
		t.Fatal(err)
	}
	if err = s.e.RestoreWorkerGit(ctx, run, g, func(context.Context, domain.RunID, string, string) error { return nil }); err == nil {
		t.Fatal("accepted missing working files")
	}
	g.drop = true
	if err = recoverGit(); err == nil {
		t.Fatal("accepted missing carried refs and stashes")
	}
	g.drop = false
	for i := 0; i < 2; i++ {
		if err = recoverGit(); err != nil {
			t.Fatal(err)
		}
		stage, stageErr := g.StageCommit(ctx, string(key))
		if stageErr != nil || stage.Head != head || stage.Tree != tree || stage.Index != gitOutput(t, dir, "rev-parse", "HEAD^{tree}") {
			t.Fatalf("stage: %+v, %v", stage, stageErr)
		}
		l, listErr := g.Carry(ctx, string(key))
		if listErr != nil || !slices.Equal(l.Stashes, []string{s.stashNew, s.stashOld}) {
			t.Fatalf("stashes %v, %v", l.Stashes, listErr)
		}
		refs := carriedRefs(t, dir)
		if refs["staged"] != meta.Staged || refs["worktrees/wt"] != s.worktree || gitOutput(t, dir, "rev-parse", "refs/tags/annotated") != s.annotated {
			t.Fatalf("carried refs %v", refs)
		}
	}
	g.changeIndex = true
	if err = recoverGit(); err == nil {
		t.Fatal("accepted a changed index after carry installation")
	}
	g.changeIndex = false
	gitOutput(t, dir, "reset", "--quiet", "HEAD", "--", "staged.txt")
	gitOutput(t, dir, "switch", "--quiet", "-c", "elsewhere")
	if err = recoverGit(); err == nil {
		t.Fatal("accepted a different working branch")
	}
	gitOutput(t, dir, "switch", "--quiet", meta.Branch)
	wrong := *run
	wrong.WorkspaceID = "different"
	if err = s.e.RestoreWorkerGit(ctx, &wrong, g, apply); err == nil {
		t.Fatal("accepted a different workspace")
	}
	gitOutput(t, store, "update-ref", "-d", snapshotPublishedRef)
	if err = recoverGit(); err == nil {
		t.Fatal("accepted unpublished files")
	}
	gitOutput(t, store, "update-ref", snapshotPublishedRef, tree)
	if err = os.Remove(filepath.Join(carryDir(savedRepo(s.repo, key), key), carryLatest)); err != nil {
		t.Fatal(err)
	}
	if err = recoverGit(); err == nil {
		t.Fatal("accepted an absent carry")
	}

	// The commit and its tree remain readable when a required blob is lost.
	missing := filepath.Join(t.TempDir(), "file")
	writeCarryFile(t, missing, "only on the lost worker")
	blob := gitOutput(t, store, "hash-object", "-w", missing)
	gitOutput(t, store, "read-tree", "--empty")
	gitOutput(t, store, "update-index", "--add", "--cacheinfo", "100644", blob, "file")
	broken := gitOutput(t, store, "write-tree")
	commit := gitOutput(t, store, append(strings.Fields(testAuthor), "commit-tree", broken, "-p", head, "-m", "unavailable file")...)
	gitOutput(t, store, "update-ref", "refs/heads/"+meta.Branch, commit)
	if err = recordVMHead(key, store, commit); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(store, "objects", blob[:2], blob[2:])); err != nil {
		t.Fatal(err)
	}
	if got, err = s.e.PrepareWorkerGit(ctx, run, g); err == nil || got != "" {
		t.Fatalf("accepted incomplete commit: %s, %v", got, err)
	}
}

// A machine lost in the middle of work leaves nothing but the last save of
// its running session: staged, unstaged and untracked files and stashes
// come back from it, and what was changed since does not.
func TestRecoverFromTheLastSaveOfARunningSession(t *testing.T) {
	ctx := t.Context()
	s := newCarriedSession(t)
	leaveUncommitted(t, s.checkout)
	writeCarryFile(t, filepath.Join(s.checkout, "untracked.txt"), "never added")
	const key domain.RunID = "run1"
	run := capturedRun(s)
	live := artifact.Capture{Run: key, Generation: run.VMGeneration, Wake: 1, At: time.Unix(1_700_000_000, 0), Live: true}
	if _, err := s.e.CaptureWork(ctx, run, live); err == nil {
		t.Fatal("a running session's copy was taken for the proof a removal needs")
	}
	staged := gitOutput(t, s.checkout, "write-tree")
	tree, head, _, err := s.e.StageCommit(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.e.SaveRunning(ctx, run, live, noState); err != nil {
		t.Fatal(err)
	}
	// Work after the save, which only the lost machine had.
	writeCarryFile(t, filepath.Join(s.checkout, "untracked.txt"), "changed since")
	meta, err := s.e.readRunMeta(key)
	if err != nil {
		t.Fatal(err)
	}
	meta.VM = true
	if err = s.e.writeRunMeta(key, meta); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(s.checkout, s.checkout+".lost"); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(t.TempDir(), "replacement")
	gitOutput(t, t.TempDir(), "clone", "-q", "-b", "main", "--no-local", "--single-branch", "--no-tags", s.repo, dir)
	g := &recoveryCheckout{t: t, dir: dir}
	got, err := s.e.PrepareWorkerGit(ctx, run, g)
	if err != nil || got != head {
		t.Fatalf("prepare: %q, %v; want %s", got, err, head)
	}
	gitOutput(t, dir, "switch", "-q", "-c", meta.Branch, got)
	if err = s.e.RestoreWorkerGit(ctx, run, g, func(_ context.Context, _ domain.RunID, at, files string) error {
		tmp := filepath.Join(t.TempDir(), "index")
		g.git(tmp, nil, "read-tree", at)
		g.git(tmp, nil, "read-tree", "--reset", "-u", files)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if stage, _ := g.StageCommit(ctx, string(key)); stage.Head != head || stage.Tree != tree {
		t.Fatalf("restored %+v; want tree %s at %s", stage, tree, head)
	}
	if data, readErr := os.ReadFile(filepath.Join(dir, "untracked.txt")); readErr != nil || string(data) != "never added" {
		t.Fatalf("the untracked file came back as %q, %v", data, readErr)
	}
	if l, _ := g.Carry(ctx, string(key)); !slices.Equal(l.Stashes, []string{s.stashNew, s.stashOld}) {
		t.Fatalf("stashes %v", l.Stashes)
	}
	if refs := carriedRefs(t, dir); refs["staged"] != staged {
		t.Fatalf("what was staged came back as %q; want %s", refs["staged"], staged)
	}

	// Nothing says whether files the watch recorded are older or newer: the
	// save stands.
	store, err := s.e.snapshotStorePath(key)
	if err != nil {
		t.Fatal(err)
	}
	gitOutput(t, store, "fetch", "-q", s.checkout+".lost", head+":refs/heads/"+meta.Branch)
	if err = recordVMHead(key, store, head); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, store, "update-ref", snapshotPublishedRef, gitOutput(t, store, "rev-parse", head+"^{tree}"))
	gitOutput(t, store, "update-ref", snapshotPublishedHeadRef, head)
	if w, workErr := s.e.workerWork(ctx, run); workErr != nil || w.tree != tree {
		t.Fatalf("with files the watch recorded: tree %s, %v; want the save's %s", w.tree, workErr, tree)
	}
	// A sandbox of a later generation has no save of its own yet.
	later := *run
	later.VMGeneration++
	if _, savedErr := s.e.savedWork(ctx, &later); !errors.Is(savedErr, fs.ErrNotExist) {
		t.Fatalf("the save of an earlier generation = %v; want none", savedErr)
	}
}

// noState is a save that names no state disk.
var noState = SavedState{Keep: func(...artifact.Digest) error { return nil }}

// The last save that holds all of a session's work, and the state disk it
// goes with, stand until another holds all of it. One that left work out is
// kept beside it, and one that failed changes nothing.
func TestOnlyAWholeSaveReplacesTheLastWholeOne(t *testing.T) {
	ctx := t.Context()
	s := newCarriedSession(t)
	run := capturedRun(s)
	var kept []artifact.Digest
	save := func(n byte) ([]string, error) {
		return s.e.SaveRunning(ctx, run, artifact.Capture{Run: run.ID, Generation: run.VMGeneration, Wake: 1, At: time.Unix(1_700_000_000+int64(n), 0), Live: true},
			SavedState{Point: artifact.Digest{n}, Keep: func(points ...artifact.Digest) error {
				kept = points
				return nil
			}})
	}
	archive := savedRepo(s.repo, run.ID)
	work := func() string {
		t.Helper()
		digest, _, err := savedCapture(archive, run)
		if err != nil {
			t.Fatal(err)
		}
		m, err := s.e.verifiedCapture(ctx, run.ID, archive, digest)
		if err != nil {
			t.Fatal(err)
		}
		return runCheckoutGit(t, archive, "cat-file", "-p", m.Tree+":work.txt")
	}
	stands := func(when string, last byte, text string, want ...artifact.Digest) {
		t.Helper()
		at, err := s.e.LastSave(ctx, run)
		if err != nil || last == 0 && !at.IsZero() || last != 0 && !at.Equal(time.Unix(1_700_000_000+int64(last), 0)) {
			t.Fatalf("%s: last saved %v, %v; want that of save %d", when, at, err, last)
		}
		if got := work(); got != text {
			t.Fatalf("%s: the work is %q; want %q", when, got, text)
		}
		if state, stateErr := s.e.SavedState(run); stateErr != nil || state != want[0] {
			t.Fatalf("%s: it goes with the state disk %v, %v; want %v", when, state, stateErr, want[0])
		}
		if !slices.Equal(kept, want) {
			t.Fatalf("%s: the state disks kept are %v; want %v", when, kept, want)
		}
	}
	g := &recoveryCheckout{t: t, dir: s.checkout}
	partly := func(n byte, text string) {
		t.Helper()
		writeCarryFile(t, filepath.Join(s.checkout, "work.txt"), text)
		if left, err := save(n); err != nil || len(left) == 0 {
			t.Fatalf("a save with a conflicted index left out %v, %v; want what is staged", left, err)
		}
	}

	s.conflict(t)
	partly(1, "one")
	stands("with nothing whole", 0, "one", artifact.Digest{1})
	g.git("", nil, "read-tree", "HEAD")
	writeCarryFile(t, filepath.Join(s.checkout, "work.txt"), "two")
	if left, err := save(2); err != nil || len(left) != 0 {
		t.Fatalf("a whole save left out %v, %v", left, err)
	}
	stands("saved whole", 2, "two", artifact.Digest{2})
	s.conflict(t)
	partly(3, "three")
	stands("saved in part", 2, "two", artifact.Digest{2}, artifact.Digest{3})
	t.Run("whole save temporarily unavailable", func(t *testing.T) {
		dir := captureDir(archive, run.ID)
		digest, err := os.ReadFile(filepath.Join(dir, carryLatest))
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, string(digest)+".json")
		away := filepath.Join(t.TempDir(), "manifest")
		if err := os.Rename(path, away); err != nil {
			t.Fatal(err)
		}
		if _, err := save(4); err == nil {
			t.Error("a save went ahead without reading the last whole save")
		}
		if err := os.Rename(away, path); err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(kept, artifact.Digest{2}) {
			t.Errorf("disks kept after the failed save = %v; want the whole save kept", kept)
		}
	})
	partly(4, "four")
	stands("saved in part again", 2, "two", artifact.Digest{2}, artifact.Digest{4})
	g.git("", nil, "read-tree", "HEAD")
	runCheckoutGit(t, s.repo, "config", boundKey, "1")
	writeCarryFile(t, filepath.Join(s.checkout, "work.txt"), "five")
	if _, err := save(5); err == nil {
		t.Fatal("a save over the workspace's limit was kept")
	}
	stands("not saved", 2, "two", artifact.Digest{2}, artifact.Digest{4})
	runCheckoutGit(t, s.repo, "config", "--unset", boundKey)
	if left, err := save(6); err != nil || len(left) != 0 {
		t.Fatalf("a whole save left out %v, %v", left, err)
	}
	stands("saved whole again", 6, "five", artifact.Digest{6})
}

// A session whose machine is gone gets its last save on its branch, with
// the git work that was saved with it, also where that save left work out,
// where a later listing of its git work is current, and where the record of
// its checkout is gone. A branch that went on meanwhile stays, and the
// answer says where the save is.
func TestTheLastSaveIsPublishedWithItsOwnGitWork(t *testing.T) {
	for _, moved := range []bool{false, true} {
		t.Run(fmt.Sprint("branch moved ", moved), func(t *testing.T) {
			ctx := t.Context()
			s := newCarriedSession(t)
			run := capturedRun(s)
			writeCarryFile(t, filepath.Join(s.checkout, "work.txt"), "saved")
			g := &recoveryCheckout{t: t, dir: s.checkout}
			id := g.git("", strings.NewReader("theirs"), "hash-object", "-w", "--stdin")
			g.git("", strings.NewReader("100644 "+id+" 2\tconflicted.txt\n100644 "+id+" 3\tconflicted.txt\n"), "update-index", "--index-info")
			state := noState
			state.Conversation = "conversation-a"
			c := artifact.Capture{Run: run.ID, Generation: run.VMGeneration, Wake: 1, At: time.Unix(1_700_000_000, 0), Live: true}
			if left, err := s.e.SaveRunning(ctx, run, c, state); err != nil || len(left) == 0 {
				t.Fatalf("the save left out %v, %v; want what is staged", left, err)
			}
			saved, err := s.e.LastSaved(run)
			if err != nil || saved.Digest == "" || saved.Conversation != "conversation-a" || len(saved.LeftOut) == 0 {
				t.Fatalf("the last save is %+v, %v", saved, err)
			}
			archive := savedRepo(s.repo, run.ID)
			m, err := readCapture(archive, run.ID, saved.Digest)
			if err != nil {
				t.Fatal(err)
			}
			if err = writeDurable(filepath.Join(carryDir(archive, run.ID), carryLatest), []byte(strings.Repeat("ab", 32))); err != nil {
				t.Fatal(err)
			}
			meta, err := s.e.runMetaPath(run.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err = os.Remove(meta); err != nil {
				t.Fatal(err)
			}
			branch, tip := "refs/heads/"+run.Branch, ""
			if moved {
				head := runCheckoutGit(t, s.repo, "rev-parse", branch)
				tip = runCheckoutGit(t, s.repo, append(strings.Fields(testAuthor), "commit-tree", head+"^{tree}", "-p", head, "-m", "pushed since")...)
				runCheckoutGit(t, s.repo, "update-ref", branch, tip)
			}
			for range 2 {
				got, publishErr := s.e.PublishSaved(ctx, run, saved.Digest, "saved work", domain.GitIdentity{Name: "Ada", Email: "ada@example.test"}, nil)
				if publishErr != nil {
					t.Fatal(publishErr)
				}
				want := PublishedSave{Commit: got.Commit}
				if moved {
					want.Beside = carriedRoot + m.Carry[:12] + "/HEAD"
				} else {
					tip = got.Commit
				}
				if now := runCheckoutGit(t, s.repo, "rev-parse", branch); got != want || now != tip {
					t.Fatalf("published %+v with the branch at %s; want %+v and %s", got, now, want, tip)
				}
				if text := runCheckoutGit(t, archive, "show", got.Commit+":work.txt"); text != "saved" {
					t.Fatalf("the commit has %q; want what was saved", text)
				}
			}
			if carry, _, digest, carryErr := s.e.latestCarry(ctx, run.ID, s.repo); carryErr != nil || digest != m.Carry || len(carry.Stashes) == 0 {
				t.Fatalf("the next checkout gets %s, %v with %d stashes; want what was saved with the files", digest, carryErr, len(carry.Stashes))
			}
		})
	}
}

// A save that made its git work current and nothing after it leaves the
// save before it whole, also after another save fails.
func TestTheNewestFinishedSaveStaysWhole(t *testing.T) {
	ctx := t.Context()
	s := newCarriedSession(t)
	run := capturedRun(s)
	archive := savedRepo(s.repo, run.ID)
	at := func(n int64) artifact.Capture {
		return artifact.Capture{Run: run.ID, Generation: run.VMGeneration, Wake: 1, At: time.Unix(1_700_000_000+n, 0), Live: true}
	}
	if _, err := s.e.SaveRunning(ctx, run, at(0), noState); err != nil {
		t.Fatal(err)
	}
	finished, err := os.ReadFile(filepath.Join(captureDir(archive, run.ID), carryLatest))
	if err != nil {
		t.Fatal(err)
	}
	meta, err := s.e.readRunMeta(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	second := at(1)
	second.At = second.At.UTC()
	_, carry, err := s.e.carryCheckout(ctx, run.ID, meta, s.repo, &second, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = writeDurable(filepath.Join(carryDir(archive, run.ID), carryLatest), []byte(carry.Digest)); err != nil {
		t.Fatal(err)
	}
	// The next one ends as it lists the git work, once it dropped what no
	// save needs.
	writeCarryFile(t, filepath.Join(s.checkout, "work"), "another change")
	runCheckoutGit(t, s.repo, "config", boundKey, "1")
	runCheckoutGit(t, s.checkout, append(strings.Fields(testAuthor), "stash", "push", "--quiet", "-m", "newest")...)
	if _, _, err = s.e.captureCheckout(ctx, run.ID, run.WorkspaceID, []domain.RunID{run.ID}, at(2), &noState, nil); err == nil {
		t.Fatal("a save over the workspace's limit was kept")
	}
	if _, err = s.e.verifiedCapture(ctx, run.ID, archive, string(finished)); err != nil {
		t.Fatal(err)
	}
}

// The archive of a session that is saved again and again stays about the
// size of its newest save, which is whole.
func TestASessionsArchiveHoldsItsNewestSave(t *testing.T) {
	ctx := t.Context()
	s := newCarriedSession(t)
	run := capturedRun(s)
	archive := savedRepo(s.repo, run.ID)
	const size = 256 << 10
	content := make([]byte, size)
	save := func(n int) error {
		t.Helper()
		if _, err := rand.Read(content); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(s.checkout, "large.bin"), content, 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := s.e.SaveRunning(ctx, run, artifact.Capture{Run: run.ID, Generation: run.VMGeneration, Wake: 1, At: time.Unix(1_700_000_000+int64(n), 0), Live: true}, noState)
		return err
	}
	const saves = 2*compactPacks + 2
	for n := range saves {
		if err := save(n); err != nil {
			t.Fatal(err)
		}
	}
	packs, held, err := archiveSize(archive)
	if err != nil || packs > 2*compactPacks || held > 2*compactPacks*size {
		t.Fatalf("after %d saves of %d bytes the archive holds %d in %d packs, %v", saves, size, held, packs, err)
	}
	latest, err := os.ReadFile(filepath.Join(captureDir(archive, run.ID), carryLatest))
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.e.verifiedCapture(ctx, run.ID, archive, string(latest))
	if err != nil {
		t.Fatal(err)
	}
	if got := runCheckoutGit(t, archive, "cat-file", "-s", m.Tree+":large.bin"); got != strconv.Itoa(size) {
		t.Fatalf("the newest save's file has %s bytes; want %d", got, size)
	}
	if l := s.stashNew; runCheckoutGit(t, archive, "cat-file", "-t", l) != "commit" {
		t.Fatalf("the archive lacks the stash %s", l)
	}

	// What a save that failed left is dropped before the size is judged.
	runCheckoutGit(t, s.repo, "config", boundKey, strconv.Itoa(2*size))
	leftover := filepath.Join(t.TempDir(), "leftover")
	for n := range 8 {
		if _, err = rand.Read(content); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(leftover, content, 0o644); err != nil {
			t.Fatal(err)
		}
		id := runCheckoutGit(t, archive, "hash-object", "-w", leftover)
		g := recoveryCheckout{t: t, dir: archive}
		g.git("", strings.NewReader(id+"\n"), "pack-objects", "--quiet", "--window=0", filepath.Join(archive, "objects", "pack", "pack"))
		runCheckoutGit(t, archive, "update-ref", carryPrefix(run.ID)+strings.Repeat("ab", 32)+"/"+strconv.Itoa(n), id)
	}
	runCheckoutGit(t, archive, "prune-packed")
	if _, held, err = archiveSize(archive); err != nil || held < 6*size {
		t.Fatalf("the leftovers make the archive %d bytes, %v; want over twice the limit", held, err)
	}
	tmp := filepath.Join(archive, "objects", "pack", "tmp_pack_left")
	if err = os.WriteFile(tmp, make([]byte, 5*size), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = save(saves); err != nil {
		t.Fatalf("a save after one that failed = %v", err)
	}
	if _, err = os.Stat(tmp); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("temporary pack after compaction: %v", err)
	}
	if latest, err = os.ReadFile(filepath.Join(captureDir(archive, run.ID), carryLatest)); err != nil {
		t.Fatal(err)
	}

	// Over twice what one pack may hold, it takes no save and keeps the last.
	runCheckoutGit(t, s.repo, "config", boundKey, strconv.Itoa(size/4))
	if err = save(saves + 1); !errors.Is(err, ErrSnapshotStorageLimit) {
		t.Fatalf("a save over the limit = %v; want ErrSnapshotStorageLimit", err)
	}
	if _, err = s.e.verifiedCapture(ctx, run.ID, archive, string(latest)); err != nil {
		t.Fatal(err)
	}
}

func TestCompactedSaveOutlivesEvidence(t *testing.T) {
	ctx := t.Context()
	s := newCarriedSession(t)
	run := capturedRun(s)
	archive := savedRepo(s.repo, run.ID)
	c := artifact.Capture{Run: run.ID, Generation: run.VMGeneration, Wake: 1, At: time.Unix(1_700_000_000, 0), Live: true}
	save := func() {
		t.Helper()
		c.At = c.At.Add(time.Minute)
		if left, err := s.e.SaveRunning(ctx, run, c, noState); err != nil || len(left) != 0 {
			t.Fatalf("save left out %v: %v", left, err)
		}
	}
	for n := range compactPacks {
		if err := os.WriteFile(filepath.Join(s.checkout, "pending"), []byte(strconv.Itoa(n)), 0o644); err != nil {
			t.Fatal(err)
		}
		save()
		packs, _, err := archiveSize(archive)
		if err != nil {
			t.Fatal(err)
		}
		if packs >= compactPacks {
			break
		}
		if n+1 == compactPacks {
			t.Fatalf("only %d packs before compaction", packs)
		}
	}
	if _, err := s.e.CaptureEvidence(ctx, run.ID, "p1"); err != nil {
		t.Fatal(err)
	}
	save()
	if err := s.e.RemoveEvidence(ctx, run.WorkspaceID, "p1"); err != nil {
		t.Fatal(err)
	}
	if err := s.e.pruneEvidence(ctx, run.WorkspaceID); err != nil {
		t.Fatal(err)
	}
	latest, err := os.ReadFile(filepath.Join(captureDir(archive, run.ID), carryLatest))
	if err != nil {
		t.Fatal(err)
	}
	held := map[string]bool{}
	if err := ownObjects(ctx, "git", filepath.Join(archive, "objects"), []string{s.base}, held); err != nil {
		t.Fatal(err)
	}
	if held[s.base] {
		t.Fatal("the archive copied the workspace's history")
	}
	if _, err := s.e.verifiedCapture(ctx, run.ID, archive, string(latest)); err != nil {
		t.Fatal(err)
	}
}

func TestRecoveryDoesNotPairPublishedFilesWithASavedDisk(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := startSaving(t)
	key := s.run.ID
	s.mustSave(t, 1, false)
	_, saved, err := savedCapture(s.archive, s.run)
	if err != nil {
		t.Fatal(err)
	}
	writeCarryFile(t, filepath.Join(s.checkout, "work.txt"), "after the save")
	tree, head, _, err := s.e.StageCommit(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, carry, _, carryErr := s.e.carryUncarried(ctx, key, nil); carryErr != nil || carry == nil {
		t.Fatalf("carry at close: %v, %v", carry, carryErr)
	}
	meta, err := s.e.readRunMeta(key)
	if err != nil {
		t.Fatal(err)
	}
	meta.VM = true
	if err = s.e.writeRunMeta(key, meta); err != nil {
		t.Fatal(err)
	}
	store, err := s.e.snapshotStorePath(key)
	if err != nil {
		t.Fatal(err)
	}
	gitOutput(t, store, "fetch", "-q", s.checkout, "HEAD:refs/heads/"+meta.Branch)
	if err = recordVMHead(key, store, head); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, store, "update-ref", snapshotPublishedRef, tree)
	gitOutput(t, store, "update-ref", snapshotPublishedHeadRef, head)
	if disk, readErr := s.e.SavedState(s.run); readErr != nil || disk != saved.State || disk == (artifact.Digest{}) {
		t.Fatalf("saved disk: %v, %v", disk, readErr)
	}
	if published, readErr := s.e.publishedWork(ctx, s.run); readErr != nil || published.tree == saved.Tree {
		t.Fatalf("expected different published files: %s, %v", published.tree, readErr)
	}
	if err = os.Remove(filepath.Join(carryDir(s.archive, key), saved.Carry+".json")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if work, readErr := s.e.workerWork(ctx, s.run); !errors.Is(readErr, fs.ErrNotExist) {
		t.Fatalf("missing carry for saved tree %s: got tree %s, %v", saved.Tree, work.tree, readErr)
	}
	later := *s.run
	later.VMGeneration++
	if disk, readErr := s.e.SavedState(&later); readErr != nil || disk != (artifact.Digest{}) {
		t.Fatalf("disk without a save: %v, %v", disk, readErr)
	}
	if work, readErr := s.e.workerWork(ctx, &later); readErr != nil || work.tree != tree {
		t.Fatalf("without a save: %s, %v", work.tree, readErr)
	}
}
