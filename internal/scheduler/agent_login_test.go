package scheduler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

const (
	fixtureLogin   = `{"claudeAiOauth":{"accessToken":"fixture-access","refreshToken":"fixture-refresh","expiresAt":%d,"scopes":["user:inference"]}}`
	fixtureNoToken = `{"claudeAiOauth":{"accessToken":"","refreshToken":"","expiresAt":0,"scopes":["user:inference"]}}`
	noTokenProblem = "~/.claude/.credentials.json: Claude OAuth access token is missing or invalid"
	claudeSignIn   = "dashboard Agents page, or cloudfield agent login claude"
	refused        = acpTurnFailedReason + `acphost: session/prompt: {"code":-32000,"message":"Authentication required"}; `
	refusedProblem = "the agent refused: Authentication required"
)

// writeClaudeLogin replaces the member's Claude Code login file, at a
// modification time later than any earlier one.
func writeClaudeLogin(t *testing.T, e *testEnv, body string) {
	t.Helper()
	home, err := e.sched.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(home, ".claude", ".credentials.json")
	if err = os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatal(err)
	}
	var written time.Time
	if info, statErr := os.Stat(name); statErr == nil {
		written = info.ModTime()
	}
	if err = os.WriteFile(name, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.Chtimes(name, time.Time{}, written.Add(time.Second)); err != nil && !written.IsZero() {
		t.Fatal(err)
	}
}

func signedIn() string {
	return fmt.Sprintf(fixtureLogin, time.Now().Add(time.Hour).UnixMilli())
}

func loginProblem(t *testing.T, e *testEnv) (string, bool) {
	t.Helper()
	profile, _ := harness.Lookup("claude")
	problem, blocks, err := e.sched.LoginProblem(e.member.ID, e.member.ID, "claude", profile)
	if err != nil {
		t.Fatal(err)
	}
	return problem, blocks
}

// A launch on an account whose login file cannot sign the agent in is
// refused before anything is created, with the file's problem and the way
// back in; it starts once the member signs in again, or when a workspace
// variable signs the agent in instead.
func TestLaunchRefusesASignedOutLoginAndSaysHowToSignIn(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	launch := func() error {
		_, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "task", "claude", domain.LaunchTUI)
		return err
	}
	writeClaudeLogin(t, e, fixtureNoToken)
	err := launch()
	want := "scheduler: Ada's Claude Code login is signed out: " + noTokenProblem + ". Sign in, then launch again: " + claudeSignIn
	if !errors.Is(err, ErrSignedOut) || err.Error() != want {
		t.Fatalf("Launch = %v, want %q", err, want)
	}
	if runs, listErr := e.db.ListRunsByWorkspace(t.Context(), e.ws.ID); listErr != nil || len(runs) != 0 {
		t.Fatalf("runs after the refused launch = %v, %v, want none", runs, listErr)
	}

	e.ws.Environment.Variables["ANTHROPIC_API_KEY"] = "fixture-key"
	if err = e.db.UpdateWorkspace(t.Context(), e.ws); err != nil {
		t.Fatal(err)
	}
	if err = launch(); err != nil {
		t.Fatalf("Launch with an API key in the workspace = %v", err)
	}
	delete(e.ws.Environment.Variables, "ANTHROPIC_API_KEY")
	if err = e.db.UpdateWorkspace(t.Context(), e.ws); err != nil {
		t.Fatal(err)
	}
	if err = launch(); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("Launch without the API key = %v, want the refusal again", err)
	}

	writeClaudeLogin(t, e, signedIn())
	if err = launch(); err != nil {
		t.Fatalf("Launch after signing in again = %v", err)
	}
}

