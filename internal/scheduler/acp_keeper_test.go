package scheduler

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/acpkeeper"
	"github.com/3xDevOps/cloudfield/internal/codexapp"
	"github.com/3xDevOps/cloudfield/internal/collab"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// restart closes s, as a server update stops the process, and starts the
// next server process on the same state and runtime.
func (e *testEnv) restart(t *testing.T, s *Scheduler) *Scheduler {
	t.Helper()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	next, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close() })
	startScheduler(t, next)
	// Closing a scheduler that is still recovering races its recovery.
	select {
	case <-next.RecoveryReady():
	case <-time.After(30 * time.Second):
		t.Fatal("recovery did not finish")
	}
	waitFor(t, "the adopted session", func() bool { return next.acp.session(e.onlyRun(t, next)) != nil })
	return next
}

func (e *testEnv) onlyRun(t *testing.T, s *Scheduler) domain.RunID {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	for id := range s.runs {
		return id
	}
	return ""
}

func thoughts(items []acphost.Item) int {
	n := 0
	for _, it := range items {
		if it.Kind == acphost.KindThought {
			n++
		}
	}
	return n
}

func interrupted(items []acphost.Item) bool {
	return slices.ContainsFunc(items, func(it acphost.Item) bool {
		return it.Kind == acphost.KindTurnEnd && it.StopReason == "interrupted" ||
			it.Kind == acphost.KindNotice && it.Notice.Title == "Turn interrupted"
	})
}

func TestEnhancedRunKeepsItsTurnThroughRestarts(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	run := e.launchACP(t, "")
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptThink}, false, nil); err != nil {
		t.Fatal(err)
	}
	e.waitAgentWorking(t, run.ID)

	s := e.sched
	for range 2 {
		before := thoughts(waitItems(t, s, run.ID, "streaming", func(items []acphost.Item) bool { return thoughts(items) > 0 }))
		s = e.restart(t, s)
		items := waitItems(t, s, run.ID, "streaming after the restart", func(items []acphost.Item) bool { return thoughts(items) > before+3 })
		if interrupted(items) {
			t.Fatalf("the restart interrupted the turn: %+v", items)
		}
		if st := s.acp.session(run.ID).State(); !st.TurnInFlight {
			t.Fatalf("the adopted session has no turn in flight: %+v", st)
		}
	}
	if execs := rt.all(); len(execs) != 1 || execs[0].exited() {
		t.Fatalf("the restarts replaced the adapter: %d execs", len(execs))
	}
	if prompts := rt.all()[0].wire.prompts(t); len(prompts) != 1 {
		t.Fatalf("the agent got %d prompts, want the one the member sent", len(prompts))
	}
	if err := s.ACPCancel(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	waitItems(t, s, run.ID, "the cancelled turn", turnEnded("cancelled", 1))
	e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention)
}

func TestEnhancedRunKeepsAPendingPermissionThroughARestart(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	run := e.launchACP(t, "")
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptAskPermission}, false, nil); err != nil {
		t.Fatal(err)
	}
	var pending []domain.RunInputRequest
	waitFor(t, "permission request", func() bool {
		pending = e.sched.PendingInputs(run.ID)
		return len(pending) == 1
	})

	opened, known := e.sched.InputOpened(run.ID)[pending[0]]
	if !known {
		t.Fatal("the request has no opening time")
	}
	time.Sleep(50 * time.Millisecond)

	s := e.restart(t, e.sched)
	var adopted []domain.RunInputRequest
	waitFor(t, "the permission request after the restart", func() bool {
		adopted = s.PendingInputs(run.ID)
		return len(adopted) == 1
	})
	if adopted[0].ID != pending[0].ID {
		t.Fatalf("the request is %q after the restart, want %q", adopted[0].ID, pending[0].ID)
	}
	// The adopted session reports no request, its turn, then the request
	// again: it is the one that was open, since when it opened.
	if again := s.InputOpened(run.ID)[adopted[0]]; !again.Equal(opened) {
		t.Fatalf("the request opened at %v after the restart, want %v still", again, opened)
	}
	if err := s.ACPAnswer(run.ID, adopted[0].ID, "allow", nil); err != nil {
		t.Fatal(err)
	}
	items := waitItems(t, s, run.ID, "the answered turn", assistantSaid("permission: allow"))
	if interrupted(items) {
		t.Fatalf("the restart interrupted the turn: %+v", items)
	}
	waitItems(t, s, run.ID, "the turn's end", turnEnded("end_turn", 1))
	if prompts := rt.all()[0].wire.prompts(t); len(rt.all()) != 1 || len(prompts) != 1 {
		t.Fatalf("the agent got %d prompts in %d execs, want one in one", len(prompts), len(rt.all()))
	}
}

