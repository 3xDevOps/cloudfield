package scheduler

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// Every name the server makes for a session's branch takes its
// workspace's prefix as it is when the name is made: at launch, when the
// agent names it and at the first turn end. A
// prefix changed later leaves the branches named before it alone.
func TestSessionBranchesTakeTheWorkspacePrefix(t *testing.T) {
	t.Parallel()
	e, bare := namingEnv(t)
	ctx := t.Context()
	if err := e.db.SetWorkspaceBranchPrefix(ctx, e.ws.ID, "Team/"); err != nil {
		t.Fatal(err)
	}

	named := e.launchNamed(t, "fix the login bug", domain.LaunchOptions{})
	if named.Branch != "Team/fix-the-login-bug" {
		t.Fatalf("launch branch = %q, want Team/fix-the-login-bug", named.Branch)
	}
	branch, err := e.sched.NameBranch(ctx, named.ID, "auth/redirect", domain.BranchByAgent)
	if err != nil || branch != "Team/auth/redirect" {
		t.Fatalf("NameBranch = %q, %v; want Team/auth/redirect", branch, err)
	}
	if again, againErr := e.sched.NameBranch(ctx, named.ID, "auth/redirect", domain.BranchByAgent); againErr != nil || again != branch {
		t.Fatalf("naming it again the same = %q, %v; want %q", again, againErr, branch)
	}
	titled := e.launchNamed(t, "the page loops", domain.LaunchOptions{})
	if err = e.db.SetRunTitle(ctx, titled.ID, "Stop the loop"); err != nil {
		t.Fatal(err)
	}
	if row := e.endTurn(t, titled.ID); row.Branch != "Team/stop-the-loop" {
		t.Fatalf("branch after the first turn = %q, want Team/stop-the-loop", row.Branch)
	}

	if err = e.db.SetWorkspaceBranchPrefix(ctx, e.ws.ID, ""); err != nil {
		t.Fatal(err)
	}
	for run, want := range map[domain.RunID]string{named.ID: "Team/auth/redirect", titled.ID: "Team/stop-the-loop"} {
		row, getErr := e.db.GetRun(ctx, run)
		if getErr != nil || row.Branch != want || runGit(t, bare, "rev-parse", "--verify", "--quiet", "refs/heads/"+want) == "" {
			t.Fatalf("after the prefix changed, session %s has %v, %v; want %s kept", run, row, getErr, want)
		}
	}
	top := e.launchNamed(t, "fix the login bug", domain.LaunchOptions{})
	if top.Branch != "fix-the-login-bug" {
		t.Fatalf("launch branch with no prefix = %q, want fix-the-login-bug", top.Branch)
	}
	_, err = e.sched.NameBranch(ctx, top.ID, "main", domain.BranchByAgent)
	var perr *protocol.Error
	if !errors.As(err, &perr) || perr.Code != protocol.CodeInvalidParams || !strings.Contains(perr.Message, "it is a protected branch name") {
		t.Fatalf("NameBranch(main) with no prefix = %v, want it refused as protected", err)
	}
	other := e.launchNamed(t, "add tests", domain.LaunchOptions{})
	if branch, err = e.sched.NameBranch(ctx, other.ID, "fix-the-login-bug", domain.BranchByAgent); err != nil || branch != "fix-the-login-bug-"+shortRunID(other.ID) {
		t.Fatalf("NameBranch to a taken name = %q, %v; want the id form", branch, err)
	}
}