// For a member who keeps no added login, a workspace variable lifts the
// signed-out refusal exactly as before logins existed: any value of
// CLAUDE_CODE_USE_BEDROCK does, and CLAUDE_CODE_USE_FOUNDRY does not.
func TestASignedOutLaunchReadsWorkspaceVariablesAsBefore(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		variable, value string
		refused         bool
	}{
		{"CLAUDE_CODE_USE_BEDROCK", "0", false},
		{"CLAUDE_CODE_USE_VERTEX", "off", false},
		{"CLAUDE_CODE_USE_FOUNDRY", "1", true},
	} {
		e := newTestEnv(t, nil)
		writeClaudeLogin(t, e, fixtureNoToken)
		e.ws.Environment.Variables[tc.variable] = tc.value
		if err := e.db.UpdateWorkspace(t.Context(), e.ws); err != nil {
			t.Fatal(err)
		}
		_, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "task", "claude", domain.LaunchTUI)
		if refused := errors.Is(err, ErrSignedOut); refused != tc.refused || (err != nil && !refused) {
			t.Errorf("%s=%s: Launch = %v; want refused %v", tc.variable, tc.value, err, tc.refused)
		}
	}
}

func TestLoginProblemReadsTheLoginFile(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	if problem, blocks := loginProblem(t, e); problem != "" || blocks {
		t.Fatalf("no login file = %q, %v, want no problem: a missing login is login_found false", problem, blocks)
	}
	writeClaudeLogin(t, e, signedIn())
	if problem, blocks := loginProblem(t, e); problem != "" || blocks {
		t.Fatalf("signed in = %q, %v, want no problem", problem, blocks)
	}
	writeClaudeLogin(t, e, fixtureNoToken)
	if problem, blocks := loginProblem(t, e); problem != noTokenProblem || !blocks {
		t.Fatalf("signed out = %q, %v, want %q blocking a launch", problem, blocks, noTokenProblem)
	}
}

func newClaudeACPEnv(t *testing.T) (*testEnv, *acpRuntime, *domain.Run) {
	t.Helper()
	e, rt := newACPEnv(t, func(cfg *Config) {
		cfg.Harnesses["claude"] = HarnessSpec{TUIArgs: []string{"fake-agent", "{task}"}, ACPArgs: []string{"acp-mock"}}
	})
	rt.fixture.RefuseNext = new(atomic.Int32)
	writeClaudeLogin(t, e, signedIn())
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	e.opened(t, run.ID)
	if e.sched.acp.session(run.ID) == nil {
		t.Fatal("the launch's open ended without an agent session")
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	return e, rt, run
}

func refuse(t *testing.T, e *testEnv, run domain.RunID) {
	t.Helper()
	if _, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "say pong"}, false, nil); err == nil {
		t.Fatal("Inject of a refused prompt succeeded")
	}
}

func waitReason(t *testing.T, e *testEnv, run domain.RunID, want string) {
	t.Helper()
	var got string
	defer func() {
		if t.Failed() {
			t.Logf("last reason: %q", got)
		}
	}()
	waitFor(t, "the reason "+want, func() bool {
		row, err := e.db.GetRun(t.Context(), run)
		if err != nil {
			return false
		}
		got = row.Reason
		return row.Status == domain.RunNeedsAttention && row.Reason == want
	})
}

// The incident: the login file lost its token under a running session. The
// refused turn says whose login is signed out, with the file's problem and
// the way back in, and the account shows it.
func TestRefusedTurnOnASignedOutLoginSaysHowToSignIn(t *testing.T) {
	t.Parallel()
	e, rt, run := newClaudeACPEnv(t)
	writeClaudeLogin(t, e, fixtureNoToken)
	rt.fixture.RefuseNext.Store(1)
	refuse(t, e, run.ID)
	waitReason(t, e, run.ID, refused+"Ada's Claude Code login is signed out. Sign in, then send the message again: "+claudeSignIn)
	waitItems(t, e.sched, run.ID, "the sign-in notice with the file's problem", func(items []acphost.Item) bool {
		return slices.ContainsFunc(items, func(it acphost.Item) bool {
			return it.Kind == acphost.KindNotice && it.Notice.Title == "Agent signed out" &&
				strings.HasSuffix(it.Notice.Description, claudeSignIn+". The login file reads: "+noTokenProblem+".")
		})
	})
	if problem, blocks := loginProblem(t, e); problem != noTokenProblem || !blocks {
		t.Fatalf("LoginProblem = %q, %v, want the file's problem", problem, blocks)
	}
}