func TestEnhancedRunRestoresWhenItsKeeperIsGone(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	rt.dropAdapters(t)
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	startScheduler(t, s)
	items := waitItems(t, s, run.ID, "the restart notice", func(items []acphost.Item) bool {
		return slices.ContainsFunc(items, func(it acphost.Item) bool {
			return it.Kind == acphost.KindNotice && it.Notice.Title == "Agent restarted"
		})
	})
	waitFor(t, "the restored session", func() bool { return s.acp.session(run.ID) != nil })
	if execs := rt.all(); len(execs) != 2 || !slices.ContainsFunc(execs[1].agent.Methods(), func(m string) bool {
		return m == acp.AgentMethodSessionLoad || m == acp.AgentMethodSessionResume
	}) {
		t.Fatalf("the restart did not restore the session in a new adapter: %d execs, %+v", len(execs), items)
	}
}

func killAgent(t *testing.T, exec *acpExec) {
	t.Helper()
	exec.exitCode.Store(137)
	exec.exitSignal.Store(9)
	if _, err := exec.Stop(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
}

func hostMemoryAvailable(available uint64) func(*Config) {
	return func(cfg *Config) {
		cfg.hostMemory = func() (uint64, uint64, error) { return 32 << 30, available, nil }
	}
}

func TestEnhancedRunRestartsAnAgentASignalKilled(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t, hostMemoryAvailable(16<<30))
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	kill := func(exec *acpExec) { killAgent(t, exec) }
	kill(rt.all()[0])
	waitFor(t, "the conversation restored in a new agent", func() bool {
		return len(rt.all()) == 2 && e.sched.acp.session(run.ID) != nil && e.sched.IdleEnhanced(run.ID)
	})
	methods := rt.all()[1].agent.Methods()
	if !slices.Contains(methods, acp.AgentMethodSessionResume) {
		t.Fatal("the restart did not resume the conversation")
	}
	if slices.Contains(methods, acp.AgentMethodSessionPrompt) {
		t.Fatalf("the restart sent a turn again: %v", methods)
	}
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "after the kill"}, false, nil); err != nil {
		t.Fatal(err)
	}
	items := waitItems(t, e.sched, run.ID, "a turn after the kill", turnEnded("end_turn", 2))
	if !noticed("Agent killed", "signal 9")(items) {
		t.Fatalf("the restart did not name the signal: %+v", items)
	}
	if last := e.sched.LastInterruption(run.ID, true); last == nil || !strings.Contains(last.Reason, "signal 9") || strings.Contains(last.Reason, "memory") {
		t.Fatalf("after a successful turn, want the signal but no invented memory diagnosis, got %+v", last)
	}

	kill(rt.all()[1])
	waitFor(t, "the agent killed again left stopped", func() bool {
		row, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && strings.HasPrefix(row.Reason, acpEndedReason) && strings.Contains(row.Reason, "killed within 5 minutes of its last restart")
	})
	if n := len(rt.all()); n != 2 {
		t.Fatalf("an agent killed again right after its restart was restarted: %d ACP servers", n)
	}
}

func TestEnhancedExplicitExit137DoesNotClaimASignal(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t, hostMemoryAvailable(16<<30))
	run := e.launchACP(t, acpmock.PromptWait)
	e.waitAgentWorking(t, run.ID)
	adapter := rt.all()[0]
	adapter.exitCode.Store(137)
	if _, err := adapter.Stop(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	items := waitItems(t, e.sched, run.ID, "the adapter's exit code", noticed("Agent exited", "code 137"))
	if hasNotice("Agent killed")(items) {
		t.Fatal("an explicit exit was reported as a signal")
	}
	waitFor(t, "automatic restart after exit 137", func() bool {
		return len(rt.all()) == 2 && e.sched.acp.session(run.ID) != nil
	})
}

