package scheduler

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/linear"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// namingEnv launches sessions on a real git engine whose sandboxes run git
// in their checkouts, as a container's does.
func namingEnv(t *testing.T) (*testEnv, string) {
	t.Helper()
	e, seed := realGitEnv(t)
	bare := seed(e.ws.ID)
	e.rt.mu.Lock()
	e.rt.execHandler = func(id runtime.ID, argv []string) (int, string, error) {
		if argv[0] != "git" {
			return 0, "", nil
		}
		c, err := e.rt.get(id)
		if err != nil {
			return 0, "", err
		}
		out, err := exec.Command("git", append([]string{"-C", c.spec.WorktreeHostPath}, argv[1:]...)...).Output()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode(), string(out), nil
		}
		return 0, string(out), err
	}
	e.rt.mu.Unlock()
	return e, bare
}

func (e *testEnv) launchNamed(t *testing.T, task string, opts domain.LaunchOptions) *domain.Run {
	t.Helper()
	run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, task, "fake", domain.LaunchTUI, opts)
	if err != nil {
		t.Fatalf("LaunchWithOptions: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	return run
}

const (
	keepName          = ". Keep the name and describe the change in the pull request title."
	keepNameAndTiming = keepName + " Next time, name the branch at launch or during the first turn."
)

func refusedName(t *testing.T, err error, branch, why, advice string) {
	t.Helper()
	want := "Cannot rename " + branch + " because " + why + advice
	var perr *protocol.Error
	if !errors.As(err, &perr) || perr.Code != protocol.CodeInvalidState || perr.Message != want {
		t.Fatalf("NameBranch = %v, want %q", err, want)
	}
}

const fallbackReason = "Cloudfield locked the name when the first turn ended, the branch was pulled or pushed, or the session ended"

// endTurn reports the end of run's turn and waits until the server has
// made its branch's name final.
func (e *testEnv) endTurn(t *testing.T, run domain.RunID) *domain.Run {
	t.Helper()
	for _, r := range []agentstatus.Report{{State: agentstatus.Working, TurnStart: true}, {State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}} {
		if err := e.sched.ReportAgentState(t.Context(), run, r); err != nil {
			t.Fatalf("report %+v: %v", r, err)
		}
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		why, err := e.db.BranchFinal(t.Context(), run)
		if err != nil {
			t.Fatal(err)
		}
		if why != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the branch's name never became final at the turn end")
		}
		time.Sleep(10 * time.Millisecond)
	}
	row, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

// The agent names its branch once, in the repository, its checkout and
// the session's record; a second name is refused, the same one is not.
func TestAgentNamesItsBranchOnce(t *testing.T) {
	t.Parallel()
	e, bare := namingEnv(t)
	ctx := t.Context()
	sub := e.subscribe(t)
	run := e.launchNamed(t, "fix the login bug", domain.LaunchOptions{})
	old := run.Branch

	branch, err := e.sched.NameBranch(ctx, run.ID, "Login/Redirect", domain.BranchByAgent)
	if want := "cloudfield/login/redirect"; err != nil || branch != want {
		t.Fatalf("NameBranch = %q, %v; want %q", branch, err, want)
	}
	if heads := runGit(t, bare, "for-each-ref", "--format=%(refname:short)", "refs/heads/"); heads != "cloudfield/login/redirect\nmain" {
		t.Fatalf("branches of the repository:\n%s", heads)
	}
	if head, cfg := runGit(t, run.Worktree, "rev-parse", "--abbrev-ref", "HEAD"), runGit(t, run.Worktree, "config", "cloudfield.branch"); head != branch || cfg != branch {
		t.Fatalf("checkout on %q with cloudfield.branch %q, want %q", head, cfg, branch)
	}
	row, err := e.db.GetRun(ctx, run.ID)
	if err != nil || row.Branch != branch {
		t.Fatalf("stored branch = %v, %v; want %q", row, err, branch)
	}
	waitForEvent(t, sub, func(ev events.Event) bool {
		p, ok := ev.Payload.(events.GitBranchRenamedPayload)
		return ok && ev.RunID == run.ID && p.From == old && p.To == branch
	})

	_, err = e.sched.NameBranch(ctx, run.ID, "something-else", domain.BranchByAgent)
	refusedName(t, err, branch, "the agent already named it", keepName)
	if again, err := e.sched.NameBranch(ctx, run.ID, "login/redirect", domain.BranchByAgent); err != nil || again != branch {
		t.Fatalf("naming it again the same = %q, %v; want %q", again, err, branch)
	}
	// The turn end keeps the agent's name.
	if row = e.endTurn(t, run.ID); row.Branch != branch {
		t.Fatalf("branch after the turn end = %q, want %q", row.Branch, branch)
	}
}

// A name the checkout cannot take, because a local branch there holds it,
// is refused, and the session keeps its branch everywhere.
func TestANameTheCheckoutRefusesKeepsTheBranch(t *testing.T) {
	t.Parallel()
	e, bare := namingEnv(t)
	ctx := t.Context()
	run := e.launchNamed(t, "fix the login bug", domain.LaunchOptions{})
	runGit(t, run.Worktree, "branch", "cloudfield/redirect")
	if branch, err := e.sched.NameBranch(ctx, run.ID, "redirect", domain.BranchByAgent); err == nil {
		t.Fatalf("NameBranch = %q, want the checkout's refusal", branch)
	}
	if row, err := e.db.GetRun(ctx, run.ID); err != nil || row.Branch != run.Branch {
		t.Fatalf("stored branch = %v, %v; want %q", row, err, run.Branch)
	}
	if head := runGit(t, run.Worktree, "rev-parse", "--abbrev-ref", "HEAD"); head != run.Branch {
		t.Fatalf("checkout on %q, want %q", head, run.Branch)
	}
	if out := runGit(t, bare, "branch", "--list", run.Branch); !strings.Contains(out, run.Branch) {
		t.Fatalf("repository lost %s", run.Branch)
	}
}

// A name a ref holds gets the session's id; one that is no name is refused.
func TestAgentNameThatIsTakenGetsTheSessionID(t *testing.T) {
	t.Parallel()
	e, bare := namingEnv(t)
	ctx := t.Context()
	run := e.launchNamed(t, "fix the login bug", domain.LaunchOptions{})
	runGit(t, bare, "update-ref", "refs/heads/cloudfield/taken", "refs/heads/main")

	_, err := e.sched.NameBranch(ctx, run.ID, "not a name!", domain.BranchByAgent)
	var perr *protocol.Error
	if !errors.As(err, &perr) || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("NameBranch(not a name!) = %v, want invalid params", err)
	}
	branch, err := e.sched.NameBranch(ctx, run.ID, "taken", domain.BranchByAgent)
	if want := "cloudfield/taken-" + shortRunID(run.ID); err != nil || branch != want {
		t.Fatalf("NameBranch(taken) = %q, %v; want %q", branch, err, want)
	}
}

