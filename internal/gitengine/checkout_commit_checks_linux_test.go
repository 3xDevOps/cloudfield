package gitengine

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

func removeRunRecord(t *testing.T, e *Engine) {
	t.Helper()
	if err := os.Remove(filepath.Join(e.cfg.CheckoutsDir, string(readerRun)+".json")); err != nil {
		t.Fatal(err)
	}
}

// TestTheSessionEndCommitReadsTheCheckedReader commits a change in a
// checkout, with and without its identity record, after a snapshot, so the
// store holds a copy of its index already: over a pack the check
// refuses the commit fails with the check's error and the branch stays;
// over a pack it takes the change is committed.
func TestTheSessionEndCommitReadsTheCheckedReader(t *testing.T) {
	for _, c := range []struct {
		name           string
		record, refuse bool
	}{
		{name: "a refused pack with its record", record: true, refuse: true},
		{name: "a refused pack without its record", refuse: true},
		{name: "a good pack with its record", record: true},
		{name: "a good pack without its record"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, checkout := checkedCheckout(t)
			readerSnapshot(t, e, checkout)
			if !c.record {
				removeRunRecord(t, e)
			}
			if c.refuse {
				unsortedTreePack(t, checkout)
			} else {
				newPack(t, checkout, 1<<10)
			}
			head := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
			putFile(t, filepath.Join(checkout, "new.txt"), "new content\n")
			commit, err := e.CommitAll(t.Context(), readerRun, "server commit", domain.GitIdentity{}, nil)
			if c.refuse {
				if !errors.Is(err, ErrObjectsRefused) || !strings.Contains(err.Error(), "treeNotSorted") {
					t.Fatalf("CommitAll = %q, %v, want the check's treeNotSorted", commit, err)
				}
				if got := runCheckoutGit(t, checkout, "rev-parse", "HEAD"); got != head {
					t.Fatalf("HEAD = %s after the refused commit, want %s", got, head)
				}
				return
			}
			if err != nil {
				t.Fatalf("CommitAll: %v", err)
			}
			if got := runCheckoutGit(t, checkout, "show", commit+":new.txt"); got != "new content" {
				t.Fatalf("new.txt in the commit = %q", got)
			}
		})
	}
}

// TestASessionEndCommitDuringAPackCheckFailsAndCommitsOnceItEnds commits
// a checkout without its record, after a snapshot, while a pack it gained
// since, which leaves its index as it was, waits for its turn to be
// checked: the commit fails with ErrObjectsChecking as a failed final
// commit and leaves HEAD, the index lock and the change as they were; once
// the check ends, the commit holds the change.
func TestASessionEndCommitDuringAPackCheckFailsAndCommitsOnceItEnds(t *testing.T) {
	e, checkout := checkedCheckout(t)
	readerSnapshot(t, e, checkout)
	removeRunRecord(t, e)
	packLoose(t, checkout, rawObject(t, checkout, "blob", "made-up content\n"))
	head := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	putFile(t, filepath.Join(checkout, "new.txt"), "new content\n")
	release := holdCheckTurns(t, e)
	_, err := e.CommitAll(t.Context(), readerRun, "server commit", domain.GitIdentity{}, nil)
	if !errors.Is(err, ErrObjectsChecking) {
		t.Fatalf("CommitAll while the pack waits = %v, want %v", err, ErrObjectsChecking)
	}
	if failures := FinalFailures(err); len(failures) != 1 || failures[0].Outcome != domain.PublishCommitFailed {
		t.Fatalf("CommitAll while the pack waits gave final failures %v, want one commit-failed", failures)
	}
	if got := runCheckoutGit(t, checkout, "rev-parse", "HEAD"); got != head {
		t.Fatalf("HEAD = %s after the failed commit, want %s", got, head)
	}
	if _, statErr := os.Stat(filepath.Join(checkout, ".git", "index.lock")); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("the failed commit left index.lock: %v", statErr)
	}
	release()
	for range 100 {
		commit, commitErr := e.CommitAll(t.Context(), readerRun, "server commit", domain.GitIdentity{}, nil)
		if commitErr == nil {
			if got := runCheckoutGit(t, checkout, "show", commit+":new.txt"); got != "new content" {
				t.Fatalf("new.txt in the commit = %q", got)
			}
			return
		}
		if err = commitErr; !errors.Is(err, ErrObjectsChecking) {
			t.Fatalf("CommitAll once the check had its turn: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("CommitAll never saw the check end: %v", err)
}

// TestFetchRunBranchReadsTheCheckedReader fetches a branch into a checkout
// holding a pack the check refuses: the fetch fails with the check's error
// and writes no ref.
func TestFetchRunBranchReadsTheCheckedReader(t *testing.T) {
	e, checkout := checkedCheckout(t)
	unsortedTreePack(t, checkout)
	emptyFeature(t, e, readerWS)
	_, err := e.FetchRunBranch(t.Context(), readerWS, "feature", readerRun, "refs/remotes/children/c1")
	if !errors.Is(err, ErrObjectsRefused) || !strings.Contains(err.Error(), "treeNotSorted") {
		t.Fatalf("FetchRunBranch = %v, want the check's treeNotSorted", err)
	}
	if _, statErr := os.Stat(filepath.Join(checkout, ".git", "refs", "remotes", "children", "c1")); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("the fetch wrote the ref: %v", statErr)
	}
}

// TestTheSessionEndCommitChecksEachExtraRepositoryOnItsOwn commits a
// session whose extra repository, without its record and after a snapshot,
// holds a pack the check refuses: the session's own checkout commits, and
// the extra repository's commit fails alone with the check's error.
func TestTheSessionEndCommitChecksEachExtraRepositoryOnItsOwn(t *testing.T) {
	e, checkout := checkedCheckout(t)
	const extraWS = domain.WorkspaceID("ws-extra")
	seedEvidenceWorkspace(t, e, extraWS)
	key := domain.RepoKey(readerRun, 1)
	extra, _, err := e.CreateRunCheckout(t.Context(), extraWS, key, "main", "write", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = e.writeSnapshotTreeOnce(t, key, extra); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if err = os.Remove(filepath.Join(e.cfg.CheckoutsDir, string(key)+".json")); err != nil {
		t.Fatal(err)
	}
	unsortedTreePack(t, extra)
	putFile(t, filepath.Join(extra, "new.txt"), "new content\n")
	putFile(t, filepath.Join(checkout, "new.txt"), "new content\n")
	commit, err := e.CommitAll(t.Context(), readerRun, "server commit", domain.GitIdentity{}, nil)
	if failures := FinalFailures(err); len(failures) != 1 || failures[0].Key != key || !errors.Is(err, ErrObjectsRefused) || !strings.Contains(err.Error(), "treeNotSorted") {
		t.Fatalf("CommitAll = %v, want the extra repository's commit alone to fail with the check's treeNotSorted", err)
	}
	if got := runCheckoutGit(t, checkout, "show", commit+":new.txt"); got != "new content" {
		t.Fatalf("new.txt in the session's commit = %q", got)
	}
}
