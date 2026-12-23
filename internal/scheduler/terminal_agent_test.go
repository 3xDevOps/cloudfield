package scheduler

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// terminalEnv is a switchEnv whose sandboxes are VMs that sleep by a save.
type terminalEnv struct {
	*switchEnv
	sr *saveRuntime
}

func newTerminalEnv(t *testing.T, opts ...func(*Config)) *terminalEnv {
	t.Helper()
	var sr *saveRuntime
	e := newSwitchEnv(t, append([]func(*Config){func(cfg *Config) {
		cfg.VMSleepAfter = time.Nanosecond
		sr = &saveRuntime{acpRuntime: cfg.Runtime.(*acpRuntime), saved: map[runtime.ID]string{}}
		cfg.Runtime = sr
	}}, opts...)...)
	supervisor := e.sup.exec
	e.rt.execHandler = func(id runtime.ID, argv []string) (int, string, error) {
		if slices.Contains(argv, guestCPUScript) {
			return 0, "0\n", nil
		}
		return supervisor(id, argv)
	}
	return &terminalEnv{switchEnv: e, sr: sr}
}

// launchTerminal launches a Standard session of agent whose agent reported
// the conversation sess-1, when session is set.
func (e *switchEnv) launchTerminal(t *testing.T, agent string, session bool) domain.RunID {
	t.Helper()
	installInHome(t, e.testEnv, agent)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", agent, domain.LaunchTUI)
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	e.sup.run = run.ID
	waitFor(t, "the terminal", func() bool { return e.pty.session(run.ID) != nil })
	if session {
		e.reports(t, run.ID, agentstatus.Report{State: agentstatus.Idle, Reason: agentstatus.ReasonIdle, SessionID: "sess-1"})
	}
	return run.ID
}

func (e *switchEnv) reports(t *testing.T, run domain.RunID, report agentstatus.Report) {
	t.Helper()
	if err := e.sched.ReportAgentState(t.Context(), run, report); err != nil {
		t.Fatalf("report %+v: %v", report, err)
	}
}

// agentExits has run's agent exit with code, as its supervisor records and
// says, and waits for the session to say so.
func (e *switchEnv) agentExits(t *testing.T, run domain.RunID, code string) {
	t.Helper()
	e.sup.setState("exited " + code + "\n")
	if err := e.sched.TerminalChanged(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	why := "the agent exited with code " + code
	if r, err := e.db.GetRun(t.Context(), run); err == nil {
		switch {
		case r.HarnessSessionID == "":
			why += "; no conversation was recorded"
		case r.Harness == "gemini":
			why += "; Cloudfield has no resume command for gemini"
		}
	}
	e.waitNotRunning(t, e.sched, run, why)
}

// waitNotRunning waits for s to say run's agent is not running, for why, on
// the session's record and then on its row, which is written second.
func (e *testEnv) waitNotRunning(t *testing.T, s *Scheduler, run domain.RunID, why string) {
	t.Helper()
	waitFor(t, "the session to say its agent is not running: "+why, func() bool {
		got, err := e.db.GetRun(t.Context(), run)
		return err == nil && s.Sleep(run).ConversationError == why && got.Status == domain.RunNeedsAttention && got.Reason == agentNotRunningReason+why
	})
}

func (e *switchEnv) typed(run domain.RunID) []string {
	var out []string
	for _, in := range e.pty.injected() {
		if in.run == run {
			out = append(out, in.message)
		}
	}
	return out
}

// delivery collects what became of the messages sent with its callbacks.
type delivery struct {
	mu   sync.Mutex
	errs map[string]error
}

func (d *delivery) of(text string) func(error) {
	return func(err error) {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.errs == nil {
			d.errs = map[string]error{}
		}
		d.errs[text] = err
	}
}

func (d *delivery) got(text string) (error, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	err, ok := d.errs[text]
	return err, ok
}

func (e *switchEnv) send(t *testing.T, run domain.RunID, text string, d *delivery) string {
	t.Helper()
	var delivered func(error)
	if d != nil {
		delivered = d.of(text)
	}
	outcome, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: text}, false, delivered)
	if err != nil {
		t.Fatalf("send %q: %v", text, err)
	}
	return outcome
}

// Each path that types into a session's terminal reads what the terminal
// runs first, also when nothing told the server the agent exited, and
// types nothing into a shell.
func TestNothingIsTypedIntoATerminalWhoseAgentExited(t *testing.T) {
	t.Parallel()
	exited := func(_ runtime.ID, argv []string) (int, string, error) {
		if slices.Contains(argv, supervisorStateFile) {
			return 0, "exited 0\n", nil
		}
		return 0, "", nil
	}
	const why = "the agent exited with code 0; no conversation was recorded"
	t.Run("a person's message", func(t *testing.T) {
		t.Parallel()
		e := newTestEnv(t, withServerBinary(fakeServerBinary(t, "typed wake cli")))
		withCoordination(t, e)
		e.rt.execHandler = exited
		run, _ := e.launchQuiet(t, "gemini")
		outcome, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "rm -rf `pwd`; echo done"}, false, nil)
		if err != nil || outcome != acphost.OutcomeQueued || len(e.pty.injected()) != 0 {
			t.Fatalf("a message to a shell = %q, %v, typed %+v; want it queued and nothing typed", outcome, err, e.pty.injected())
		}
		if got := e.sched.Sleep(run).ConversationError; got != why {
			t.Fatalf("the session says %q, want %q", got, why)
		}
		if last := e.sched.LastInterruption(run, true); last == nil || !strings.Contains(last.Reason, "code 0") {
			t.Fatalf("the shell replaced the agent with no exit status recorded: %+v", last)
		}
	})
	t.Run("the Codex fallback", func(t *testing.T) {
		t.Parallel()
		e, rt, _ := newCodexEnv(t)
		rt.startErr = errors.New("no such container")
		e.rt.execHandler = exited
		run, _ := e.launchOn(t, "codex")
		// The bridge that cannot connect reads the terminal, and does not
		// call a session whose agent exited one whose app-server is down.
		e.waitNotRunning(t, e.sched, run.ID, why)
		outcome, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "hello"}, false, nil)
		if err != nil || outcome != acphost.OutcomeQueued || len(e.pty.injected()) != 0 {
			t.Fatalf("a message to a shell = %q, %v, typed %+v; want it queued and nothing typed", outcome, err, e.pty.injected())
		}
	})
	t.Run("the typed wake", func(t *testing.T) {
		t.Parallel()
		e := newTestEnv(t, withServerBinary(fakeServerBinary(t, "typed wake cli")))
		withCoordination(t, e)
		e.rt.execHandler = exited
		run, _ := e.launchQuiet(t, "gemini")
		if err := e.sched.Wake(t.Context(), run, protocol.CoordInboxContext(1)); err == nil || len(e.pty.injected()) != 0 {
			t.Fatalf("Wake = %v, typed %+v; want nothing typed into the shell", err, e.pty.injected())
		}
		if got := e.sched.Sleep(run).ConversationError; got != why {
			t.Fatalf("the session says %q, want %q", got, why)
		}
		if e.sched.Wakeable(run) || e.sched.TypedWake(run) || e.sched.MailWakes(run) {
			t.Fatal("the session whose agent exited still takes a wake, so its wake is retried without end")
		}
	})
}