// A server that shuts down while it restarts a killed agent waits for the
// restart, so nothing the restart writes outlives Close.
func TestCloseWaitsForAKilledAgentsRestart(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t, hostMemoryAvailable(16<<30))
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	restarting, closed, held := make(chan struct{}), make(chan struct{}), make(chan struct{})
	rt.mu.Lock()
	rt.onAttach = func() error {
		defer close(held)
		close(restarting)
		<-e.sched.superCtx.Done()
		// The window in which a Close that does not wait returns.
		select {
		case <-closed:
			t.Error("Close returned while the killed agent's restart was under way")
		case <-time.After(time.Second):
		}
		return nil
	}
	rt.mu.Unlock()
	killAgent(t, rt.all()[0])
	<-restarting
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	close(closed)
	<-held
}

func TestAKilledAgentIsNotRestartedOnAHostShortOfMemory(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t, hostMemoryAvailable(1<<30))
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	killAgent(t, rt.all()[0])
	waitFor(t, "the killed agent left stopped", func() bool {
		row, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && strings.HasPrefix(row.Reason, acpEndedReason) &&
			strings.Contains(row.Reason, "the host has 1.0 GiB of memory available, under the 3.2 GiB every launch keeps free")
	})
	if n := len(rt.all()); n != 1 {
		t.Fatalf("an agent was restarted on a host short of memory: %d ACP servers", n)
	}
}

// The launch's attach to the session is held until the server is attached
// to the agent's keeper, which a keeper started only after the launch
// attached never is.
func TestEnhancedLaunchStartsItsKeeperBesideTheRestOfTheLaunch(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	e.rt.attachHook = func(ctx context.Context, id runtime.ID) (runtime.Attachment, error) {
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			rt.mu.Lock()
			attached := len(rt.attached)
			rt.mu.Unlock()
			if attached > 0 {
				break
			}
			if time.Now().After(deadline) {
				return nil, errors.New("the keeper had not started when the launch attached")
			}
		}
		e.rt.mu.Lock()
		e.rt.attachHook = nil
		e.rt.mu.Unlock()
		return e.rt.Attach(ctx, id)
	}
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	rt.mu.Lock()
	keepers, bridges := len(rt.specs), len(rt.bridges)
	rt.mu.Unlock()
	if keepers != 1 || bridges != 1 {
		t.Fatalf("%d keepers and %d bridges started, want the one of each the launch started ahead", keepers, bridges)
	}
}

// A launch that fails after its keeper started leaves no keeper start
// behind for a later open of the run to take.
func TestEnhancedLaunchThatFailsDropsTheKeeperItStartedAhead(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	e.rt.attachHook = func(context.Context, runtime.ID) (runtime.Attachment, error) {
		return nil, errors.New("fake runtime: attach failed")
	}
	if _, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP); err == nil || !strings.Contains(err.Error(), "attach failed") {
		t.Fatalf("Launch: %v, want the attach's failure", err)
	}
	e.sched.acp.mu.Lock()
	ahead := len(e.sched.acp.ahead)
	e.sched.acp.mu.Unlock()
	rt.mu.Lock()
	attached := slices.Clone(rt.attached)
	rt.mu.Unlock()
	if ahead != 0 {
		t.Fatalf("%d keeper starts are left for an open that will not come", ahead)
	}
	for _, b := range attached {
		select {
		case <-b.done:
		case <-time.After(5 * time.Second):
			t.Fatal("the failed launch stayed attached to the keeper it started")
		}
	}
}

// A keeper start that ran out of time says nothing about whether the
// session has a keeper: the open fails, where it would read the failure as
// a session staged before keepers and start the agent without one.
func TestEnhancedLaunchWhoseKeeperStartRanOutOfTimeStartsNoAgentWithoutAKeeper(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	rt.slowKeeper = make(chan struct{})
	e.rt.attachHook = func(ctx context.Context, id runtime.ID) (runtime.Attachment, error) {
		// The start's time ends while the launch attaches.
		<-rt.slowKeeper
		e.sched.acp.mu.Lock()
		for _, k := range e.sched.acp.ahead {
			k.cancel()
		}
		e.sched.acp.mu.Unlock()
		e.rt.mu.Lock()
		e.rt.attachHook = nil
		e.rt.mu.Unlock()
		return e.rt.Attach(ctx, id)
	}
	run := e.launchACP(t, "say pong")
	items := waitItems(t, e.sched, run.ID, "the failure", hasNotice("Enhanced agent failed"))
	if execs := rt.all(); len(execs) != 0 {
		t.Fatalf("%d agents run without a keeper after a keeper start that ran out of time", len(execs))
	}
	if !slices.ContainsFunc(items, func(it acphost.Item) bool {
		return it.Kind == acphost.KindNotice && strings.Contains(it.Notice.Description, "did not start in time")
	}) {
		t.Fatalf("the failure does not say the keeper's start ran out of time: %+v", items)
	}
}