// The agent naming its branch again the same gets the name the first call
// gave, under a prefix that gave way to cloudfield/run- and in the session id
// form.
func TestNamingTheBranchAgainUnderAFallbackPrefix(t *testing.T) {
	t.Parallel()
	e, bare := namingEnv(t)
	ctx := t.Context()
	if err := e.db.SetWorkspaceBranchPrefix(ctx, e.ws.ID, "team/"); err != nil {
		t.Fatal(err)
	}
	runGit(t, bare, "update-ref", "refs/heads/team", "refs/heads/main")
	runGit(t, bare, "update-ref", "refs/heads/cloudfield/run-taken", "refs/heads/main")
	for name, run := range map[string]*domain.Run{"fix": e.launchNamed(t, "fix the login bug", domain.LaunchOptions{}), "taken": e.launchNamed(t, "add tests", domain.LaunchOptions{})} {
		branch, err := e.sched.NameBranch(ctx, run.ID, name, domain.BranchByAgent)
		if err != nil || !strings.HasPrefix(branch, "cloudfield/run-"+name) {
			t.Fatalf("NameBranch(%s) = %q, %v; want it under cloudfield/run-", name, branch, err)
		}
		if again, againErr := e.sched.NameBranch(ctx, run.ID, name, domain.BranchByAgent); againErr != nil || again != branch {
			t.Fatalf("naming it %s again = %q, %v; want %q", name, again, againErr, branch)
		}
	}
}

// With no prefix, a first turn end whose title would name the branch main
// gives it the session id form.
func TestFirstTurnEndWithNoPrefixSkipsAReservedName(t *testing.T) {
	t.Parallel()
	e, _ := namingEnv(t)
	ctx := t.Context()
	if err := e.db.SetWorkspaceBranchPrefix(ctx, e.ws.ID, ""); err != nil {
		t.Fatal(err)
	}
	run := e.launchNamed(t, "fix the login bug", domain.LaunchOptions{})
	if err := e.db.SetRunTitle(ctx, run.ID, "Main"); err != nil {
		t.Fatal(err)
	}
	if row, want := e.endTurn(t, run.ID), "main-"+shortRunID(run.ID); row.Branch != want {
		t.Fatalf("branch after the first turn = %q, want %q", row.Branch, want)
	}
}

// An extra repository's branch takes the prefix of its own workspace.
func TestAnExtraRepositoryTakesItsWorkspacePrefix(t *testing.T) {
	t.Parallel()
	e, seed := realGitEnv(t)
	seed(e.ws.ID)
	api := &domain.Workspace{Name: "my api", BaseBranch: "main"}
	if err := e.db.CreateWorkspace(t.Context(), api); err != nil {
		t.Fatal(err)
	}
	seed(api.ID)
	if err := e.db.SetWorkspaceBranchPrefix(t.Context(), api.ID, "api-"); err != nil {
		t.Fatal(err)
	}
	run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "wire the api", "fake", domain.LaunchTUI,
		domain.LaunchOptions{ExtraWorkspaces: []domain.WorkspaceID{api.ID}})
	if err != nil {
		t.Fatalf("LaunchWithOptions: %v", err)
	}
	if run.Branch != "cloudfield/wire-the-api" || len(run.Extras) != 1 || !strings.HasPrefix(run.Extras[0].Branch, "api-wire-the-api-") {
		t.Fatalf("branch %q, extras %+v; want cloudfield/wire-the-api and api-wire-the-api-<id>", run.Branch, run.Extras)
	}
}

// A spare is made, and claimed, under its workspace's prefix as it is at
// each step.
func TestASpareTakesTheWorkspacePrefix(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	ctx := t.Context()
	if err := e.db.SetWorkspaceBranchPrefix(ctx, e.ws.ID, "Team/"); err != nil {
		t.Fatal(err)
	}
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	if err := e.db.SetWorkspaceBranchPrefix(ctx, e.ws.ID, ""); err != nil {
		t.Fatal(err)
	}
	run, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong again", "claude", domain.LaunchACP, domain.LaunchOptions{})
	if err != nil || run.ID != spare {
		t.Fatalf("launch = %v, %v; want the spare %s claimed", run, err, spare)
	}
	e.git.mu.Lock()
	prefixes := slices.Clone(e.git.prefixes)
	e.git.mu.Unlock()
	if !slices.Contains(prefixes, "spare Team/") || !slices.Contains(prefixes, "claim ") || slices.Contains(prefixes, "claim Team/") {
		t.Fatalf("prefixes given to git = %q; want the spare made under Team/ and claimed with none", prefixes)
	}
}