// Whether the agent has reported is not asked: Claude Code, pi and omp
// report nothing before their first prompt.
func TestAMessageIsTypedToAnAgentThatHasNotReportedYet(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launchTerminal(t, "omp", false)
	if outcome := e.send(t, run, "first prompt", nil); outcome != "" {
		t.Fatalf("outcome = %q, want the message typed", outcome)
	}
	if got := e.typed(run); !slices.Equal(got, []string{"first prompt"}) {
		t.Fatalf("typed %q, want the first prompt", got)
	}
}

// The state says "started" as soon as the agent's command runs, and a
// resume of a conversation that is gone exits a moment later. A message
// sent in that moment is typed nowhere until the command has settled.
func TestAMessageSentAsTheAgentStartsWaitsForItToSettle(t *testing.T) {
	t.Parallel()
	const settle = 400 * time.Millisecond
	e := newSwitchEnv(t, func(cfg *Config) { cfg.agentSettle = settle })
	var exits atomic.Int64
	supervisor := e.rt.execHandler
	e.rt.execHandler = func(id runtime.ID, argv []string) (int, string, error) {
		if at := exits.Load(); at != 0 && time.Now().UnixNano() > at {
			e.sup.setState("exited 1\n")
		}
		return supervisor(id, argv)
	}
	run := e.launchTerminal(t, "omp", true)
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	e.sched.mu.Unlock()
	exits.Store(time.Now().Add(settle / 2).UnixNano())
	e.sched.agentStarted(entry)
	if outcome := e.send(t, run, "sent as the agent starts", nil); outcome != acphost.OutcomeQueued {
		t.Fatalf("a message sent as the agent's command exits = %q, want it held", outcome)
	}
	if got := e.typed(run); len(got) != 0 {
		t.Fatalf("typed %q into a terminal whose command had not settled", got)
	}
}

// The supervisor of a sandbox started before this server has no state file
// while its first command runs, and writes "started" for every swap.
func TestASandboxStartedBeforeTheUpgradeStillTakesMessages(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"", "n1 started\n"} {
		e := newSwitchEnv(t)
		run := e.launchTerminal(t, "omp", false)
		e.sup.setState(state)
		e.send(t, run, "carry on", nil)
		if got := e.typed(run); !slices.Equal(got, []string{"carry on"}) {
			t.Fatalf("with the state %q typed %q, want the message", state, got)
		}
		if got := e.sched.Sleep(run).ConversationError; got != "" {
			t.Fatalf("with the state %q the session says %q", state, got)
		}
	}
}

func TestAMessageSentToAShellIsHeldWithoutAWakeAndDeliveredAfterResume(t *testing.T) {
	t.Parallel()
	e := newTerminalEnv(t)
	run := e.launchTerminal(t, "omp", true)
	e.agentExits(t, run, "0")
	e.sleepRun(t, run)
	var d delivery
	for _, text := range []string{"first", "second"} {
		if outcome := e.send(t, run, text, &d); outcome != acphost.OutcomeQueued {
			t.Fatalf("a message to a session whose agent is not running = %q, want it queued", outcome)
		}
	}
	if e.sched.Sleep(run).AsleepSince == nil || e.sr.restores != 0 || len(e.typed(run)) != 0 {
		t.Fatalf("the held messages woke the session (%d restores) or were typed: %q", e.sr.restores, e.typed(run))
	}
	if _, told := d.got("first"); told {
		t.Fatal("a held message's sender was told it reached the agent")
	}
	if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	waitFor(t, "the held messages typed in order", func() bool { return slices.Equal(e.typed(run), []string{"first", "second"}) })
	waitFor(t, "their senders told", func() bool {
		first, one := d.got("first")
		second, two := d.got("second")
		return one && two && first == nil && second == nil
	})
	if e.sr.restores != 1 || e.sched.Sleep(run).AsleepSince != nil {
		t.Fatal("Resume did not wake the sleeping session")
	}
	if ran := e.sup.ran(); len(ran) != 1 || !strings.Contains(ran[0], "'--resume=sess-1'") {
		t.Fatalf("Resume ran %q, want the recorded conversation's command once", ran)
	}
}