// A refusal the login file does not explain is remembered for the account,
// so other sessions and the launch form learn of it. One refusal warns; a
// turn that ends well clears it.
func TestRefusedTurnIsRememberedForTheAccountUntilATurnWorks(t *testing.T) {
	t.Parallel()
	e, rt, run := newClaudeACPEnv(t)
	rt.fixture.RefuseNext.Store(1)
	refuse(t, e, run.ID)
	waitReason(t, e, run.ID, refused+"Cloudfield restarted the agent to reread Ada's login: send it again. Refused again? Sign in: "+claudeSignIn)
	if problem, blocks := loginProblem(t, e); problem != refusedProblem || blocks {
		t.Fatalf("after one refusal = %q, %v, want %q without blocking a launch", problem, blocks, refusedProblem)
	}
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "say pong"}, false, nil); err != nil {
		t.Fatalf("message after the restart: %v", err)
	}
	waitItems(t, e.sched, run.ID, "the answered turn", assistantSaid("pong"))
	waitFor(t, "the refusal forgotten", func() bool {
		problem, _ := loginProblem(t, e)
		return problem == ""
	})
}

// A refusal never refuses a launch: the refusing agent may hold a stale copy
// of a sound login, which a new session's container does not share. The
// account shows it until the login file changes.
func TestRefusalsWarnWithoutBlockingLaunchesUntilTheMemberSignsInAgain(t *testing.T) {
	t.Parallel()
	e, rt, run := newClaudeACPEnv(t)
	before := len(rt.all())
	rt.fixture.RefuseNext.Store(1)
	refuse(t, e, run.ID)
	waitFor(t, "the restarted agent", func() bool { return len(rt.all()) == before+1 && e.sched.acp.session(run.ID) != nil })
	rt.fixture.RefuseNext.Store(1)
	refuse(t, e, run.ID)
	waitReason(t, e, run.ID, refused+"a restart did not help. Start a new session, or if Ada's Claude Code login is signed out, sign in: "+claudeSignIn)
	if problem, blocks := loginProblem(t, e); problem != refusedProblem || blocks {
		t.Fatalf("after two refusals = %q, %v, want %q without blocking a launch", problem, blocks, refusedProblem)
	}
	if _, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP); err != nil {
		t.Fatalf("Launch of a second session = %v", err)
	}

	writeClaudeLogin(t, e, signedIn())
	if problem, blocks := loginProblem(t, e); problem != "" || blocks {
		t.Fatalf("after signing in again = %q, %v, want no problem", problem, blocks)
	}
}

// homeOf is the home of the test's member.
func homeOf(t *testing.T, e *testEnv) string {
	t.Helper()
	home, err := e.sched.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	return home
}

// Claude Code keeps an Anthropic Console sign-in outside its login file,
// which stays the empty placeholder Cloudfield mounts: in its configuration
// file when it created an API key, in an Anthropic profile when it did not.
var consoleSignIns = map[string]map[string]string{
	"API key": {".claude.json": `{"primaryApiKey":"fixture-key"}`},
	"profile": {
		".config/anthropic/configs/default.json":     `{"authentication":{"type":"user_oauth"}}`,
		".config/anthropic/credentials/default.json": `{"access_token":"fixture-access","refresh_token":"fixture-refresh"}`,
	},
}

const mcpOnly = `{"mcpOAuth":{"tools":{"accessToken":"fixture-mcp"}}}`

func TestClaudeShareNeedsASubscriptionBesideMCP(t *testing.T) {
	t.Parallel()
	for name, files := range consoleSignIns {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newShareEnv(t, nil)
			for rel, body := range files {
				writeHomeFile(t, e.ownerHome, rel, body)
			}
			writeHomeFile(t, e.ownerHome, claudeLogin, mcpOnly)
			state, _, err := e.sched.CheckSharedLaunch(t.Context(), e.member.ID, e.owner.ID, "claude")
			if err != nil || state != SharedLoginMissing {
				t.Fatalf("share with only MCP credentials = %v, %v; want missing", state, err)
			}
			if _, err := e.launch(t, "claude"); err == nil || !strings.Contains(err.Error(), "sharing needs a subscription login") || e.containerCount() != 0 {
				t.Fatalf("launch = %v; want a refusal before starting a sandbox", err)
			}
			writeHomeFile(t, e.ownerHome, claudeLogin, `{"mcpOAuth":{},"claudeAiOauth":{"accessToken":"fixture-access"}}`)
			if _, err := e.launch(t, "claude"); err != nil {
				t.Fatalf("share with a subscription beside MCP: %v", err)
			}
		})
	}
}