func TestEnhancedRunWithoutAKeeperRunsItsAdapterDirectly(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	rt.noKeeper = true
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	if execs := rt.all(); len(execs) != 1 || execs[0].argv[0] != "acp-mock" {
		t.Fatalf("the adapter did not run directly: %d execs", len(execs))
	}
	if sc, err := e.sched.readSidecar(run.ID); err != nil || sc.AgentExec == nil || sc.AgentKeeper != nil {
		t.Fatalf("sidecar %+v, %v; want the adapter's exec and no keeper", sc.AgentExec, err)
	}

	s := e.restart(t, e.sched)
	if execs := rt.all(); len(execs) != 2 || !execs[0].exited() {
		t.Fatalf("the restart did not replace the adapter: %d execs", len(execs))
	}
	if _, err := s.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "again"}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitItems(t, s, run.ID, "a turn in the restored session", turnEnded("end_turn", 2))
}

func TestEnhancedRunDoesNotStartASecondAgentBesideAKeeperItCouldNotStop(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	rt.onAttach = func() error {
		rt.all()[0].stopErr = errors.New("acpRuntime: stop is stuck")
		return errors.New("acpRuntime: the bridge failed")
	}
	run := e.launchACP(t, "say pong")
	items := waitItems(t, e.sched, run.ID, "the failure", hasNotice("Enhanced agent failed"))
	if execs := rt.all(); len(execs) != 1 {
		t.Fatalf("%d agents run, want only the keeper's", len(execs))
	}
	if !slices.ContainsFunc(items, func(it acphost.Item) bool {
		return it.Kind == acphost.KindNotice && strings.Contains(it.Notice.Description, "could not be stopped")
	}) {
		t.Fatal("the failure does not say the keeper could not be stopped")
	}
}

func hasNotice(title string) func([]acphost.Item) bool {
	return func(items []acphost.Item) bool {
		return slices.ContainsFunc(items, func(it acphost.Item) bool {
			return it.Kind == acphost.KindNotice && it.Notice.Title == title
		})
	}
}

func TestEnhancedRunRunsItsKeeperAsRoot(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	rt.mu.Lock()
	specs := append(slices.Clone(rt.specs), rt.bridges...)
	rt.mu.Unlock()
	if len(specs) != 2 {
		t.Fatalf("%d execs, want the keeper and its bridge", len(specs))
	}
	for _, spec := range specs {
		if spec.User != "0" {
			t.Errorf("%v runs as %q, want root", spec.Argv, spec.User)
		}
	}
	sc, err := e.sched.readSidecar(run.ID)
	if err != nil || sc.AgentKeeper == nil || path.Dir(path.Dir(sc.AgentKeeper.Socket)) != acpkeeper.SocketRoot {
		t.Fatalf("keeper %+v, %v; want a socket in its own directory under %s", sc.AgentKeeper, err, acpkeeper.SocketRoot)
	}
}

func TestEnhancedRunHasItsKeeperProtectOnlyAnAgentWithACommandPrefix(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t, withMockClaude)
	const protect = acpkeeper.CommandPrefixEnv + "=CLAUDE_CODE_SHELL_PREFIX"
	for i, agent := range []string{"claude", "fake"} {
		run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", agent, domain.LaunchACP)
		if err != nil {
			t.Fatal(err)
		}
		waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
		rt.mu.Lock()
		keeper, bridge := rt.specs[i], rt.bridges[i]
		rt.mu.Unlock()
		for _, spec := range []runtime.ExecSpec{keeper, bridge} {
			if got := slices.Contains(spec.Env, protect); got != (agent == "claude") {
				t.Errorf("%s: %v runs with %v, protection asked for: %t", agent, spec.Argv[:3], spec.Env, got)
			}
		}
	}
}

