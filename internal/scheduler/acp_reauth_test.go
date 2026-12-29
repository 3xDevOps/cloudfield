package scheduler

import (
	"context"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// An agent that lost its sign-in recovers by itself: the restarted agent
// reads the login again and answers the message sent after the refusal.
func TestEnhancedAuthRefusalRestartsTheAgentAndResendsTheTurn(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	rt.fixture.RefuseNext = new(atomic.Int32)
	run := e.launchACP(t, "")
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	before := len(rt.all())

	rt.fixture.RefuseNext.Store(1)
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "say pong"}, false, nil); err == nil {
		t.Fatal("Inject of a refused prompt succeeded")
	}
	waitItems(t, e.sched, run.ID, "the sign-in notice", noticeTitled("Sign-in refused"))
	waitFor(t, "the restarted agent", func() bool { return len(rt.all()) == before+1 && e.sched.acp.session(run.ID) != nil })
	waitFor(t, "the refusal shown after the restart", func() bool {
		row, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && row.Status == domain.RunNeedsAttention && strings.Contains(row.Reason, "send it again")
	})
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "say pong"}, false, nil); err != nil {
		t.Fatalf("message after the restart: %v", err)
	}
	waitItems(t, e.sched, run.ID, "the answered turn", assistantSaid("pong"))
	// The answered turn ends without a report, so the run may already wait
	// on the member; what matters is that the refusal no longer shows.
	waitFor(t, "the refusal cleared", func() bool {
		row, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && !strings.HasPrefix(row.Reason, acpTurnFailedReason)
	})
}

func TestClaudeProfileLostOnMailWake(t *testing.T) {
	t.Parallel()
	e, rt, sr := newSaveEnv(t, true, withServerBinary(fakeServerBinary(t, "test cli")))
	coord, _ := withCoordination(t, e)
	home := homeOf(t, e)
	for rel, body := range consoleSignIns["profile"] {
		writeHomeFile(t, home, rel, body)
	}
	run := e.launchClaudeACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "first answer", turnEnded("end_turn", 1))
	conversation := e.sched.AgentConversation(run.ID)
	e.sleepRun(t, run.ID)
	for rel := range consoleSignIns["profile"] {
		if err := os.Remove(home + "/" + rel); err != nil {
			t.Fatal(err)
		}
	}
	for rel, body := range consoleSignIns["API key"] {
		writeHomeFile(t, home, rel, body)
	}
	// Claude streams the error before refusing: the wake already returned
	// success, so the replacement needs to be told it still owes the mail.
	if err := e.sched.WakeEnhanced(t.Context(), run.ID, acpmock.PromptMissingProfile); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "the actual profile error", noticed("Prompt failed", "credentials/default.json: Error: ENOENT"))
	waitFor(t, "Claude to resume the conversation", func() bool {
		return len(rt.all()) == 2 && e.sched.AgentConversation(run.ID) == conversation && e.sched.IdleEnhanced(run.ID)
	})
	if sr.restores != 1 || startedAnew(rt) != 1 || !rt.all()[0].exited() {
		t.Fatal("want one VM wake and a fresh agent in the original conversation")
	}
	if problem, _ := loginProblem(t, e); problem != "" {
		t.Fatalf("the stale process blamed the new sign-in: %s", problem)
	}
	coord.mu.Lock()
	wakes := slices.Clone(coord.refusedWakes)
	coord.mu.Unlock()
	if !slices.Equal(wakes, []domain.RunID{run.ID}) {
		t.Fatalf("refused mail wakes = %v, want only %s", wakes, run.ID)
	}
	if err := e.sched.WakeEnhanced(t.Context(), run.ID, "say pong"); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "answer after restart", turnEnded("end_turn", 2))
	if got := sentPrompts(t, rt.all()[1]); !slices.Equal(got, []string{"say pong"}) {
		t.Fatalf("prompts to replacement = %q, want only the new wake", got)
	}
	if err := e.sched.WakeEnhanced(t.Context(), run.ID, acpmock.PromptMissingProfile); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the refusal at the restart limit", func() bool {
		row, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && row.Status == domain.RunNeedsAttention && strings.HasPrefix(row.Reason, acpTurnFailedReason) &&
			strings.HasSuffix(row.Reason, "Start a new session, or if Ada's Claude Code login is signed out, sign in: "+claudeSignIn)
	})
	coord.mu.Lock()
	defer coord.mu.Unlock()
	if len(rt.all()) != 2 || !slices.Equal(coord.refusedWakes, []domain.RunID{run.ID, run.ID}) {
		t.Fatalf("want the second wake still owed without a restart: %v, %d agents", coord.refusedWakes, len(rt.all()))
	}
}

