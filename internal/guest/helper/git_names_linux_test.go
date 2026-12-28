package helper

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// A commit the server makes installs its index through a staged file in
// .git, and clears the one an earlier release's helper left.
func TestAServerCommitLeavesNoStagedIndex(t *testing.T) {
	p := newGitPair(t, nil)
	if err := os.WriteFile(filepath.Join(p.checkout, ".git", "index.cloudfield"), []byte("left by a crash\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.checkout, "work.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := p.host.CommitAll(testContext(t), testRun, "a task", domain.GitIdentity{}, nil); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"index.cloudfield", "index.cloudfield"} {
		if _, err := os.Lstat(filepath.Join(p.checkout, ".git", name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf(".git/%s after the commit: stat = %v, want none", name, err)
		}
	}
}

// A checkout's first boot records its base, branch and workspace as
// cloudfield.*. A spare an earlier release's helper first booted keeps its
// cloudfield.* keys, and its claim moves cloudfield.base, so the two never disagree.
func TestCheckoutKeysKeepTheNamesTheCheckoutWasMadeWith(t *testing.T) {
	p := newGitPair(t, nil)
	ctx := testContext(t)
	for key, want := range map[string]string{"cloudfield.base": p.base, "cloudfield.branch": p.branch, "cloudfield.workspace": string(testWorkspace)} {
		if got := runGit(t, p.checkout, "config", key); got != want {
			t.Errorf("first boot: %s = %q, want %q", key, got, want)
		}
	}
	if old := runGitQuiet(p.checkout, "config", "--get-regexp", `^cloudfield\.`); old != "" {
		t.Errorf("a new checkout carries the keys of earlier releases: %s", old)
	}

	const spare = domain.RunID("ses2")
	_, branch, err := p.host.CreateSpareCheckoutAt(ctx, testWorkspace, spare, p.base, "main", domain.DefaultBranchPrefix, "", false)
	if err != nil {
		t.Fatal(err)
	}
	spareCheckout := filepath.Join(p.guestDir, string(spare))
	runGit(t, p.guestDir, "clone", "--quiet", "--no-hardlinks", "--no-checkout", p.repo, spareCheckout)
	runGit(t, spareCheckout, "checkout", "--quiet", "-b", branch, p.base)
	for key, value := range map[string]string{"cloudfield.base": p.base, "cloudfield.branch": branch, "cloudfield.workspace": string(testWorkspace)} {
		runGit(t, spareCheckout, "config", key, value)
	}
	if _, err = p.git.setup(ctx, []*guestpb.Checkout{{
		Key: string(spare), Workspace: string(testWorkspace), Branch: branch, Base: p.base, BaseBranch: "main",
		Uid: uint32(os.Getuid()), Gid: uint32(os.Getgid()), Spare: true,
	}}); err != nil {
		t.Fatal(err)
	}

	clone := filepath.Join(t.TempDir(), "clone")
	runGit(t, filepath.Dir(clone), "clone", "--quiet", p.repo, clone)
	if err = os.WriteFile(filepath.Join(clone, "base.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, clone, "add", "base.txt")
	runGit(t, clone, "commit", "--quiet", "-m", "base")
	runGit(t, clone, "push", "--quiet", "origin", "HEAD:refs/heads/main")
	base := runGit(t, clone, "rev-parse", "HEAD")
	if _, err = p.host.SwitchSpareBase(ctx, spare, base, "main"); err != nil {
		t.Fatal(err)
	}
	if got := runGit(t, spareCheckout, "config", "cloudfield.base"); got != base {
		t.Errorf("claimed spare of an earlier release: cloudfield.base = %q, want the new base %q", got, base)
	}
	if mixed := runGitQuiet(spareCheckout, "config", "--get-regexp", `^cloudfield\.`); mixed != "" {
		t.Errorf("the claim added keys the spare was not made with: %s", mixed)
	}
}