func TestResumeReplacesTheShellWithTheRecordedConversation(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launchTerminal(t, "omp", true)
	if err := e.sched.Resume(t.Context(), run, e.member.ID); err == nil || !strings.Contains(err.Error(), "session is not paused") {
		t.Fatalf("Resume of a session whose agent runs = %v, want it left alone", err)
	}
	e.agentExits(t, run, "130")
	if state := e.sched.Sleep(run); !state.ConversationResumable {
		t.Fatalf("the session's record = %+v, want Resume offered", state)
	}
	sub := e.subscribe(t)
	if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	ran := e.sup.ran()
	if len(ran) != 1 || !strings.Contains(ran[0], "exec 'omp'") || !strings.Contains(ran[0], "'--resume=sess-1'") {
		t.Fatalf("Resume ran %q, want omp on the recorded conversation", ran)
	}
	if state := e.sched.Sleep(run); state.ConversationError != "" || state.ConversationResumable {
		t.Fatalf("the session's record after Resume = %+v, want an agent that runs", state)
	}
	if got, _ := e.db.GetRun(t.Context(), run); strings.HasPrefix(got.Reason, agentNotRunningReason) || got.HarnessSessionID != "sess-1" {
		t.Fatalf("the resumed session's row says %q on conversation %q", got.Reason, got.HarnessSessionID)
	}
	for told := false; !told; {
		select {
		case ev := <-sub.Events():
			p, ok := ev.Payload.(events.RunSleepPayload)
			told = ok && ev.RunID == run && p.ConversationError == "" && !p.ConversationResumable
		case <-time.After(waitTimeout):
			t.Fatal("no sleep event said the agent runs again")
		}
	}
}

func TestResumeOfASleepingSessionWakesItAndStartsTheAgent(t *testing.T) {
	t.Parallel()
	t.Run("restored", func(t *testing.T) {
		t.Parallel()
		e := newTerminalEnv(t)
		run := e.launchTerminal(t, "omp", true)
		e.agentExits(t, run, "0")
		e.sleepRun(t, run)
		if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
			t.Fatalf("Resume: %v", err)
		}
		if ran := e.sup.ran(); e.sr.restores != 1 || len(ran) != 1 || !strings.Contains(ran[0], "'--resume=sess-1'") {
			t.Fatalf("Resume restored the session %d times and ran %q, want the recorded conversation in its restored shell", e.sr.restores, ran)
		}
		if state := e.sched.Sleep(run); state.AsleepSince != nil || state.ConversationError != "" {
			t.Fatalf("the session's record after Resume = %+v, want it awake with its agent", state)
		}
	})
	// A sandbox with no saved state starts from its disk on the recorded
	// conversation, and Resume starts no second agent over that one.
	t.Run("from its disk", func(t *testing.T) {
		t.Parallel()
		e := newTerminalEnv(t)
		run := e.launchTerminal(t, "omp", true)
		e.agentExits(t, run, "0")
		e.sleepRun(t, run)
		cid := e.cid(t, run)
		if err := e.sr.Stop(t.Context(), cid, 0); err != nil {
			t.Fatal(err)
		}
		// A supervisor that starts removes the state its last start left.
		e.sup.setState("")
		if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
			t.Fatalf("Resume: %v", err)
		}
		command := e.sr.command(cid)
		if len(command) == 0 || !strings.Contains(command[len(command)-1], "'--resume=sess-1'") {
			t.Fatalf("the sandbox started from its disk with %q, want the recorded conversation", command)
		}
		if ran := e.sup.ran(); len(ran) != 0 {
			t.Fatalf("Resume swapped in %q over the agent the boot started", ran)
		}
		if state := e.sched.Sleep(run); state.AsleepSince != nil || state.ConversationError != "" {
			t.Fatalf("the session's record after Resume = %+v, want it awake with its agent", state)
		}
	})
	// The boot's own resume failed: Resume tries no second time.
	t.Run("from its disk, and the agent exits", func(t *testing.T) {
		t.Parallel()
		e := newTerminalEnv(t)
		run := e.launchTerminal(t, "omp", true)
		e.agentExits(t, run, "0")
		e.sleepRun(t, run)
		if err := e.sr.Stop(t.Context(), e.cid(t, run), 0); err != nil {
			t.Fatal(err)
		}
		e.sup.setState("exited 1\n")
		if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
			t.Fatalf("Resume: %v", err)
		}
		if ran := e.sup.ran(); len(ran) != 0 {
			t.Fatalf("Resume ran %q after the boot's agent exited, want no second try", ran)
		}
		if got := e.sched.Sleep(run).ConversationError; got != "the agent exited with code 1" {
			t.Fatalf("the session says %q, want the boot's exit", got)
		}
	})
}

// A sandbox with no saved state would start from its disk on the recorded
// conversation, which Start a new conversation is there to leave: it
// starts as a shell, and the new conversation's command runs in that.
func TestStartANewConversationOfASleepingSessionBootsNoRecordedOne(t *testing.T) {
	t.Parallel()
	e := newTerminalEnv(t)
	run := e.launchTerminal(t, "omp", true)
	e.agentExits(t, run, "0")
	e.sleepRun(t, run)
	cid := e.cid(t, run)
	if err := e.sr.Stop(t.Context(), cid, 0); err != nil {
		t.Fatal(err)
	}
	// What the supervisor of a boot with no command writes.
	e.sup.setState("shell\n")
	if _, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, true); err != nil {
		t.Fatalf("Start a new conversation: %v", err)
	}
	if command := e.sr.command(cid); len(command) == 0 || strings.Contains(strings.Join(command, " "), "--resume") {
		t.Fatalf("the sandbox started from its disk with %q, want a shell and no recorded conversation", command)
	}
	if ran := e.sup.ran(); len(ran) != 1 || strings.Contains(ran[0], "--resume") {
		t.Fatalf("Start a new conversation ran %q, want one command on a new conversation", ran)
	}
	if state := e.sched.Sleep(run); state.AsleepSince != nil || state.ConversationError != "" {
		t.Fatalf("the session's record = %+v, want it awake with its agent", state)
	}
}