func TestClaudeProfileFailureThenRefusedRestore(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	writeClaudeLogin(t, e, signedIn())
	run := e.launchClaudeACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "first answer", turnEnded("end_turn", 1))
	rt.fixture.RefuseSessions = true
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptMissingProfile}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the new agent's explicit refusal on the account", func() bool {
		problem, blocks := loginProblem(t, e)
		return problem == refusedProblem && !blocks
	})
}

func TestClaudeSignInRestartKeepsTheChildsAnswer(t *testing.T) {
	shortProvisionalGrace(t)
	e, _ := newACPEnv(t, withServerBinary(fakeServerBinary(t, "test cli")))
	c, _ := withCoordination(t, e)
	parent := e.launchACP(t, "")
	c.remind = func(ctx context.Context, run domain.RunID, _ string) error {
		_, err := e.sched.Inject(ctx, run, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptMissingProfile}, false, nil)
		return err
	}
	child := launchChildRun(t, e, parent, "claude", domain.LaunchACP)
	waitItems(t, e.sched, child.ID, "the sign-in restart", noticeTitled("Sign-in refused"))
	waitFor(t, "the answer forwarded to the parent", func() bool { return len(c.provisionalReports()) > 0 })
	if got := c.provisionalReports(); len(got) != 1 || got[0].run != child.ID || !strings.Contains(got[0].message, "pong") || strings.Contains(got[0].message, "credentials/") {
		t.Fatalf("want only the child's answer, got %+v", got)
	}
}

// When the restarted agent still finds no sign-in, the failure shows with
// the agent's error and the agent is not restarted again.
func TestEnhancedAuthRefusalAfterARestartShowsTheFailure(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	rt.fixture.RefusePrompts = true
	run := e.launchACP(t, "")
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	before := len(rt.all())

	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "first"}, false, nil); err == nil {
		t.Fatal("Inject of a refused prompt succeeded")
	}
	waitFor(t, "the restarted agent", func() bool { return len(rt.all()) == before+1 && e.sched.acp.session(run.ID) != nil })
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "second"}, false, nil); err == nil {
		t.Fatal("Inject of a prompt refused again succeeded")
	}
	waitFor(t, "the failure shown", func() bool {
		row, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && row.Status == domain.RunNeedsAttention &&
			strings.HasPrefix(row.Reason, acpTurnFailedReason) && strings.Contains(row.Reason, "Authentication required") &&
			strings.Contains(row.Reason, "a restart did not help. Start a new session, or if Ada's fake login is signed out, sign in: cloudfield terminal, then fake's own sign-in")
	})
	time.Sleep(200 * time.Millisecond)
	if n := len(rt.all()); n != before+1 {
		t.Fatalf("agent processes = %d, want exactly one restart after %d", n, before)
	}
}

// A root command in another session that takes the shared home leaves the
// agent unable to read its login; the restart gives the home back and says
// what it found.
func TestEnhancedAuthRefusalRestoresATakenHome(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	rt.fixture.RefuseNext = new(atomic.Int32)
	run := e.launchACP(t, "")
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	home, err := e.sched.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(home)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(home, 0o500); err != nil {
		t.Fatal(err)
	}
	// Only root can take the home as a container's root does.
	if os.Geteuid() == 0 {
		if err = os.Lchown(home, 0, 0); err != nil {
			t.Fatal(err)
		}
	}

	rt.fixture.RefuseNext.Store(1)
	if _, err = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "say pong"}, false, nil); err == nil {
		t.Fatal("Inject of a refused prompt succeeded")
	}
	waitItems(t, e.sched, run.ID, "the restore notice", noticeTitled("Home restored"))
	info, err := os.Stat(home)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o700 {
		t.Fatalf("home mode = %04o, want 0700", got)
	}
	got, want := info.Sys().(*syscall.Stat_t), before.Sys().(*syscall.Stat_t)
	if got.Uid != want.Uid || got.Gid != want.Gid {
		t.Fatalf("home owner = %d:%d, want %d:%d", got.Uid, got.Gid, want.Uid, want.Gid)
	}
	waitFor(t, "the restarted agent", func() bool { return e.sched.acp.session(run.ID) != nil })
	if _, err = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "say pong"}, false, nil); err != nil {
		t.Fatalf("message after the restart: %v", err)
	}
	waitItems(t, e.sched, run.ID, "the answered turn", assistantSaid("pong"))
}
