package scheduler

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/coordhooks"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// installed puts the agent and its ACP server in the member's home, where a
// background launch looks for them.
func newBackgroundEnv(t *testing.T, agent string, installed bool, opts ...func(*Config)) (*testEnv, *acpRuntime) {
	t.Helper()
	e, rt := newACPEnv(t, append([]func(*Config){func(cfg *Config) {
		cfg.Harnesses[agent] = HarnessSpec{
			TUIArgs:      []string{"fake-agent", "{task}"},
			HeadlessArgs: []string{"fake-agent", "-p", "{task}"},
			ACPArgs:      []string{"acp-mock"},
		}
	}}, opts...)...)
	if installed {
		home, err := e.cfg.Homes.Path(e.member.ID)
		if err != nil {
			t.Fatal(err)
		}
		bin := filepath.Join(home, ".local", "bin")
		if err := os.MkdirAll(bin, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, exe := range []string{"fake-agent", "acp-mock"} {
			if err := os.WriteFile(filepath.Join(bin, exe), []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	// A session VM's exec runs as the session user, who may not signal the
	// guest's PID 1.
	e.rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		if strings.HasPrefix(strings.Join(argv, " "), "/bin/sh -c kill ") {
			return 1, "", nil
		}
		return 0, "", nil
	}
	return e, rt
}

// enhancedAgent is a shipped agent whose profile sets BackgroundACP.
const enhancedAgent = "opencode"

func (e *testEnv) launchBackground(t *testing.T, agent, task string) *domain.Run {
	t.Helper()
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, task, agent, domain.LaunchHeadless)
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	return run
}

func TestBackgroundRunOverACPFinishesOnEndTurn(t *testing.T) {
	t.Parallel()
	e, rt := newBackgroundEnv(t, enhancedAgent, true)
	// The run ends by itself, and its container is destroyed with it.
	started := make(chan *fakeContainer, 1)
	e.rt.startHook = func(c *fakeContainer) { started <- c }
	run := e.launchBackground(t, enhancedAgent, "say pong")
	if !run.ACP {
		t.Fatal("a background session of an agent with an installed ACP server is not driven over ACP")
	}
	c := <-started
	cmd := strings.Join(c.spec.Command, " ")
	if !strings.Contains(cmd, "cloudfield-run-supervisor") || strings.Contains(cmd, "fake-agent") {
		t.Fatalf("container command %q, want the supervisor's login shell only", cmd)
	}
	if c.spec.Env["NO_BROWSER"] != "1" || c.spec.Env[coordtransport.EnhancedEnv] != "" {
		t.Fatalf("env NO_BROWSER=%q %s=%q, want 1 and unset", c.spec.Env["NO_BROWSER"], coordtransport.EnhancedEnv, c.spec.Env[coordtransport.EnhancedEnv])
	}
	if execs := rt.all(); len(execs) != 1 || execs[0].argv[0] != "acp-mock" {
		t.Fatalf("execs %+v, want the ACP server", execs)
	}

	got := e.waitStoreStatus(t, run.ID, domain.RunCompleted)
	if got.Reason != exitedCompletedReason || !got.ACP {
		t.Fatalf("finished session %+v, want completed with %q", got, exitedCompletedReason)
	}
	page, err := e.sched.ACPHistory(run.ID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	items := page.Items
	if !assistantSaid("pong")(items) || !turnEnded("end_turn", 1)(items) {
		t.Fatalf("the item log does not hold the one turn: %+v", items)
	}
	if sent := e.rt.sent(); !slices.Equal(sent, []syscall.Signal{syscall.SIGUSR1}) {
		t.Fatalf("the container was ended with %v, want SIGUSR1", sent)
	}
}

func TestBackgroundRunOverACPAllowsPermissions(t *testing.T) {
	t.Parallel()
	e, _ := newBackgroundEnv(t, enhancedAgent, true)
	run := e.launchBackground(t, enhancedAgent, acpmock.PromptAskPermission)
	e.waitStoreStatus(t, run.ID, domain.RunCompleted)
	page, err := e.sched.ACPHistory(run.ID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	items := page.Items
	if !assistantSaid("permission: allow")(items) {
		t.Fatalf("the permission request was not allowed: %+v", items)
	}
	if !slices.ContainsFunc(items, func(it acphost.Item) bool {
		return it.Kind == acphost.KindRequest && it.Request.Status == acphost.RequestAnswered && it.Request.Answer == "allow"
	}) {
		t.Fatalf("the item log does not show the answered request: %+v", items)
	}
}

func TestBackgroundRunOverACPFailsOnAnotherStop(t *testing.T) {
	t.Parallel()
	e, _ := newBackgroundEnv(t, enhancedAgent, true)
	run := e.launchBackground(t, enhancedAgent, acpmock.PromptWait)
	waitFor(t, "the turn", func() bool {
		return e.sched.acp.session(run.ID) != nil && e.sched.acp.session(run.ID).State().TurnInFlight
	})
	if err := e.sched.ACPCancel(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	got := e.waitStoreStatus(t, run.ID, domain.RunFailed)
	if want := exitedFailedReasonPrefix + "1: the agent's turn ended: cancelled"; got.Reason != want {
		t.Fatalf("reason %q, want %q", got.Reason, want)
	}
	if sent := e.rt.sent(); !slices.Equal(sent, []syscall.Signal{syscall.SIGUSR2}) {
		t.Fatalf("the container was ended with %v, want SIGUSR2", sent)
	}
}

// endTurnUnderLock ends a Background run's turn while the test holds its op
// lock, so the turn's end waits for what the test does next.
func (e *testEnv) endTurnUnderLock(t *testing.T) (*domain.Run, *supervised, func()) {
	t.Helper()
	run := e.launchBackground(t, enhancedAgent, acpmock.PromptWait)
	waitFor(t, "the turn", func() bool {
		return e.sched.acp.session(run.ID) != nil && e.sched.acp.session(run.ID).State().TurnInFlight
	})
	unlock := e.sched.acp.lockOp(run.ID)
	if err := e.sched.ACPCancel(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the turn's end to wait for the lock", func() bool {
		e.sched.acp.mu.Lock()
		defer e.sched.acp.mu.Unlock()
		return e.sched.acp.ops[run.ID].refs == 2
	})
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
	return run, entry, unlock
}

// A move stops the agent before it replaces the container, and a session VM's
// replacement has the same ID: the stopped agent's turn end must not reach
// it, while the move runs or once it has ended.
func TestBackgroundRunOverACPTurnEndSkipsAMovedContainer(t *testing.T) {
	t.Parallel()
	for name, moved := range map[string]bool{"moving": false, "moved": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, _ := newBackgroundEnv(t, enhancedAgent, true)
			run, entry, unlock := e.endTurnUnderLock(t)
			e.sched.mu.Lock()
			entry.finalizing, entry.moving, entry.moveFrom = true, true, entry.containerID
			cid := entry.containerID
			e.sched.mu.Unlock()
			if err := e.sched.acp.stopAdapterLocked(t.Context(), run.ID); err != nil {
				t.Fatal(err)
			}
			replacement := &fakeContainer{id: cid, state: "running", done: make(chan struct{})}
			e.rt.mu.Lock()
			e.rt.containers[cid] = replacement
			e.rt.mu.Unlock()
			if moved {
				e.sched.acp.setRun(run.ID, &acpRun{})
				e.sched.mu.Lock()
				entry.finalizing, entry.moving, entry.moveFrom = false, false, ""
				e.sched.mu.Unlock()
			}
			unlock()
			waitFor(t, "the turn's end to let go of the lock", func() bool {
				e.sched.acp.mu.Lock()
				defer e.sched.acp.mu.Unlock()
				return e.sched.acp.ops[run.ID] == nil
			})
			if sent := e.rt.sent(); len(sent) != 0 || replacement.currentState() != "running" {
				t.Fatalf("the replacement got %v and is %s, want no signal and running", sent, replacement.currentState())
			}
		})
	}
}

// A revoke sweep claims a run, then gives it back untouched when its recheck
// finds the account still shared: a turn that ended meanwhile still ends the
// run.
func TestBackgroundRunOverACPTurnEndOutlastsAReleasedMoveClaim(t *testing.T) {
	t.Parallel()
	e, _ := newBackgroundEnv(t, enhancedAgent, true)
	run, entry, unlock := e.endTurnUnderLock(t)
	e.sched.mu.Lock()
	entry.finalizing, entry.moving, entry.moveFrom = true, true, entry.containerID
	e.sched.mu.Unlock()
	unlock()
	waitFor(t, "the turn's end to signal the container", func() bool { return len(e.rt.sent()) > 0 })
	e.sched.releaseMoveClaim(entry)
	e.waitStoreStatus(t, run.ID, domain.RunFailed)
	if sent := e.rt.sent(); !slices.Equal(sent, []syscall.Signal{syscall.SIGUSR2}) {
		t.Fatalf("the container was ended with %v, want SIGUSR2", sent)
	}
}

// A turn-state callback, such as one reading a refused sign-in, can outlast
// the stop grace: once a move has published the replacement, the stopped
// agent's turn end must not end it.
func TestBackgroundRunOverACPLateTurnEndSkipsTheReplacement(t *testing.T) {
	t.Parallel()
	e, _ := newBackgroundEnv(t, enhancedAgent, true)
	run := e.launchBackground(t, enhancedAgent, acpmock.PromptWait)
	waitFor(t, "the turn", func() bool {
		return e.sched.acp.session(run.ID) != nil && e.sched.acp.session(run.ID).State().TurnInFlight
	})
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	cid := entry.containerID
	e.sched.mu.Unlock()
	stopped := e.sched.acp.current(run.ID)
	if err := e.sched.acp.stopAdapter(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	replacement := &fakeContainer{id: cid, state: "running", done: make(chan struct{})}
	e.rt.mu.Lock()
	e.rt.containers[cid] = replacement
	e.rt.mu.Unlock()
	next := &acpRun{}
	e.sched.acp.setRun(run.ID, next)
	e.sched.acp.turnState(entry, stopped, true, acphost.TurnState{Reason: "end_turn"})
	waitFor(t, "the turn's end to let go of the lock", func() bool {
		e.sched.acp.mu.Lock()
		defer e.sched.acp.mu.Unlock()
		return e.sched.acp.ops[run.ID] == nil
	})
	e.sched.acp.mu.Lock()
	ended := next.ended
	e.sched.acp.mu.Unlock()
	if sent := e.rt.sent(); ended || len(sent) != 0 || replacement.currentState() != "running" {
		t.Fatalf("the replacement got %v, ended %v, and is %s, want no signal and running", sent, ended, replacement.currentState())
	}
}

// refusalHeld launches a Background run whose task's sign-in is refused and
// returns while the refusal's callback looks up the sign-in. release lets
// the callback go on and waits until it has passed the failure reason.
func refusalHeld(t *testing.T) (e *testEnv, run *domain.Run, entry *supervised, release func()) {
	t.Helper()
	hook := &atomic.Pointer[func(domain.RunID)]{}
	e, _ = newBackgroundEnv(t, enhancedAgent, true, func(cfg *Config) {
		cfg.Store = onGetRun{Unscoped: cfg.Store.(storetest.Unscoped), hook: hook}
	})
	inLogin, released := make(chan struct{}), make(chan struct{})
	var held atomic.Bool
	block := func(domain.RunID) {
		if strings.Contains(string(debug.Stack()), ").runLogin(") && !held.Swap(true) {
			close(inLogin)
			<-released
		}
	}
	hook.Store(&block)
	run = e.launchBackground(t, enhancedAgent, acpmock.PromptRefuse)
	<-inLogin
	// turnState, which follows the reason in the callback, clears it.
	e.sched.mu.Lock()
	entry = e.sched.runs[run.ID]
	entry.authRefused = errors.New("turn state reached")
	e.sched.mu.Unlock()
	return e, run, entry, func() {
		close(released)
		waitFor(t, "the refusal's turn state", func() bool {
			e.sched.mu.Lock()
			defer e.sched.mu.Unlock()
			return entry.authRefused == nil
		})
	}
}

// A stopped agent's refused sign-in, read once a move has published the
// replacement, is not the reason the replacement's own failure ends the run
// with.
func TestBackgroundLateRefusalSkipsTheReplacementsReason(t *testing.T) {
	t.Parallel()
	e, run, entry, release := refusalHeld(t)
	e.sched.acp.mu.Lock()
	e.sched.acp.runs[run.ID].stopping = true
	delete(e.sched.acp.runs, run.ID)
	e.sched.acp.mu.Unlock()
	next := &acpRun{}
	e.sched.acp.setRun(run.ID, next)
	release()
	e.sched.acp.endOneShot(entry, next, false, turnEndReport("max_tokens"))
	got := e.waitStoreStatus(t, run.ID, domain.RunFailed)
	if strings.Contains(got.Reason, "Authentication required") || !strings.Contains(got.Reason, "max_tokens") {
		t.Fatalf("reason %q; want the replacement's max_tokens", got.Reason)
	}
}

// An agent that ended the run before its refusal's callback had the reason,
// as a refused continuation does, ends it saying how to sign in.
func TestBackgroundRefusalAfterTheAgentsOwnEndSaysHowToSignIn(t *testing.T) {
	t.Parallel()
	e, run, entry, release := refusalHeld(t)
	r := e.sched.acp.current(run.ID)
	e.sched.acp.endOneShot(entry, r, false, agentstatus.Report{State: agentstatus.Idle, Reason: "send the continuation to the agent: refused"})
	// The end stops the agent first; its session's end waits for the
	// callback, up to the stop grace.
	waitFor(t, "the agent stopping", func() bool { return e.sched.acp.stopping(r) })
	release()
	got := e.waitStoreStatus(t, run.ID, domain.RunFailed)
	if !strings.HasPrefix(got.Reason, acpTurnFailedReason) || !strings.Contains(got.Reason, "Sign in") {
		t.Fatalf("reason %q; want the refused sign-in and how to sign in", got.Reason)
	}
}

// An agent that ended the run itself, and that a move then replaced before
// its refusal's callback had the reason, does not give the replacement's end
// its refused sign-in.
func TestBackgroundRefusalAfterItsOwnEndSkipsAReplacement(t *testing.T) {
	t.Parallel()
	e, run, entry, release := refusalHeld(t)
	stopped := e.sched.acp.current(run.ID)
	unlock := e.sched.acp.lockOp(run.ID)
	e.sched.acp.endOneShot(entry, stopped, false, agentstatus.Report{State: agentstatus.Idle, Reason: "send the continuation to the agent: refused"})
	// The move claims the run, stops the agent, publishes the replacement
	// and lets go, before the end the agent asked for runs.
	e.sched.mu.Lock()
	entry.moving = true
	e.sched.mu.Unlock()
	e.sched.acp.mu.Lock()
	stopped.stopping = true
	delete(e.sched.acp.runs, run.ID)
	e.sched.acp.mu.Unlock()
	next := &acpRun{}
	e.sched.acp.setRun(run.ID, next)
	e.sched.mu.Lock()
	entry.moving = false
	e.sched.mu.Unlock()
	unlock()
	release()
	e.sched.acp.endOneShot(entry, next, false, turnEndReport("max_tokens"))
	got := e.waitStoreStatus(t, run.ID, domain.RunFailed)
	if strings.Contains(got.Reason, "Authentication required") || !strings.Contains(got.Reason, "max_tokens") {
		t.Fatalf("reason %q; want the replacement's max_tokens", got.Reason)
	}
}

// The run's agent refused while a move holds the run, as the replacement a
// move sent the task to does before the move lets go, or the agent a revoke
// recheck claims and then leaves, ends the run saying how to sign in.
func TestBackgroundRefusalWhileAMoveHoldsTheRunSaysHowToSignIn(t *testing.T) {
	t.Parallel()
	e, run, entry, release := refusalHeld(t)
	unlock := e.sched.acp.lockOp(run.ID)
	e.sched.mu.Lock()
	entry.moving = true
	e.sched.mu.Unlock()
	release()
	e.sched.mu.Lock()
	entry.moving = false
	e.sched.mu.Unlock()
	unlock()
	got := e.waitStoreStatus(t, run.ID, domain.RunFailed)
	if !strings.HasPrefix(got.Reason, acpTurnFailedReason) || !strings.Contains(got.Reason, "Sign in") {
		t.Fatalf("reason %q; want the refused sign-in and how to sign in", got.Reason)
	}
}

// A continuation whose send fails once a move has published the replacement
// ends neither the replacement nor its container.
func TestBackgroundContinuationFailedSendSkipsTheReplacement(t *testing.T) {
	t.Parallel()
	e, rt := newBackgroundEnv(t, enhancedAgent, true)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", enhancedAgent, domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	entry.launchMode = domain.LaunchHeadless
	swap := &accountSwap{From: e.member.ID, To: e.member.ID, Continuation: acpmock.PromptWait}
	entry.accountSwap = swap
	e.sched.mu.Unlock()
	sess := e.sched.acp.session(run.ID)
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		e.sched.acp.sendContinuation(entry, swap)
	}()
	waitFor(t, "the continuation's turn", func() bool { return sess.State().TurnInFlight })
	// The move takes the agent off the run and publishes the replacement
	// before the old agent's stop fails the send. The stop closes the
	// agent's output first, so it never answers the prompt, as a closed
	// session's agent may. The old agent is not marked stopping, so the
	// failed send is seen ending it: a send that succeeded ends none.
	e.sched.acp.mu.Lock()
	stopped := e.sched.acp.runs[run.ID]
	delete(e.sched.acp.runs, run.ID)
	e.sched.acp.mu.Unlock()
	next := &acpRun{}
	e.sched.acp.setRun(run.ID, next)
	if _, err = rt.all()[0].Stop(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	<-sent
	waitFor(t, "the run's op lock free", func() bool {
		e.sched.acp.mu.Lock()
		defer e.sched.acp.mu.Unlock()
		return e.sched.acp.ops[run.ID] == nil
	})
	e.sched.acp.mu.Lock()
	ended, failed := next.ended, stopped.ended
	e.sched.acp.mu.Unlock()
	if sent := e.rt.sent(); ended || !failed || len(sent) != 0 {
		t.Fatalf("the replacement was ended %v, the agent the send failed on %v, and the container got %v; want only the failed agent ended", ended, failed, sent)
	}
}

func TestBackgroundRunOverACPFailsWhenItsSettingIsRefused(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		opts   domain.LaunchOptions
		reason string
	}{
		"model":  {domain.LaunchOptions{Model: "anthropic/claude-sonnet-4-5"}, "model not set: "},
		"effort": {domain.LaunchOptions{Effort: "high"}, "effort not set: "},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, rt := newBackgroundEnv(t, enhancedAgent, true)
			// No configOptions: the model goes through session/set_model, which
			// the mock agent does not implement, and there is no effort option.
			rt.fixture.SessionNew = json.RawMessage(`{"sessionId":"legacy"}`)
			run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", enhancedAgent, domain.LaunchHeadless, tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			got := e.waitStoreStatus(t, run.ID, domain.RunFailed)
			if want := exitedFailedReasonPrefix + "1: " + tc.reason; !strings.HasPrefix(got.Reason, want) {
				t.Fatalf("reason %q, want prefix %q", got.Reason, want)
			}
			if slices.Contains(rt.all()[0].agent.Methods(), acp.AgentMethodSessionPrompt) {
				t.Fatalf("the task ran without its %s", name)
			}
		})
	}
}