func TestResumeIsRefusedWhileAProgramHoldsTheTerminal(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launchTerminal(t, "omp", true)
	e.agentExits(t, run, "0")
	e.sup.mu.Lock()
	e.sup.job = "vim\n"
	e.sup.mu.Unlock()
	if !e.sched.TerminalProgram(t.Context(), run) {
		t.Fatal("the editor should have the terminal until it returns to the shell")
	}
	const want = "vim runs in the agent's terminal, and starting the agent would end it; quit it there first"
	if err := e.sched.Resume(t.Context(), run, e.member.ID); !errors.Is(err, ErrInvalidTransition) || !strings.Contains(err.Error(), want) {
		t.Fatalf("Resume beside a person's editor = %v, want it refused with the program's name", err)
	}
	if _, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, true); !errors.Is(err, ErrInvalidTransition) || !strings.Contains(err.Error(), want) {
		t.Fatalf("Start a new conversation beside a person's editor = %v, want it refused with the program's name", err)
	}
	if ran := e.sup.ran(); len(ran) != 0 || e.sched.Sleep(run).ConversationError == "" {
		t.Fatalf("a refused start ran %q or cleared the record", ran)
	}
	e.sup.mu.Lock()
	e.sup.job = ""
	e.sup.mu.Unlock()
	if e.sched.TerminalProgram(t.Context(), run) || e.sched.Sleep(run).ConversationError == "" {
		t.Fatal("leaving the editor should show the stopped agent again")
	}
}

// What a start's refusal quotes from the sandbox, the name of the program in
// the terminal and the swap's own error output, is a sandbox process's to
// write, and reaches the terminal of the person who asked.
func TestARefusedStartQuotesNoControlBytesFromTheSandbox(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launchTerminal(t, "omp", true)
	e.agentExits(t, run, "0")
	e.sup.mu.Lock()
	e.sup.job = "\x1b]52;c;aGk=\x07vi\n"
	e.sup.mu.Unlock()
	err := e.sched.Resume(t.Context(), run, e.member.ID)
	if err == nil || strings.ContainsFunc(err.Error(), unicode.IsControl) || !strings.Contains(err.Error(), "]52;c;aGk=vi runs in the agent's terminal") {
		t.Fatalf("Resume beside a program with a hostile name = %q, want its name without the control bytes", err)
	}
	e.sup.mu.Lock()
	e.sup.job = ""
	e.sup.mu.Unlock()
	supervisor := e.rt.execHandler
	e.rt.fakeRuntime.mu.Lock()
	e.rt.execStderr = "kill: Illegal number: \x1b]52;c;aGk=\x07\n"
	e.rt.execHandler = func(id runtime.ID, argv []string) (int, string, error) {
		if len(argv) > 3 && argv[3] == "aether-swap" {
			return 1, "", nil
		}
		return supervisor(id, argv)
	}
	e.rt.fakeRuntime.mu.Unlock()
	err = e.sched.Resume(t.Context(), run, e.member.ID)
	if err == nil || strings.ContainsFunc(err.Error(), unicode.IsControl) || !strings.Contains(err.Error(), "exit 1: kill: Illegal number: ]52;c;aGk=") {
		t.Fatalf("Resume whose swap failed on a hostile process id = %q, want the error without the control bytes", err)
	}
}

// A frozen terminal cannot be read, so the pause reads it first: a message
// to a paused session whose agent exited is held, not left in the shell's
// input for the moment the sandbox runs again.
func TestAPauseReadsTheTerminalSoItsMessagesAreHeld(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launchTerminal(t, "omp", true)
	e.sup.setState("exited 0\n")
	if err := e.sched.Pause(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	if got := e.sched.Sleep(run).ConversationError; got != "the agent exited with code 0" {
		t.Fatalf("the paused session says %q, want its agent not running", got)
	}
	if outcome := e.send(t, run, "held while paused", nil); outcome != acphost.OutcomeQueued || len(e.typed(run)) != 0 {
		t.Fatalf("a message to the paused shell = %q, typed %q; want it queued and nothing typed", outcome, e.typed(run))
	}
	if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	waitFor(t, "the held message typed to the resumed agent", func() bool { return slices.Equal(e.typed(run), []string{"held while paused"}) })
	if ran := e.sup.ran(); e.sched.Paused(run) || len(ran) != 1 || !strings.Contains(ran[0], "'--resume=sess-1'") {
		t.Fatalf("Resume left the session paused or ran %q, want the recorded conversation", ran)
	}
}

// A second Resume, as from another device, waits for the first and then
// finds the agent running: it starts nothing, which would stop that agent.
func TestASecondResumeLeavesTheRunningAgentAlone(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launchTerminal(t, "omp", true)
	e.agentExits(t, run, "0")
	hold := make(chan struct{})
	e.sup.mu.Lock()
	e.sup.hold = hold
	e.sup.mu.Unlock()
	errs := make(chan error, 2)
	for range 2 {
		go func() { errs <- e.sched.Resume(t.Context(), run, e.member.ID) }()
	}
	time.Sleep(50 * time.Millisecond)
	e.sup.mu.Lock()
	e.sup.hold = nil
	e.sup.mu.Unlock()
	close(hold)
	first, second := <-errs, <-errs
	if first != nil {
		first, second = second, first
	}
	if first != nil || second == nil || !errors.Is(second, ErrInvalidTransition) || !strings.Contains(second.Error(), "the agent is running") {
		t.Fatalf("two Resumes = %v and %v, want one start and one refusal", first, second)
	}
	if ran := e.sup.ran(); len(ran) != 1 {
		t.Fatalf("two Resumes ran %q, want the agent started once", ran)
	}
}

func TestStartANewConversationInATerminalKeepsTheRecordUntilTheAgentReports(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launchTerminal(t, "omp", true)
	if _, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, true); !errors.Is(err, ErrInvalidTransition) || !strings.Contains(err.Error(), "the agent is running") {
		t.Fatalf("Start a new conversation over an agent that runs = %v, want it left alone", err)
	}
	e.agentExits(t, run, "0")
	sub := e.subscribe(t)
	if _, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, true); err != nil {
		t.Fatalf("Start a new conversation: %v", err)
	}
	ran := e.sup.ran()
	if len(ran) != 1 || !strings.Contains(ran[0], "exec 'omp'") || strings.Contains(ran[0], "--resume") {
		t.Fatalf("Start a new conversation ran %q, want omp on no conversation", ran)
	}
	if note := waitTimelineEvent(t, sub, run, events.TimelineNote).Payload.(events.TimelinePayload); note.Message != "started a new conversation; the earlier one was sess-1" || !note.AgentNamed {
		t.Fatalf("the timeline says %+v, want it tagged AgentNamed", note)
	}
	if got, _ := e.db.GetRun(t.Context(), run); got.HarnessSessionID != "sess-1" || e.sched.Sleep(run).ConversationError != "" {
		t.Fatalf("after the start the session records %q, want the earlier conversation until the new agent reports", got.HarnessSessionID)
	}
	e.reports(t, run, agentstatus.Report{State: agentstatus.Working, SessionID: "sess-2"})
	if got, _ := e.db.GetRun(t.Context(), run); got.HarnessSessionID != "sess-2" {
		t.Fatalf("the session records %q, want the conversation the new agent reported", got.HarnessSessionID)
	}
	if note := waitTimelineEvent(t, sub, run, events.TimelineNote).Payload.(events.TimelinePayload); note.Message != "the agent's conversation is now sess-2; the earlier one was sess-1" || !note.AgentNamed {
		t.Fatalf("the timeline says %+v of the record's change, want it tagged AgentNamed", note)
	}
}

