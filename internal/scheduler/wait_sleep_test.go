package scheduler

import (
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// newWaitEnv is newHaltEnv with SleepWaiting set to on.
func newWaitEnv(t *testing.T, unloadAfter time.Duration, on bool) (*testEnv, *haltRuntime) {
	t.Helper()
	var hr *haltRuntime
	e, _ := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime {
		hr = &haltRuntime{memoryRuntime: mr}
		return hr
	}, func(cfg *Config) {
		cfg.VMSleepAfter, cfg.VMUnloadAfter, cfg.SleepWaiting = time.Nanosecond, unloadAfter, on
	})
	return e, hr
}

// launchAsking launches a session VM whose agent then asks permission in a
// second turn, and returns it with the request that waits.
func (e *testEnv) launchAsking(t *testing.T, hr *haltRuntime) (domain.RunID, runtime.ID, domain.RunInputRequest) {
	t.Helper()
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	e.prompt(t, e.sched, run, acpmock.PromptAskPermission)
	waitFor(t, "the agent's request", func() bool { return len(e.sched.PendingInputs(run)) == 1 })
	return run, cid, e.sched.PendingInputs(run)[0]
}

// sweeps runs the sleep sweep n times and waits for the sleeps it started.
func (e *testEnv) sweeps(t *testing.T, run domain.RunID, n int) {
	t.Helper()
	for range n {
		e.sched.sleepIdle(t.Context())
		waitFor(t, "the sweep's sleep to settle", func() bool {
			e.sched.mu.Lock()
			defer e.sched.mu.Unlock()
			return !e.sched.runs[run].sleeping
		})
	}
}

// answer is what both answer handlers do: settle the sleep outside control
// admission, then answer inside it.
func (e *testEnv) answer(t *testing.T, run domain.RunID, request, option string) error {
	t.Helper()
	if err := e.sched.SettleSleep(t.Context(), run); err != nil {
		return err
	}
	return e.sched.ACPAnswer(run, request, option, nil)
}

func TestASessionWaitingOnARequestSleepsInMemoryAndItsAnswerWakesItOnce(t *testing.T) {
	t.Parallel()
	e, hr := newWaitEnv(t, time.Hour, true)
	run, cid, request := e.launchAsking(t, hr)
	agent := e.sched.acp.session(run)

	e.sleepRun(t, run)
	if state := e.sched.Sleep(run); !state.InMemory || !hr.Halted(t.Context(), cid) || hr.isSaved(cid) {
		t.Fatalf("the waiting session is %+v, halted %v, saved %v; want it halted in memory", state, hr.Halted(t.Context(), cid), hr.isSaved(cid))
	}
	if c := e.sched.VMs(); c.Paused != 1 || c.Awake != 0 {
		t.Fatalf("the VMs count %+v, want the waiting one paused and none awake", c)
	}
	if pending := e.sched.PendingInputs(run); len(pending) != 1 || pending[0] != request || e.sched.acp.session(run) != agent {
		t.Fatalf("the halt left %v pending on another connection %t, want %v on the agent's own", pending, e.sched.acp.session(run) != agent, request)
	}

	// The unload delay does not save it, and mail does not wake it.
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	e.sched.mu.Unlock()
	if err := e.sched.unloadIdle(t.Context(), entry); !errors.Is(err, errStayAwake) || hr.isSaved(cid) || !hr.Halted(t.Context(), cid) {
		t.Fatalf("the unload of a session that waits on a request: %v, saved %v; want it left halted", err, hr.isSaved(cid))
	}
	if err := e.sched.WakeEnhanced(t.Context(), run, "mail"); !errors.Is(err, errACPBusy) || hr.unhalts.Load() != 0 {
		t.Fatalf("mail to the waiting session: %v after %d unhalts, want it refused as busy with the VM left halted", err, hr.unhalts.Load())
	}

	if err := e.answer(t, run, request.ID, "allow"); err != nil {
		t.Fatalf("the answer: %v", err)
	}
	if state := e.sched.Sleep(run); state.AsleepSince != nil || hr.unhalts.Load() != 1 || hr.restores != 0 {
		t.Fatalf("the answer left the session %+v after %d unhalts and %d restores, want it awake after one unhalt", state, hr.unhalts.Load(), hr.restores)
	}
	if e.sched.acp.session(run) != agent {
		t.Fatal("the wake reattached to the agent or started another")
	}
	items := waitItems(t, e.sched, run, "the turn that asked", turnEnded("end_turn", 2))
	if n := strings.Count(spoken(items, "assistant"), "permission: allow"); n != 1 {
		t.Fatalf("the agent got the answer %d times, want once", n)
	}
	if err := e.answer(t, run, request.ID, "reject"); !errors.Is(err, acphost.ErrAlreadyAnswered) {
		t.Fatalf("a second answer: %v, want it refused as already answered", err)
	}
}

