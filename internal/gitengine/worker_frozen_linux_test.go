package gitengine

import (
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestRecoverFrozenGitOnAFreshCheckout(t *testing.T) {
	s := newCarriedSession(t)
	ctx, run := t.Context(), capturedRun(s)
	earlier := mustCapture(t, s.e, run, 1)
	leaveUncommitted(t, s.checkout)
	tree, head, staged, err := s.e.StageCommit(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	proofs, _, err := s.e.CaptureWorkMeasured(ctx, run, captureAt(run, 2))
	if err != nil {
		t.Fatal(err)
	}
	meta, err := s.e.readRunMeta(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	meta.VM = true
	if err = s.e.writeRunMeta(run.ID, meta); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(s.checkout, s.checkout+".unavailable"); err != nil {
		t.Fatal(err)
	}
	gitOutput(t, s.repo, "update-ref", "-d", "refs/heads/"+s.branch)
	dir := filepath.Join(t.TempDir(), "replacement")
	gitOutput(t, t.TempDir(), "clone", "-q", "-b", "main", "--no-local", "--single-branch", "--no-tags", s.repo, dir)
	g := &recoveryCheckout{t: t, dir: dir}
	apply := func(_ context.Context, id domain.RunID, at, files string) error {
		if id != run.ID || at != head || files != tree {
			return fmt.Errorf("apply %s at %s with files %s", id, at, files)
		}
		tmp := filepath.Join(t.TempDir(), "index")
		g.git(tmp, nil, "read-tree", at)
		g.git(tmp, nil, "read-tree", "--reset", "-u", files)
		return nil
	}
	refuse := func(pair []artifact.Receipt) {
		t.Helper()
		if got, prepErr := s.e.PrepareFrozenGit(ctx, run, pair, g); prepErr == nil || got != "" {
			t.Fatalf("prepared %q with invalid receipts: %v", got, prepErr)
		}
		if restoreErr := s.e.RestoreFrozenGit(ctx, run, pair, g, apply); restoreErr == nil {
			t.Fatal("restored with invalid receipts")
		}
	}
	refuse(earlier)
	refuse(proofs[:1])
	refuse([]artifact.Receipt{proofs[0], earlier[1]})
	other := slices.Clone(proofs)
	other[0].Wake++
	other[1].Wake++
	refuse(other)
	if err = s.e.VerifyFrozenGit(ctx, run, proofs); err != nil {
		t.Fatal(err)
	}
	changed := *run
	changed.WorkingBranch = "other"
	if err = s.e.VerifyFrozenGit(ctx, &changed, proofs); err == nil {
		t.Fatal("accepted a different replacement branch")
	}
	got, err := s.e.PrepareFrozenGit(ctx, run, proofs, g)
	if err != nil || got != head {
		t.Fatalf("prepared %q, want %q: %v", got, head, err)
	}
	gitOutput(t, dir, "switch", "-q", "-c", s.branch, got)
	for range 2 {
		if err = s.e.RestoreFrozenGit(ctx, run, proofs, g, apply); err != nil {
			t.Fatal(err)
		}
		if !g.holds(tree) || g.git("", nil, "rev-parse", "HEAD") != head {
			t.Fatal("the captured files or HEAD changed")
		}
		refs := carriedRefs(t, dir)
		if refs["staged"] != staged.Tree || refs["worktrees/wt"] != s.worktree || refs["operations/0/rebase-merge/orig-head"] != s.side {
			t.Fatalf("carried refs: %v", refs)
		}
		for ref, want := range map[string]string{
			"refs/heads/side": s.side, "refs/tags/annotated": s.annotated, "refs/notes/commits": s.note,
			"stash@{0}": s.stashNew, "stash@{1}": s.stashOld,
		} {
			if id := g.git("", nil, "rev-parse", ref); id != want {
				t.Fatalf("%s = %s, want %s", ref, id, want)
			}
		}
	}
	pin := capturePrefix(run.ID) + hex.EncodeToString(proofs[0].Manifest[:]) + captureTree
	gitOutput(t, savedRepo(s.repo, run.ID), "update-ref", pin, s.base+"^{tree}")
	refuse(proofs)
}

func TestFrozenGitDoesNotSelectARunningSave(t *testing.T) {
	s := newProofSession(t)
	ctx, run := t.Context(), capturedRun(s)
	live := captureAt(run, 1)
	live.Live, live.Clean = true, false
	pair, _, err := s.e.captureCheckout(ctx, run.ID, run.WorkspaceID, []domain.RunID{run.ID}, live, &noState, nil)
	if err != nil {
		t.Fatal(err)
	}
	meta, err := s.e.readRunMeta(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	meta.VM = true
	if err = s.e.writeRunMeta(run.ID, meta); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "replacement")
	gitOutput(t, t.TempDir(), "clone", "-q", "-b", "main", "--no-local", "--single-branch", "--no-tags", s.repo, dir)
	g := &recoveryCheckout{t: t, dir: dir}
	head, err := s.e.PrepareWorkerGit(ctx, run, g)
	if err != nil {
		t.Fatalf("expected a usable running save: %v", err)
	}
	gitOutput(t, dir, "switch", "-q", "-c", s.branch, head)
	apply := func(context.Context, domain.RunID, string, string) error {
		t.Fatal("applied a running save")
		return nil
	}
	for _, receipts := range [][]artifact.Receipt{nil, pair} {
		if got, prepErr := s.e.PrepareFrozenGit(ctx, run, receipts, g); prepErr == nil || got != "" {
			t.Fatalf("prepared %q from the live save: %v", got, prepErr)
		}
		if err = s.e.RestoreFrozenGit(ctx, run, receipts, g, apply); err == nil {
			t.Fatal("the live save was accepted as frozen")
		}
	}
}

func TestFrozenGitChecksTheCheckoutBeforeStaging(t *testing.T) {
	for _, mode := range []string{"topic", "detached"} {
		t.Run(mode, func(t *testing.T) {
			s := newProofSession(t)
			run := capturedRun(s)
			if mode == "topic" {
				runCheckoutGit(t, s.checkout, "switch", "-c", "topic")
			} else {
				runCheckoutGit(t, s.checkout, "switch", "--detach")
			}
			pair := mustCapture(t, s.e, run, 1)
			meta, err := s.e.readRunMeta(run.ID)
			if err != nil {
				t.Fatal(err)
			}
			meta.VM = true
			if err = s.e.writeRunMeta(run.ID, meta); err != nil {
				t.Fatal(err)
			}
			if err = s.e.VerifyCaptured(t.Context(), run, pair); err != nil {
				t.Fatal(err)
			}
			if err = s.e.VerifyFrozenGit(t.Context(), run, pair); err == nil {
				t.Fatal("accepted a different checkout head for staging")
			}
		})
	}
}