func shortRunID(run domain.RunID) string {
	_, random, _ := strings.Cut(string(run), "-")
	return random
}

// An agent that names nothing gets the Linear key and the title at its
// first turn end, and may not name it after.
func TestFirstTurnEndNamesTheBranchAfterTheTitle(t *testing.T) {
	t.Parallel()
	e, bare := namingEnv(t)
	ctx := t.Context()
	run := e.launchNamed(t, "the login page loops", domain.LaunchOptions{LinearIssueURL: "https://linear.app/acme/issue/ENG-12"})
	if err := e.db.SetRunTitle(ctx, run.ID, "Fix the login redirect"); err != nil {
		t.Fatal(err)
	}
	want := "cloudfield/eng-12-fix-the-login-redirect"
	if row := e.endTurn(t, run.ID); row.Branch != want {
		t.Fatalf("branch after the first turn = %q, want %q", row.Branch, want)
	}
	if head := runGit(t, run.Worktree, "rev-parse", "--abbrev-ref", "HEAD"); head != want {
		t.Fatalf("checkout on %q, want %q", head, want)
	}
	if out := runGit(t, bare, "branch", "--list", want); !strings.Contains(out, want) {
		t.Fatalf("repository has no %s", want)
	}
	_, err := e.sched.NameBranch(ctx, run.ID, "too-late", domain.BranchByAgent)
	refusedName(t, err, want, fallbackReason, keepNameAndTiming)
}

