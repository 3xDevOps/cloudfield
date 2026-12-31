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
	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// openWithNoSandbox leaves a Standard session open with no sandbox and no
// start error, as one whose sandbox was found removed.
func openWithNoSandbox(t *testing.T) (*testEnv, *domain.Run) {
	t.Helper()
	e, ended := endedWithNoSandbox(t)
	failedStart(t, e, ended.ID)
	forgetStartError(t, e.sched, ended.ID)
	return e, ended
}

func forgetStartError(t *testing.T, s *Scheduler, run domain.RunID) {
	t.Helper()
	waitFor(t, "the failed build to end", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.runs[run].waking == nil
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runs[run].startErr = ""
	if err := s.writeSidecar(s.runs[run].sidecar()); err != nil {
		t.Fatal(err)
	}
}

// A start nobody asked for is tried once. Whatever refused it, but for want
// of room, the session keeps the error and nothing starts another until a
// person resumes it.
func TestOneFailedUnattendedStartWaitsForAPerson(t *testing.T) {
	t.Parallel()
	for name, refuse := range map[string]func(e *testEnv) (undo func(), want string){
		"a failed setup script": func(e *testEnv) (func(), string) {
			e.rt.startErr = errors.New("the setup script failed")
			return func() { e.rt.startErr = nil }, "the setup script failed"
		},
		"the session limit": func(e *testEnv) (func(), string) {
			was := e.sched.cfg.Store
			limit := &store.LiveSessionLimitError{Member: string(e.member.ID), Live: 1, Limit: 1}
			e.sched.cfg.Store = &claimHookStore{Store: was, claim: func(*domain.Run) error { return limit }}
			return func() { e.sched.cfg.Store = was }, limit.Error()
		},
		// The store as it scopes access, with the member's grant revoked.
		"a revoked account": func(e *testEnv) (func(), string) {
			was := e.sched.cfg.Store
			e.sched.cfg.Store = e.db
			if err := e.db.RevokeWorkspaceGrant(e.t.Context(), e.ws.ID, e.member.ID, ""); err != nil {
				e.t.Fatal(err)
			}
			return func() { e.sched.cfg.Store = was }, "has no access to workspace"
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, run := openWithNoSandbox(t)
			ctx := t.Context()
			undo, want := refuse(e)
			first := e.sched.WakeRun(ctx, run.ID, "")
			if first == nil || !strings.Contains(first.Error(), want) {
				t.Fatalf("the start mail asked for = %v; want it refused with %q", first, want)
			}
			undo()
			sandbox := e.sched.Sandbox(run.ID)
			if sandbox.State != protocol.SandboxNone || !strings.Contains(sandbox.Error, want) {
				t.Fatalf("sandbox after the refused start = %+v; want none, with %q", sandbox, want)
			}
			again := e.sched.WakeRun(ctx, run.ID, "")
			if again == nil || !strings.Contains(again.Error(), "does not start it on its own again") || e.sched.Wakeable(run.ID) || e.rt.byName(string(run.ID)) != nil {
				t.Fatalf("a second unattended start = %v, wakeable %v, sandbox %v; want none tried", again, e.sched.Wakeable(run.ID), e.rt.byName(string(run.ID)))
			}
			if err := e.sched.Wake(ctx, run.ID, "you have mail"); err == nil {
				t.Fatal("mail woke a session whose start failed")
			}
			if err := e.sched.Resume(ctx, run.ID, e.member.ID); err != nil {
				t.Fatalf("a person's Resume: %v", err)
			}
			if sandbox = e.sched.Sandbox(run.ID); sandbox.State != protocol.SandboxAwake || sandbox.Error != "" {
				t.Fatalf("sandbox after the person's Resume = %+v; want it awake", sandbox)
			}
		})
	}
}

