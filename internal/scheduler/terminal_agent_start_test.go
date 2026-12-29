package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// The reason says what the terminal's state records, and, where Resume is
// not offered, why Cloudfield cannot bring the conversation back.
func TestTheReasonSaysWhyResumeIsNotOffered(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		agent     string
		session   bool
		state     string
		want      string
		resumable bool
	}{
		"a conversation Cloudfield reopens": {"omp", true, "exited 2\n", "the agent exited with code 2", true},
		"no conversation recorded":          {"omp", false, "exited 0\n", "the agent exited with code 0; no conversation was recorded", false},
		"an agent with no resume command":   {"pi", true, "exited 0\n", "the agent exited with code 0; Cloudfield has no resume command for pi", false},
		"a shell with no exit recorded":     {"omp", true, "n1 shell\n", "the terminal runs a shell", true},
		"a shell and no conversation":       {"omp", false, "n1 shell\n", "the terminal runs a shell; no conversation was recorded", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newSwitchEnv(t)
			run := e.launchTerminal(t, tc.agent, tc.session)
			e.sup.setState(tc.state)
			if err := e.sched.TerminalChanged(t.Context(), run); err != nil {
				t.Fatal(err)
			}
			e.waitNotRunning(t, e.sched, run, tc.want)
			if got := e.sched.Sleep(run).ConversationResumable; got != tc.resumable {
				t.Fatalf("resumable = %v, want %v", got, tc.resumable)
			}
			// A second read of the same terminal says the same.
			e.sched.mu.Lock()
			entry := e.sched.runs[run]
			e.sched.mu.Unlock()
			if _, err := e.sched.syncTerminalNow(t.Context(), entry); err != nil {
				t.Fatal(err)
			}
			if got := e.sched.Sleep(run).ConversationError; got != tc.want {
				t.Fatalf("after a second read the session says %q, want %q", got, tc.want)
			}
		})
	}
}

// A message held while a Standard agent was not running belongs to the
// agent the session has when it is handed on: after a switch to Enhanced
// that is the Enhanced agent, and the terminal, which runs a login shell
// then, gets nothing.
func TestAHeldMessageGoesToTheEnhancedAgentAfterASwitch(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	waits := &recordedWaits{}
	e.sched.UseRunWaits(waits)
	run := e.launchTerminal(t, "omp", true)
	e.agentExits(t, run, "0")
	var d delivery
	if outcome := e.send(t, run, "held for the agent", &d); outcome != acphost.OutcomeQueued {
		t.Fatalf("outcome = %q, want the message held", outcome)
	}
	if err := e.sched.SwitchMode(t.Context(), run, e.member.ID, domain.LaunchACP, admitNow); err != nil {
		t.Fatalf("switch to Enhanced: %v", err)
	}
	waitFor(t, "the held message's sender to be told", func() bool {
		_, told := d.got("held for the agent")
		return told
	})
	if got := e.typed(run); len(got) != 0 {
		t.Fatalf("typed %q into the login shell of an Enhanced session", got)
	}
	if err, _ := d.got("held for the agent"); err != nil {
		t.Fatalf("the held message: %v", err)
	}
	if got := waits.prompted(); !slices.Contains(got, run) || len(waits.ended()) != 0 {
		t.Fatalf("the held message asked for the waits of %v and ended those of %v, want %s asked and none ended", got, waits.ended(), run)
	}
	waitItems(t, e.sched, run, "the held message in the Enhanced conversation", func(items []acphost.Item) bool {
		return slices.ContainsFunc(items, func(item acphost.Item) bool {
			return item.Kind == acphost.KindMessage && item.Message.Role == "user" && strings.Contains(item.Message.Text, "held for the agent")
		})
	})
}