// A session with a Linear issue and no title gets the key and its task
// without the issue's link.
func TestFirstTurnEndWithoutATitleNamesTheBranchAfterTheIssue(t *testing.T) {
	t.Parallel()
	e, _ := namingEnv(t)
	for task, want := range map[string]string{
		"Tidy the landing page https://linear.app/acme/issue/ENG-12/tidy-it": "cloudfield/eng-12-tidy-the-landing-page",
		"https://linear.app/acme/issue/ENG-13":                               "cloudfield/eng-13",
	} {
		run := e.launchNamed(t, task, domain.LaunchOptions{LinearIssueURL: linear.FindIssueURL(task)})
		if row := e.endTurn(t, run.ID); row.Branch != want {
			t.Fatalf("branch of %q after the first turn = %q, want %q", task, row.Branch, want)
		}
		if head := runGit(t, run.Worktree, "rev-parse", "--abbrev-ref", "HEAD"); head != want {
			t.Fatalf("checkout of %q on %q, want %q", task, head, want)
		}
	}
}

// A branch something outside the server holds by its name keeps it: one
// pushed to a remote, one a member pulled, one a pull request was opened
// from, or one a subsession started from.
func TestBranchOthersHoldKeepsItsName(t *testing.T) {
	t.Parallel()
	e, _ := namingEnv(t)
	ctx := t.Context()

	pushed := e.launchNamed(t, "fix the login bug", domain.LaunchOptions{})
	runGit(t, pushed.Worktree, "update-ref", "refs/remotes/origin/"+pushed.Branch, "HEAD")
	_, err := e.sched.NameBranch(ctx, pushed.ID, "other", domain.BranchByAgent)
	refusedName(t, err, pushed.Branch, "it was pushed to origin/"+pushed.Branch, keepNameAndTiming)
	if err = e.db.SetRunTitle(ctx, pushed.ID, "A title"); err != nil {
		t.Fatal(err)
	}
	if row := e.endTurn(t, pushed.ID); row.Branch != pushed.Branch {
		t.Fatalf("pushed branch after the turn end = %q, want %q", row.Branch, pushed.Branch)
	}

	tracked := e.launchNamed(t, "tidy the docs", domain.LaunchOptions{})
	runGit(t, tracked.Worktree, "config", "branch."+tracked.Branch+".remote", "origin")
	_, err = e.sched.NameBranch(ctx, tracked.ID, "other", domain.BranchByAgent)
	refusedName(t, err, tracked.Branch, "it tracks a remote branch", keepNameAndTiming)
	// The name stays final once the checkout forgets the remote.
	runGit(t, tracked.Worktree, "config", "--unset", "branch."+tracked.Branch+".remote")
	_, err = e.sched.NameBranch(ctx, tracked.ID, "other", domain.BranchByAgent)
	refusedName(t, err, tracked.Branch, fallbackReason, keepNameAndTiming)

	pulled := e.launchNamed(t, "add a test", domain.LaunchOptions{})
	if err = e.sched.FinalizeBranch(ctx, pulled.ID); err != nil {
		t.Fatal(err)
	}
	_, err = e.sched.NameBranch(ctx, pulled.ID, "other", domain.BranchByAgent)
	refusedName(t, err, pulled.Branch, fallbackReason, keepNameAndTiming)

	reviewed := e.launchNamed(t, "open a pull request", domain.LaunchOptions{})
	if err = e.db.RecordRunPullRequest(ctx, &store.RunPullRequest{RunID: reviewed.ID, Repository: "acme/app", Number: 7, URL: "https://github.com/acme/app/pull/7", State: "open", ObservedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	_, err = e.sched.NameBranch(ctx, reviewed.ID, "other", domain.BranchByAgent)
	refusedName(t, err, reviewed.Branch, "a pull request was recorded for this session", keepNameAndTiming)

	parent := e.launchNamed(t, "start a subsession", domain.LaunchOptions{})
	if err = e.sched.FinalizeBranch(ctx, parent.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err = e.db.ReserveChild(ctx, e.child(parent, "review", "", testBaseCommit)); err != nil {
		t.Fatal(err)
	}
	_, err = e.sched.NameBranch(ctx, parent.ID, "other", domain.BranchByAgent)
	refusedName(t, err, parent.Branch, "a subsession was started from it", keepNameAndTiming)
}

// The idle a mode switch reports ends no turn, so it names no branch.
func TestModeSwitchIdleDoesNotNameTheBranch(t *testing.T) {
	t.Parallel()
	e, _ := namingEnv(t)
	ctx := t.Context()
	run := e.launchNamed(t, "fix the login bug", domain.LaunchOptions{})
	if err := e.db.SetRunTitle(ctx, run.ID, "Fix the login redirect"); err != nil {
		t.Fatal(err)
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	entry.switching = domain.LaunchTUI
	e.sched.mu.Unlock()
	for _, r := range []agentstatus.Report{{State: agentstatus.Working, TurnStart: true}, {State: agentstatus.Idle, Reason: agentstatus.ReasonIdle}} {
		if err := e.sched.ReportAgentState(ctx, run.ID, r); err != nil {
			t.Fatalf("report %+v: %v", r, err)
		}
	}
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if why, err := e.db.BranchFinal(ctx, run.ID); err != nil || why != "" {
			t.Fatalf("BranchFinal during a mode switch = %q, %v; want the name still open", why, err)
		}
	}
	e.sched.mu.Lock()
	entry.switching = ""
	e.sched.mu.Unlock()
	if row := e.endTurn(t, run.ID); row.Branch != "cloudfield/fix-the-login-redirect" {
		t.Fatalf("branch after the next turn end = %q", row.Branch)
	}
}

// A session that ended keeps its branch's name.
func TestEndedSessionKeepsItsBranchName(t *testing.T) {
	t.Parallel()
	e, _ := namingEnv(t)
	ctx := t.Context()
	run := e.launchNamed(t, "fix the login bug", domain.LaunchOptions{})
	if err := e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunMerged)
	_, err := e.sched.NameBranch(ctx, run.ID, "other", domain.BranchByAgent)
	refusedName(t, err, "the branch", "the session has ended", keepNameAndTiming)
	// Recorded, so a resumed session keeps the name too.
	if why, finalErr := e.db.BranchFinal(ctx, run.ID); finalErr != nil || why != fallbackReason {
		t.Fatalf("BranchFinal of an ended session = %q, %v; want its name final", why, finalErr)
	}
}

// A server that stopped after the repository's branch moved, before the
// store and the checkout took the new name, brings both to it when the
// name is next made final.
func TestARenameAServerStoppedInReachesTheStoreAndCheckout(t *testing.T) {
	t.Parallel()
	e, _ := namingEnv(t)
	ctx := t.Context()
	sub := e.subscribe(t)
	run := e.launchNamed(t, "fix the login bug", domain.LaunchOptions{})
	moved, err := e.sched.cfg.Git.RenameRunBranch(ctx, run.ID, domain.DefaultBranchPrefix, "login/redirect", false, nil)
	if err != nil {
		t.Fatalf("RenameRunBranch: %v", err)
	}
	if err = e.sched.FinalizeBranch(ctx, run.ID); err != nil {
		t.Fatalf("FinalizeBranch: %v", err)
	}
	if row, getErr := e.db.GetRun(ctx, run.ID); getErr != nil || row.Branch != moved {
		t.Fatalf("stored branch = %v, %v; want %q", row, getErr, moved)
	}
	if head, cfg := runGit(t, run.Worktree, "rev-parse", "--abbrev-ref", "HEAD"), runGit(t, run.Worktree, "config", "cloudfield.branch"); head != moved || cfg != moved {
		t.Fatalf("checkout on %q with cloudfield.branch %q, want %q", head, cfg, moved)
	}
	waitForEvent(t, sub, func(ev events.Event) bool {
		p, ok := ev.Payload.(events.GitBranchRenamedPayload)
		return ok && ev.RunID == run.ID && p.From == run.Branch && p.To == moved
	})
}

// A request cancelled once the repository's branch moved still records the
// new name: the move is not undone by the cancel.
func TestACancelledNameRequestStillRecordsTheMove(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login bug", "fake", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	e.rt.mu.Lock()
	e.rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		if len(argv) > 2 && argv[1] == "config" && argv[2] == "--get" {
			return 1, "", nil
		}
		return 0, "", nil
	}
	e.rt.mu.Unlock()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e.git.mu.Lock()
	e.git.renamed = cancel
	e.git.mu.Unlock()
	branch, err := e.sched.NameBranch(ctx, run.ID, "login-redirect", domain.BranchByAgent)
	if err != nil || branch != "cloudfield/login-redirect" {
		t.Fatalf("NameBranch = %q, %v", branch, err)
	}
	row, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil || row.Branch != branch {
		t.Fatalf("stored branch = %v, %v; want %q", row, err, branch)
	}
}

// A request cancelled after the repository's branch moved still renames
// the checkout's, so the two never disagree.
func TestACancelAfterTheMoveStillRenamesTheCheckout(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the login bug", "fake", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	var mu sync.Mutex
	var renamedInCheckout bool
	e.rt.mu.Lock()
	e.rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		if len(argv) > 2 && argv[1] == "config" && argv[2] == "--get" {
			return 1, "", nil
		}
		if len(argv) > 2 && argv[1] == "branch" && argv[2] == "-m" {
			mu.Lock()
			renamedInCheckout = true
			mu.Unlock()
		}
		return 0, "", nil
	}
	e.rt.mu.Unlock()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e.git.mu.Lock()
	e.git.moved = cancel
	e.git.mu.Unlock()
	branch, err := e.sched.NameBranch(ctx, run.ID, "login-redirect", domain.BranchByAgent)
	if err != nil || branch != "cloudfield/login-redirect" {
		t.Fatalf("NameBranch = %q, %v", branch, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !renamedInCheckout {
		t.Fatal("the checkout's branch was not renamed after the request was cancelled")
	}
}

// A Background session's exit waits for the rename its result started:
// the diff watch stops and the final publish runs only after it.
func TestBackgroundExitWaitsForItsBranchName(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "fix the login bug", "fake", domain.LaunchHeadless)
	if err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	if err = e.db.SetRunTitle(ctx, run.ID, "Fix the login redirect"); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var order []string
	note := func(step string) {
		mu.Lock()
		defer mu.Unlock()
		order = append(order, step)
	}
	renaming, stopped := make(chan struct{}), make(chan struct{})
	var renameOnce, stopOnce sync.Once
	e.git.mu.Lock()
	e.git.stopWatchHook = func(r domain.RunID) {
		if r == run.ID {
			note("stop watch")
			stopOnce.Do(func() { close(stopped) })
		}
	}
	e.git.mu.Unlock()
	e.rt.mu.Lock()
	e.rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		switch {
		case len(argv) > 2 && argv[1] == "config" && argv[2] == "--get":
			return 1, "", nil
		case len(argv) > 2 && argv[1] == "branch" && argv[2] == "-m":
			renameOnce.Do(func() { close(renaming) })
			select {
			case <-stopped:
			case <-time.After(time.Second):
			}
			note("rename")
		}
		return 0, "", nil
	}
	e.rt.mu.Unlock()

	go e.sched.TurnEnded(run.ID, "done")
	select {
	case <-renaming:
	case <-time.After(waitTimeout):
		t.Fatal("the turn end never renamed the branch")
	}
	e.rt.byName(string(run.ID)).exitNow(0)
	row := e.waitStoreStatus(t, run.ID, domain.RunCompleted)
	mu.Lock()
	got := slices.Clone(order)
	mu.Unlock()
	if len(got) < 2 || got[0] != "rename" || got[1] != "stop watch" {
		t.Fatalf("steps = %v, want the rename before the watch stopped", got)
	}
	if want := "cloudfield/fix-the-login-redirect"; row.Branch != want {
		t.Fatalf("branch = %q, want %q", row.Branch, want)
	}
}