func TestRefusalOnALostShareDoesNotSignOutTheConsoleOwner(t *testing.T) {
	t.Parallel()
	e, rt, _ := newFallbackEnv(t, enhancedClaude)
	e.share(t)
	rt.fixture.RefuseNext = new(atomic.Int32)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.owner.ID, "", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, run.ID)
	writeHomeFile(t, e.ownerHome, claudeLogin, mcpOnly)
	writeHomeFile(t, e.ownerHome, ".claude.json", `{"primaryApiKey":"fixture-key"}`)
	rt.fixture.RefuseNext.Store(1)
	refuse(t, e.testEnv, run.ID)
	waitItems(t, e.sched, run.ID, "why the shared login cannot sign in", noticed("Sign-in refused", "sharing needs a subscription login"))
	profile, _ := harness.Lookup("claude")
	if problem, _, err := e.sched.LoginProblem(e.owner.ID, e.owner.ID, "claude", profile); err != nil || problem != "" {
		t.Fatalf("owner's Console login after the borrower's refusal = %q, %v", problem, err)
	}
}

// A member whose agent was refused for want of a sign-in, and who then
// signs in through the Anthropic Console, is no longer told the agent
// refused.
func TestAConsoleSignInClearsARememberedRefusal(t *testing.T) {
	t.Parallel()
	for name, files := range consoleSignIns {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, rt, run := newClaudeACPEnv(t)
			writeClaudeLogin(t, e, "")
			before := len(rt.all())
			rt.fixture.RefuseNext.Store(1)
			refuse(t, e, run.ID)
			waitFor(t, "the restarted agent", func() bool { return len(rt.all()) == before+1 && e.sched.acp.session(run.ID) != nil })
			if problem, blocks := loginProblem(t, e); problem != refusedProblem || blocks {
				t.Fatalf("after the refusal = %q, %v, want %q without blocking a launch", problem, blocks, refusedProblem)
			}
			writeHomeFile(t, homeOf(t, e), ".claude.json", `{"numStartups":2}`)
			if problem, _ := loginProblem(t, e); problem != refusedProblem {
				t.Fatalf("after the agent rewrote its configuration file = %q, want %q still", problem, refusedProblem)
			}

			for rel, body := range files {
				writeHomeFile(t, homeOf(t, e), rel, body)
			}
			if problem, blocks := loginProblem(t, e); problem != "" || blocks {
				t.Fatalf("after the Console sign-in = %q, %v, want no problem", problem, blocks)
			}
		})
	}
}

// A Console sign-in signs in the owner's own launches whatever the login
// file holds. A launch by a member the account is shared with carries the
// login file alone, so the file's problem still refuses it.
func TestAConsoleSignInSignsInTheOwnersOwnLaunchesOnly(t *testing.T) {
	t.Parallel()
	for name, files := range consoleSignIns {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newTestEnv(t, nil)
			writeClaudeLogin(t, e, fixtureNoToken)
			for rel, body := range files {
				writeHomeFile(t, homeOf(t, e), rel, body)
			}
			if problem, blocks := loginProblem(t, e); problem != "" || blocks {
				t.Fatalf("the owner's own launch = %q, %v, want no problem", problem, blocks)
			}
			if _, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "task", "claude", domain.LaunchTUI); err != nil {
				t.Fatalf("Launch on a Console sign-in = %v", err)
			}
			profile, _ := harness.Lookup("claude")
			problem, blocks, err := e.sched.LoginProblem("mem-borrower", e.member.ID, "claude", profile)
			if err != nil || problem != noTokenProblem || !blocks {
				t.Fatalf("a borrower's launch = %q, %v, %v, want %q blocking it", problem, blocks, err, noTokenProblem)
			}
		})
	}
}

