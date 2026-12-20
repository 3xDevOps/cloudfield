package gitengine

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// leaveUncommitted leaves in checkout an edit of a tracked file, a file
// staged as v1 and edited to v2, and a file git does not track. The edit to
// v2 is one git finds only by reading the file: same size and time as
// staged, under an index of that same time.
func leaveUncommitted(t *testing.T, checkout string) {
	t.Helper()
	staged, instant := filepath.Join(checkout, "staged.txt"), time.Unix(1_600_000_000, 0)
	writeCarryFile(t, filepath.Join(checkout, "work"), "edited\n")
	for _, step := range []func(){
		func() { writeCarryFile(t, staged, "v1\n") },
		func() { runCheckoutGit(t, checkout, "add", "staged.txt") },
		func() { writeCarryFile(t, staged, "v2\n") },
	} {
		step()
		if err := os.Chtimes(staged, instant, instant); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chtimes(filepath.Join(checkout, ".git", "index"), instant, instant); err != nil {
		t.Fatal(err)
	}
	writeCarryFile(t, filepath.Join(checkout, "untracked.txt"), "new\n")
}

// A file edited to the same size in the second it was staged differs from
// its index entry only in content. Staging for a commit must still take the
// edit, however long after it runs.
func TestStagingForACommitTakesAnEditMadeAsTheFileWasStaged(t *testing.T) {
	s := newProofSession(t)
	leaveUncommitted(t, s.checkout)
	tree, _, before, err := s.e.StageCommit(t.Context(), "run1")
	if err != nil {
		t.Fatal(err)
	}
	store, err := s.e.snapshotStorePath("run1")
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{tree: "v2", before.Tree: "v1"} {
		got, showErr := s.e.git(t.Context(), store, "cat-file", "blob", id+":staged.txt")
		if showErr != nil || got != want {
			t.Fatalf("staged.txt in %s = %q, %v, want %q", id, got, showErr, want)
		}
	}
}