func TestStandardSideConversationRejectsRetainedIDAcrossRestart(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t, func(cfg *Config) { delete(cfg.Harnesses, "claude") })
	run := e.launchTerminal(t, "claude", true)
	e.agentExits(t, run, "0")
	if _, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, true); err != nil {
		t.Fatal(err)
	}
	since, current := e.sched.standardSideConversation(run, "sess-1")
	if current || since.IsZero() {
		t.Fatalf("fresh start: cutoff %v, retained ID current %v", since, current)
	}
	s := e.restart(t, func(s *Scheduler) { s.UseCoordination(e.coord, e.bin) })
	if got, ok := s.standardSideConversation(run, "sess-1"); ok || !got.Equal(since) {
		t.Fatalf("after recovery: cutoff %v, retained ID current %v", got, ok)
	}
	if err := s.ReportAgentState(t.Context(), run, agentstatus.Report{State: agentstatus.Working, SessionID: "sess-2"}); err != nil {
		t.Fatal(err)
	}
	if got, ok := s.standardSideConversation(run, "sess-2"); !ok || !got.Equal(since) {
		t.Fatalf("after report: cutoff %v, replacement ID current %v", got, ok)
	}
	if _, ok := s.standardSideConversation(run, "sess-1"); ok {
		t.Fatal("a caller with the stale row could resume the previous conversation")
	}
	if err := s.ReportAgentState(t.Context(), run, agentstatus.Report{State: agentstatus.Working, SessionID: "sess-1"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.standardSideConversation(run, "sess-1"); !ok {
		t.Fatal("the user resumed the previous conversation inside the agent but side questions remained blocked")
	}
}

func TestStandardSideConversationWithoutID(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launchTerminal(t, "opencode", false)
	for range 2 {
		e.agentExits(t, run, "0")
		before := time.Now()
		if _, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, true); err != nil {
			t.Fatal(err)
		}
		if since, ok := e.sched.standardSideConversation(run, ""); ok || since.Before(before) || since.After(time.Now()) {
			t.Fatalf("fresh start without ID: cutoff %v, current %v", since, ok)
		}
	}
}

func TestFailedFreshStartKeepsStandardSideConversation(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launchTerminal(t, "omp", true)
	e.agentExits(t, run, "0")
	e.sup.mu.Lock()
	e.sup.exitStatus = "1"
	e.sup.mu.Unlock()
	if _, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, true); err == nil {
		t.Fatal("expected the replacement to exit at startup")
	}
	if since, ok := e.sched.standardSideConversation(run, "sess-1"); !ok || !since.IsZero() {
		t.Fatalf("failed start changed the conversation: cutoff %v, current %v", since, ok)
	}
}

// A resume that fails is an exit like any other: its code is on the
// record, the recorded conversation stays, and nothing starts by itself.
func TestAFailedTerminalResumeKeepsTheRecordedConversation(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launchTerminal(t, "omp", true)
	e.agentExits(t, run, "0")
	e.send(t, run, "held", nil)
	e.sup.mu.Lock()
	e.sup.exitStatus = "1"
	e.sup.mu.Unlock()
	err := e.sched.Resume(t.Context(), run, e.member.ID)
	if err == nil || !strings.Contains(err.Error(), "the agent's terminal exited with code 1 as it started; the Terminal tab shows its output") {
		t.Fatalf("Resume whose agent exits at once = %v, want the exit", err)
	}
	if ran := e.sup.ran(); len(ran) != 1 || strings.Contains(ran[0], "exec 'omp' '--auto-approve'\n") {
		t.Fatalf("a failed resume ran %q, want the resume once and no new conversation", ran)
	}
	state := e.sched.Sleep(run)
	if state.ConversationError != "the agent exited with code 1" || !state.ConversationResumable {
		t.Fatalf("the session's record = %+v, want the new exit and Resume still offered", state)
	}
	if got, _ := e.db.GetRun(t.Context(), run); got.HarnessSessionID != "sess-1" || got.Reason != agentNotRunningReason+state.ConversationError {
		t.Fatalf("the session records %q and says %q", got.HarnessSessionID, got.Reason)
	}
	if got := e.typed(run); len(got) != 0 {
		t.Fatalf("typed %q into the shell a failed resume left", got)
	}
}

