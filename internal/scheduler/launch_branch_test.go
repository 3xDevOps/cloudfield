package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func refusedLaunch(t *testing.T, err error, why string) {
	t.Helper()
	var perr *protocol.Error
	if !errors.As(err, &perr) || perr.Code != protocol.CodeInvalidParams || !strings.Contains(perr.Message, why) {
		t.Fatalf("launch = %v, want invalid params saying %q", err, why)
	}
	if got, want := string(perr.Data), `{"reason":"invalid_branch_name","field":"branch"}`; got != want {
		t.Fatalf("launch refusal data = %s, want %s", got, want)
	}
}

// waitBranchSettled waits until the server has made run's branch name
// final for its session, as the end of a turn does.
func (e *testEnv) waitBranchSettled(t *testing.T, run domain.RunID) {
	t.Helper()
	waitFor(t, "the turn end to settle the branch name", func() bool {
		entry := e.sched.namingEntry(run)
		if entry == nil {
			return false
		}
		entry.branchMu.Lock()
		defer entry.branchMu.Unlock()
		return entry.branchFinal
	})
}

// A launch with a branch name gets exactly that branch, final from the
// start: the agent cannot rename it, and the first turn end keeps it.
func TestALaunchNamedBranchIsExactAndFinal(t *testing.T) {
	t.Parallel()
	e, bare := namingEnv(t)
	ctx := t.Context()
	run := e.launchNamed(t, "fix the login bug", domain.LaunchOptions{Branch: "  Team/Login-Fix "})
	const want = "Team/Login-Fix"
	if run.Branch != want {
		t.Fatalf("branch = %q, want %q", run.Branch, want)
	}
	if out := runGit(t, bare, "branch", "--list", want); !strings.Contains(out, want) {
		t.Fatalf("repository has no %s", want)
	}
	if head := runGit(t, run.Worktree, "rev-parse", "--abbrev-ref", "HEAD"); head != want {
		t.Fatalf("checkout on %q, want %q", head, want)
	}
	row, err := e.db.GetRun(ctx, run.ID)
	if err != nil || row.Branch != want || row.BranchSource != domain.BranchLaunch {
		t.Fatalf("stored branch = %+v, %v; want %q named at launch", row, err, want)
	}

	_, err = e.sched.NameBranch(ctx, run.ID, "something-else", domain.BranchByAgent)
	refusedName(t, err, want, "it was named at launch", keepName)
	if err = e.db.SetRunTitle(ctx, run.ID, "Fix the login redirect"); err != nil {
		t.Fatal(err)
	}
	e.endTurn(t, run.ID)
	e.waitBranchSettled(t, run.ID)
	if row, err = e.db.GetRun(ctx, run.ID); err != nil || row.Branch != want || row.BranchSource != domain.BranchLaunch {
		t.Fatalf("after the turn end: %+v, %v; want %q named at launch", row, err, want)
	}
	if heads := runGit(t, bare, "for-each-ref", "--format=%(refname:short)", "refs/heads/"); heads != want+"\nmain" {
		t.Fatalf("branches of the repository after the turn end:\n%s", heads)
	}
}

func TestContinueBranchDoesNotMoveSharedWork(t *testing.T) {
	e, bare := namingEnv(t)
	ctx := t.Context()
	base := runGit(t, bare, "rev-parse", "main")
	runGit(t, bare, "branch", "release/next", base)
	for _, working := range []string{"release/next", "main"} {
		r := e.launchNamed(t, "work on the release", domain.LaunchOptions{Base: &domain.LaunchBase{Commit: base, Branch: "main", WorkingBranch: working}})
		if r.WorkingBranch != working || r.Branch == working || r.Branch == "main" || runGit(t, r.Worktree, "branch", "--show-current") != working {
			t.Fatalf("working branch = %q, backup = %q; want independent checkout of %q", r.WorkingBranch, r.Branch, working)
		}
		runGit(t, r.Worktree, "-c", "user.name=Editor", "-c", "user.email=editor@example.org", "commit", "--allow-empty", "-m", "local work")
		tip := runGit(t, r.Worktree, "rev-parse", "HEAD")
		if _, err := e.sched.cfg.Git.PublishRunBranch(ctx, r.ID); err != nil {
			t.Fatal(err)
		}
		if runGit(t, bare, "rev-parse", r.Branch) != tip || runGit(t, bare, "rev-parse", working) != base {
			t.Fatalf("saving moved the shared %s branch or missed the backup", working)
		}
		if _, err := e.sched.NameBranch(ctx, r.ID, "renamed", domain.BranchByAgent); err == nil {
			t.Fatal("a continued branch was renamed by the agent")
		}
	}
}

