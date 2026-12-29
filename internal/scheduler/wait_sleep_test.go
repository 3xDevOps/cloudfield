package scheduler

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// newWaitEnv is newHaltEnv with SleepWaiting set to on.
func newWaitEnv(t *testing.T, unloadAfter time.Duration, on bool, opts ...func(*Config)) (*testEnv, *haltRuntime) {
	t.Helper()
	var hr *haltRuntime
	e, _ := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime {
		hr = &haltRuntime{memoryRuntime: mr}
		return hr
	}, append(opts, func(cfg *Config) {
		cfg.VMSleepAfter, cfg.VMUnloadAfter, cfg.SleepWaiting = time.Nanosecond, unloadAfter, on
	})...)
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

// sweeps runs the sleep sweep three times and waits for the sleeps it started.
func (e *testEnv) sweeps(t *testing.T, run domain.RunID) {
	t.Helper()
	for range 3 {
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
	e.sweeps(t, run)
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
	saved.sweeps(t, srun)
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
			e.sweeps(t, run)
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
		e.sweeps(t, run)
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

// savedCard checks a session saved to disk with its request: a new viewer
// and the attention list get the request as it was asked, mail does not
// wake it, a release would quote it, and the answer alone wakes it and
// reaches the agent once.
func savedCard(t *testing.T, e *testEnv, hr *haltRuntime, run domain.RunID, cid runtime.ID, request domain.RunInputRequest) {
	t.Helper()
	if !hr.isSaved(cid) || !e.sched.Sleep(run).Saved || e.sched.acp.session(run) != nil {
		t.Fatalf("the session is %+v, saved %v, attached %t; want it saved and let go", e.sched.Sleep(run), hr.isSaved(cid), e.sched.acp.session(run) != nil)
	}
	stream, err := e.sched.ACPSubscribe(run, 0)
	if err != nil {
		t.Fatal(err)
	}
	stream.Cancel()
	if stream.State == nil {
		t.Fatal("a new viewer of the saved session gets no requests")
	}
	for name, pending := range map[string][]acphost.Request{"a new viewer": stream.State.Pending, "the attention list": e.sched.ACPPending(run)} {
		if len(pending) != 1 || pending[0].ID != request.ID || pending[0].Kind != acphost.RequestPermission || pending[0].Title != "rm -rf build" || len(pending[0].Options) != 3 {
			t.Fatalf("%s gets %+v, want request %s with its title and three options", name, pending, request.ID)
		}
	}
	if pending := e.sched.PendingInputs(run); len(pending) != 1 || pending[0] != request {
		t.Fatalf("the saved session's record holds %v, want %v", pending, request)
	}
	if err = e.sched.WakeEnhanced(t.Context(), run, "mail"); !errors.Is(err, errACPBusy) || hr.restores != 0 {
		t.Fatalf("mail to the saved session: %v after %d restores, want it refused as busy", err, hr.restores)
	}
	if err = e.answer(t, run, request.ID, "allow"); err != nil {
		t.Fatalf("the answer to the saved session: %v", err)
	}
	if e.asleep(run) || hr.restores != 1 {
		t.Fatalf("the answer left the session asleep %t after %d restores, want it awake after one", e.asleep(run), hr.restores)
	}
	items := waitItems(t, e.sched, run, "the turn that asked", turnEnded("end_turn", 2))
	if n := strings.Count(spoken(items, "assistant"), "permission: allow"); n != 1 {
		t.Fatalf("the agent got the answer %d times, want once", n)
	}
	if err = e.answer(t, run, request.ID, "reject"); !errors.Is(err, acphost.ErrAlreadyAnswered) {
		t.Fatalf("a second answer: %v, want it refused as already answered", err)
	}
}

// A save ends the connection the request is pending on, so the memory guard
// takes the session last. What it saves stays answerable.
func TestTheMemoryGuardSavesASessionWaitingOnARequestLastAndItStaysAnswerable(t *testing.T) {
	t.Parallel()
	e, hr := newWaitEnv(t, time.Hour, true)
	waiting, cid, request := e.launchAsking(t, hr)
	e.sleepRun(t, waiting)
	quiet := e.runOf(t, e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30))
	e.sleepRun(t, quiet)

	candidates := e.sched.memoryCandidates(t.Context())
	if len(candidates) != 2 || candidates[0].e.runID != quiet || candidates[1].e.runID != waiting || candidates[1].idle {
		t.Fatalf("the guard's order is %+v, want the quiet session first and the waiting one last, not as idle", candidates)
	}
	if !e.sched.saveCandidate(t.Context(), candidates[1], false) {
		t.Fatal("the guard could not save the waiting session as its last resort")
	}
	savedCard(t, e, hr, waiting, cid, request)
}

func TestARequestSavedForAnOperatorPauseStaysAnswerable(t *testing.T) {
	t.Parallel()
	var paused atomic.Bool
	e, hr := newWaitEnv(t, time.Hour, true, func(c *Config) {
		c.Operator = &operator.Policy{VerifiedHold: func() (bool, bool) { return paused.Load(), false }}
	})
	e.sched.recoveryReadyOnce.Do(func() { close(e.sched.recoveryReady) })
	run, cid, request := e.launchAsking(t, hr)
	e.sleepRun(t, run)
	paused.Store(true)
	// The sleep's goroutine may still hold the session's lifecycle.
	waitFor(t, "the operator's save", func() bool { return e.sched.SleepForOperator(t.Context()) == nil })
	paused.Store(false)
	savedCard(t, e, hr, run, cid, request)
}

// A release withdraws the request of a session saved with one under the
// text it was asked with.
func TestAReleaseQuotesTheRequestOfASessionSavedWithOne(t *testing.T) {
	t.Parallel()
	e, hr := newWaitEnv(t, time.Hour, true)
	run, _, _ := e.launchAsking(t, hr)
	e.sleepRun(t, run)
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	e.sched.mu.Unlock()
	// Sleep publishes the asleep state before it releases the lock saveCandidate tries.
	if err := entry.lockLifecycle(t.Context()); err != nil {
		t.Fatal(err)
	}
	entry.lifecycleMu.Unlock()
	candidates := e.sched.memoryCandidates(t.Context())
	if len(candidates) != 1 || !e.sched.saveCandidate(t.Context(), candidates[0], false) {
		t.Fatalf("the guard did not save the waiting session: %+v", candidates)
	}
	if text := e.sched.withdrawRequests(t.Context(), entry); text != "rm -rf build" {
		t.Fatalf("the release withdrew the request as %q, want its own text", text)
	}
}

// Mail that arrives while the session falls asleep with its request finds
// it as busy as before and after.
func TestMailWhileASessionFallsAsleepWithARequestDoesNotWakeIt(t *testing.T) {
	t.Parallel()
	e, hr := newWaitEnv(t, time.Hour, true)
	run, cid, request := e.launchAsking(t, hr)
	halting, halt := make(chan struct{}), make(chan struct{})
	hr.beforeHalt = sync.OnceValue(func() error {
		close(halting)
		<-halt
		return nil
	})
	waitFor(t, "the session halting", func() bool {
		e.sched.sleepIdle(t.Context())
		select {
		case <-halting:
			return true
		default:
			return false
		}
	})
	mail := make(chan error, 1)
	go func() { mail <- e.sched.WakeEnhanced(t.Context(), run, "mail") }()
	// Refused at once, or held until the sleep is over.
	var err error
	select {
	case err = <-mail:
		close(halt)
	case <-time.After(200 * time.Millisecond):
		close(halt)
		err = <-mail
	}
	if !errors.Is(err, errACPBusy) {
		t.Fatalf("mail during the sleep: %v, want it refused as busy", err)
	}
	e.sleepRun(t, run)
	if hr.unhalts.Load() != 0 || !hr.Halted(t.Context(), cid) || len(e.sched.PendingInputs(run)) != 1 || e.sched.PendingInputs(run)[0] != request {
		t.Fatalf("after the mail: %d unhalts, halted %v, pending %v; want the session asleep with its request and never run again", hr.unhalts.Load(), hr.Halted(t.Context(), cid), e.sched.PendingInputs(run))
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
	e.sweeps(t, run)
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

	// The next server runs with the setting off and no unload delay: the
	// request was kept under the settings the session fell asleep with.
	e.cfg.SleepWaiting, e.cfg.VMUnloadAfter = false, 0
	reattach := make(chan struct{})
	release := sync.OnceFunc(func() { close(reattach) })
	defer release()
	hr.onUnhalt = func() { <-reattach }
	s2 := e.restartACP(t)
	// Before the take-up has reattached to the agent, nothing holds the
	// request but the session's record.
	if candidates := s2.memoryCandidates(t.Context()); len(candidates) != 1 || !candidates[0].card || candidates[0].idle {
		t.Fatalf("before the take-up the guard lists %+v, want the waiting session as its last resort", candidates)
	}
	if err := s2.WakeEnhanced(t.Context(), run, "mail"); !errors.Is(err, errACPBusy) {
		t.Fatalf("mail before the take-up: %v, want it refused as busy", err)
	}
	release()
	takenUp(t, s2, run)
	if state := s2.Sleep(run); !state.InMemory || hr.isSaved(cid) || !hr.Halted(t.Context(), cid) {
		t.Fatalf("after the restart the waiting session is %+v, saved %v, halted %v; want it asleep in memory", state, hr.isSaved(cid), hr.Halted(t.Context(), cid))
	}
	if pending := s2.ACPPending(run); len(pending) != 1 || pending[0].ID != request.ID {
		t.Fatalf("the take-up halted the VM with %v pending on its agent, want %s sent again first", pending, request.ID)
	}
	if busy := s2.sessionFacts(run, true, true, idleFacts{}).busy; busy != "" {
		t.Fatalf("the take-up reads the waiting session as working (%s), which wakes it", busy)
	}
	s2.mu.Lock()
	entry := s2.runs[run]
	s2.mu.Unlock()
	if err := s2.unloadIdle(t.Context(), entry); !errors.Is(err, errStayAwake) || hr.isSaved(cid) || !hr.Halted(t.Context(), cid) {
		t.Fatalf("with no unload delay the unload of the waiting session: %v, saved %v, halted %v; want it left halted", err, hr.isSaved(cid), hr.Halted(t.Context(), cid))
	}
	if err := s2.WakeEnhanced(t.Context(), run, "mail"); !errors.Is(err, errACPBusy) {
		t.Fatalf("mail after the take-up: %v, want it refused as busy", err)
	}
	unhalts := hr.unhalts.Load()
	if unhalts != 1 {
		t.Fatalf("%d unhalts before the answer, want the take-up's alone", unhalts)
	}
	if err := s2.SettleSleep(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	if pending := s2.ACPPending(run); len(pending) != 1 || pending[0].Kind != acphost.RequestPermission {
		t.Fatalf("once settled the agent's requests are %+v, want the permission request to answer", pending)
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

// A wake that arrives before the take-up reattaches itself, and its answer
// waits for the agent to send the request again.
func TestAnAnswerBeforeTheTakeUpWaitsForTheRequestSentAgain(t *testing.T) {
	t.Parallel()
	e, hr := newWaitEnv(t, time.Hour, true)
	run, _, request := e.launchAsking(t, hr)
	e.sleepRun(t, run)

	reattach := make(chan struct{})
	release := sync.OnceFunc(func() { close(reattach) })
	defer release()
	hr.onUnhalt = func() { <-reattach }
	s2 := e.restartACP(t)
	if pending := s2.ACPPending(run); len(pending) != 1 || pending[0].ID != request.ID || pending[0].Kind != acphost.RequestPermission {
		t.Fatalf("before any reattach the session's requests are %+v, want the permission request %s from its history", pending, request.ID)
	}
	settled := make(chan error, 1)
	go func() { settled <- s2.SettleSleep(t.Context(), run) }()
	release()
	if err := <-settled; err != nil {
		t.Fatal(err)
	}
	if pending := s2.ACPPending(run); len(pending) != 1 || pending[0].ID != request.ID || pending[0].Kind != acphost.RequestPermission {
		t.Fatalf("once settled the agent's requests are %+v, want the permission request %s", pending, request.ID)
	}
	if err := s2.ACPAnswer(run, request.ID, "allow", nil); err != nil {
		t.Fatal(err)
	}
	items := waitItems(t, s2, run, "the turn that asked", turnEnded("end_turn", 2))
	if n := strings.Count(spoken(items, "assistant"), "permission: allow"); n != 1 {
		t.Fatalf("the agent got the answer %d times, want once", n)
	}
}

// A tool call that runs beside the one the request asks about is work the
// halt would stop.
func TestAToolRunningBesideTheRequestKeepsTheSessionAwake(t *testing.T) {
	t.Parallel()
	e, hr := newWaitEnv(t, time.Hour, true)
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	e.prompt(t, e.sched, run, acpmock.PromptAskBesideTool)
	waitFor(t, "the agent's request", func() bool { return len(e.sched.PendingInputs(run)) == 1 })
	e.sweeps(t, run)
	if e.asleep(run) || hr.Halted(t.Context(), cid) {
		t.Fatal("a session whose agent runs a tool beside its request fell asleep")
	}
	if err := e.answer(t, run, e.sched.PendingInputs(run)[0].ID, "allow"); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run, "the turn that asked", turnEnded("end_turn", 2))
}

// sleepDisconnected launches a session VM, loses its agent's conversation,
// and returns it asleep with a message parked for the conversation a person
// opens next: halted in memory for an unload delay of an hour, saved once a
// shorter one has passed.
func sleepDisconnected(t *testing.T, unload time.Duration) (e *testEnv, hr *haltRuntime, run domain.RunID, lose *atomic.Bool) {
	t.Helper()
	e, hr = newWaitEnv(t, unload, true)
	lose = new(atomic.Bool)
	hr.fixture.LoseSessions, hr.fixture.RefuseNext = lose, new(atomic.Int32)
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run = e.runOf(t, cid)
	waitItems(t, e.sched, run, "the task's turn", turnEnded("end_turn", 1))
	lose.Store(true)
	killAgent(t, hr.all()[0])
	waitFor(t, "the conversation to wait for a choice", func() bool { return e.sched.conversationWaits(run) })
	e.prompt(t, e.sched, run, "after the choice")
	e.sleepRun(t, run)
	if unload < time.Hour {
		waitFor(t, "the VM saved", func() bool {
			e.sched.sleepIdle(t.Context())
			return hr.isSaved(cid)
		})
	}
	return e, hr, run, lose
}

// Retry and Start a new conversation need no Resume first, from memory or
// from disk, under the server that put the session to sleep or the next
// one: the wake opens nothing, and the one open that follows takes the
// parked message to the conversation the person chose.
func TestOpeningASleepingDisconnectedSessionsConversationOpensItOnce(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		unload        time.Duration
		restart, anew bool
	}{
		{"retry from disk", 50 * time.Millisecond, false, false},
		{"new from disk", 50 * time.Millisecond, false, true},
		{"new with no unload delay", 0, false, true},
		{"retry after a restart", time.Hour, true, false},
		{"new after a restart", time.Hour, true, true},
		{"retry from disk after a restart", 50 * time.Millisecond, true, false},
		{"new from disk after a restart", 50 * time.Millisecond, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, hr, run, lose := sleepDisconnected(t, tc.unload)
			s := e.sched
			if tc.restart {
				unhalts := hr.unhalts.Load()
				s = e.restartACP(t)
				if tc.unload == time.Hour {
					// The take-up's own try to restore the conversation fails.
					waitFor(t, "the take-up to run the VM", func() bool { return hr.unhalts.Load() > unhalts })
					s.mu.Lock()
					entry := s.runs[run]
					s.mu.Unlock()
					if err := entry.lockLifecycle(t.Context()); err != nil {
						t.Fatal(err)
					}
					entry.lifecycleMu.Unlock()
				}
			}
			agents, anew := len(hr.all()), startedAnew(hr.acpRuntime)
			lose.Store(false)
			restored, err := s.OpenConversation(t.Context(), run, e.member.ID, tc.anew)
			if err != nil || restored == tc.anew {
				t.Fatalf("OpenConversation = restored %t, %v; want restored %t", restored, err, !tc.anew)
			}
			sess := s.acp.session(run)
			if e.asleep(run) && !tc.restart || sess == nil || s.Sleep(run).AsleepSince != nil {
				t.Fatalf("the session is %+v with a conversation open %t, want it awake with one", s.Sleep(run), sess != nil)
			}
			if started, asked := len(hr.all())-agents, startedAnew(hr.acpRuntime)-anew; started != 1 || (asked == 1) != tc.anew {
				t.Fatalf("%d agents started, %d of them on a new conversation; want one, new %t", started, asked, tc.anew)
			}
			// A restart keeps no parked message.
			if tc.restart {
				return
			}
			items := waitItems(t, s, run, "the parked message's turn", func(items []acphost.Item) bool {
				return strings.Contains(spoken(items, "user"), "after the choice")
			})
			if n := strings.Count(spoken(items, "user"), "after the choice"); n != 1 {
				t.Fatalf("the parked message reached the agent %d times, want once", n)
			}
		})
	}
}

// An agent that exited with no conversation waiting for a choice shows Retry
// Enhanced. Its session sleeps like any that only waits, and Resume, which
// is all Retry Enhanced asks of a sleeping session, starts one agent again.
func TestASessionWhoseAgentExitedSleepsAndResumeStartsItsAgentAgain(t *testing.T) {
	t.Parallel()
	e, hr := newWaitEnv(t, time.Hour, true)
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	waitItems(t, e.sched, run, "the task's turn", turnEnded("end_turn", 1))
	exec := hr.all()[0]
	exec.exitCode.Store(1)
	if _, err := exec.Stop(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the agent's exit recorded", func() bool { return e.sched.acp.openError(run) != nil })
	if e.sched.conversationWaits(run) {
		t.Fatal("the exited agent left a conversation waiting for a choice")
	}
	e.sleepRun(t, run)
	if c := e.sched.VMs(); !hr.Halted(t.Context(), cid) || c.Awake != 0 {
		t.Fatalf("the session whose agent exited is halted %v with the VMs counted %+v, want it halted and none awake", hr.Halted(t.Context(), cid), c)
	}
	agents := len(hr.all())
	if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if e.asleep(run) || e.sched.acp.session(run) == nil || len(hr.all())-agents != 1 {
		t.Fatalf("Resume left the session asleep %t, with an agent %t, after %d agents started; want it awake with one new agent", e.asleep(run), e.sched.acp.session(run) != nil, len(hr.all())-agents)
	}
}

// A restart that interrupts the take-up finds the VM running and the
// session's record without the request, which its agent had not sent again
// yet. The next server keeps the session asleep with it all the same.
func TestASecondRestartDuringTheTakeUpKeepsTheRequest(t *testing.T) {
	t.Parallel()
	e, hr := newWaitEnv(t, time.Hour, true)
	run, cid, request := e.launchAsking(t, hr)
	e.sleepRun(t, run)
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	entry.pendingInputs = nil
	err := e.sched.writeSidecar(entry.sidecar())
	e.sched.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	s2 := e.restartAfter(t, func() {
		if wakeErr := hr.Unhalt(t.Context(), cid); wakeErr != nil {
			t.Fatal(wakeErr)
		}
	})
	takenUp(t, s2, run)
	if state := s2.Sleep(run); !state.InMemory || hr.isSaved(cid) || !hr.Halted(t.Context(), cid) {
		t.Fatalf("the next server left the session %+v, saved %v, halted %v; want it halted in memory", state, hr.isSaved(cid), hr.Halted(t.Context(), cid))
	}
	if err = s2.WakeEnhanced(t.Context(), run, "mail"); !errors.Is(err, errACPBusy) {
		t.Fatalf("mail: %v, want it refused as busy", err)
	}
	s2.mu.Lock()
	entry = s2.runs[run]
	s2.mu.Unlock()
	if err = s2.unloadIdle(t.Context(), entry); !errors.Is(err, errStayAwake) || hr.isSaved(cid) {
		t.Fatalf("the unload: %v, saved %v; want the session left halted", err, hr.isSaved(cid))
	}
	if err = s2.SettleSleep(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	if err = s2.ACPAnswer(run, request.ID, "allow", nil); err != nil {
		t.Fatalf("the answer: %v", err)
	}
	items := waitItems(t, s2, run, "the turn that asked", turnEnded("end_turn", 2))
	if n := strings.Count(spoken(items, "assistant"), "permission: allow"); n != 1 {
		t.Fatalf("the agent got the answer %d times, want once", n)
	}
}
