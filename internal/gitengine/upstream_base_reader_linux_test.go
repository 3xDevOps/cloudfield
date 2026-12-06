package gitengine

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEffectiveBaseAnswersOrFails(t *testing.T) {
	for _, c := range []struct {
		name string
		// set changes the checkout and returns the base it wants, "" for an
		// error.
		set func(t *testing.T, checkout, upstream, head string, meta runMeta) string
	}{
		{"upstream commit missing", func(t *testing.T, checkout, upstream, _ string, _ runMeta) string {
			removeLoose(t, checkout, upstream)
			return ""
		}},
		{"upstream commit missing behind a shallow boundary", func(t *testing.T, checkout, upstream, _ string, meta runMeta) string {
			removeLoose(t, checkout, upstream)
			putFile(t, filepath.Join(checkout, ".git", "shallow"), upstream+"\n")
			return meta.Base
		}},
		{"commit between upstream and HEAD missing", func(t *testing.T, checkout, _, _ string, meta runMeta) string {
			mid := commitInCheckout(t, checkout, "mid")
			commitInCheckout(t, checkout, "after mid")
			runCheckoutGit(t, checkout, "update-ref", "refs/remotes/origin/"+meta.BaseBranch, runCheckoutGit(t, checkout, "rev-parse", "HEAD~2"))
			removeLoose(t, checkout, mid)
			return ""
		}},
		{"unrelated upstream", func(t *testing.T, checkout, _, _ string, meta runMeta) string {
			orphan := runCheckoutGit(t, checkout, "commit-tree", runCheckoutGit(t, checkout, "hash-object", "-t", "tree", os.DevNull), "-m", "orphan")
			runCheckoutGit(t, checkout, "update-ref", "refs/remotes/origin/"+meta.BaseBranch, orphan)
			return meta.Base
		}},
		{"upstream not after the fork point", func(t *testing.T, checkout, _, _ string, meta runMeta) string {
			orphan := runCheckoutGit(t, checkout, "commit-tree", runCheckoutGit(t, checkout, "hash-object", "-t", "tree", os.DevNull), "-m", "orphan")
			runCheckoutGit(t, checkout, "-c", "user.name=Test", "-c", "user.email=test@example.test", "merge", "-q", "--allow-unrelated-histories", "-m", "merge", orphan)
			runCheckoutGit(t, checkout, "update-ref", "refs/remotes/origin/"+meta.BaseBranch, orphan)
			return meta.Base
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, checkout, upstream, head, meta := upstreamCheckout(t)
			readerSnapshot(t, e, checkout)
			want := c.set(t, checkout, upstream, head, meta)
			head = runCheckoutGit(t, checkout, "rev-parse", "HEAD")
			base, err := e.effectiveBase(t.Context(), readerRun, checkout, head, meta.Base, meta.BaseBranch)
			switch {
			case want != "" && (err != nil || base != want):
				t.Fatalf("effectiveBase = %q, %v; want %s", base, err, want)
			case want == "" && err == nil:
				t.Fatalf("effectiveBase = %q; want an error", base)
			}
		})
	}
}

func removeLoose(t *testing.T, checkout, id string) {
	t.Helper()
	if err := os.Remove(filepath.Join(checkout, ".git", "objects", id[:2], id[2:])); err != nil {
		t.Fatal(err)
	}
}

func TestPublishedBaseTreeFailsOnARefItCannotRead(t *testing.T) {
	e, checkout := writeCheckout(t, readerWS, readerRun)
	readerSnapshot(t, e, checkout)
	store, err := e.snapshotStorePath(readerRun)
	if err != nil {
		t.Fatal(err)
	}
	if tree, treeErr := e.publishedBaseTree(t.Context(), readerRun); treeErr != nil || tree == "" {
		t.Fatalf("publishedBaseTree without refs/aether/upstream = %q, %v; want refs/aether/base", tree, treeErr)
	}
	putFile(t, filepath.Join(store, "refs", "aether", "upstream"), "not an object id\n")
	if tree, treeErr := e.publishedBaseTree(t.Context(), readerRun); treeErr == nil {
		t.Fatalf("publishedBaseTree with a broken refs/aether/upstream = %q; want an error", tree)
	}
}