// The disk guard lets go of a session nobody asked to resume: it un-pauses
// the sandbox and leaves a stopped agent stopped, with the shell a person
// may be using.
func TestTheDiskGuardsReleaseStartsNoAgent(t *testing.T) {
	t.Parallel()
	e := newTerminalEnv(t)
	run := e.launchTerminal(t, "omp", true)
	e.agentExits(t, run, "0")
	if err := e.sched.Pause(t.Context(), run, ""); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	entry.diskHeld = true
	e.sched.mu.Unlock()
	e.sched.releaseHeldVMs(t.Context())
	e.sched.mu.Lock()
	paused := entry.paused
	e.sched.mu.Unlock()
	if paused {
		t.Fatal("the session is still paused after the guard let go")
	}
	if ran := e.sup.ran(); len(ran) != 0 {
		t.Fatalf("the guard's release ran %d commands in the agent's terminal", len(ran))
	}
	if got := e.sched.Sleep(run).ConversationError; got != "the agent exited with code 0" {
		t.Fatalf("the session says %q, want its agent still not running", got)
	}
}

// A caller that leaves once the supervisor has its signal, as a person who
// interrupts the command line does, leaves an agent that runs: the server
// reads the terminal all the same, and the session says so.
func TestAStartWhoseCallerLeavesAfterTheSignalIsFinished(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launchTerminal(t, "omp", true)
	e.agentExits(t, run, "0")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	supervisor := e.rt.execHandler
	e.rt.execHandler = func(id runtime.ID, argv []string) (int, string, error) {
		code, stdout, err := supervisor(id, argv)
		if slices.Contains(argv, "cloudfield-swap") {
			cancel()
			// The exec outlives the caller, as the settle wait does.
			time.Sleep(200 * time.Millisecond)
		}
		return code, stdout, err
	}
	if err := e.sched.Resume(ctx, run, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if got := e.sched.Sleep(run).ConversationError; got != "" {
		t.Fatalf("the session says %q over an agent that runs", got)
	}
	if outcome := e.send(t, run, "carry on", nil); outcome != "" {
		t.Fatalf("a message to the started agent = %q, want it typed", outcome)
	}
	if got := e.typed(run); !slices.Equal(got, []string{"carry on"}) {
		t.Fatalf("typed %q, want the message", got)
	}
}

// Retry on a sleeping session with no saved state: the wake starts the
// sandbox from its disk on the recorded conversation, which is the retry.
// No second agent starts over it, and one that exited is not tried again.
func TestRetryOfASessionThatStartsFromItsDiskStartsTheAgentOnce(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		state    string
		restored bool
		refusal  string
	}{
		"the agent runs":   {"", true, ""},
		"the agent exited": {"exited 1\n", false, "the agent exited with code 1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newTerminalEnv(t)
			run := e.launchTerminal(t, "omp", true)
			e.agentExits(t, run, "0")
			e.sleepRun(t, run)
			if err := e.sr.Stop(t.Context(), e.cid(t, run), 0); err != nil {
				t.Fatal(err)
			}
			e.sup.setState(tc.state)
			restored, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, false)
			if restored != tc.restored || (err != nil) != (tc.refusal != "") || err != nil && (!errors.Is(err, ErrInvalidTransition) || !strings.Contains(err.Error(), tc.refusal)) {
				t.Fatalf("retry = %v, %v; want restored %v and the refusal %q", restored, err, tc.restored, tc.refusal)
			}
			if ran := e.sup.ran(); len(ran) != 0 {
				t.Fatalf("retry swapped in %d commands over the boot's agent", len(ran))
			}
		})
	}
}

// A run.sleep event records what it is about, so a list of past events
// reads the same after the session changes mode: a Standard session's
// stopped agent, the agent running again, and neither where an Enhanced
// agent takes the conversation.
func TestTheSleepEventRecordsTheStandardAgentsState(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launchTerminal(t, "omp", true)
	sub := e.subscribe(t)
	next := func(what string) events.RunSleepPayload {
		t.Helper()
		for {
			select {
			case ev := <-sub.Events():
				if p, ok := ev.Payload.(events.RunSleepPayload); ok && ev.RunID == run {
					return p
				}
			case <-time.After(waitTimeout):
				t.Fatalf("no sleep event for %s", what)
			}
		}
	}
	e.agentExits(t, run, "0")
	if p := next("the exit"); p.Agent != events.AgentStopped || p.ConversationError != "the agent exited with code 0" {
		t.Fatalf("the exit's event = %+v, want it to record a stopped agent", p)
	}
	if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if p := next("the start"); p.Agent != events.AgentRunning || p.ConversationError != "" {
		t.Fatalf("the start's event = %+v, want it to record the agent running", p)
	}
	e.agentExits(t, run, "0")
	if p := next("the second exit"); p.Agent != events.AgentStopped {
		t.Fatalf("the second exit's event = %+v, want it to record a stopped agent", p)
	}
	if err := e.sched.SwitchMode(t.Context(), run, e.member.ID, domain.LaunchACP, admitNow); err != nil {
		t.Fatalf("switch to Enhanced: %v", err)
	}
	if p := next("the switch"); p.Agent != "" || p.ConversationError != "" {
		t.Fatalf("the event of an Enhanced agent taking the conversation = %+v, want no terminal agent's state", p)
	}
}