func TestBackgroundRunOverACPContinuesAfterRestart(t *testing.T) {
	t.Parallel()
	e, rt := newBackgroundEnv(t, enhancedAgent, true)
	run := e.launchBackground(t, enhancedAgent, acpmock.PromptWait)
	waitFor(t, "the turn", func() bool {
		return e.sched.acp.session(run.ID) != nil && e.sched.acp.session(run.ID).State().TurnInFlight
	})
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	rt.dropAdapters(t)

	cfg := e.cfg
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	s2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	startScheduler(t, s2)
	e.waitStoreStatus(t, run.ID, domain.RunCompleted)
	page, err := s2.ACPHistory(run.ID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	items := page.Items
	if !slices.ContainsFunc(items, func(it acphost.Item) bool {
		return it.Kind == acphost.KindMessage && it.Message.Role == "user" && it.Message.Text == oneShotResume
	}) {
		t.Fatalf("the restored session was not asked to continue: %+v", items)
	}
}

func TestBackgroundRunOverACPResendsTaskToANewSession(t *testing.T) {
	t.Parallel()
	e, rt := newBackgroundEnv(t, enhancedAgent, true)
	run := e.launchBackground(t, enhancedAgent, acpmock.PromptWait)
	waitFor(t, "the turn", func() bool {
		return e.sched.acp.session(run.ID) != nil && e.sched.acp.session(run.ID).State().TurnInFlight
	})
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	rt.dropAdapters(t)
	rt.fixture.Initialize = json.RawMessage(`{"protocolVersion":1,"agentCapabilities":{}}`)

	cfg := e.cfg
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	s2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	startScheduler(t, s2)
	waitFor(t, "the task sent to the new session", func() bool {
		page, err := s2.ACPHistory(run.ID, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		var prompts []string
		reset := false
		for _, it := range page.Items {
			switch {
			case it.Kind == acphost.KindReset:
				reset = true
			case it.Kind == acphost.KindMessage && it.Message.Role == "user":
				prompts = append(prompts, it.Message.Text)
			}
		}
		return reset && slices.Equal(prompts, []string{withInstructions(acpmock.PromptWait, s2.runInstructions(coordhooks.Guide{RunID: string(run.ID), Role: coordhooks.RoleInteractive, Wake: true, Questions: true})), withInstructions(acpmock.PromptWait, s2.runInstructions(coordhooks.Guide{RunID: string(run.ID), Role: coordhooks.RoleInteractive, Wake: true, Questions: true}))})
	})
	if err := s2.ACPCancel(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunFailed)
}

func TestBackgroundRunKeepsCommandLine(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		agent     string
		installed bool
	}{
		{"no ACP server installed", enhancedAgent, false},
		{"agent keeps Background on its command line", "claude", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, rt := newBackgroundEnv(t, tc.agent, tc.installed)
			run := e.launchBackground(t, tc.agent, "say pong")
			if run.ACP {
				t.Fatal("the background session is driven over ACP")
			}
			if cmd := e.rt.byName(string(run.ID)).spec.Command; !slices.Equal(cmd, []string{"fake-agent", "-p", withInstructions("say pong", e.sched.runInstructions(coordhooks.Guide{Role: coordhooks.RoleBackground, Background: true}))}) {
				t.Fatalf("container command %q, want the headless command line", cmd)
			}
			if execs := rt.all(); len(execs) != 0 {
				t.Fatalf("started an ACP server: %+v", execs)
			}
		})
	}
}