// A start nobody asked for that finds no room waits for it, and no person
// has to resume the session.
func TestAnUnattendedStartWaitsForRoom(t *testing.T) {
	t.Parallel()
	e, run := openWithNoSandbox(t)
	ctx := t.Context()
	capacity := e.sched.cfg.filesystemCapacity
	var free atomic.Uint64
	setFreeBytes(e, &free)
	if err := e.sched.WakeRun(ctx, run.ID, ""); !IsCapacityRefusal(err) || !e.sched.returnWaits(run.ID) {
		t.Fatalf("the start mail asked for = %v, waits %t; want it refused for room and waiting", err, e.sched.returnWaits(run.ID))
	}
	if sandbox := e.sched.Sandbox(run.ID); sandbox.State != protocol.SandboxNone || !sandbox.WaitsForRoom || sandbox.Error == "" {
		t.Fatalf("sandbox while it waits = %+v; want none, waiting for room, with what was short", sandbox)
	}
	e.sched.cfg.filesystemCapacity = capacity
	if err := e.sched.WakeRun(ctx, run.ID, ""); err != nil {
		t.Fatalf("the start once there is room = %v", err)
	}
	e.sched.noteAwake("observed")
	if sandbox := e.sched.Sandbox(run.ID); sandbox.State != protocol.SandboxAwake || sandbox.Error != "" || e.sched.returnWaits(run.ID) {
		t.Fatalf("sandbox once there is room = %+v; want it awake and nothing waiting", sandbox)
	}
}

// Close waits for the try of a sandbox that waited for room, so none builds
// on past it.
func TestCloseWaitsForAReturnBeingTried(t *testing.T) {
	t.Parallel()
	e, run := openWithNoSandbox(t)
	var hold atomic.Bool
	trying, release := make(chan struct{}, 1), make(chan struct{})
	e.sched.cfg.filesystemCapacity = func(string) (disk.Usage, error) {
		if hold.Load() {
			select {
			case trying <- struct{}{}:
			default:
			}
			<-release
		}
		return disk.Usage{TotalBytes: 100 << 30}, nil
	}
	if err := e.sched.WakeRun(t.Context(), run.ID, ""); !IsCapacityRefusal(err) {
		t.Fatalf("the start with no room = %v; want it refused for room", err)
	}
	e.sched.mu.Lock()
	e.sched.runs[run.ID].returnRefused = time.Now().UTC().Add(-2 * returnRetryGap)
	e.sched.mu.Unlock()
	e.sched.awake.mu.Lock()
	delete(e.sched.awake.waiting, run.ID)
	e.sched.awake.mu.Unlock()
	hold.Store(true)
	e.sched.noteAwake("observed")
	<-trying
	closed := make(chan error, 1)
	go func() { closed <- e.sched.Close() }()
	select {
	case err := <-closed:
		t.Errorf("Close returned %v while the sandbox was being tried", err)
		close(release)
	case <-time.After(300 * time.Millisecond):
		close(release)
		if err := <-closed; err != nil {
			t.Fatal(err)
		}
	}
}