// spoken is every message of role in items, joined.
func spoken(items []acphost.Item, role string) string {
	var said strings.Builder
	for _, it := range items {
		if it.Kind == acphost.KindMessage && it.Message.Role == role {
			said.WriteString(it.Message.Text)
		}
	}
	return said.String()
}

func TestTwoAnswersAtOnceWakeAWaitingSessionOnceAndOneWins(t *testing.T) {
	t.Parallel()
	e, hr := newWaitEnv(t, time.Hour, true)
	run, _, request := e.launchAsking(t, hr)
	e.sleepRun(t, run)

	results := make(chan error, 2)
	for _, option := range []string{"allow", "reject"} {
		go func() { results <- e.answer(t, run, request.ID, option) }()
	}
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, acphost.ErrAlreadyAnswered) {
		t.Fatalf("the two answers: %v and %v, want one taken and one refused as already answered", first, second)
	}
	if hr.unhalts.Load() != 1 {
		t.Fatalf("%d unhalts, want the two answers to wake the VM once", hr.unhalts.Load())
	}
	items := waitItems(t, e.sched, run, "the turn that asked", turnEnded("end_turn", 2))
	if n := strings.Count(spoken(items, "assistant"), "permission: "); n != 1 {
		t.Fatalf("the agent got %d answers, want one", n)
	}
}

func TestAnAnswerWhoseWakeFailsLeavesTheRequestForARetry(t *testing.T) {
	t.Parallel()
	e, hr := newWaitEnv(t, time.Hour, true)
	run, cid, request := e.launchAsking(t, hr)
	e.sleepRun(t, run)

	e.sched.rebooting.Store(true)
	if err := e.answer(t, run, request.ID, "allow"); err == nil {
		t.Fatal("an answer was taken while the session could not wake")
	}
	if pending := e.sched.PendingInputs(run); len(pending) != 1 || !hr.Halted(t.Context(), cid) {
		t.Fatalf("the failed wake left %v pending, halted %v; want the request kept on the halted VM", pending, hr.Halted(t.Context(), cid))
	}
	e.sched.rebooting.Store(false)
	if err := e.answer(t, run, request.ID, "allow"); err != nil {
		t.Fatalf("the retry: %v", err)
	}
	items := waitItems(t, e.sched, run, "the turn that asked", turnEnded("end_turn", 2))
	if n := strings.Count(spoken(items, "assistant"), "permission: allow"); n != 1 {
		t.Fatalf("the agent got the answer %d times, want once", n)
	}
}

func TestWithoutTheSettingASessionWaitingOnARequestStaysAwake(t *testing.T) {
	t.Parallel()
	e, hr := newWaitEnv(t, time.Hour, false)
	run, cid, request := e.launchAsking(t, hr)
	e.sweeps(t, run, 3)
	if e.asleep(run) || hr.Halted(t.Context(), cid) {
		t.Fatal("a session that waits on a request fell asleep with the setting off")
	}
	if err := e.answer(t, run, request.ID, "allow"); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run, "the turn that asked", turnEnded("end_turn", 2))
}