func (e *testEnv) runStatusEvents(sub events.Subscription, run domain.RunID) []events.RunStatusPayload {
	var got []events.RunStatusPayload
	for {
		select {
		case ev := <-sub.Events():
			if p, ok := ev.Payload.(events.RunStatusPayload); ok && ev.RunID == run {
				got = append(got, p)
			}
		default:
			return got
		}
	}
}

// statusTrail collects the run's status events until done accepts them.
func (e *testEnv) statusTrail(t *testing.T, sub events.Subscription, run domain.RunID, done func([]events.RunStatusPayload) bool) []events.RunStatusPayload {
	t.Helper()
	var trail []events.RunStatusPayload
	waitFor(t, "the status events", func() bool {
		trail = append(trail, e.runStatusEvents(sub, run)...)
		return done(trail)
	})
	return trail
}

func (e *testEnv) launchClaudeACP(t *testing.T, task string) *domain.Run {
	t.Helper()
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, task, "claude", domain.LaunchACP)
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	return run
}

func parkedIdle(trail []events.RunStatusPayload) bool {
	return len(trail) > 0 && trail[len(trail)-1].To == domain.RunNeedsAttention && trail[len(trail)-1].Reason == turnEndedReason
}

func statusIndex(trail []events.RunStatusPayload, to domain.RunStatus, reason string) int {
	return slices.IndexFunc(trail, func(p events.RunStatusPayload) bool { return p.To == to && p.Reason == reason })
}