// A session whose earlier start failed stops saying so once a new one waits
// for room: the wait asks nothing of a person.
func TestAWaitForRoomDropsTheEarlierFailure(t *testing.T) {
	t.Parallel()
	e, run := openWithNoSandbox(t)
	ctx := t.Context()
	reason := func() string {
		t.Helper()
		got, err := e.db.GetRun(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got.Reason
	}
	e.rt.startErr = errors.New("the setup script failed")
	if err := e.sched.Resume(ctx, run.ID, e.member.ID); err == nil || !strings.HasPrefix(reason(), domain.SandboxNotStartedReasonPrefix) {
		t.Fatalf("the failed start = %v, reason %q; want the reason to say so", err, reason())
	}
	e.rt.startErr = nil
	var free atomic.Uint64
	setFreeBytes(e, &free)
	if err := e.sched.Resume(ctx, run.ID, e.member.ID); !IsCapacityRefusal(err) {
		t.Fatalf("Resume with no room = %v; want it refused for room", err)
	}
	if !e.sched.Sandbox(run.ID).WaitsForRoom || reason() != turnEndedReason {
		t.Fatalf("while it waits: sandbox %+v, reason %q; want it waiting and the failure gone", e.sched.Sandbox(run.ID), reason())
	}
}

// Mail starts the sandbox of an Enhanced session that has none, and never
// that of one a person paused: only their Resume ends the pause.
func TestMailNeverStartsAPausedSession(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t, hostMemoryAvailable(16<<30))
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
	setGone(e.sched, entry, true)
	t.Cleanup(func() { setGone(e.sched, entry, false) })
	if !e.sched.Wakeable(run.ID) || !e.sched.IdleEnhanced(run.ID) {
		t.Fatal("an Enhanced session with no sandbox takes no mail; want mail to build it one")
	}
	if err := e.sched.Pause(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Pause with no sandbox: %v", err)
	}
	if e.sched.Wakeable(run.ID) || e.sched.IdleEnhanced(run.ID) {
		t.Fatal("a paused session with no sandbox is wakeable by mail")
	}
	for what, wake := range map[string]func() error{
		"mail":           func() error { return e.sched.Wake(t.Context(), run.ID, "you have mail") },
		"a prompt":       func() error { return e.sched.WakeEnhanced(t.Context(), run.ID, "you have mail") },
		"a bare wake":    func() error { return e.sched.WakeRun(t.Context(), run.ID, "") },
		"a person's key": func() error { return e.sched.WakeRun(t.Context(), run.ID, e.member.ID) },
	} {
		if err := wake(); err == nil {
			t.Errorf("%s started the sandbox of a paused session", what)
		}
		if got := e.sched.Sandbox(run.ID); got.State != protocol.SandboxNone || !e.sched.Paused(run.ID) {
			t.Fatalf("after %s: sandbox %+v, paused %v; want none and the pause kept", what, got, e.sched.Paused(run.ID))
		}
	}
	// Mail a paused session keeps is not a wake it is owed.
	now := time.Now().UTC()
	e.sched.mu.Lock()
	entry.activity, entry.owedWake = domain.ActivityWaiting, "mail from another session arrived and started no turn"
	entry.applyOwedWake(owedWake{}, false, now)
	owed := entry.owedWake
	e.sched.mu.Unlock()
	if owed != "" {
		t.Fatalf("a paused session is shown an owed wake: %q", owed)
	}
}

// A message to a session with no sandbox is kept with that cause, in
// order, whatever the session's mode, and starts nothing by itself. A
// failed start leaves it kept, its author can take it back, and the end of
// the session hands the rest back as not sent.
func TestAQueuedMessageSurvivesAFailedStartAndReturnsToTheDraftAtTheEnd(t *testing.T) {
	t.Parallel()
	e, run := openWithNoSandbox(t)
	ctx := t.Context()
	var d delivery
	send := func(id string) {
		t.Helper()
		outcome, err := e.sched.Inject(ctx, run.ID, e.member.ID, domain.AgentPrompt{Text: id, MessageID: id}, false, d.of(id))
		if err != nil || outcome != acphost.OutcomeQueued {
			t.Fatalf("message %s to a session with no sandbox = %q, %v; want it queued", id, outcome, err)
		}
		if cause := e.sched.Awaiting(run.ID, id); cause != store.CauseSandbox {
			t.Fatalf("message %s is held for %q; want the sandbox", id, cause)
		}
	}
	send("first")
	send("second")
	if got := e.sched.Sandbox(run.ID); got.State != protocol.SandboxNone || e.rt.byName(string(run.ID)) != nil {
		t.Fatalf("a message alone started a sandbox: %+v", got)
	}
	e.rt.startErr = errors.New("fake runtime: no room to start")
	if err := e.sched.Resume(ctx, run.ID, e.member.ID); err == nil {
		t.Fatal("Resume on a runtime that starts nothing succeeded")
	}
	e.rt.startErr = nil
	for _, id := range []string{"first", "second"} {
		if _, settled := d.got(id); settled || e.sched.Awaiting(run.ID, id) != store.CauseSandbox {
			t.Fatalf("after the failed start message %s is settled %v, held for %q; want it still held", id, settled, e.sched.Awaiting(run.ID, id))
		}
	}
	if !e.sched.TakeBackHeld(run.ID, "second") || e.sched.TakeBackHeld(run.ID, "second") || e.sched.Awaiting(run.ID, "second") != "" {
		t.Fatal("a held message is taken back exactly once")
	}
	if err := e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	waitFor(t, "the held message handed back", func() bool { _, ok := d.got("first"); return ok })
	if err, _ := d.got("first"); !errors.Is(err, acphost.ErrClosed) {
		t.Fatalf("the held message ended as %v; want not sent, for its author to send again", err)
	}
	if _, settled := d.got("second"); settled {
		t.Fatal("a message its author took back was settled again at the end")
	}
}