// A Console sign-in the server cannot read proves nothing: the login file's
// problem still refuses the launch, and a remembered refusal still stands
// and still clears when the login file changes.
func TestAnUnreadableConsoleSignInLeavesTheLoginFileInCharge(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	writeClaudeLogin(t, e, fixtureNoToken)
	writeHomeFile(t, homeOf(t, e), ".claude.json", `{"primaryApiKey":`)
	want := noTokenProblem + `; a sign-in outside that file cannot be read: memberhome: read claude login of "` + string(e.member.ID) + `": .claude.json: unexpected end of JSON input`
	if problem, blocks := loginProblem(t, e); problem != want || !blocks {
		t.Fatalf("signed out beside an unreadable configuration file = %q, %v, want %q blocking a launch", problem, blocks, want)
	}
	if _, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "task", "claude", domain.LaunchTUI); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("Launch = %v, want the signed-out refusal", err)
	}

	writeClaudeLogin(t, e, signedIn())
	profile, _ := harness.Lookup("claude")
	stamp, err := e.sched.loginStamp(e.member.ID, "claude", profile)
	if err != nil {
		t.Fatalf("loginStamp beside an unreadable configuration file = %v", err)
	}
	e.sched.loginRefused(domain.AccountOf(e.member.ID), "claude", stamp, acp.NewAuthRequired(nil))
	if problem, blocks := loginProblem(t, e); problem != refusedProblem || blocks {
		t.Fatalf("after the refusal = %q, %v, want %q", problem, blocks, refusedProblem)
	}
	writeClaudeLogin(t, e, signedIn())
	if problem, _ := loginProblem(t, e); problem != "" {
		t.Fatalf("after signing in again = %q, want no problem", problem)
	}
}

// A turn that a workspace variable signed in says nothing about the
// account's login, so it does not clear a refusal.
func TestATurnSignedInByTheWorkspaceKeepsTheRefusal(t *testing.T) {
	t.Parallel()
	e, rt, run := newClaudeACPEnv(t)
	before := len(rt.all())
	rt.fixture.RefuseNext.Store(1)
	refuse(t, e, run.ID)
	waitFor(t, "the restarted agent", func() bool { return len(rt.all()) == before+1 && e.sched.acp.session(run.ID) != nil })
	waitReason(t, e, run.ID, refused+"Cloudfield restarted the agent to reread Ada's login: send it again. Refused again? Sign in: "+claudeSignIn)
	e.ws.Environment.Variables["ANTHROPIC_API_KEY"] = "fixture-key"
	if err := e.db.UpdateWorkspace(t.Context(), e.ws); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "say pong"}, false, nil); err != nil {
		t.Fatalf("message after the restart: %v", err)
	}
	waitItems(t, e.sched, run.ID, "the answered turn", assistantSaid("pong"))
	waitFor(t, "the refusal no longer the run's reason", func() bool {
		row, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && !strings.HasPrefix(row.Reason, acpTurnFailedReason)
	})
	if problem, _ := loginProblem(t, e); problem != refusedProblem {
		t.Fatalf("LoginProblem after a turn the workspace signed in = %q, want %q", problem, refusedProblem)
	}
}

// What is remembered for the account is the agent's own message, never the
// error around it, which can carry the agent's stderr.
func TestRememberedRefusalKeepsOnlyTheAgentsMessage(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	cause := fmt.Errorf("open the agent conversation: %w; stderr: fixture stderr tail", acp.NewAuthRequired(map[string]string{"detail": "fixture data"}))
	e.sched.loginRefused(domain.AccountOf(e.member.ID), "claude", "", cause)
	if problem, blocks := loginProblem(t, e); problem != refusedProblem || blocks {
		t.Fatalf("LoginProblem = %q, %v, want %q", problem, blocks, refusedProblem)
	}
}

