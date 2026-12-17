package gitengine

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSavedBranchesSurviveCleanupPrivately(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "preview", "")
	if err != nil {
		t.Fatal(err)
	}
	first := commitRandom(t, checkout, "preview", 64)
	if _, err = e.PublishRunBranch(ctx, "run1"); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "switch", "--orphan", "images/preview")
	asset := commitRandom(t, checkout, "diagram", 512)
	runCheckoutGit(t, checkout, "switch", "-c", "next", "origin/main")
	latest := commitRandom(t, checkout, "ports", 64)
	if err = endCheckout(t, e, ctx, "run1"); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(checkout); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("checkout was not removed: %v", err)
	}
	runCheckoutGit(t, repo, "reflog", "expire", "--expire=now", "--all")
	runCheckoutGit(t, repo, "gc", "--prune=now")
	if got := runCheckoutGit(t, repo, "rev-parse", branch); got != latest {
		t.Fatalf("workspace branch = %s, want %s", got, latest)
	}
	other, _, err := e.CreateRunCheckout(ctx, "ws1", "run2", "main", "other", "")
	if err != nil {
		t.Fatal(err)
	}
	if e.hasObject(ctx, repo, asset) || e.hasObject(ctx, other, asset) {
		t.Fatal("private asset leaked to workspace or another checkout")
	}
	want := SavedBranch{"images/preview", asset}
	saved, err := e.SavedBranches(ctx, "ws1", "run1")
	if err != nil || len(saved) != 2 || !slices.Contains(saved, want) || !slices.Contains(saved, SavedBranch{branch, first}) {
		t.Fatalf("saved = %+v, %v; want orphan and earlier tip", saved, err)
	}
	if err = e.RestoreBranch(ctx, "ws1", "run2", want, "public"); !errors.Is(err, ErrSavedBranchNotFound) {
		t.Fatalf("restoring another session's commit: %v", err)
	}
	if err = e.RestoreBranch(ctx, "ws1", "run1", SavedBranch{branch, asset}, "public"); !errors.Is(err, ErrSavedBranchNotFound) {
		t.Fatalf("restoring a mismatched branch and commit: %v", err)
	}
	if err = e.RestoreBranch(ctx, "ws1", "run1", want, branch); !errors.Is(err, ErrBranchName) || e.hasObject(ctx, repo, asset) {
		t.Fatalf("restoring over existing branch: %v", err)
	}
	if err = e.RestoreBranch(ctx, "ws1", "run1", want, "recover/asset"); err != nil {
		t.Fatal(err)
	}
	if got := runCheckoutGit(t, repo, "rev-parse", "recover/asset"); got != asset || e.hasObject(ctx, repo, first) {
		t.Fatalf("restore exposed more than the selected tip or restored %s, want %s", got, asset)
	}
	if err = e.RestoreBranch(ctx, "ws1", "run1", SavedBranch{branch, first}, "recover/first"); err != nil {
		t.Fatal(err)
	}
	if got := runCheckoutGit(t, repo, "log", "--format=%s", "recover/first"); got != "preview\ninitial" {
		t.Fatalf("restored history = %q", got)
	}
}

func TestSavedBranchesOverBoundKeepCheckoutAndStash(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "preview", "")
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, repo, "config", "receive.maxInputSize", "20000")
	runCheckoutGit(t, checkout, "switch", "-c", "side")
	tip := commitRandom(t, checkout, "big", 100000)
	runCheckoutGit(t, checkout, "switch", branch)
	runCheckoutGit(t, checkout, "rm", "file.txt")
	runCheckoutGit(t, checkout, append(strings.Fields(testAuthor), "stash")...)
	if err = endCheckout(t, e, ctx, "run1"); !errors.Is(err, ErrCheckoutKept) || !strings.Contains(err.Error(), "20000") {
		t.Fatalf("over bound = %v, expected kept checkout and limit", err)
	}
	if got, listErr := e.SavedBranches(ctx, "ws1", "run1"); listErr != nil || len(got) != 0 {
		t.Fatalf("refused save = %+v, %v", got, listErr)
	}
	if _, err = os.Stat(filepath.Join(checkout, ".git")); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, repo, "config", "receive.maxInputSize", "1m")
	if err = endCheckout(t, e, ctx, "run1"); !errors.Is(err, ErrCheckoutKept) || !strings.Contains(err.Error(), "a stash") || strings.Contains(err.Error(), "local branch") {
		t.Fatalf("after raising the bound = %v, expected only the stash", err)
	}
	if got, listErr := e.SavedBranches(ctx, "ws1", "run1"); listErr != nil || len(got) != 1 || got[0].Commit != tip {
		t.Fatalf("retry = %+v, %v", got, listErr)
	}
}

func TestSavedBranchesKeepEarlierTipAcrossResumes(t *testing.T) {
	e, _, _ := boundEngine(t)
	ctx := t.Context()
	checkout, branch, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "preview", "")
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "switch", "-c", "draft")
	first := commitRandom(t, checkout, "first", 64)
	runCheckoutGit(t, checkout, "switch", branch)
	if err = e.CheckUncarried(ctx, "run1"); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "switch", "-C", "draft", branch)
	second := commitRandom(t, checkout, "second", 64)
	runCheckoutGit(t, checkout, "switch", branch)
	if err = endCheckout(t, e, ctx, "run1"); err != nil {
		t.Fatal(err)
	}
	got, err := e.SavedBranches(ctx, "ws1", "run1")
	if err != nil || len(got) != 2 || !slices.Contains(got, SavedBranch{"draft", first}) || !slices.Contains(got, SavedBranch{"draft", second}) {
		t.Fatalf("saved tips after rewrite = %+v, %v", got, err)
	}
}

func TestSavedBranchesRejectNonCommit(t *testing.T) {
	e, _, _ := boundEngine(t)
	ctx := t.Context()
	checkout, _, err := e.CreateRunCheckout(ctx, "ws1", "run1", "main", "preview", "")
	if err != nil {
		t.Fatal(err)
	}
	blob := runCheckoutGit(t, checkout, "rev-parse", "HEAD:file.txt")
	if err = os.WriteFile(filepath.Join(checkout, ".git", "refs", "heads", "bad"), []byte(blob+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = e.CheckUncarried(ctx, "run1"); err == nil {
		t.Fatal("accepted a blob as a saved branch")
	}
	if err = e.RemoveRunCheckout(ctx, "run1"); !errors.Is(err, ErrCheckoutKept) {
		t.Fatalf("removal = %v; want retained checkout", err)
	}
	if got, listErr := e.SavedBranches(ctx, "ws1", "run1"); listErr != nil || len(got) != 0 {
		t.Fatalf("bad tip exposed: %+v, %v", got, listErr)
	}
}

func TestSavedBranchesRestoreOldPin(t *testing.T) {
	e, _, repo := boundEngine(t)
	ctx := t.Context()
	base := runCheckoutGit(t, repo, "rev-parse", "main")
	runCheckoutGit(t, repo, "update-ref", "refs/aether/landed/run1/"+base, base)
	got, err := e.SavedBranches(ctx, "ws1", "run1")
	if err != nil || len(got) != 1 || got[0].Commit != base {
		t.Fatalf("legacy pin = %+v, %v", got, err)
	}
	if err = e.RestoreBranch(ctx, "ws1", "run1", got[0], "recover/legacy"); err != nil {
		t.Fatal(err)
	}
	if tip := runCheckoutGit(t, repo, "rev-parse", "recover/legacy"); tip != base {
		t.Fatalf("restored %s, want %s", tip, base)
	}
}
