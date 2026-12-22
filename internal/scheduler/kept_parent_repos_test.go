package scheduler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// A keep removes the checkouts of all of a subsession's repositories or of
// none: one whose branch cannot take its commits now keeps the others too.
func TestAParentsKeepRemovesEveryRepositoryOrNone(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	seed(e.ws.ID)
	docs := &domain.Workspace{Name: "docs", BaseBranch: "main"}
	if err := e.db.CreateWorkspace(t.Context(), docs); err != nil {
		t.Fatal(err)
	}
	docsRepo := seed(docs.ID)
	parent, child := childOf(t, e, domain.LaunchOptions{ExtraWorkspaces: []domain.WorkspaceID{docs.ID}})
	stashed(t)(child.Worktree)
	extra := child.Extras[0].Worktree
	if err := os.WriteFile(filepath.Join(extra, "work.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lock := branchLock(t, docsRepo, child.Extras[0].Branch)
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	child = closeEnded(t, e, child)
	e.sched.sweepKept(t, t.Context())

	_, err := e.sched.KeepForParent(t.Context(), child.ID, parent.ID, func() error { return nil })
	if err == nil || !strings.Contains(err.Error(), "stays") {
		t.Fatalf("KeepForParent = %v, want it refused for the repository that cannot be published", err)
	}
	for _, dir := range []string{child.Worktree, extra} {
		if _, statErr := os.Stat(dir); statErr != nil {
			t.Errorf("a refused keep removed a checkout: %v", statErr)
		}
	}
	if err = os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if _, err = e.sched.KeepForParent(t.Context(), child.ID, parent.ID, func() error { return nil }); err != nil {
		t.Fatalf("KeepForParent once every repository can go: %v", err)
	}
	for _, dir := range []string{child.Worktree, extra} {
		if _, statErr := os.Stat(dir); !os.IsNotExist(statErr) {
			t.Errorf("checkout %s after the keep = %v, want it gone", dir, statErr)
		}
	}
}