func TestEveryStartClearsAgentNotRunning(t *testing.T) {
	t.Parallel()
	for name, start := range map[string]func(*testing.T, *terminalEnv, domain.RunID){
		"Resume": func(t *testing.T, e *terminalEnv, run domain.RunID) {
			if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
				t.Fatal(err)
			}
		},
		"Start a new conversation": func(t *testing.T, e *terminalEnv, run domain.RunID) {
			if restored, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, true); err != nil || restored {
				t.Fatalf("Start a new conversation = restored %v, %v, want a new one", restored, err)
			}
		},
		"the retry of run.conversation": func(t *testing.T, e *terminalEnv, run domain.RunID) {
			if restored, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, false); err != nil || !restored {
				t.Fatalf("the retry = restored %v, %v, want the recorded conversation", restored, err)
			}
		},
		"the boot": func(t *testing.T, e *terminalEnv, run domain.RunID) {
			e.sleepRun(t, run)
			if err := e.sr.Stop(t.Context(), e.cid(t, run), 0); err != nil {
				t.Fatal(err)
			}
			e.sup.setState("")
			if err := e.sched.WakeRun(t.Context(), run, e.member.ID); err != nil {
				t.Fatal(err)
			}
		},
		"the switch to Standard": func(t *testing.T, e *terminalEnv, run domain.RunID) {
			if err := e.sched.SwitchMode(t.Context(), run, e.member.ID, domain.LaunchACP, admitNow); err != nil {
				t.Fatalf("switch to Enhanced: %v", err)
			}
			if got := e.sched.Sleep(run).ConversationError; got != "" {
				t.Fatalf("the Enhanced session says %q of the agent its terminal had", got)
			}
			if err := e.sched.SwitchMode(t.Context(), run, e.member.ID, domain.LaunchTUI, admitNow); err != nil {
				t.Fatalf("switch to Standard: %v", err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newTerminalEnv(t)
			run := e.launchTerminal(t, "omp", true)
			e.agentExits(t, run, "0")
			start(t, e, run)
			if state := e.sched.Sleep(run); state.ConversationError != "" || state.ConversationResumable {
				t.Fatalf("the session's record after the start = %+v, want an agent that runs", state)
			}
			if sc, err := e.sched.readSidecar(run); err != nil || sc.ConversationError != "" {
				t.Fatalf("sidecar %+v (%v), want an agent that runs", sc, err)
			}
			if got, _ := e.db.GetRun(t.Context(), run); strings.HasPrefix(got.Reason, agentNotRunningReason) {
				t.Fatalf("the started session's row still says %q", got.Reason)
			}
			e.send(t, run, "after the start", nil)
			waitFor(t, "a message typed to the started agent", func() bool { return slices.Contains(e.typed(run), "after the start") })
		})
	}
}

// A move to another account starts the agent in a new container on the
// conversation the session records, so what the old one's terminal ran no
// longer holds, and the agent it starts takes the messages held meanwhile.
func TestAnAccountMoveClearsAgentNotRunning(t *testing.T) {
	t.Parallel()
	e, _, notes := newFallbackEnv(t, func(cfg *Config) { delete(cfg.Harnesses, "claude") })
	e.share(t)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix it", "claude", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Working, SessionID: "sess-1"}); err != nil {
		t.Fatal(err)
	}
	first := e.rt.byName(string(run.ID)).id
	e.rt.mu.Lock()
	e.rt.execHandler = func(id runtime.ID, argv []string) (int, string, error) {
		if id == first && slices.Contains(argv, supervisorStateFile) {
			return 0, "exited 1\n", nil
		}
		return 0, "", nil
	}
	e.rt.mu.Unlock()
	if err = e.sched.TerminalChanged(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the session to say its agent is not running", func() bool { return e.sched.Sleep(run.ID).ConversationError != "" })
	var d delivery
	if outcome, sendErr := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "held"}, false, d.of("held")); sendErr != nil || outcome != acphost.OutcomeQueued {
		t.Fatalf("a message to a session whose agent is not running = %q, %v, want it queued", outcome, sendErr)
	}
	limit, _ := agentstatus.FromClaudeHook([]byte(`{"session_id":"sess-1","hook_event_name":"StopFailure","error":"rate_limit","last_assistant_message":"You've hit your session limit · resets 3pm (UTC)"}`))
	if err = e.sched.ReportAgentState(t.Context(), run.ID, limit); err != nil {
		t.Fatal(err)
	}
	e.assertMovedToOwner(t, run.ID, notes)
	waitFor(t, "the moved session to say its agent runs", func() bool {
		got, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && e.sched.Sleep(run.ID).ConversationError == "" && !strings.HasPrefix(got.Reason, agentNotRunningReason)
	})
	waitFor(t, "the held message typed to the moved session's agent", func() bool {
		heard, told := d.got("held")
		return told && heard == nil
	})
	if typed := e.pty.injected(); len(typed) != 1 || typed[0].message != "held" {
		t.Fatalf("typed %+v, want the held message once", typed)
	}
}

