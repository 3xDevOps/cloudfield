package scheduler

import (
	"os/exec"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestForkPRPushCannotAdvanceUpstreamDefault(t *testing.T) {
	e, seed := realGitEnv(t)
	ctx := t.Context()
	bare := seed(e.ws.ID)
	base := runGit(t, bare, "rev-parse", "main")
	tip := runGit(t, bare, "commit-tree", "main^{tree}", "-p", base, "-m", "fork work")
	ws := *e.ws
	ws.Origin = bare
	r := &domain.Run{ID: "run-fork", WorkspaceID: ws.ID, BaseBranch: "main", BaseCommit: tip, WorkingBranch: "main",
		StartPR: &domain.BranchPR{Repository: "upstream/project", HeadRepository: "contributor/project", HeadBranch: "main", BaseBranch: "main"}}
	dir, backup, err := e.sched.createCheckouts(ctx, r, &ws, "")
	if err != nil {
		t.Fatal(err)
	}
	r.Branch = backup
	check := func() {
		t.Helper()
		if got := runGit(t, dir, "rev-parse", "HEAD"); got != tip {
			t.Fatalf("checkout at %s, want fork tip %s", got, tip)
		}
		if got := runGit(t, dir, "remote"); got != "" {
			t.Fatalf("unexpected push destination: %s", got)
		}
		if err := exec.Command("git", "-C", dir, "push").Run(); err == nil || runGit(t, bare, "rev-parse", "main") != base {
			t.Fatal("a plain push could advance upstream main")
		}
	}
	check()
	reopen := func() {
		t.Helper()
		if removeErr := e.sched.cfg.Git.RemoveRunCheckout(ctx, r.ID); removeErr != nil {
			t.Fatal(removeErr)
		}
		origins, originErr := e.sched.checkoutOrigins(ctx, r, &ws)
		if originErr != nil {
			t.Fatal(originErr)
		}
		if _, reopenErr := e.sched.cfg.Git.ReopenRunCheckout(ctx, r, origins, false, false, ""); reopenErr != nil {
			t.Fatal(reopenErr)
		}
	}
	reopen()
	check()
	ws.Origin = "git@github.com:Contributor/Project.git"
	reopen()
	if got := runGit(t, dir, "remote", "get-url", "origin"); got != ws.Origin {
		t.Fatalf("push destination = %s, want configured fork %s", got, ws.Origin)
	}
}

// The workspace's upstream reaches the run's checkout, so a push or a
// pull request from inside the run goes where the workspace says.
func TestLaunchPassesWorkspaceOriginToTheCheckout(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	const origin = "https://github.com/acme/app.git"
	if err := e.db.SetWorkspaceOrigin(t.Context(), e.ws.ID, origin); err != nil {
		t.Fatalf("SetWorkspaceOrigin: %v", err)
	}

	run, _ := e.launchFake(t, "push from the session")
	if got := e.git.originFor(run.ID); got != origin {
		t.Fatalf("checkout origin = %q, want %q", got, origin)
	}
}