// bootEnv is a terminal session of omp, recording conversation sess-1,
// that ended on a server which keeps no sandbox and was resumed on a
// runtime that starts nothing: open, with no sandbox.
func bootEnv(t *testing.T) (*switchEnv, domain.RunID) {
	t.Helper()
	e := newSwitchEnv(t)
	run := e.launchTerminal(t, "omp", true)
	if err := e.sched.CloseRun(t.Context(), run, e.member.ID, domain.RunMerged); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	waitFor(t, "the ended session's sandbox removed", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run] == nil && e.rt.byName(string(run)) == nil
	})
	e.sup.setState("")
	failedStart(t, e.testEnv, run)
	forgetStartError(t, e.sched, run)
	return e, run
}

// The oldest message held for a terminal session rides the command its new
// sandbox boots, behind the line about the new sandbox, and counts as
// delivered once the agent kept running; the rest are typed after it. The
// line names the agent's branches, so its timeline note is tagged AgentNamed.
func TestTheBootPromptOfATerminalResumeIsDeliveredOnceTheAgentRuns(t *testing.T) {
	t.Parallel()
	e, run := bootEnv(t)
	var d delivery
	for _, text := range []string{"run the tests again", "then push"} {
		if outcome := e.send(t, run, text, &d); outcome != acphost.OutcomeQueued {
			t.Fatalf("message %q = %q; want it queued", text, outcome)
		}
	}
	sub := e.subscribe(t)
	if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	agentNote(t, sub, run, "This session now runs in a new sandbox.")
	container := e.rt.byName(string(run))
	if container == nil {
		t.Fatal("Resume built no sandbox")
	}
	prompts := slices.DeleteFunc(slices.Clone(container.spec.Command), func(a string) bool { return !strings.Contains(a, "run the tests again") })
	if len(prompts) != 1 || !strings.HasPrefix(prompts[0], fromCloudfield+"This session now runs in a new sandbox.") || !strings.HasSuffix(prompts[0], "\n\nrun the tests again") {
		t.Fatalf("the new sandbox boots %q; want the oldest message once, behind the line about the new sandbox", container.spec.Command)
	}
	if err, ok := d.got("run the tests again"); !ok || err != nil {
		t.Fatalf("the message that rode the boot is settled %v with %v; want it delivered", ok, err)
	}
	waitFor(t, "the next message typed", func() bool { return slices.Equal(e.typed(run), []string{"then push"}) })
	waitFor(t, "the next message settled", func() bool { _, settled := d.got("then push"); return settled })
	if err, _ := d.got("then push"); err != nil {
		t.Fatalf("the message behind it is settled with %v; want it delivered", err)
	}
}

// A resume whose check that the agent started cannot be read counts the
// message on its command as delivered: it is not typed into the agent, which
// may have it, a second time.
func TestAnUnreadableStartedCheckDoesNotTypeTheBootPromptAgain(t *testing.T) {
	t.Parallel()
	e, run := bootEnv(t)
	e.rt.fakeRuntime.mu.Lock()
	e.rt.execHandler = func(cid runtime.ID, argv []string) (int, string, error) {
		if len(argv) == 6 && argv[3] == "cloudfield-started" {
			return 0, "", errors.New("docker: connection reset")
		}
		return e.sup.exec(cid, argv)
	}
	e.rt.fakeRuntime.mu.Unlock()
	r, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	_, send, _ := protectedRoomAs(t, e.testEnv, r, e.member.ID)
	first, next := queuedSend(t, send, "run the tests again"), queuedSend(t, send, "then push")
	resume(t, e, run)
	rodeTheCommand(t, e.testEnv, first)
	waitCause(t, e.testEnv, next, "", store.AgentDelivered)
	if typed := e.typed(run); !slices.Equal(typed, []string{"then push"}) {
		t.Fatalf("typed %q into the agent; want only the message behind the one on the command", typed)
	}
}