type vmACPRuntime struct{ *acpRuntime }

func (vmACPRuntime) SessionVMs() {}

func TestEnhancedCodexInAVMPreparesItsDatabasesFirst(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t, func(cfg *Config) {
		cfg.Runtime = vmACPRuntime{cfg.Runtime.(*acpRuntime)}
		cfg.Harnesses["codex"] = HarnessSpec{TUIArgs: []string{"codex", "{task}"}, ACPArgs: []string{"codex-acp"}}
	})
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "codex", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	rt.mu.Lock()
	argv := rt.specs[0].Argv
	rt.mu.Unlock()
	want := codexapp.PrepareCommand(coordtransport.CloudfieldBinaryPath, []string{"codex-acp"})
	if len(argv) < len(want) || !slices.Equal(argv[len(argv)-len(want):], want) {
		t.Fatalf("the agent's command = %q, want it to end with %q", argv, want)
	}
	if !strings.Contains(strings.Join(argv, " "), "export CODEX_PATH") {
		t.Fatalf("the agent's command = %q, want the Codex picked before its databases are prepared", argv)
	}
}

func TestEnhancedRunRestartsItsAgentWhenItsKeeperIsTakenOver(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	sc, err := e.sched.readSidecar(run.ID)
	if err != nil || sc.AgentKeeper == nil {
		t.Fatalf("sidecar keeper %+v, %v", sc.AgentKeeper, err)
	}
	rt.mu.Lock()
	k := rt.keepers[sc.AgentKeeper.Socket]
	rt.mu.Unlock()
	host, conn := net.Pipe()
	t.Cleanup(func() { _ = host.Close() })
	go k.ServeConn(conn)
	if _, err := acpkeeper.Attach(t.Context(), host, acpkeeper.Hello{Gen: sc.AgentKeeper.Gen + 1, Token: sc.AgentKeeper.Token}); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "the takeover notice", hasNotice("Agent connection taken over"))
	waitFor(t, "a fresh agent with the restored session", func() bool {
		execs := rt.all()
		return len(execs) == 2 && execs[0].exited() && e.sched.acp.session(run.ID) != nil
	})
}

