package scheduler

import (
	"errors"
	"os"
	"path/filepath"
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