// A build stopped while it checks that the agent started gives the message
// on its command back, as a failed start does: it waits for the sandbox and
// the next start carries it.
func TestAStartStoppedDuringItsStartedCheckGivesTheBootPromptBack(t *testing.T) {
	t.Parallel()
	e, r, id := startWithMessage(t)
	e.rt.fakeRuntime.mu.Lock()
	e.rt.execHandler = func(cid runtime.ID, argv []string) (int, string, error) {
		if len(argv) == 6 && argv[3] == "cloudfield-started" {
			e.sched.mu.Lock()
			stop := e.sched.runs[r.ID].startStop
			e.sched.mu.Unlock()
			stop(context.DeadlineExceeded)
			return 0, "", context.Canceled
		}
		return e.sup.exec(cid, argv)
	}
	e.rt.fakeRuntime.mu.Unlock()
	if err := e.sched.Resume(t.Context(), r.ID, e.member.ID); err == nil {
		t.Fatal("Resume of a build stopped during its started-check succeeded")
	}
	waitCause(t, e.testEnv, id, store.CauseSandbox, store.AgentQueued)
	if cause := e.sched.Awaiting(r.ID, id); cause != store.CauseSandbox {
		t.Fatalf("after the stopped build the message is held for %q; want the sandbox", cause)
	}
	e.rt.fakeRuntime.mu.Lock()
	e.rt.execHandler = e.sup.exec
	e.rt.fakeRuntime.mu.Unlock()
	resume(t, e, r.ID)
	if !bootCommandHolds(t, e, r.ID, "run the tests again") {
		t.Fatalf("the next sandbox boots %q; want the given-back message on its command", e.rt.byName(string(r.ID)).spec.Command)
	}
	rodeTheCommand(t, e.testEnv, id)
	if typed := e.typed(r.ID); len(typed) != 0 {
		t.Fatalf("typed %q into the agent; want the message only on the command", typed)
	}
}

// A resume command that exits as it starts took no message: the one that
// rode it stays held, in front, for the agent a person starts next.
func TestAMessageThatRodeAFailedResumeStaysHeld(t *testing.T) {
	t.Parallel()
	e, run := bootEnv(t)
	var d delivery
	for _, text := range []string{"run the tests again", "then push"} {
		e.send(t, run, text, &d)
	}
	e.sup.setState("exited 1\n")
	if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if got := e.sched.Sandbox(run); got.State != protocol.SandboxAwake {
		t.Fatalf("sandbox after the resume = %+v; want it awake, running a shell", got)
	}
	e.waitNotRunning(t, e.sched, run, "the agent exited with code 1")
	for _, text := range []string{"run the tests again", "then push"} {
		if _, settled := d.got(text); settled {
			t.Fatalf("message %q was settled though the agent exited as it started", text)
		}
	}
	e.sched.parkedMu.Lock()
	var held []string
	for _, p := range e.sched.parked[run].prompts {
		held = append(held, p.prompt.Text)
	}
	e.sched.parkedMu.Unlock()
	if !slices.Equal(held, []string{"run the tests again", "then push"}) || len(e.typed(run)) != 0 {
		t.Fatalf("held after the failed resume: %q, typed %q; want both held in order and nothing typed", held, e.typed(run))
	}
}

// Mail builds a sandbox for a terminal session only when its agent was
// running as the sandbox went and the boot brings that agent back.
func TestMailBuildsNothingForASessionWhoseAgentHadExited(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	run := e.launchTerminal(t, "omp", true)
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	e.sched.mu.Unlock()
	setGone(e.sched, entry, true)
	if !e.sched.Wakeable(run) {
		t.Fatal("mail starts nothing for a session whose agent ran when its sandbox went; want one build")
	}
	setGone(e.sched, entry, false)
	e.agentExits(t, run, "0")
	setGone(e.sched, entry, true)
	t.Cleanup(func() { setGone(e.sched, entry, false) })
	if e.sched.Wakeable(run) {
		t.Fatal("mail would build a sandbox for a session whose agent had exited")
	}
	if err := e.sched.Wake(t.Context(), run, "you have mail"); err == nil || e.sched.Sandbox(run).State != protocol.SandboxNone {
		t.Fatalf("a wake of it = %v, sandbox %+v; want it dropped and nothing built", err, e.sched.Sandbox(run))
	}
	if state := e.sched.Sleep(run); state.ConversationError == "" {
		t.Fatal("the session with no sandbox no longer says its agent is not running")
	}
}