func TestEnhancedRunRestoresWhenTheServerStoppedBeforeItsSessionOpened(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	sc, err := e.sched.readSidecar(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	// A keeper whose adapter never answered initialize, as when the server
	// stopped right after it started the keeper.
	socket := path.Join(acpkeeper.SocketRoot, "opening", "keeper.sock")
	exec, err := rt.StartExecPipe(t.Context(), runtime.ID(sc.ContainerID), runtime.ExecSpec{
		Argv: acpkeeper.ServeArgv(coordtransport.CLIPath, socket, "", []string{"acp-mock"}), CreationKey: "opening",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(exec.Attachment().Stdin(), "opening-token\n"); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(exec.Attachment().Stdout()).ReadString('\n')
	if err != nil || line != "ready\n" {
		t.Fatalf("keeper said %q, %v", line, err)
	}
	identity := exec.Identity()
	sc.AgentExec, sc.AgentKeeper = &identity, &keeperRecord{Socket: socket, Token: "opening-token"}
	if err = e.sched.writeSidecar(sc); err != nil {
		t.Fatal(err)
	}

	cfg := e.cfg
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	startScheduler(t, s)
	items := waitItems(t, s, run.ID, "the restart notice", hasNotice("Agent restarted"))
	if hasNotice("Enhanced agent failed")(items) {
		t.Fatalf("the run failed: %+v", items)
	}
	waitFor(t, "the restored session", func() bool { return s.acp.session(run.ID) != nil })
	if !exec.(*acpExec).exited() {
		t.Fatal("the keeper of the unopened session still runs")
	}
}

func TestKeeperAttachFailsWhenItsGenerationIsNotRecorded(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	sc, err := e.sched.readSidecar(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	gone := &supervised{runID: run.ID, agentKeeper: sc.AgentKeeper}
	if _, _, err := e.sched.acp.attachKeeper(t.Context(), gone, rt, runtime.ID(sc.ContainerID), nil); !errors.Is(err, errUnsupervised) {
		t.Fatalf("attach with an unrecorded generation: %v, want errUnsupervised", err)
	}
}

func TestEnhancedRunNeverReattachesToTheAgentThatLostItsSession(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	lost := e.sched.acp.session(run.ID)
	rt.all()[0].stopErr = errors.New("acpRuntime: stop is stuck")
	rt.stuckStdin.Store(true)
	if err := e.sched.WakeEnhanced(t.Context(), run.ID, acpmock.PromptLoseSession); !errors.Is(err, domain.ErrPromptRefused) {
		t.Fatalf("wake of a lost session: %v, want domain.ErrPromptRefused", err)
	}
	waitFor(t, "the session restored in a fresh agent", func() bool {
		sess := e.sched.acp.session(run.ID)
		return len(rt.all()) == 2 && sess != nil && sess != lost
	})
	if !slices.Contains(rt.all()[1].agent.Methods(), acp.AgentMethodSessionResume) {
		t.Fatal("the fresh agent did not resume the lost session")
	}
}

func TestReattachedWaitsForAPausedRunsKeeper(t *testing.T) {
	t.Parallel()
	s := &Scheduler{runs: map[domain.RunID]*supervised{
		"paused":   {paused: true, agentKeeper: &keeperRecord{}},
		"resuming": {resuming: true, agentKeeper: &keeperRecord{}},
		"adopted":  {keeperAdopted: true, keeperDelivered: []string{"m1"}},
		"fresh":    {paused: true},
	}}
	for run, want := range map[domain.RunID]collab.Reattach{"paused": collab.Undecided, "resuming": collab.Undecided, "adopted": collab.Adopted, "fresh": collab.Restored, "gone": collab.Restored} {
		if _, got := s.Reattached(run); got != want {
			t.Errorf("Reattached(%s) = %v, want %v", run, got, want)
		}
	}
	if delivered, _ := s.Reattached("adopted"); !slices.Equal(delivered, []string{"m1"}) {
		t.Errorf("delivered = %v, want [m1]", delivered)
	}
}

func TestReattachedWaitsWhileAResumedRunReattaches(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	if err := e.sched.Pause(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	next, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close() })
	startScheduler(t, next)
	<-next.RecoveryReady()
	var during collab.Reattach
	rt.mu.Lock()
	rt.onAttach = func() error {
		_, during = next.Reattached(run.ID)
		return nil
	}
	rt.mu.Unlock()
	if err := next.Resume(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if during != collab.Undecided {
		t.Fatalf("Reattached while the resume reattached = %v, want undecided", during)
	}
	if _, got := next.Reattached(run.ID); got != collab.Adopted {
		t.Fatalf("Reattached after the resume = %v, want adopted", got)
	}
}

func TestEnhancedRunStreamsEveryLineOnceThroughRestarts(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	run := e.launchACP(t, "")
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptGoQuiet}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "the quiet turn", func(items []acphost.Item) bool { return thoughts(items) > 0 })
	session := e.sched.acp.session(run.ID).SessionID()
	const lines = 400
	var want strings.Builder
	streamed := make(chan struct{})
	go func() {
		defer close(streamed)
		for n := range lines {
			line := fmt.Sprintf("tick %d\n", n)
			want.WriteString(line)
			chunk, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": acp.ClientMethodSessionUpdate, "params": map[string]any{
				"sessionId": session, "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": line}},
			}})
			if _, err := rt.all()[0].agentOut.Write(append(chunk, '\n')); err != nil {
				t.Error(err)
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	s := e.sched
	for range 2 {
		time.Sleep(60 * time.Millisecond)
		s = e.restart(t, s)
	}
	<-streamed
	said := func(items []acphost.Item) string {
		var b strings.Builder
		for _, it := range items {
			if it.Kind == acphost.KindMessage && it.Message.Role == "assistant" {
				b.WriteString(it.Message.Text)
			}
		}
		return b.String()
	}
	items := waitItems(t, s, run.ID, "every line", func(items []acphost.Item) bool { return len(said(items)) >= want.Len() })
	if got := said(items); got != want.String() {
		t.Fatalf("the agent's lines through two restarts:\n%s\nwant 0 to %d once each", got, lines-1)
	}
}

