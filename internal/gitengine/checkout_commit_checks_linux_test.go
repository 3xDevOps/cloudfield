package gitengine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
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

// releaseAfter runs release once d has passed, and returns a channel
// closed after it ran.
func releaseAfter(d time.Duration, release func()) <-chan struct{} {
	released := make(chan struct{})
	go func() {
		time.Sleep(d)
		release()
		close(released)
	}()
	return released
}

// TestASessionEndCommitWaitsForAPackCheckWithinItsBudget commits a
// checkout, after a snapshot, while a pack it gained since, which leaves
// its index as it was, waits longer than checkWait for its turn to be
// checked: the commit waits for the check and holds the change, with no
// final failure.
func TestASessionEndCommitWaitsForAPackCheckWithinItsBudget(t *testing.T) {
	e, checkout := checkedCheckout(t)
	readerSnapshot(t, e, checkout)
	packLoose(t, checkout, rawObject(t, checkout, "blob", "made-up content\n"))
	putFile(t, filepath.Join(checkout, "new.txt"), "new content\n")
	released := releaseAfter(checkWait+time.Second, holdCheckTurns(t, e))
	commit, err := e.CommitAll(t.Context(), readerRun, "server commit", domain.GitIdentity{}, nil)
	requireReleased(t, released)
	if err != nil {
		t.Fatalf("CommitAll while the pack waits for its check = %v, final failures %v", err, FinalFailures(err))
	}
	if got := runCheckoutGit(t, checkout, "show", commit+":new.txt"); got != "new content" {
		t.Fatalf("new.txt in the commit = %q", got)
	}
}

// TestASessionEndCommitPastItsBudgetFailsAndCommitsNextTime commits a
// checkout without its record, after a snapshot, while a pack it gained
// since waits for its check past the commit's budget, its context: the
// commit fails with ErrObjectsChecking and the budget's end as a
// commit-failed final failure and leaves HEAD, the index and the change as
// they were, with no index lock; once the check can run, the next commit
// holds the change.
func TestASessionEndCommitPastItsBudgetFailsAndCommitsNextTime(t *testing.T) {
	e, checkout := checkedCheckout(t)
	readerSnapshot(t, e, checkout)
	removeRunRecord(t, e)
	packLoose(t, checkout, rawObject(t, checkout, "blob", "made-up content\n"))
	head := runCheckoutGit(t, checkout, "rev-parse", "HEAD")
	index, err := os.ReadFile(filepath.Join(checkout, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(checkout, "new.txt"), "new content\n")
	release := holdCheckTurns(t, e)
	budget, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	_, err = e.CommitAll(budget, readerRun, "server commit", domain.GitIdentity{}, nil)
	if !errors.Is(err, ErrObjectsChecking) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("CommitAll past its budget = %v, want %v and the budget's end", err, ErrObjectsChecking)
	}
	if failures := FinalFailures(err); len(failures) != 1 || failures[0].Outcome != domain.PublishCommitFailed {
		t.Fatalf("CommitAll past its budget gave final failures %v, want one commit-failed", failures)
	}
	if got := runCheckoutGit(t, checkout, "rev-parse", "HEAD"); got != head {
		t.Fatalf("HEAD = %s after the failed commit, want %s", got, head)
	}
	if after, readErr := os.ReadFile(filepath.Join(checkout, ".git", "index")); readErr != nil || !bytes.Equal(after, index) {
		t.Fatalf("the failed commit changed the index: %v", readErr)
	}
	if _, statErr := os.Stat(filepath.Join(checkout, ".git", "index.lock")); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("the failed commit left index.lock: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(checkout, "new.txt")); statErr != nil {
		t.Fatalf("the failed commit lost the change: %v", statErr)
	}
	release()
	commit, err := e.CommitAll(t.Context(), readerRun, "server commit", domain.GitIdentity{}, nil)
	if err != nil {
		t.Fatalf("CommitAll once the check can run: %v", err)
	}
	if got := runCheckoutGit(t, checkout, "show", commit+":new.txt"); got != "new content" {
		t.Fatalf("new.txt in the commit = %q", got)
	}
}