func parks(trail []events.RunStatusPayload) int {
	n := 0
	for _, p := range trail {
		if p.To == domain.RunNeedsAttention {
			n++
		}
	}
	return n
}

// An agent override like the test mock's drops the shipped profile's Claude
// flags, so these runs use the shipped claude argv and the runtime's mock.
func TestEnhancedClaudeRunStaysRunningWhileABackgroundTaskRuns(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t)
	sub := e.subscribe(t)
	run := e.launchClaudeACP(t, acpmock.PromptBackground)
	trail := e.statusTrail(t, sub, run.ID, parkedIdle)
	if i := statusIndex(trail, domain.RunRunning, "working in background: 1 task"); i < 0 || trail[i].From != domain.RunRunning {
		t.Fatalf("status events %+v, want running -> running %q", trail, "working in background: 1 task")
	}
	if n := parks(trail); n != 1 {
		t.Fatalf("status events %+v, want the one park after the follow-up", trail)
	}
	if !assistantSaidNow(e, run.ID, "background done") {
		t.Fatal("the session parked before the background follow-up")
	}
	got := e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
	if got.Reason != turnEndedReason {
		t.Fatalf("run reason %q, want %q", got.Reason, turnEndedReason)
	}
}

func TestEnhancedClaudeRunCountsDownItsBackgroundTasks(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t)
	sub := e.subscribe(t)
	run := e.launchClaudeACP(t, acpmock.PromptBackgroundPair)
	trail := e.statusTrail(t, sub, run.ID, parkedIdle)
	two := statusIndex(trail, domain.RunRunning, "working in background: 2 tasks")
	one := statusIndex(trail, domain.RunRunning, "working in background: 1 task")
	if two < 0 || one < two {
		t.Fatalf("status events %+v, want 2 tasks before 1 task", trail)
	}
	if n := parks(trail); n != 1 {
		t.Fatalf("status events %+v, want the one park after both follow-ups", trail)
	}
}

