package gitengine

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// commitTree reads each commit loose, packed whole and packed as a delta
// whose base is found by offset or by id, and refuses an object file that
// holds another commit.
func TestCommitTreeReadsACommitInEveryLayout(t *testing.T) {
	repo := t.TempDir()
	runCheckoutGit(t, repo, "init", "-q")
	// Messages that share most of their text make commits pack as deltas.
	body := strings.Repeat("a message long enough to pack as a delta\n", 100)
	for i := range 20 {
		if err := os.WriteFile(filepath.Join(repo, "n.txt"), []byte(fmt.Sprint(i)), 0o644); err != nil {
			t.Fatal(err)
		}
		runCheckoutGit(t, repo, "add", "n.txt")
		runCheckoutGit(t, repo, append(strings.Fields(testAuthor), "commit", "-q", "-m", fmt.Sprintf("%d\n\n%s", i, body))...)
	}
	commits := strings.Fields(runCheckoutGit(t, repo, "rev-list", "HEAD"))
	objects, err := os.OpenRoot(filepath.Join(repo, ".git", "objects"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = objects.Close() }()
	readAll := func(layout string) {
		t.Helper()
		for _, commit := range commits {
			tree, readErr := commitTree(t.Context(), objects, commit)
			if want := runCheckoutGit(t, repo, "rev-parse", commit+"^{tree}"); readErr != nil || tree != want {
				t.Fatalf("%s commit %s: tree %q, %v; want %s", layout, commit, tree, readErr, want)
			}
		}
	}
	readAll("loose")
	for layout, repack := range map[string][]string{
		"offset deltas": {"repack", "-adfq", "--window=50"},
		"id deltas":     {"-c", "repack.useDeltaBaseOffset=false", "repack", "-adfq", "--window=50"},
	} {
		runCheckoutGit(t, repo, repack...)
		idx, _ := filepath.Glob(filepath.Join(repo, ".git", "objects", "pack", "*.idx"))
		deltas := 0
		for line := range strings.SplitSeq(runCheckoutGit(t, repo, append([]string{"verify-pack", "-v"}, idx...)...), "\n") {
			if fields := strings.Fields(line); len(fields) == 7 && fields[1] == "commit" {
				deltas++
			}
		}
		if deltas == 0 {
			t.Fatalf("%s: no commit packed as a delta", layout)
		}
		readAll(layout)
	}

	var forged bytes.Buffer
	z := zlib.NewWriter(&forged)
	other := runCheckoutGit(t, repo, "cat-file", "commit", commits[1]) + "\n"
	_, _ = fmt.Fprintf(z, "commit %d\x00%s", len(other), other)
	_ = z.Close()
	if err = os.MkdirAll(filepath.Join(repo, ".git", "objects", commits[0][:2]), 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(repo, ".git", "objects", commits[0][:2], commits[0][2:]), forged.Bytes(), 0o444); err != nil {
		t.Fatal(err)
	}
	if tree, readErr := commitTree(t.Context(), objects, commits[0]); readErr == nil {
		t.Fatalf("the file of commit %s holding %s read as tree %s", commits[0], commits[1], tree)
	}
}