// The requests no halt is proven to keep hold their session awake with the
// setting on.
func TestARequestNoSleepKeepsHoldsItsSessionAwake(t *testing.T) {
	t.Parallel()
	e, hr := newWaitEnv(t, time.Hour, true)
	run, _, _ := e.launchAsking(t, hr)
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	kept := e.sched.keepsCardLocked(entry)
	for name, unproven := range map[string]func(){
		"a sudo request":             func() { entry.sudo = []*sudoRequest{{}} },
		"a Standard session":         func() { entry.launchMode = domain.LaunchTUI },
		"the Codex app-server":       func() { entry.appServer = true },
		"a session not on the agent": func() { entry.acp = false },
	} {
		sudo, mode, appServer, acp := entry.sudo, entry.launchMode, entry.appServer, entry.acp
		unproven()
		if busy := e.sched.liveFactsLocked(entry).busy; busy == "" {
			t.Errorf("%s with a request may sleep", name)
		}
		entry.sudo, entry.launchMode, entry.appServer, entry.acp = sudo, mode, appServer, acp
	}
	e.sched.mu.Unlock()
	if !kept {
		t.Fatal("an Enhanced session in a VM that halts in memory does not keep its request")
	}

	// A VM saved as it falls asleep, with no time halted in memory.
	saved, shr := newWaitEnv(t, 0, true)
	srun, scid, _ := saved.launchAsking(t, shr)
	saved.sweeps(t, srun, 3)
	if saved.asleep(srun) || shr.isSaved(scid) {
		t.Fatal("a VM with no unload delay was saved with a request waiting")
	}
}

func TestADisconnectedSessionSleepsAndOpeningItsConversationWakesIt(t *testing.T) {
	t.Parallel()
	for _, on := range []bool{true, false} {
		e, hr := newWaitEnv(t, time.Hour, on)
		lose := new(atomic.Bool)
		hr.fixture.LoseSessions, hr.fixture.RefuseNext = lose, new(atomic.Int32)
		cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
		run := e.runOf(t, cid)
		waitItems(t, e.sched, run, "the task's turn", turnEnded("end_turn", 1))
		lose.Store(true)
		killAgent(t, hr.all()[0])
		waitFor(t, "the agent disconnected", func() bool { return e.sched.acp.openError(run) != nil })
		if !on {
			e.sweeps(t, run, 3)
			if e.asleep(run) {
				t.Fatal("a disconnected session fell asleep with the setting off")
			}
			continue
		}

		// A guest that does not answer the probe keeps the session awake.
		e.rt.mu.Lock()
		e.rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
			if slices.Contains(argv, guestCPUScript) {
				return 0, "", errors.New("the guest did not answer")
			}
			return 0, "", nil
		}
		e.rt.mu.Unlock()
		e.sweeps(t, run, 3)
		if e.asleep(run) {
			t.Fatal("a disconnected session fell asleep with its guest's work unread")
		}

		e.idleGuestCPU()
		e.sleepRun(t, run)
		if state := e.sched.Sleep(run); !state.InMemory || !hr.Halted(t.Context(), cid) {
			t.Fatalf("the disconnected session is %+v, want it halted in memory", state)
		}
		lose.Store(false)
		if _, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, true); err != nil {
			t.Fatalf("a new conversation for the sleeping session: %v", err)
		}
		if e.asleep(run) || e.sched.acp.session(run) == nil || hr.unhalts.Load() != 1 {
			t.Fatalf("the new conversation left the session asleep %t, with an agent %t, after %d unhalts", e.asleep(run), e.sched.acp.session(run) != nil, hr.unhalts.Load())
		}
	}
}