// A Background session's refused turn fails the run with whose login it is
// and where to sign in.
func TestBackgroundRefusalSaysHowToSignIn(t *testing.T) {
	t.Parallel()
	e, rt := newBackgroundEnv(t, enhancedAgent, true)
	rt.fixture.RefusePrompts = true
	run := e.launchBackground(t, enhancedAgent, "say pong")
	got := e.waitStoreStatus(t, run.ID, domain.RunFailed)
	if want := refused + "Ada's OpenCode login may be signed out. Sign in: dashboard Agents page, or cloudfield agent login opencode"; got.Reason != want {
		t.Fatalf("reason %q, want %q", got.Reason, want)
	}
	profile, _ := harness.Lookup(enhancedAgent)
	if problem, _, err := e.sched.LoginProblem(e.member.ID, e.member.ID, enhancedAgent, profile); err != nil || problem != refusedProblem {
		t.Fatalf("LoginProblem = %q, %v, want %q", problem, err, refusedProblem)
	}
}

// A refusal after the login file changed restarts the agent again even
// within the window, so a message sent after signing in reaches an agent
// that has read the new login.
func TestRefusalAfterSigningInAgainRestartsTheAgent(t *testing.T) {
	t.Parallel()
	e, rt, run := newClaudeACPEnv(t)
	before := len(rt.all())
	rt.fixture.RefuseNext.Store(1)
	refuse(t, e, run.ID)
	waitFor(t, "the restarted agent", func() bool { return len(rt.all()) == before+1 && e.sched.acp.session(run.ID) != nil })
	waitReason(t, e, run.ID, refused+"Cloudfield restarted the agent to reread Ada's login: send it again. Refused again? Sign in: "+claudeSignIn)

	writeClaudeLogin(t, e, signedIn())
	rt.fixture.RefuseNext.Store(1)
	refuse(t, e, run.ID)
	waitFor(t, "the agent restarted for the new login", func() bool { return len(rt.all()) == before+2 && e.sched.acp.session(run.ID) != nil })

	// An agent that rewrites its login on every start earns no third restart.
	writeClaudeLogin(t, e, signedIn())
	rt.fixture.RefuseNext.Store(1)
	refuse(t, e, run.ID)
	waitReason(t, e, run.ID, refused+"a restart did not help. Start a new session, or if Ada's Claude Code login is signed out, sign in: "+claudeSignIn)
	if n := len(rt.all()); n != before+2 {
		t.Fatalf("agent processes = %d, want %d: no restart for a third refusal in the window", n, before+2)
	}
}

// Forward the close frame, but let the keeper report the adapter's exit
// before the failed open can read it. The final ack waits on this write.
type holdKeeperClose struct {
	io.WriteCloser
	release <-chan struct{}
}

func (w holdKeeperClose) Write(p []byte) (int, error) {
	n, err := w.WriteCloser.Write(p)
	if strings.TrimSpace(string(p)) == `{"t":"close"}` {
		<-w.release
	}
	return n, err
}

// An agent that refuses to open its conversation parks the new session with
// whose login is signed out and where to sign in, and the account shows it.
func TestRefusedSessionOpenSaysHowToSignIn(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t, func(cfg *Config) {
		cfg.Harnesses["claude"] = HarnessSpec{TUIArgs: []string{"fake-agent", "{task}"}, ACPArgs: []string{"acp-mock"}}
	})
	rt.fixture.RefuseSessions = true
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	var ahead *keeperAhead
	e.rt.attachHook = func(ctx context.Context, id runtime.ID) (runtime.Attachment, error) {
		run := e.runOf(t, id)
		e.sched.acp.mu.Lock()
		ahead = e.sched.acp.ahead[run]
		e.sched.acp.mu.Unlock()
		if ahead == nil {
			return nil, errors.New("the launch did not start a keeper")
		}
		select {
		case <-ahead.done:
			if err := errors.Join(ahead.err, ahead.startErr); err != nil {
				return nil, err
			}
		case <-time.After(waitTimeout):
			return nil, errors.New("the keeper did not attach")
		}
		bridge := ahead.bridge.(*bridgeExec)
		bridge.stdin = holdKeeperClose{bridge.stdin, release}
		e.rt.mu.Lock()
		e.rt.attachHook = nil
		e.rt.mu.Unlock()
		return e.rt.Attach(ctx, id)
	}
	writeClaudeLogin(t, e, signedIn())
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP)
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	waitFor(t, "the keeper to report the adapter's clean exit", func() bool {
		exit := ahead.keeper.Exit()
		return exit != nil && exit.Code == 0 && exit.Signal == 0
	})
	unblock()
	waitReason(t, e, run.ID, acpFailedReason+`open the agent conversation: acphost: session/new: {"code":-32000,"message":"Authentication required"}; `+
		"Ada's Claude Code login may be signed out. Sign in: "+claudeSignIn)
	if problem, blocks := loginProblem(t, e); problem != refusedProblem || blocks {
		t.Fatalf("LoginProblem = %q, %v, want %q", problem, blocks, refusedProblem)
	}
	if last := e.sched.LastInterruption(run.ID, true); last != nil {
		t.Fatalf("clean exit after refusal recorded as an interruption: %+v", last)
	}
}

