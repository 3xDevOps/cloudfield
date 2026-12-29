package gitengine

import (
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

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
			if pins := runCheckoutGit(t, archive, "for-each-ref", "--format=%(refname)", "refs/cloudfield-publish/"); pins != "" {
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
	if commit, err := s.e.PublishCaptured(ctx, run, receipts, "wip: a task", captureAuthor, nil); !errors.Is(err, ErrSnapshotStorageLimit) || errors.Is(err, ErrCapturePublishBound) {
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

func TestACapturedPublishDistinguishesALoweredBoundFromADiskShortage(t *testing.T) {
	for _, extra := range []bool{false, true} {
		name := "only checkout"
		if extra {
			name = "after the first branch moved"
		}
		t.Run(name, func(t *testing.T) {
			s := newProofSession(t)
			ctx, run := t.Context(), capturedRun(s)
			leaveUncommitted(t, s.checkout)
			repo, branch, checkout := s.repo, s.branch, s.checkout
			if extra {
				if _, err := s.e.InitWorkspaceRepo(ctx, "ws2"); err != nil {
					t.Fatal(err)
				}
				seedBareMain(t, s.e, "ws2")
				var err error
				if repo, err = s.e.repoPath("ws2"); err != nil {
					t.Fatal(err)
				}
				key := run.ID + "-r1"
				checkout, branch, err = s.e.CreateRunCheckout(ctx, "ws2", key, "main", "a task", "")
				if err != nil {
					t.Fatal(err)
				}
				run.Extras = []domain.RunRepo{{Key: key, WorkspaceID: "ws2", Branch: branch}}
			}
			writeCarryFile(t, filepath.Join(checkout, "edit.txt"), "keep this edit\n")
			ref := "refs/heads/" + branch
			before := runCheckoutGit(t, repo, "rev-parse", ref)
			receipts := mustCapture(t, s.e, run, 2)
			runCheckoutGit(t, repo, "config", boundKey, "64")
			for range 2 {
				_, err := s.e.PublishCaptured(ctx, run, receipts, "wip: a task", captureAuthor, nil)
				if !errors.Is(err, ErrCapturePublishBound) || !errors.Is(err, errPackTooLarge) {
					t.Fatalf("publish with a lower limit = %v, want a pack refusal the release can park", err)
				}
				if tip := runCheckoutGit(t, repo, "rev-parse", ref); tip != before {
					t.Fatalf("refusal moved %s from %s to %s", ref, before, tip)
				}
				if extra && runCheckoutGit(t, s.repo, "rev-parse", "refs/heads/"+s.branch) == s.base {
					t.Fatal("the first checkout did not publish")
				}
			}
			if data, err := os.ReadFile(filepath.Join(checkout, "edit.txt")); err != nil || string(data) != "keep this edit\n" {
				t.Fatalf("edit left for parking = %q, %v", data, err)
			}
		})
	}
}

func TestACapturedReleaseHonorsTheWorkspaceObjectChecks(t *testing.T) {
	s := newProofSession(t)
	run := capturedRun(s)
	writeCarryFile(t, filepath.Join(s.checkout, ".gitmodules"), "[unfinished\n")
	receipts := mustCapture(t, s.e, run, 2)
	runCheckoutGit(t, s.repo, "config", "fetch.fsckObjects", "true")
	runCheckoutGit(t, s.repo, "config", "fetch.fsck.gitmodulesParse", "error")
	_, err := s.e.PublishCaptured(t.Context(), run, receipts, "wip: a task", captureAuthor, nil)
	if !errors.Is(err, ErrObjectsRefused) || !strings.Contains(err.Error(), "gitmodulesParse") {
		t.Fatalf("publish with stricter workspace checks = %v, want an object refusal the release can park", err)
	}
	if tip := runCheckoutGit(t, s.repo, "rev-parse", "refs/heads/"+s.branch); tip != s.base {
		t.Fatalf("refusal moved the branch from %s to %s", s.base, tip)
	}
}