// TestFetchRunBranchWaitsForAPackCheck fetches a branch into a checkout,
// after a snapshot checked its objects, whose new pack waits longer than checkWait for its turn to be checked:
// the fetch waits for the check and writes the ref.
func TestFetchRunBranchWaitsForAPackCheck(t *testing.T) {
	e, checkout := checkedCheckout(t)
	readerSnapshot(t, e, checkout)
	packLoose(t, checkout, rawObject(t, checkout, "blob", "made-up content\n"))
	emptyFeature(t, e, readerWS)
	released := releaseAfter(checkWait+time.Second, holdCheckTurns(t, e))
	commit, err := e.FetchRunBranch(t.Context(), readerWS, "feature", readerRun, "refs/remotes/children/c1")
	requireReleased(t, released)
	if err != nil {
		t.Fatalf("FetchRunBranch while the pack waits for its check: %v", err)
	}
	if got := runCheckoutGit(t, checkout, "rev-parse", "refs/remotes/children/c1"); got != commit {
		t.Fatalf("refs/remotes/children/c1 = %s, want %s", got, commit)
	}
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

// requireReleased fails the test unless the checks held were released
// before the read that waited for them returned, then waits for that.
func requireReleased(t *testing.T, released <-chan struct{}) {
	t.Helper()
	select {
	case <-released:
	default:
		t.Error("the read returned before the check it needed could run")
		<-released
	}
}

// TestReadsWaitForACheckTurnAnotherSessionHolds gives a checkout, after a
// snapshot, a loose object while other sessions hold every check turn for
// longer than two waits for a turn: the fetch and the session-end commit
// wait for a turn, check it and succeed, with no final failure.
func TestReadsWaitForACheckTurnAnotherSessionHolds(t *testing.T) {
	const held = 2*checkWait + 2*time.Second
	t.Run("fetch", func(t *testing.T) {
		e, checkout := checkedCheckout(t)
		readerSnapshot(t, e, checkout)
		rawObject(t, checkout, "blob", "made-up content\n")
		emptyFeature(t, e, readerWS)
		released := releaseAfter(held, holdCheckTurns(t, e))
		commit, err := e.FetchRunBranch(t.Context(), readerWS, "feature", readerRun, "refs/remotes/children/c1")
		requireReleased(t, released)
		if err != nil {
			t.Fatalf("FetchRunBranch while other sessions hold the turns: %v", err)
		}
		if got := runCheckoutGit(t, checkout, "rev-parse", "refs/remotes/children/c1"); got != commit {
			t.Fatalf("refs/remotes/children/c1 = %s, want %s", got, commit)
		}
	})
	t.Run("session-end commit", func(t *testing.T) {
		e, checkout := checkedCheckout(t)
		readerSnapshot(t, e, checkout)
		rawObject(t, checkout, "blob", "made-up content\n")
		putFile(t, filepath.Join(checkout, "new.txt"), "new content\n")
		released := releaseAfter(held, holdCheckTurns(t, e))
		budget, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		commit, err := e.CommitAll(budget, readerRun, "server commit", domain.GitIdentity{}, nil)
		requireReleased(t, released)
		if err != nil {
			t.Fatalf("CommitAll while other sessions hold the turns = %v, final failures %v", err, FinalFailures(err))
		}
		if got := runCheckoutGit(t, checkout, "show", commit+":new.txt"); got != "new content" {
			t.Fatalf("new.txt in the commit = %q", got)
		}
	})
}

// TestASessionEndCommitWaitingForATurnPastItsBudgetFails commits a
// checkout, after a snapshot, holding a new loose object while other
// sessions hold every check turn past the commit's budget: the commit fails
// with ErrObjectsChecking as a commit-failed final failure.
func TestASessionEndCommitWaitingForATurnPastItsBudgetFails(t *testing.T) {
	e, checkout := checkedCheckout(t)
	readerSnapshot(t, e, checkout)
	rawObject(t, checkout, "blob", "made-up content\n")
	putFile(t, filepath.Join(checkout, "new.txt"), "new content\n")
	holdCheckTurns(t, e)
	budget, cancel := context.WithTimeout(t.Context(), checkWait+2*time.Second)
	defer cancel()
	_, err := e.CommitAll(budget, readerRun, "server commit", domain.GitIdentity{}, nil)
	if !errors.Is(err, ErrObjectsChecking) {
		t.Fatalf("CommitAll past its budget = %v, want %v", err, ErrObjectsChecking)
	}
	if failures := FinalFailures(err); len(failures) != 1 || failures[0].Outcome != domain.PublishCommitFailed {
		t.Fatalf("CommitAll past its budget gave final failures %v, want one commit-failed", failures)
	}
}

// TestACommitWaitingForAPackCheckThatCannotRunGivesItsError commits a
// checkout, after a snapshot, whose new pack's check fails, each time
// after longer than checkWait, for a reason other than its content: the
// commit fails with that check's error, not with a wait for it.
func TestACommitWaitingForAPackCheckThatCannotRunGivesItsError(t *testing.T) {
	e, checkout := checkedCheckout(t)
	readerSnapshot(t, e, checkout)
	packLoose(t, checkout, rawObject(t, checkout, "blob", "made-up content\n"))
	putFile(t, filepath.Join(checkout, "new.txt"), "new content\n")
	dir := t.TempDir()
	useGitWrapper(t, e, filepath.Join(dir, "git"), fmt.Sprintf(`case "$*" in *"init --bare"*/check-*) sleep %d; echo "made-up init failure" >&2; exit 1;; esac`, int((checkWait+time.Second)/time.Second)))
	budget, cancel := context.WithTimeout(t.Context(), 4*checkWait)
	defer cancel()
	_, err := e.CommitAll(budget, readerRun, "server commit", domain.GitIdentity{}, nil)
	if err == nil || !strings.Contains(err.Error(), "made-up init failure") {
		t.Fatalf("CommitAll while the check cannot run = %v, want the check's own error", err)
	}
	if failures := FinalFailures(err); len(failures) != 1 || failures[0].Outcome != domain.PublishCommitFailed {
		t.Fatalf("CommitAll while the check cannot run gave final failures %v, want one commit-failed", failures)
	}
}