// A Background session whose agent refuses to open its conversation fails
// with the whole sign-in text, which the exit detail's cap would cut.
func TestBackgroundRefusedOpenKeepsTheSignInText(t *testing.T) {
	t.Parallel()
	e, rt := newBackgroundEnv(t, enhancedAgent, true)
	rt.fixture.RefuseSessions = true
	run := e.launchBackground(t, enhancedAgent, "say pong")
	got := e.waitStoreStatus(t, run.ID, domain.RunFailed)
	want := acpFailedReason + `open the agent conversation: acphost: session/new: {"code":-32000,"message":"Authentication required"}; ` +
		"Ada's OpenCode login may be signed out. Sign in: dashboard Agents page, or cloudfield agent login opencode"
	if got.Reason != want {
		t.Fatalf("reason %q, want %q", got.Reason, want)
	}
}

// A turn that ends well clears the refusal it saw, not one recorded while it
// was reading the login.
func TestClearingARefusalLeavesALaterOne(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	key := loginKey{domain.AccountOf(e.member.ID), "claude"}
	e.sched.loginRefused(domain.AccountOf(e.member.ID), "claude", "", acp.NewAuthRequired(nil))
	e.sched.mu.Lock()
	seen := e.sched.loginRefusals[key]
	e.sched.mu.Unlock()
	time.Sleep(time.Millisecond)
	e.sched.loginRefused(domain.AccountOf(e.member.ID), "claude", "", acp.NewAuthRequired(nil))
	e.sched.mu.Lock()
	later := e.sched.loginRefusals[key]
	e.sched.mu.Unlock()
	if later == seen {
		t.Fatal("a later refusal equals the earlier one, so clearing the earlier would clear it")
	}
}

// A Background run keeps its mode when the server asks how it signed in:
// Codex's CODEX_API_KEY signs in Background runs only, over ACP too, and a
// run it signed in is not the account's login.
func TestBackgroundRunOverACPSignedInByTheWorkspaceIsNotTheAccountsLogin(t *testing.T) {
	t.Parallel()
	e, _ := newBackgroundEnv(t, "codex", true)
	run := e.launchBackground(t, "codex", "say pong")
	e.waitStoreStatus(t, run.ID, domain.RunCompleted)
	row, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil || !row.ACP || row.Mode != domain.LaunchHeadless {
		t.Fatalf("run = %+v, %v, want a Background run over ACP", row, err)
	}
	if !e.sched.runLogin(t.Context(), run.ID).known {
		t.Fatal("runLogin without a workspace key is not the account's login")
	}
	e.ws.Environment.Variables["CODEX_API_KEY"] = "fixture-key"
	if err = e.db.UpdateWorkspace(t.Context(), e.ws); err != nil {
		t.Fatal(err)
	}
	if e.sched.runLogin(t.Context(), run.ID).known {
		t.Fatal("runLogin with CODEX_API_KEY in the workspace is the account's login, want the workspace's key")
	}
}
