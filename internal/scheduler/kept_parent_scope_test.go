package scheduler

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// A parent discards only what it was told of, a kept checkout. The files of
// a subsession's failed final commit, which nobody told it of and the
// server tries to commit again, stay for a person.
func TestAParentCannotDiscardAFailedFinalCommit(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	seed(e.ws.ID)
	parent, child := childOf(t, e, domain.LaunchOptions{})
	work := filepath.Join(child.Worktree, "work.txt")
	if err := os.WriteFile(work, []byte("only here\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(child.Worktree, ".git", "index.lock"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	child = closeEnded(t, e, child)
	before := e.refusals(t, child.ID)
	if len(before) != 1 || before[0].Outcome != domain.PublishCommitFailed {
		t.Fatalf("rows after the end %+v, want the failed commit alone", before)
	}
	var perr *protocol.Error
	if _, err := e.sched.DiscardKeptForParent(t.Context(), child.ID, parent.ID, func() error { return nil }); !errors.As(err, &perr) || perr.Code != protocol.CodeInvalidState {
		t.Fatalf("a parent's discard of a failed commit = %v, want it refused", err)
	}
	if _, err := os.Stat(work); err != nil {
		t.Fatalf("the refused discard lost the files: %v", err)
	}
	if after := e.refusals(t, child.ID); len(after) != 1 {
		t.Fatalf("rows after the refused discard %+v, want the failed commit's", after)
	}
	if err := e.sched.DiscardKept(t.Context(), child.ID, e.member.ID); err != nil {
		t.Fatalf("a person's discard of it: %v", err)
	}
}

// A subsession's kept checkout does not let its parent discard another
// repository's work that was never saved, which the parent was not told of:
// nothing is deleted, and the refusal names the repository. A keep of files
// no commit holds is refused the same way.
func TestAParentsDiscardRefusesUnsavedWorkOfAnotherRepository(t *testing.T) {
	t.Parallel()
	for outcome, spoil := range map[domain.PublishOutcome]func(t *testing.T, repo string, extra domain.RunRepo) string{
		domain.PublishCommitFailed: func(_ *testing.T, _ string, extra domain.RunRepo) string {
			return filepath.Join(extra.Worktree, ".git", "index.lock")
		},
		domain.PublishFailed: func(t *testing.T, repo string, extra domain.RunRepo) string {
			return branchLock(t, repo, extra.Branch)
		},
	} {
		t.Run(string(outcome), func(t *testing.T) {
			t.Parallel()
			e, seed := realGitEnv(t)
			seed(e.ws.ID)
			docs := &domain.Workspace{Name: "docs", BaseBranch: "main"}
			if err := e.db.CreateWorkspace(t.Context(), docs); err != nil {
				t.Fatal(err)
			}
			repo := seed(docs.ID)
			parent, child := childOf(t, e, domain.LaunchOptions{ExtraWorkspaces: []domain.WorkspaceID{docs.ID}})
			stashed(t)(child.Worktree)
			extra := child.Extras[0]
			work := filepath.Join(extra.Worktree, "work.txt")
			if err := os.WriteFile(work, []byte("only here\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(spoil(t, repo, extra), nil, 0o644); err != nil {
				t.Fatal(err)
			}
			child = closeEnded(t, e, child)
			before := e.refusals(t, child.ID)
			if len(before) != 2 || before[0].Outcome != domain.PublishCheckoutKept || before[1].Outcome != outcome {
				t.Fatalf("rows after the end %+v, want the kept checkout and %s", before, outcome)
			}
			attached := func() error { return nil }
			_, err := e.sched.DiscardKeptForParent(t.Context(), child.ID, parent.ID, attached)
			refusals := map[string]error{"discard": err}
			if outcome == domain.PublishCommitFailed {
				_, refusals["keep"] = e.sched.KeepForParent(t.Context(), child.ID, parent.ID, attached)
			}
			for what, err := range refusals {
				if err == nil || !strings.Contains(err.Error(), `repository "docs", branch `+extra.Branch+" ("+string(outcome)+")") {
					t.Errorf("%s = %v, want it refused with docs and %s named", what, err, outcome)
				}
			}
			for _, kept := range []string{work, child.Worktree} {
				if _, err := os.Stat(kept); err != nil {
					t.Errorf("a refusal deleted a checkout: %v", err)
				}
			}
			if after := e.refusals(t, child.ID); len(after) != 2 {
				t.Errorf("rows after the refusals %+v, want both", after)
			}
		})
	}
}