func TestEnhancedClaudeRunParksWhileADevServerRuns(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t)
	sub := e.subscribe(t)
	run := e.launchClaudeACP(t, acpmock.PromptDevServer)
	trail := e.statusTrail(t, sub, run.ID, parkedIdle)
	if i := slices.IndexFunc(trail, func(p events.RunStatusPayload) bool { return strings.HasPrefix(p.Reason, agentstatus.ReasonBackground) }); i >= 0 {
		t.Fatalf("status events %+v, want the dev server never to hold the session working", trail)
	}
}

// Without Claude's task frames the host cannot tell a follow-up from noise,
// so output after the turn leaves the run parked.
func TestEnhancedRunOfAnotherAgentStaysParkedOnOutputAfterItsTurn(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t)
	sub := e.subscribe(t)
	run := e.launchACP(t, acpmock.PromptBackground)
	trail := e.statusTrail(t, sub, run.ID, parkedIdle)
	waitItems(t, e.sched, run.ID, "the late output", func(items []acphost.Item) bool {
		return assistantSaid("background done")(items) && slices.ContainsFunc(items, func(it acphost.Item) bool { return it.Usage != nil })
	})
	trail = append(trail, e.runStatusEvents(sub, run.ID)...)
	if last := trail[len(trail)-1]; last.To != domain.RunNeedsAttention || parks(trail) != 1 {
		t.Fatalf("status events %+v, want one park and nothing after it", trail)
	}
	if i := slices.IndexFunc(trail, func(p events.RunStatusPayload) bool { return strings.HasPrefix(p.Reason, agentstatus.ReasonBackground) }); i >= 0 {
		t.Fatalf("status events %+v, want no background reason", trail)
	}
}