// A blank name lets the server name the branch, as a launch without one.
func TestALaunchWithABlankBranchNameNamesItAsBefore(t *testing.T) {
	t.Parallel()
	e, _ := namingEnv(t)
	run := e.launchNamed(t, "fix the login bug", domain.LaunchOptions{Branch: "  "})
	row, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil || row.Branch != "cloudfield/fix-the-login-bug" || row.BranchSource != "" {
		t.Fatalf("stored branch = %+v, %v; want the automatic name, not final", row, err)
	}
}

// A launch whose name the repository cannot give it is refused with the
// reason, and leaves no session, sandbox, branch or marker behind.
func TestALaunchRefusedForItsBranchNameLeavesNothing(t *testing.T) {
	t.Parallel()
	e, bare := namingEnv(t)
	ctx := t.Context()
	other := e.launchNamed(t, "fix the login bug", domain.LaunchOptions{})
	runGit(t, bare, "update-ref", "refs/heads/team/x", "refs/heads/main")
	refs := func() string {
		return runGit(t, bare, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads", "refs/cloudfield")
	}
	sandboxes := func() int {
		e.rt.mu.Lock()
		defer e.rt.mu.Unlock()
		return len(e.rt.containers)
	}
	beforeRefs, beforeSandboxes := refs(), sandboxes()
	refused := map[string]string{
		other.Branch: "a branch of that name already exists",
		"team/x":     "a branch of that name already exists",
		"team":       "it nests with the branch team/x",
		"main":       "it is a protected branch name",
		"a..b":       "git check-ref-format refuses it",
		"refs/x":     "it starts with refs/",
	}
	for _, c := range "$`;|&<>()'\"!#{}" {
		name := "fix/" + string(c) + "x"
		refused[name] = fmt.Sprintf("invalid branch name %q: it contains %c, which is not allowed in a session branch name", name, c)
	}
	for name, why := range refused {
		_, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "another task", "fake", domain.LaunchTUI, domain.LaunchOptions{Branch: name})
		refusedLaunch(t, err, why)
		runs, err := e.db.ListRunsByMember(ctx, e.member.ID)
		if err != nil || len(runs) != 1 {
			t.Fatalf("sessions after the launch named %q: %v, %v; want only %s", name, runIDsOf(runs), err, other.ID)
		}
		if got := sandboxes(); got != beforeSandboxes {
			t.Fatalf("sandboxes after the launch named %q: %d, want %d", name, got, beforeSandboxes)
		}
		if got := refs(); got != beforeRefs {
			t.Fatalf("refs after the launch named %q:\n%s\nwant:\n%s", name, got, beforeRefs)
		}
	}
}

// A session with extra repositories gets the name in its primary
// repository only; each extra keeps its automatic name.
func TestALaunchNameIsThePrimaryRepositorysBranch(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	seed(e.ws.ID)
	api := &domain.Workspace{Name: "my api", BaseBranch: "main"}
	if err := e.db.CreateWorkspace(t.Context(), api); err != nil {
		t.Fatal(err)
	}
	seed(api.ID)
	run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "wire the api", "fake", domain.LaunchTUI,
		domain.LaunchOptions{ExtraWorkspaces: []domain.WorkspaceID{api.ID}, Branch: "Wire/API"})
	if err != nil {
		t.Fatalf("LaunchWithOptions: %v", err)
	}
	if run.Branch != "Wire/API" || len(run.Extras) != 1 || !strings.HasPrefix(run.Extras[0].Branch, domain.DefaultBranchPrefix+"wire-the-api-") {
		t.Fatalf("branch %q, extras %+v; want Wire/API and an automatic extra", run.Branch, run.Extras)
	}
}