func TestMailBuildsNothingForAnAgentTheBootCannotStart(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		agent    string
		recorded bool
		want     bool
	}{
		"a recorded conversation its agent resumes": {"omp", true, true},
		"no recorded conversation":                  {"omp", false, false},
		"an agent with no resume command":           {"gemini", true, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newSwitchEnv(t)
			run := e.launchTerminal(t, tc.agent, tc.recorded)
			e.sched.mu.Lock()
			entry := e.sched.runs[run]
			e.sched.mu.Unlock()
			setGone(e.sched, entry, true)
			t.Cleanup(func() { setGone(e.sched, entry, false) })
			if got := e.sched.Wakeable(run); got != tc.want {
				t.Fatalf("mail builds a sandbox = %v, want %v", got, tc.want)
			}
		})
	}
}

// Mail builds the sandbox of a terminal session whose agent it brings back,
// once: not again after that start failed, and not while a person's pause
// stands.
func TestMailGivesATerminalSessionOneStart(t *testing.T) {
	t.Parallel()
	e, run := bootEnv(t)
	ctx := t.Context()
	if !e.sched.Wakeable(run) {
		t.Fatal("mail starts nothing for a terminal session whose agent the boot brings back")
	}
	e.testEnv.rt.startErr = errors.New("the setup script failed")
	if err := e.sched.Wake(ctx, run, "you have mail"); err == nil || !strings.Contains(err.Error(), "the setup script failed") {
		t.Fatalf("the wake mail asked for = %v; want the failed start", err)
	}
	e.testEnv.rt.startErr = nil
	if e.sched.Wakeable(run) || e.sched.Sandbox(run).Error == "" {
		t.Fatalf("after the failed start: wakeable %v, sandbox %+v; want mail to wait for a person", e.sched.Wakeable(run), e.sched.Sandbox(run))
	}
	forgetStartError(t, e.sched, run)
	if err := e.sched.Pause(ctx, run, e.member.ID); err != nil {
		t.Fatalf("Pause with no sandbox: %v", err)
	}
	if e.sched.Wakeable(run) {
		t.Fatal("mail would build a sandbox for a terminal session a person paused")
	}
}

// A message held for an Enhanced session with no sandbox reaches the agent
// of the sandbox built next, once its conversation is restored, with the
// line about the new sandbox.
func TestAHeldMessageReachesTheEnhancedAgentOnceItsSandboxIsUp(t *testing.T) {
	t.Parallel()
	e, rt := newACPEnv(t, hostMemoryAvailable(16<<30))
	ctx := t.Context()
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	if err := e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatalf("CloseRun: %v", err)
	}
	waitFor(t, "the ended session's sandbox removed", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run.ID] == nil && e.rt.byName(string(run.ID)) == nil
	})
	failedStart(t, e, run.ID)
	var d delivery
	m1 := e.sending(t, run.ID, "carry on")
	outcome, err := e.sched.Inject(ctx, run.ID, e.member.ID, domain.AgentPrompt{Text: "carry on", MessageID: m1}, false, d.of("carry on"))
	if err != nil || outcome != acphost.OutcomeQueued || e.sched.Awaiting(run.ID, m1) != store.CauseSandbox {
		t.Fatalf("message to a session with no sandbox = %q, %v, held for %q; want it queued for the sandbox", outcome, err, e.sched.Awaiting(run.ID, m1))
	}
	e.sched.unpark(run.ID)
	time.Sleep(50 * time.Millisecond)
	if _, settled := d.got("carry on"); settled {
		t.Fatal("the message was settled while its session had no sandbox")
	}
	if err = e.sched.Resume(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	waitFor(t, "the held message settled", func() bool { _, settled := d.got("carry on"); return settled })
	if sent, _ := d.got("carry on"); sent != nil {
		t.Fatalf("the held message was not delivered: %v", sent)
	}
	agents := rt.all()
	prompts := agents[len(agents)-1].wire.prompts(t)
	if texts := textOf(prompts[len(prompts)-1]); len(texts) != 2 || texts[0] != "carry on" || !strings.Contains(texts[1], "new sandbox") || !strings.Contains(texts[1], "The conversation was restored") {
		t.Fatalf("the new sandbox's agent got %q; want the held message with the line about the new sandbox", texts)
	}
	if e.sched.Awaiting(run.ID, "m1") != "" {
		t.Fatal("the delivered message is still held")
	}
}