// A close or a kill that comes while the agent's rename runs waits for it:
// the end stops the diff watch and publishes only after it, and refuses a
// rename once it has begun.
func TestAnEndWaitsForTheRenameInFlight(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		outcome domain.RunStatus
		end     func(ctx context.Context, e *testEnv, run domain.RunID) error
	}{
		{"close", domain.RunMerged, func(ctx context.Context, e *testEnv, run domain.RunID) error {
			return e.sched.CloseRun(ctx, run, e.member.ID, domain.RunMerged)
		}},
		{"kill", domain.RunAbandoned, func(ctx context.Context, e *testEnv, run domain.RunID) error {
			return e.sched.Kill(ctx, run, e.member.ID)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			ctx := t.Context()
			run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "fix the login bug", "fake", domain.LaunchTUI)
			if err != nil {
				t.Fatal(err)
			}
			e.waitStoreStatus(t, run.ID, domain.RunRunning)
			var mu sync.Mutex
			var order []string
			note := func(step string) {
				mu.Lock()
				defer mu.Unlock()
				order = append(order, step)
			}
			renaming, stopped := make(chan struct{}), make(chan struct{})
			var renameOnce, stopOnce sync.Once
			e.git.mu.Lock()
			e.git.stopWatchHook = func(r domain.RunID) {
				if r == run.ID {
					note("stop watch")
					stopOnce.Do(func() { close(stopped) })
				}
			}
			e.git.mu.Unlock()
			e.rt.mu.Lock()
			e.rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
				switch {
				case len(argv) > 2 && argv[1] == "config" && argv[2] == "--get":
					return 1, "", nil
				case len(argv) > 2 && argv[1] == "branch" && argv[2] == "-m":
					renameOnce.Do(func() { close(renaming) })
					select {
					case <-stopped:
					case <-time.After(time.Second):
					}
					note("rename")
				}
				return 0, "", nil
			}
			e.rt.mu.Unlock()

			named := make(chan error, 1)
			go func() {
				_, nameErr := e.sched.NameBranch(ctx, run.ID, "login-redirect", domain.BranchByAgent)
				named <- nameErr
			}()
			select {
			case <-renaming:
			case <-time.After(waitTimeout):
				t.Fatal("the agent's name never reached the checkout")
			}
			if err = tc.end(ctx, e, run.ID); err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			row := e.waitStoreStatus(t, run.ID, tc.outcome)
			if err = <-named; err != nil {
				t.Fatalf("NameBranch = %v", err)
			}
			mu.Lock()
			got := slices.Clone(order)
			mu.Unlock()
			if len(got) < 2 || got[0] != "rename" || got[1] != "stop watch" {
				t.Fatalf("steps = %v, want the rename before the watch stopped", got)
			}
			if want := "cloudfield/login-redirect"; row.Branch != want {
				t.Fatalf("branch = %q, want %q", row.Branch, want)
			}
			_, err = e.sched.NameBranch(ctx, run.ID, "other", domain.BranchByAgent)
			refusedName(t, err, "the branch", "the session has ended", keepNameAndTiming)
		})
	}
}