func TestEnhancedClaudeRunRestoredWithATaskPendingIsInterrupted(t *testing.T) {
	delay := acpmock.BackgroundDelay
	acpmock.BackgroundDelay = time.Hour
	t.Cleanup(func() { acpmock.BackgroundDelay = delay })
	e, rt := newACPEnv(t)
	run := e.launchClaudeACP(t, acpmock.PromptBackground)
	waitFor(t, "the turn to end with background work pending", func() bool {
		sess := e.sched.acp.session(run.ID)
		return sess != nil && assistantSaidNow(e, run.ID, "started") && sess.State().Background
	})
	waitFor(t, "the session to report its task", func() bool {
		r, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && r.Reason == "working in background: 1 task"
	})
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	rt.dropAdapters(t)

	cfg := e.cfg
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	s2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	startScheduler(t, s2)
	waitFor(t, "the restored session to report the interrupted turn", func() bool {
		r, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && r.Status == domain.RunNeedsAttention && r.Reason == acpInterruptedReason && r.Activity == domain.ActivityWaiting
	})
}

func assistantSaidNow(e *testEnv, run domain.RunID, text string) bool {
	page, err := e.sched.ACPHistory(run, 0, 0)
	return err == nil && assistantSaid(text)(page.Items)
}

func TestEnhancedClaudeRunKeepsAQuestionAskedBeforeItsTurnEndedWithTasksLive(t *testing.T) {
	delay := acpmock.BackgroundDelay
	acpmock.BackgroundDelay = 4 * time.Second
	t.Cleanup(func() { acpmock.BackgroundDelay = delay })
	e, _ := newACPEnv(t)
	withCoordination(t, e)
	sub := e.subscribe(t)
	run := e.launchClaude(t, "", domain.LaunchOptions{PermissionPrompts: domain.PermissionPromptsAsk, PermissionPromptsClient: domain.AutoAllowClientCLI})
	waitFor(t, "idle session", func() bool { return e.sched.acp.session(run.ID) != nil })
	sess := e.sched.acp.session(run.ID)
	inject := func(text string) {
		t.Helper()
		if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: text}, false, nil); err != nil {
			t.Fatal(err)
		}
	}
	inject(acpmock.PromptBackground)
	waitFor(t, "the session to report its task", func() bool {
		r, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && r.Reason == "working in background: 1 task"
	})
	inject(acpmock.PromptAskPermission)
	var pending []domain.RunInputRequest
	waitFor(t, "the permission request", func() bool {
		pending = e.sched.PendingInputs(run.ID)
		return len(pending) == 1
	})
	if err := e.sched.ReportNeedsInput(t.Context(), run.ID, "needs-input-1", "which region?", time.Now()); err != nil {
		t.Fatal(err)
	}
	if r, err := e.db.GetRun(t.Context(), run.ID); err != nil || r.Status != domain.RunRunning {
		t.Fatalf("run = %+v, %v; want running until the turn ends", r, err)
	}
	if err := e.sched.ACPAnswer(run.ID, pending[0].ID, "allow", nil); err != nil {
		t.Fatal(err)
	}
	const question = "needs input: which region?"
	trail := e.statusTrail(t, sub, run.ID, func(trail []events.RunStatusPayload) bool {
		return statusIndex(trail, domain.RunNeedsAttention, question) >= 0
	})
	if !sess.State().Background {
		t.Fatalf("the question showed after the task drained, not at the turn end: %+v", sess.State())
	}

	waitItems(t, e.sched, run.ID, "the autonomous follow-up", func(items []acphost.Item) bool {
		return assistantSaid("background done")(items) && slices.ContainsFunc(items, func(it acphost.Item) bool { return it.Usage != nil })
	})
	waitFor(t, "the follow-up to settle", func() bool { return !sess.State().Background && !sess.State().TurnInFlight })
	trail = append(trail, e.runStatusEvents(sub, run.ID)...)
	asked := statusIndex(trail, domain.RunNeedsAttention, question)
	for _, p := range trail {
		if p.HeldSince != nil {
			t.Fatalf("status event %+v of a session never held shows a hold time", p)
		}
	}
	for _, p := range trail[asked+1:] {
		if p.To != domain.RunNeedsAttention || p.Reason != question {
			t.Fatalf("status events %+v, want nothing to move the session off its question", trail[asked:])
		}
	}
	if r, err := e.db.GetRun(t.Context(), run.ID); err != nil || r.Status != domain.RunNeedsAttention || r.Reason != question {
		t.Fatalf("run = %+v, %v; want the question kept after the tasks ended", r, err)
	}

	inject("thanks")
	e.statusTrail(t, sub, run.ID, func(trail []events.RunStatusPayload) bool {
		return slices.ContainsFunc(trail, func(p events.RunStatusPayload) bool { return p.To == domain.RunRunning })
	})
}