// A switch to Enhanced that fails starts the terminal's agent again. The
// call of a supervisor whose agent exits then is refused while the switch
// runs, so the switch reads the terminal as it ends.
func TestAFailedSwitchWhoseTerminalExitsSaysTheAgentIsNotRunning(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launchTerminal(t, "omp", true)
	e.rt.startErr = errors.New("exec: no such file")
	e.sup.exitStatus = "1"
	if err := e.sched.SwitchMode(t.Context(), run, e.member.ID, domain.LaunchACP, admitNow); err == nil || !strings.Contains(err.Error(), "exec: no such file") {
		t.Fatalf("switch error %v", err)
	}
	const want = "the agent exited with code 1"
	if state := e.sched.Sleep(run); state.ConversationError != want || !state.ConversationResumable {
		t.Fatalf("the session's record after the switch = %+v, want %q", state, want)
	}
}

// A closed session keeps its sandbox for a while, and no agent starts in
// it: the people whose messages it held are told at the close.
func TestACloseTellsTheSendersOfHeldMessages(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launchTerminal(t, "omp", true)
	e.agentExits(t, run, "0")
	var d delivery
	if outcome := e.send(t, run, "held", &d); outcome != acphost.OutcomeQueued {
		t.Fatalf("outcome = %q, want the message held", outcome)
	}
	if err := e.sched.CloseRun(t.Context(), run, e.member.ID, domain.RunMerged); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	if err, told := d.got("held"); !told || !errors.Is(err, acphost.ErrClosed) {
		t.Fatalf("the held message's sender heard %v (told %v), want that no agent took it", err, told)
	}
	if got := e.sched.Sleep(run).ConversationError; got != "" {
		t.Fatalf("the closed session still says %q", got)
	}
	if got := e.typed(run); len(got) != 0 {
		t.Fatalf("typed %q into the closed session's shell", got)
	}
}

// A question the agent left open when it exited would refuse every message
// with "answer it in the terminal", where nothing can answer it.
func TestAnExitClosesTheAgentsOpenRequests(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launchTerminal(t, "omp", true)
	request := domain.RunInputRequest{ID: "permission-1", SessionID: "sess-1", Kind: "permission"}
	e.reports(t, run, agentstatus.Report{InputUpdates: []domain.RunInputUpdate{{Operation: "replace", Requests: []domain.RunInputRequest{request}}}})
	if _, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "hello"}, false, nil); !errors.Is(err, domain.ErrPromptNotSent) {
		t.Fatalf("a message to an agent that asks = %v, want it refused", err)
	}
	e.agentExits(t, run, "1")
	if open := e.sched.PendingInputs(run); len(open) != 0 {
		t.Fatalf("the exited agent's requests are still open: %+v", open)
	}
	if outcome := e.send(t, run, "hello", nil); outcome != acphost.OutcomeQueued {
		t.Fatalf("a message after the exit = %q, want it queued", outcome)
	}
}

// A person typing in the shell is not the agent's activity, and the shell
// is no reason to keep the sandbox awake.
// Gemini reports no turn, so output on its terminal is what un-parks it:
// what a person types in the shell its exit left is not that.
func TestAShellSessionSleepsAndIsNotJudgedAStall(t *testing.T) {
	t.Parallel()
	e := newTerminalEnv(t)
	run := e.launchTerminal(t, "gemini", true)
	e.agentExits(t, run, "0")
	before, _ := e.db.GetRun(t.Context(), run)
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	entry.parkedAt = time.Now().Add(-time.Hour)
	e.sched.mu.Unlock()
	sess := e.pty.session(run)
	for range 2 {
		sess.mu.Lock()
		sess.last = time.Now()
		sess.mu.Unlock()
		e.sched.checkStalls(t.Context())
	}
	if got, _ := e.db.GetRun(t.Context(), run); got.Status != domain.RunNeedsAttention || got.Reason != before.Reason {
		t.Fatalf("output in the shell made the session %s (%q), want it left as it was", got.Status, got.Reason)
	}
	e.sleepRun(t, run)
	if !e.sr.isSaved(e.cid(t, run)) || e.sched.Sleep(run).ConversationError == "" {
		t.Fatal("a session whose agent is not running did not sleep with its record")
	}
}

func TestMailWakesNoSleepingSessionWhoseAgentIsNotRunning(t *testing.T) {
	t.Parallel()
	e := newTerminalEnv(t)
	run := e.launchTerminal(t, "omp", true)
	e.agentExits(t, run, "0")
	e.sleepRun(t, run)
	if e.sched.Wakeable(run) || e.sched.MailWakes(run) {
		t.Fatal("a sleeping session whose agent is not running takes a wake")
	}
	if err := e.sched.Wake(t.Context(), run, "mail"); err == nil {
		t.Fatal("Wake of a session whose agent is not running succeeded")
	}
	if e.sr.restores != 0 || e.sched.Sleep(run).AsleepSince == nil || len(e.sup.ran()) != 0 {
		t.Fatalf("mail woke the session (%d restores) or started its agent (%q)", e.sr.restores, e.sup.ran())
	}
}