// A process in the sandbox may call the supervisor's report as often as it
// likes. Calls that arrive while a read of the terminal waits or runs fold
// into one further read, which sees an exit the first read was too early
// for.
func TestTerminalReportsDuringAReadStartOneMoreRead(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launchTerminal(t, "omp", true)
	supervisor := e.rt.execHandler
	var reads atomic.Int32
	release := make(chan struct{})
	e.rt.fakeRuntime.mu.Lock()
	e.rt.execHandler = func(id runtime.ID, argv []string) (int, string, error) {
		code, out, err := supervisor(id, argv)
		if len(argv) == 5 && argv[3] == "cloudfield-state" {
			reads.Add(1)
			<-release
		}
		return code, out, err
	}
	e.rt.fakeRuntime.mu.Unlock()
	report := func() {
		t.Helper()
		if err := e.sched.TerminalChanged(t.Context(), run); err != nil {
			t.Fatal(err)
		}
	}
	report()
	waitFor(t, "the first read of the terminal", func() bool { return reads.Load() == 1 })
	e.sup.setState("exited 7\n")
	for range 50 {
		report()
	}
	release <- struct{}{}
	waitFor(t, "the read the later reports asked for", func() bool { return reads.Load() == 2 })
	release <- struct{}{}
	e.waitNotRunning(t, e.sched, run, "the agent exited with code 7")
	select {
	case release <- struct{}{}:
		t.Fatal("52 reports started a third read of the terminal")
	case <-time.After(200 * time.Millisecond):
	}
}

// A start ends the login shell the terminal runs, which belongs to the
// member who controls the session. It yields to them where it happens, so
// also when the session's record still says the agent runs: its supervisor
// never said otherwise. Waking a paused session whose agent runs ends
// nobody's shell.
func TestAStartYieldsToAnotherMembersControlWhateverTheRecordSays(t *testing.T) {
	t.Parallel()
	ctl := control.New(control.Config{})
	e := newSwitchEnv(t, func(cfg *Config) { cfg.Control = ctl })
	run := e.launchTerminal(t, "omp", true)
	const bob = domain.MemberID("mem-bob")
	if _, _, err := ctl.Acquire(string(run), string(bob), "bob-tab", false); err != nil {
		t.Fatal(err)
	}
	e.sup.setState("exited 0\n")
	if e.sched.Sleep(run).ConversationError != "" {
		t.Fatal("the session's record already says the agent is not running")
	}
	var held *ControlHeldError
	if err := e.sched.Resume(t.Context(), run, e.member.ID); !errors.As(err, &held) || held.Holder != bob {
		t.Fatalf("Resume while Bob controls the session = %v, want it to yield to Bob", err)
	}
	if _, err := e.sched.OpenConversation(t.Context(), run, e.member.ID, true); !errors.As(err, &held) || held.Holder != bob {
		t.Fatalf("Start a new conversation while Bob controls the session = %v, want it to yield to Bob", err)
	}
	if ran := e.sup.ran(); len(ran) != 0 {
		t.Fatalf("the refused starts ran %q in Bob's shell", ran)
	}
	if err := e.sched.Resume(t.Context(), run, bob); err != nil {
		t.Fatalf("the controller's own Resume: %v", err)
	}
	if ran := e.sup.ran(); len(ran) != 1 {
		t.Fatalf("the controller's Resume ran %q, want the agent once", ran)
	}
	if err := e.sched.Pause(t.Context(), run, bob); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("Resume of a paused session whose agent runs, while Bob controls it: %v", err)
	}
	if ran := e.sup.ran(); len(ran) != 1 || e.sched.Paused(run) {
		t.Fatalf("the wake ran %q or left the session paused", ran)
	}
}