func TestEnhancedClaudeRunParksAQuestionAskedBetweenTurnsWithTasksLive(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t)
	withCoordination(t, e)
	run := e.launchClaudeACP(t, acpmock.PromptHold)
	waitFor(t, "the session to report its task", func() bool {
		r, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && r.Reason == "working in background: 1 task"
	})
	if err := e.sched.ReportNeedsInput(t.Context(), run.ID, "needs-input-1", "which region?", time.Now()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the question", func() bool {
		r, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && r.Status == domain.RunNeedsAttention && r.Reason == "needs input: which region?"
	})
	if !e.sched.acp.session(run.ID).State().Background {
		t.Fatal("the held task is not live")
	}
}

func TestShutdownWaitsForBackgroundEnd(t *testing.T) {
	d := newACPDriver(&Scheduler{})
	entry := &supervised{runID: "background"}
	unlock := d.lockOp(entry.runID)
	d.endOneShot(entry, &acpRun{}, true, turnEndReport("end_turn"))
	done := make(chan struct{})
	go func() {
		d.shutdown()
		close(done)
	}()
	waitFor(t, "shutdown", func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.closed
	})
	select {
	case <-done:
		t.Error("shutdown returned while the background end still waited for the run lock")
	case <-time.After(50 * time.Millisecond):
	}
	unlock()
	<-done
}