// A launch that asks to wait behind others is refused for its name
// instead of waiting.
func TestALaunchNameIsCheckedBeforeTheLaunchWaits(t *testing.T) {
	e := newTestEnv(t, nil)
	e.waitingIntent(t)
	e.git.mu.Lock()
	e.git.launchBranchErr = fmt.Errorf("%w %q: it is a protected branch name", gitengine.ErrBranchName, "main")
	e.git.mu.Unlock()
	_, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "asks to wait", "fake", domain.LaunchTUI,
		domain.LaunchOptions{Queue: true, Branch: "main"})
	refusedLaunch(t, err, "it is a protected branch name")
}

// takenAfterCheck is a GitEngine whose check finds every name free, as
// it does when another ref takes the name after the check.
type takenAfterCheck struct{ GitEngine }

func (takenAfterCheck) CheckLaunchBranch(_ context.Context, _ domain.WorkspaceID, _, name string) (string, error) {
	return strings.TrimSpace(name), nil
}

// A name taken between the launch's check and its reservation refuses the
// launch with the reason, and leaves no branch or marker in an extra
// repository.
func TestALaunchWhoseNameIsTakenAfterTheCheckIsRefused(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t, func(cfg *Config) { cfg.Git = takenAfterCheck{cfg.Git} })
	bare := seed(e.ws.ID)
	api := &domain.Workspace{Name: "my api", BaseBranch: "main"}
	if err := e.db.CreateWorkspace(t.Context(), api); err != nil {
		t.Fatal(err)
	}
	apiBare := seed(api.ID)
	runGit(t, bare, "update-ref", "refs/heads/Taken", "refs/heads/main")
	refs := func() string {
		return runGit(t, apiBare, "for-each-ref", "--format=%(refname) %(objectname)")
	}
	before := refs()
	_, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "wire the api", "fake", domain.LaunchTUI,
		domain.LaunchOptions{ExtraWorkspaces: []domain.WorkspaceID{api.ID}, Branch: "Taken"})
	refusedLaunch(t, err, `"Taken": a branch of that name already exists`)
	if got := refs(); got != before {
		t.Fatalf("refs of the extra repository after the refused launch:\n%s\nwant:\n%s", got, before)
	}
}

// A launch that claims the spare gives it exactly the name; one refused
// before the claim leaves the spare, and one refused at the claim does
// not go on cold.
func TestALaunchThatClaimsTheSpareTakesItsBranchName(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	ctx := t.Context()
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	launch := func(name string) (*domain.Run, error) {
		return e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong again", "claude", domain.LaunchACP, domain.LaunchOptions{Branch: name})
	}

	e.git.mu.Lock()
	e.git.launchBranchErr = fmt.Errorf("%w %q: a branch of that name already exists", gitengine.ErrBranchName, "Taken")
	e.git.mu.Unlock()
	_, err := launch("Taken")
	refusedLaunch(t, err, "a branch of that name already exists")
	if got := e.spare(); got != spare {
		t.Fatalf("spare after the refused launch = %q, want %q kept", got, spare)
	}
	e.git.mu.Lock()
	e.git.launchBranchErr = nil
	e.git.mu.Unlock()

	run, err := launch("Team/Login")
	if err != nil || run.ID != spare {
		t.Fatalf("launch = %v, %v; want the spare %s claimed", run, err, spare)
	}
	row, err := e.db.GetRun(ctx, run.ID)
	if err != nil || row.Branch != "Team/Login" || row.BranchSource != domain.BranchLaunch {
		t.Fatalf("stored branch = %+v, %v; want Team/Login named at launch", row, err)
	}

	next := e.waitSpare(t)
	e.git.mu.Lock()
	e.git.nameErr = fmt.Errorf("%w %q: a branch of that name already exists", gitengine.ErrBranchName, "Raced")
	e.git.mu.Unlock()
	_, err = launch("Raced")
	refusedLaunch(t, err, "a branch of that name already exists")
	runs, err := e.db.ListRunsByMember(ctx, e.member.ID)
	if err != nil || len(runs) != 2 {
		t.Fatalf("sessions after the claim refused its name: %v, %v; want no cold launch beside the two", runIDsOf(runs), err)
	}
	waitFor(t, "the missed spare to go", func() bool {
		return slices.Contains(e.git.releasedSpares(), next)
	})
}