// The wakes are off while the agent is not running and back once a person
// starts it: an agent woken by a typed line has no resume command, so a
// new conversation is what starts it.
func TestTheTypedWakeComesBackAfterResume(t *testing.T) {
	t.Parallel()
	for agent, start := range map[string]func(*switchEnv, domain.RunID) error{
		"omp": func(e *switchEnv, run domain.RunID) error { return e.sched.Resume(t.Context(), run, e.member.ID) },
		"gemini": func(e *switchEnv, run domain.RunID) error {
			if err := e.sched.Resume(t.Context(), run, e.member.ID); !errors.Is(err, ErrInvalidTransition) || !strings.Contains(err.Error(), "Cloudfield has no resume command for gemini; start a new conversation instead") {
				t.Errorf("Resume of an agent with no resume command = %v, want the reason and the way out", err)
			}
			_, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, true)
			return err
		},
	} {
		t.Run(agent, func(t *testing.T) {
			t.Parallel()
			e := newSwitchEnv(t)
			run := e.launchTerminal(t, agent, true)
			typed := agent == "gemini"
			if !e.sched.MailWakes(run) || e.sched.TypedWake(run) != typed {
				t.Fatalf("a running %s: mail wakes %v, typed wake %v", agent, e.sched.MailWakes(run), e.sched.TypedWake(run))
			}
			e.agentExits(t, run, "0")
			if e.sched.MailWakes(run) || e.sched.TypedWake(run) || e.sched.Wakeable(run) {
				t.Fatal("a session whose agent is not running takes a wake")
			}
			if state := e.sched.Sleep(run); state.ConversationResumable == typed {
				t.Fatalf("the session's record = %+v, want Resume offered only where a resume command exists", state)
			}
			if err := start(e, run); err != nil {
				t.Fatal(err)
			}
			if !e.sched.MailWakes(run) || e.sched.TypedWake(run) != typed {
				t.Fatalf("the started %s: mail wakes %v, typed wake %v", agent, e.sched.MailWakes(run), e.sched.TypedWake(run))
			}
		})
	}
}

// An agent that exited while no server ran told nobody: the server that
// starts reads the terminal it takes up.
func TestAnExitIsKnownAfterAServerRestart(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launchTerminal(t, "omp", true)
	e.sup.setState("exited 3\n")
	s2 := e.restart(t, func(s *Scheduler) { s.UseCoordination(e.coord, e.bin) })
	const why = "the agent exited with code 3"
	e.waitNotRunning(t, s2, run, why)
	if state := s2.Sleep(run); !state.ConversationResumable {
		t.Fatalf("the session's record = %+v, want Resume offered", state)
	}
	if sc, err := s2.readSidecar(run); err != nil || sc.ConversationError != why || !sc.Resumable {
		t.Fatalf("sidecar %+v (%v), want the record kept for the next server", sc, err)
	}
}

// Mail is a machine: in a shell it types nothing and starts nothing, also
// while a person's program runs there and nothing has told the server.
func TestAWakeStartsNoAgentWhileAPersonUsesTheShell(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launchTerminal(t, "gemini", true)
	e.sup.setState("exited 0\n")
	e.sup.mu.Lock()
	e.sup.job = "vim\n"
	e.sup.mu.Unlock()
	e.sched.mu.Lock()
	e.sched.runs[run].startedAt = time.Now().Add(-time.Minute)
	e.sched.mu.Unlock()
	if err := e.sched.Wake(t.Context(), run, protocol.CoordInboxContext(1)); err == nil {
		t.Fatal("Wake of a session whose terminal runs a shell succeeded")
	}
	if ran, typed := e.sup.ran(), e.typed(run); len(ran) != 0 || len(typed) != 0 {
		t.Fatalf("mail started %q or typed %q in a person's shell", ran, typed)
	}
	if e.sched.Sleep(run).ConversationError == "" {
		t.Fatal("the wake that found a shell did not say the agent is not running")
	}
}

// The window the gate cannot close: an agent that exits after the read
// takes the message that was already on its way. Its supervisor then says
// so, and the next message is held.
func TestAnExitBetweenTheReadAndThePasteHoldsTheNextMessage(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launchTerminal(t, "omp", true)
	var once sync.Once
	e.pty.mu.Lock()
	e.pty.onInject = func(domain.RunID, string) {
		once.Do(func() {
			e.sup.setState("exited 0\n")
			if err := e.sched.TerminalChanged(t.Context(), run); err != nil {
				t.Error(err)
			}
		})
	}
	e.pty.mu.Unlock()
	if outcome := e.send(t, run, "on its way", nil); outcome != "" {
		t.Fatalf("outcome = %q, want the message typed", outcome)
	}
	waitFor(t, "the session to say its agent is not running", func() bool { return e.sched.Sleep(run).ConversationError != "" })
	if outcome := e.send(t, run, "the next one", nil); outcome != acphost.OutcomeQueued {
		t.Fatalf("the message after the exit = %q, want it queued", outcome)
	}
	if got := e.typed(run); !slices.Equal(got, []string{"on its way"}) {
		t.Fatalf("typed %q, want only the message sent before the exit", got)
	}
}

// Messages, mail, the supervisor's call and two people's Resume at once:
// every message reaches the agent once, in the order it was sent, and
// none is typed while the terminal runs a shell.
func TestMessagesAndStartsAtOnceTypeNothingIntoAShell(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launchTerminal(t, "omp", true)
	e.agentExits(t, run, "0")
	e.pty.mu.Lock()
	e.pty.onInject = func(_ domain.RunID, message string) {
		e.sup.mu.Lock()
		defer e.sup.mu.Unlock()
		if !agentRuns(e.sup.state) {
			t.Errorf("%q was typed while the terminal's state was %q", message, e.sup.state)
		}
	}
	e.pty.mu.Unlock()
	var d delivery
	texts := []string{"one", "two", "three", "four", "five", "six"}
	var wg sync.WaitGroup
	sent := make(chan struct{})
	wg.Go(func() {
		defer close(sent)
		for _, text := range texts {
			if _, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: text}, false, d.of(text)); err != nil {
				t.Errorf("send %q: %v", text, err)
			}
		}
	})
	for range 2 {
		wg.Go(func() { _ = e.sched.Resume(t.Context(), run, e.member.ID) })
		wg.Go(func() { _ = e.sched.Wake(t.Context(), run, "mail") })
		wg.Go(func() { _ = e.sched.TerminalChanged(t.Context(), run) })
	}
	wg.Wait()
	<-sent
	waitFor(t, "every message typed once, in order", func() bool { return slices.Equal(e.typed(run), texts) })
	if ran := e.sup.ran(); len(ran) != 1 {
		t.Fatalf("two Resumes ran %q, want the agent started once", ran)
	}
}