func TestEnhancedRunKeepsAPendingPermissionOfALaterTurnThroughRestarts(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	if err := e.sched.WakeEnhanced(t.Context(), run.ID, acpmock.PromptAskPermission); err != nil {
		t.Fatal(err)
	}
	var pending []domain.RunInputRequest
	waitFor(t, "permission request", func() bool {
		pending = e.sched.PendingInputs(run.ID)
		return len(pending) == 1
	})
	s := e.sched
	for range 2 {
		s = e.restart(t, s)
		var adopted []domain.RunInputRequest
		waitFor(t, "the permission request after the restart", func() bool {
			adopted = s.PendingInputs(run.ID)
			return len(adopted) == 1
		})
		if adopted[0].ID != pending[0].ID {
			t.Fatalf("the request is %q after the restart, want %q", adopted[0].ID, pending[0].ID)
		}
	}
	if err := s.ACPAnswer(run.ID, pending[0].ID, "allow", nil); err != nil {
		t.Fatal(err)
	}
	items := waitItems(t, s, run.ID, "the answered turn", assistantSaid("permission: allow"))
	if interrupted(items) {
		t.Fatalf("a restart interrupted the turn: %+v", items)
	}
	waitItems(t, s, run.ID, "the turn's end", turnEnded("end_turn", 2))
	if len(rt.all()) != 1 {
		t.Fatalf("%d agents, want the first one adopted", len(rt.all()))
	}
}

func TestEnhancedAnswerRightAfterARestartWaitsForRecovery(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t)
	run := e.launchACP(t, "")
	waitFor(t, "session", func() bool { return e.sched.acp.session(run.ID) != nil })
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: acpmock.PromptAskPermission}, false, nil); err != nil {
		t.Fatal(err)
	}
	var pending []domain.RunInputRequest
	waitFor(t, "permission request", func() bool {
		pending = e.sched.PendingInputs(run.ID)
		return len(pending) == 1
	})
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	// A slow inspect holds recovery open long enough to answer during it.
	e.rt.setInspectDelay(500 * time.Millisecond)
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	answered := make(chan error, 1)
	go func() {
		for !s.recovering.Load() {
			time.Sleep(time.Millisecond)
		}
		answered <- s.ACPAnswer(run.ID, pending[0].ID, "allow", nil)
	}()
	startScheduler(t, s)
	if err := <-answered; err != nil {
		t.Fatalf("answer during recovery: %v", err)
	}
	waitItems(t, s, run.ID, "the answered turn", assistantSaid("permission: allow"))
}

func TestEnhancedRunsReconnectWhileOneIsStuckAfterARestart(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t)
	runs := make([]domain.RunID, 3)
	for i := range runs {
		run := e.launchACP(t, "say pong")
		waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
		runs[i] = run.ID
	}
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	stuck := make(chan struct{})
	release := sync.OnceFunc(func() { close(stuck) })
	var attaches atomic.Int32
	rt.mu.Lock()
	rt.onAttach = func() error {
		if attaches.Add(1) == 1 {
			<-stuck
		}
		return nil
	}
	rt.mu.Unlock()
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	startScheduler(t, s)
	t.Cleanup(release)
	adopted := func() int {
		n := 0
		for _, id := range runs {
			if s.acp.session(id) != nil {
				n++
			}
		}
		return n
	}
	waitFor(t, "the other sessions while one reconnect is stuck", func() bool { return adopted() == len(runs)-1 })
	select {
	case <-s.RecoveryReady():
		t.Fatal("recovery finished before the stuck session reconnected")
	default:
	}
	release()
	select {
	case <-s.RecoveryReady():
	case <-time.After(waitTimeout):
		t.Fatal("recovery did not finish")
	}
	waitFor(t, "every session", func() bool { return adopted() == len(runs) })
	if execs := rt.all(); len(execs) != len(runs) {
		t.Fatalf("%d agents, want the %d from before the restart adopted", len(execs), len(runs))
	}
}

func TestCancelWhileWaitingForTheKeepersWelcome(t *testing.T) {
	t.Parallel()
	pr, pw := io.Pipe()
	att := &fakeAttachment{c: &fakeContainer{}, pr: pr, pw: pw}
	defer func() { _ = att.Close() }()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := acpkeeper.Attach(ctx, bridgeConn{att}, acpkeeper.Hello{Gen: 1})
		done <- err
	}()
	waitFor(t, "the hello sent to the frozen bridge", func() bool { return att.c.stdinString() != "" })
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("attach = %v, want cancellation", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelling the handshake still waits for the frozen keeper's welcome")
	}
}
