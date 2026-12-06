package gitengine

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// upstreamCheckout gives the checkout an upstream commit, named by
// origin/<base branch>, and a commit of its own on top, and returns both.
func upstreamCheckout(t *testing.T) (e *Engine, checkout, upstream, head string, meta runMeta) {
	t.Helper()
	e, checkout = writeCheckout(t, readerWS, readerRun)
	meta, err := e.readRunMeta(readerRun)
	if err != nil {
		t.Fatal(err)
	}
	upstream = commitInCheckout(t, checkout, "upstream")
	runCheckoutGit(t, checkout, "update-ref", "refs/remotes/origin/"+meta.BaseBranch, upstream)
	head = commitInCheckout(t, checkout, "own")
	return e, checkout, upstream, head, meta
}

// TestAReadDuringARepackFindsEveryObject repacks the checkout, then has a
// git read the session's history as soon as a refresh of the same session
// has put its first file in place.
func TestAReadDuringARepackFindsEveryObject(t *testing.T) {
	e, checkout, upstream, head, meta := upstreamCheckout(t)
	readerSnapshot(t, e, checkout)
	store, err := e.snapshotStorePath(readerRun)
	if err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, checkout, "repack", "-adq")
	var during string
	var duringErr error
	objectLinked = func(string) {
		objectLinked = nil
		out, gitErr := exec.Command("git", "--git-dir", store, "merge-base", head, upstream).CombinedOutput()
		during, duringErr = strings.TrimSpace(string(out)), gitErr
	}
	t.Cleanup(func() { objectLinked = nil })
	if _, err = refreshReader(t.Context(), e, checkout); err != nil {
		t.Fatal(err)
	}
	if duringErr != nil || during != upstream {
		t.Fatalf("merge-base during the refresh = %q, %v; want %s", during, duringErr, upstream)
	}
	if base, baseErr := e.effectiveBase(t.Context(), readerRun, checkout, head, meta.Base, meta.BaseBranch); baseErr != nil || base != upstream {
		t.Fatalf("effectiveBase after the refresh = %q, %v; want %s", base, baseErr, upstream)
	}
}

// TestEffectiveBaseFailsWithoutTheUpstreamCommit removes the upstream
// commit from the checkout's objects, which only a shallow checkout may
// lack.
func TestEffectiveBaseFailsWithoutTheUpstreamCommit(t *testing.T) {
	for _, shallow := range []bool{false, true} {
		t.Run(map[bool]string{false: "full", true: "shallow"}[shallow], func(t *testing.T) {
			e, checkout, upstream, head, meta := upstreamCheckout(t)
			readerSnapshot(t, e, checkout)
			if err := os.Remove(filepath.Join(checkout, ".git", "objects", upstream[:2], upstream[2:])); err != nil {
				t.Fatal(err)
			}
			if shallow {
				putFile(t, filepath.Join(checkout, ".git", "shallow"), upstream+"\n")
			}
			base, err := e.effectiveBase(t.Context(), readerRun, checkout, head, meta.Base, meta.BaseBranch)
			switch {
			case shallow && (err != nil || base != meta.Base):
				t.Fatalf("effectiveBase of a shallow checkout = %q, %v; want the fork point %s", base, err, meta.Base)
			case !shallow && err == nil:
				t.Fatalf("effectiveBase without the upstream commit = %q; want an error", base)
			}
		})
	}
}

// TestARepackAfterTheLastLinkLeavesEveryObject commits and repacks the
// checkout as soon as a refresh has linked the last file of the checkout's
// pack, then refreshes again. Both the packed and the loose commit must
// stay readable.
func TestARepackAfterTheLastLinkLeavesEveryObject(t *testing.T) {
	e, checkout := writeCheckout(t, readerWS, readerRun)
	readerSnapshot(t, e, checkout)
	packed := commitInCheckout(t, checkout, "packed")
	runCheckoutGit(t, checkout, "repack", "-adq")
	old := commitInCheckout(t, checkout, "loose")
	pack, _, _ := readerPack(t, checkout)
	last := strings.TrimSuffix(filepath.Base(pack), ".pack") + ".idx"
	for _, ext := range []string{".rev", ".bitmap"} {
		if _, err := os.Stat(strings.TrimSuffix(pack, ".pack") + ext); err == nil {
			last = strings.TrimSuffix(filepath.Base(pack), ".pack") + ext
		}
	}
	var newer string
	objectLinked = func(name string) {
		if name == last {
			objectLinked = nil
			newer = commitInCheckout(t, checkout, "repacked")
			runCheckoutGit(t, checkout, "repack", "-adq")
		}
	}
	t.Cleanup(func() { objectLinked = nil })
	store, err := e.snapshotStorePath(readerRun)
	if err != nil {
		t.Fatal(err)
	}
	unreadable := func(id string) string {
		if out, gitErr := exec.Command("git", "--git-dir", store, "cat-file", "-e", id).CombinedOutput(); gitErr != nil {
			return fmt.Sprintf("%v: %s", gitErr, out)
		}
		return ""
	}
	if _, err = refreshReader(t.Context(), e, checkout); err != nil {
		t.Fatal(err)
	}
	if newer == "" {
		t.Fatalf("the refresh never linked %s", last)
	}
	for _, id := range []string{packed, old} {
		if msg := unreadable(id); msg != "" {
			t.Fatalf("after a refresh that succeeded, %s is not in the reader: %s", id, msg)
		}
	}
	if _, err = refreshReader(t.Context(), e, checkout); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{packed, old, newer} {
		if msg := unreadable(id); msg != "" {
			t.Fatalf("after the next refresh, %s is not in the reader: %s", id, msg)
		}
	}
	if _, err = os.Lstat(filepath.Join(store, checkoutReaderDir, "objects", old[:2], old[2:])); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("after the next refresh the reader still holds the loose %s the checkout packed: %v", old, err)
	}
	reader, err := filepath.Glob(filepath.Join(store, checkoutReaderDir, "objects", "pack", "*.idx"))
	if err != nil || len(reader) != 1 {
		t.Fatalf("after the next refresh the reader holds indexes %v, %v; want the one pack the checkout holds", reader, err)
	}
}
