package gitengine

import (
	"errors"
	"io/fs"
	"math"
	"os"
	"strings"
	"testing"
)

func TestAReleasedCaptureIsTheTipItsSessionPublished(t *testing.T) {
	s := newProofSession(t)
	ctx, run := t.Context(), capturedRun(s)
	if _, err := s.e.PublishRunBranch(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	leaveUncommitted(t, s.checkout)
	commit := mustPublish(t, s.e, run, mustCapture(t, s.e, run, 2))
	const ref = "refs/heads/"
	if tip := runCheckoutGit(t, s.repo, "rev-parse", ref+s.branch); tip != commit {
		t.Fatalf("the release left the branch at %s, want %s", tip, commit)
	}

	store, err := s.e.snapshotStorePath(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	meta, err := s.e.readRunMeta(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !s.e.publishedBySession(ctx, run.ID, meta, store, commit) {
		t.Fatalf("the session may not rewrite the commit %s its own release published", commit)
	}
	elsewhere := runCheckoutGit(t, s.repo, append(strings.Fields(testAuthor), "commit-tree", commit+"^{tree}", "-p", commit, "-m", "elsewhere")...)
	if s.e.publishedBySession(ctx, run.ID, meta, store, elsewhere) {
		t.Fatalf("the session may rewrite %s, a commit someone else moved its branch to", elsewhere)
	}

	if err = s.e.DiscardRunCheckout(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	runCheckoutGit(t, s.repo, "update-ref", "-d", ref+s.branch)
	next := s.reopen(t)
	if tip := runCheckoutGit(t, s.repo, "rev-parse", ref+s.branch); tip != commit {
		t.Fatalf("the deleted branch was made again at %s, want the released commit %s", tip, commit)
	}
	if head := runCheckoutGit(t, next, "rev-parse", "HEAD"); head != commit {
		t.Fatalf("the next checkout is at %s, want the released commit %s", head, commit)
	}
	if got := runCheckoutGit(t, next, "show", "HEAD:staged.txt"); got != "v2" {
		t.Fatalf("the next checkout's staged.txt = %q, want v2", got)
	}
}

func TestDeletingAReleasedSessionDropsItsCapturesFromItsArchive(t *testing.T) {
	for name, moved := range map[string]bool{"a branch the release moved": false, "a branch that moved first": true} {
		t.Run(name, func(t *testing.T) {
			s := newProofSession(t)
			ctx, run := t.Context(), capturedRun(s)
			if _, err := s.e.PublishRunBranch(ctx, run.ID); err != nil {
				t.Fatal(err)
			}
			leaveUncommitted(t, s.checkout)
			receipts := mustCapture(t, s.e, run, 2)
			archive := savedRepo(s.repo, run.ID)
			saved := savedRoot + "kept/0"
			runCheckoutGit(t, archive, "update-ref", saved, s.base)
			if moved {
				elsewhere := runCheckoutGit(t, s.repo, append(strings.Fields(testAuthor), "commit-tree", s.base+"^{tree}", "-p", s.base, "-m", "elsewhere")...)
				runCheckoutGit(t, s.repo, "update-ref", "refs/heads/"+s.branch, elsewhere)
			}
			mustPublish(t, s.e, run, receipts)
			if pins := runCheckoutGit(t, archive, "for-each-ref", "--format=%(refname)", "refs/cloudfield/"); pins != "" {
				t.Errorf("the release left in the archive: %s", pins)
			}

			if err := s.e.DiscardRunCheckout(ctx, run.ID); err != nil {
				t.Fatal(err)
			}
			if err := s.e.RemoveRunHistory(ctx, run.ID); err != nil {
				t.Fatal(err)
			}
			if pins := runCheckoutGit(t, archive, "for-each-ref", "--format=%(refname)"); pins != saved {
				t.Errorf("the deleted session's archive pins %q, want only %s", pins, saved)
			}
			for _, dir := range []string{captureDir(archive, run.ID), carryDir(archive, run.ID)} {
				if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("the deleted session's archive keeps %s (%v)", dir, err)
				}
			}
		})
	}
}

func TestAReleaseTakesNoDiskPromisedToOtherCopies(t *testing.T) {
	s := newProofSession(t)
	ctx, run := t.Context(), capturedRun(s)
	leaveUncommitted(t, s.checkout)
	receipts := mustCapture(t, s.e, run, 2)
	packs := func() string {
		return strings.Join(lsDir(t, s.repo+"/objects/pack"), " ")
	}
	before := packs()
	promise := func(bytes int64) {
		s.e.vmReceiveMu.Lock()
		s.e.vmReceiveReserved = bytes
		s.e.vmReceiveMu.Unlock()
	}

	promise(math.MaxInt64 / 2)
	if commit, err := s.e.PublishCaptured(ctx, run, receipts, "wip: a task", captureAuthor, nil); !errors.Is(err, ErrSnapshotStorageLimit) {
		t.Fatalf("a release with the free disk promised away = %q, %v, want ErrSnapshotStorageLimit", commit, err)
	}
	if tip := runCheckoutGit(t, s.repo, "rev-parse", "refs/heads/"+s.branch); tip != s.base {
		t.Fatalf("the refused release moved the branch to %s", tip)
	}
	if after := packs(); after != before {
		t.Fatalf("the refused release wrote packs: %s, were %s", after, before)
	}

	promise(0)
	commit := mustPublish(t, s.e, run, receipts)
	if tip := runCheckoutGit(t, s.repo, "rev-parse", "refs/heads/"+s.branch); tip != commit {
		t.Fatalf("with the disk free again the branch is at %s, want %s", tip, commit)
	}
}

func lsDir(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.Name()
	}
	return names
}