// A renamed session's end publishes its work to the new name and deletes
// its checkout, and Resume checks the new name out again.
func TestARenamedSessionEndsAndResumesOnItsNewName(t *testing.T) {
	t.Parallel()
	e, bare := namingEnv(t)
	ctx := t.Context()
	run := e.launchNamed(t, "fix the login bug", domain.LaunchOptions{})
	branch, err := e.sched.NameBranch(ctx, run.ID, "login-redirect", domain.BranchByAgent)
	if err != nil {
		t.Fatalf("NameBranch: %v", err)
	}
	if err = os.WriteFile(filepath.Join(run.Worktree, "work.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	closeEnded(t, e, run)
	if got := runGit(t, bare, "ls-tree", "--name-only", branch, "work.txt"); got != "work.txt" {
		t.Fatalf("%s lacks the session's work: %q", branch, got)
	}
	if _, err = os.Stat(run.Worktree); !os.IsNotExist(err) {
		t.Fatalf("the checkout of a session whose branch holds its work is still there: %v", err)
	}
	if _, err = e.sched.ResumeSession(ctx, run.ID, e.member.ID, ResumeOptions{}); err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	waitAwake(t, e.sched, run.ID)
	if head := runGit(t, run.Worktree, "rev-parse", "--abbrev-ref", "HEAD"); head != branch {
		t.Fatalf("resumed checkout on %q, want %q", head, branch)
	}
	if heads := runGit(t, bare, "for-each-ref", "--format=%(refname:short)", "refs/heads/"); heads != branch+"\nmain" {
		t.Fatalf("branches of the repository after the resume:\n%s", heads)
	}
}

// A resumed session whose new sandbox did not start has no checkout; a
// member's pull of its branch still goes ahead.
func TestAPullOfAResumeThatDidNotStartGoesAhead(t *testing.T) {
	t.Parallel()
	e, _ := namingEnv(t)
	run := e.launchNamed(t, "fix the login bug", domain.LaunchOptions{})
	closeEnded(t, e, run)
	failedStart(t, e, run.ID)
	if err := e.sched.FinalizeBranch(t.Context(), run.ID); err != nil {
		t.Fatalf("FinalizeBranch of a resumed session with no sandbox: %v", err)
	}
}

func waitForEvent(t *testing.T, sub events.Subscription, match func(events.Event) bool) {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case ev, ok := <-sub.Events():
			if !ok {
				t.Fatal("subscription closed")
			}
			if match(ev) {
				return
			}
		case <-timeout:
			t.Fatal("timed out waiting for the event")
		}
	}
}