func TestTheMemoryGuardTakesASessionWaitingOnARequestLast(t *testing.T) {
	t.Parallel()
	e, hr := newWaitEnv(t, time.Hour, true)
	waiting, _, _ := e.launchAsking(t, hr)
	e.sleepRun(t, waiting)
	quiet := e.runOf(t, e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30))
	e.sleepRun(t, quiet)

	candidates := e.sched.memoryCandidates(t.Context())
	if len(candidates) != 2 || candidates[0].e.runID != quiet || !candidates[0].idle || candidates[1].e.runID != waiting || candidates[1].idle {
		t.Fatalf("the guard's order is %+v, want the quiet session first and the waiting one last, not as idle", candidates)
	}
}

func TestOnlyResumeLiftsAPersonsPause(t *testing.T) {
	t.Parallel()
	e, hr := newWaitEnv(t, time.Hour, true)
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	if err := e.sched.Pause(t.Context(), run, e.member.ID); err != nil {
		t.Fatal(err)
	}
	e.sweeps(t, run, 3)
	if e.sched.Wakeable(run) || e.sched.IdleEnhanced(run) {
		t.Fatal("a session a person paused takes the server's prompt")
	}
	if err := e.sched.Wake(t.Context(), run, "mail"); err == nil {
		t.Fatal("mail woke a session a person paused")
	}
	if !e.sched.Paused(run) || e.asleep(run) {
		t.Fatalf("the paused session is paused %t, asleep %t; want it paused and never taken by the sweep", e.sched.Paused(run), e.asleep(run))
	}
	if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if e.sched.Paused(run) {
		t.Fatal("Resume left the session paused")
	}
}

func TestASessionStoppedOnItsUsageLimitSleepsAndAMoveOwedStaysAwake(t *testing.T) {
	t.Parallel()
	e, hr := newWaitEnv(t, time.Hour, false)
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	e.sched.setUsageLimitLocked(entry, "limit reached")
	owed := e.sched.liveFactsLocked(entry).busy
	e.sched.mu.Unlock()
	if owed == "" {
		t.Fatal("a session whose move to another account is owed may sleep")
	}
	e.sched.clearUsageLimit(entry)
	if _, err := e.sched.applyAgentReport(t.Context(), run, agentstatus.Report{State: agentstatus.Idle, Reason: "limit reached", UsageLimit: true}); err != nil {
		t.Fatal(err)
	}
	if !e.sched.UsageLimited(run) {
		t.Fatal("the session does not read as stopped on its usage limit")
	}
	e.sleepRun(t, run)
	if !hr.Halted(t.Context(), cid) {
		t.Fatal("a session stopped on its usage limit was not halted")
	}
}

// A session whose turn ended to wait for CI, other sessions or mail is
// quiet; one that waits for a process is not, since nothing would run its
// VM again when the process ends.
func TestAReportedWaitSleepsUnlessItIsForAProcess(t *testing.T) {
	t.Parallel()
	e, hr := newWaitEnv(t, time.Hour, false)
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	for activity, awake := range map[domain.RunActivity]bool{
		domain.ActivityWaiting:       false,
		domain.ActivityWaitingCI:     false,
		domain.ActivityWaitingAgents: false,
		domain.ActivityNeedsYou:      false,
		domain.ActivityWaitingTools:  true,
		domain.ActivityWorking:       true,
	} {
		entry.activity = activity
		if busy := e.sched.liveFactsLocked(entry).busy; (busy != "") != awake {
			t.Errorf("a %s session is held awake by %q, want held %t", activity, busy, awake)
		}
	}
	entry.activity = domain.ActivityWaitingCI
	e.sched.mu.Unlock()
	e.sleepRun(t, run)
	if err := e.sched.Wake(t.Context(), run, "the checks finished"); err != nil {
		t.Fatalf("the wake for the event it waits on: %v", err)
	}
	if e.asleep(run) || hr.unhalts.Load() != 1 {
		t.Fatalf("the wake left the session asleep %t after %d unhalts", e.asleep(run), hr.unhalts.Load())
	}
	items := waitItems(t, e.sched, run, "the woken turn", turnEnded("end_turn", 2))
	if n := strings.Count(spoken(items, "user"), "the checks finished"); n != 1 {
		t.Fatalf("the agent got the wake's prompt %d times, want once", n)
	}
}

