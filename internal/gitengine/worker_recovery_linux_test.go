package gitengine

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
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
	_, carry, err := s.e.carryCheckout(ctx, key, meta, s.repo, nil)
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
	gitOutput(t, store, "update-ref", snapshotPublishedRef, tree)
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
	recoverGit := func() error { return s.e.RestoreWorkerGit(ctx, run, g, apply) }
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