// Past the unload delay a disconnected session is saved to disk like any
// quiet one, and its wake brings it back as it slept: awake, with no agent
// session, for a person to open one.
func TestADisconnectedSessionIsSavedAfterItsUnloadDelayAndStillWakes(t *testing.T) {
	t.Parallel()
	e, hr := newWaitEnv(t, 50*time.Millisecond, true)
	lose := new(atomic.Bool)
	hr.fixture.LoseSessions, hr.fixture.RefuseNext = lose, new(atomic.Int32)
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	waitItems(t, e.sched, run, "the task's turn", turnEnded("end_turn", 1))
	lose.Store(true)
	killAgent(t, hr.all()[0])
	waitFor(t, "the agent disconnected", func() bool { return e.sched.acp.openError(run) != nil })
	e.sleepRun(t, run)
	waitFor(t, "the halted VM saved", func() bool {
		e.sched.sleepIdle(t.Context())
		return hr.isSaved(cid)
	})
	if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("Resume from disk: %v", err)
	}
	if e.asleep(run) || hr.restores != 1 || e.sched.acp.openError(run) == nil {
		t.Fatalf("Resume left the session asleep %t after %d restores, disconnected %t; want it awake and disconnected as before", e.asleep(run), hr.restores, e.sched.acp.openError(run) != nil)
	}
	lose.Store(false)
	if _, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, true); err != nil || e.sched.acp.session(run) == nil {
		t.Fatalf("a new conversation after the wake: %v", err)
	}
}

func TestARestartLeavesAWaitingSessionAsleepWithItsRequestAndTheAnswerArrivesOnce(t *testing.T) {
	t.Parallel()
	e, hr := newWaitEnv(t, time.Hour, true)
	run, cid, request := e.launchAsking(t, hr)
	e.sleepRun(t, run)

	s2 := e.restartACP(t)
	takenUp(t, s2, run)
	if state := s2.Sleep(run); !state.InMemory || hr.isSaved(cid) || !hr.Halted(t.Context(), cid) {
		t.Fatalf("after the restart the waiting session is %+v, saved %v, halted %v; want it asleep in memory", state, hr.isSaved(cid), hr.Halted(t.Context(), cid))
	}
	// The agent's session holds the request from the take-up on, the run's
	// record a moment later.
	if !s2.cardWaits(run) {
		t.Fatal("after the restart the agent's session holds no request")
	}
	s2.mu.Lock()
	entry := s2.runs[run]
	s2.mu.Unlock()
	if err := s2.unloadIdle(t.Context(), entry); !errors.Is(err, errStayAwake) || hr.isSaved(cid) {
		t.Fatalf("an unload after the restart: %v, saved %v; want the waiting session left halted", err, hr.isSaved(cid))
	}
	unhalts := hr.unhalts.Load()
	if err := s2.SettleSleep(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	if err := s2.ACPAnswer(run, request.ID, "allow", nil); err != nil {
		t.Fatalf("the answer after the restart: %v", err)
	}
	if hr.unhalts.Load() != unhalts+1 || hr.restores != 0 {
		t.Fatalf("the answer woke the VM with %d unhalts and %d restores, want one unhalt", hr.unhalts.Load()-unhalts, hr.restores)
	}
	items := waitItems(t, s2, run, "the turn that asked", turnEnded("end_turn", 2))
	if n := strings.Count(spoken(items, "assistant"), "permission: allow"); n != 1 {
		t.Fatalf("the agent got the answer %d times, want once", n)
	}
}
