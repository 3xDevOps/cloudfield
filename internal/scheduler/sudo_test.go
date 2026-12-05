package scheduler

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

type sudoRuntime struct {
	*fakeRuntime
	setup atomic.Bool
	mu    sync.Mutex
	execs []runtime.AttachedExec
	// pauseHook runs at the start of every Pause.
	pauseHook func()
}

func (r *sudoRuntime) Pause(ctx context.Context, id runtime.ID) error {
	if r.pauseHook != nil {
		r.pauseHook()
	}
	return r.fakeRuntime.Pause(ctx, id)
}

func (r *sudoRuntime) SettingUp(runtime.ID) bool { return r.setup.Load() }

func (r *sudoRuntime) ExecAttached(_ context.Context, _ runtime.ID, spec runtime.AttachedExec) (int, error) {
	r.mu.Lock()
	r.execs = append(r.execs, spec)
	r.mu.Unlock()
	if _, err := io.WriteString(spec.Stdout, "ran\n"); err != nil {
		return 0, err
	}
	return 7, nil
}

func (r *sudoRuntime) ran() []runtime.AttachedExec {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.execs)
}

func newSudoEnv(t *testing.T) (*testEnv, *sudoRuntime, *domain.Run) {
	t.Helper()
	e, rt := newSudoRuntimeEnv(t, nil)
	run, _ := e.launchFake(t, "install jq")
	return e, rt, run
}

func newSudoRuntimeEnv(t *testing.T, mutate func(*Config)) (*testEnv, *sudoRuntime) {
	t.Helper()
	var rt *sudoRuntime
	e := newTestEnv(t, func(cfg *Config) {
		rt = &sudoRuntime{fakeRuntime: cfg.Runtime.(*fakeRuntime)}
		cfg.Runtime = rt
		if mutate != nil {
			mutate(cfg)
		}
	})
	return e, rt
}

type sudoOutcome struct {
	code int
	err  error
	out  string
}

// startSudo runs the command the way the coordination socket does and
// returns once its request shows.
func startSudo(t *testing.T, e *testEnv, ctx context.Context, run domain.RunID, p protocol.RunSudoParams) (domain.RunInputRequest, <-chan sudoOutcome) {
	t.Helper()
	done := make(chan sudoOutcome, 1)
	go func() {
		var out bytes.Buffer
		code, err := e.sched.Sudo(ctx, run, time.Now(), p, []byte("piped input"), &out, io.Discard)
		done <- sudoOutcome{code, err, out.String()}
	}()
	var request domain.RunInputRequest
	waitFor(t, "the sudo request", func() bool {
		inputs := e.sched.PendingInputs(run)
		if len(inputs) == 1 {
			request = inputs[0]
		}
		return len(inputs) == 1
	})
	return request, done
}

func refusal(t *testing.T, err error) string {
	t.Helper()
	var perr *protocol.Error
	if !errors.As(err, &perr) {
		t.Fatalf("err = %v, want a refusal", err)
	}
	return perr.Message
}

func TestSudoAsksAPersonAndRunsAsRootOnceAllowed(t *testing.T) {
	t.Parallel()
	e, rt, run := newSudoEnv(t)
	sub := e.subscribe(t)
	request, done := startSudo(t, e, t.Context(), run.ID, protocol.RunSudoParams{Argv: []string{"apt-get", "install", "-y", "jq"}, Dir: "/workspace/src"})
	if request.SessionID != domain.SudoSessionID || request.Kind != "permission" || !strings.HasPrefix(request.ID, domain.SudoRequestPrefix) ||
		request.Title != "Run as root in /workspace/src: apt-get install -y jq" {
		t.Fatalf("request = %+v", request)
	}
	if got, err := e.db.GetRun(t.Context(), run.ID); err != nil || got.Activity != domain.ActivityNeedsYou {
		t.Fatalf("run while asking = %+v, %v; want needs-you", got, err)
	}
	if len(rt.ran()) != 0 {
		t.Fatal("the command ran before anyone allowed it")
	}

	if err := e.sched.DecideSudo(t.Context(), run.ID, request.ID, true, e.member.ID); err != nil {
		t.Fatal(err)
	}
	got := <-done
	if got.err != nil || got.code != 7 || got.out != "ran\n" {
		t.Fatalf("Sudo = %+v", got)
	}
	execs := rt.ran()
	if len(execs) != 1 || execs[0].User != "0:0" || execs[0].WorkingDir != "/workspace/src" ||
		!slices.Equal(execs[0].Argv, []string{"apt-get", "install", "-y", "jq"}) || string(execs[0].Stdin) != "piped input" {
		t.Fatalf("execs = %+v", execs)
	}
	for {
		ev := waitTimelineEvent(t, sub, run.ID, events.TimelineNote)
		if ev.Payload.(events.TimelinePayload).Message == "allowed sudo as root in /workspace/src: apt-get install -y jq" {
			if ev.ActorID != e.member.ID {
				t.Fatalf("timeline actor = %q, want %q", ev.ActorID, e.member.ID)
			}
			break
		}
	}
	if inputs := e.sched.PendingInputs(run.ID); len(inputs) != 0 {
		t.Fatalf("pending after the decision = %+v", inputs)
	}
	if err := e.sched.DecideSudo(t.Context(), run.ID, request.ID, false, e.member.ID); !errors.Is(err, ErrSudoNotPending) {
		t.Fatalf("second decision = %v, want ErrSudoNotPending", err)
	}
}

func TestSudoEndsWithoutRunningWhenDeniedUnansweredOrAbandoned(t *testing.T) {
	t.Parallel()
	e, rt, run := newSudoEnv(t)
	p := protocol.RunSudoParams{Argv: []string{"psql", "-c", "drop table users"}, User: "postgres", Dir: "/"}

	request, done := startSudo(t, e, t.Context(), run.ID, p)
	if request.Title != "Run as postgres in /: psql -c 'drop table users'" {
		t.Fatalf("title = %q", request.Title)
	}
	if err := e.sched.DecideSudo(t.Context(), run.ID, request.ID, false, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if got := <-done; refusal(t, got.err) != "Ada denied this command" {
		t.Fatalf("denied = %+v", got)
	}

	e.sched.sudoWait = 20 * time.Millisecond
	_, done = startSudo(t, e, t.Context(), run.ID, p)
	if got := <-done; refusal(t, got.err) != "nobody allowed this command within 10 minutes" {
		t.Fatalf("unanswered = %+v", got)
	}
	e.sched.sudoWait = time.Hour

	ctx, hangUp := context.WithCancel(t.Context())
	_, done = startSudo(t, e, ctx, run.ID, p)
	hangUp()
	if got := <-done; !errors.Is(got.err, context.Canceled) {
		t.Fatalf("abandoned = %+v", got)
	}

	p.NonInteractive = true
	if _, err := e.sched.Sudo(t.Context(), run.ID, time.Now(), p, nil, io.Discard, io.Discard); refusal(t, err) != "a person must allow this command; -n cannot wait for one" {
		t.Fatalf("-n = %v", err)
	}
	if inputs := e.sched.PendingInputs(run.ID); len(inputs) != 0 {
		t.Fatalf("pending = %+v, want none", inputs)
	}
	if got, err := e.db.GetRun(t.Context(), run.ID); err != nil || got.Activity == domain.ActivityNeedsYou {
		t.Fatalf("run = %+v, %v; want it no longer waiting on anyone", got, err)
	}
	if len(rt.ran()) != 0 {
		t.Fatalf("execs = %+v, want none", rt.ran())
	}
}

func TestSudoRunsWithoutAskingWhileTheSetupScriptRuns(t *testing.T) {
	t.Parallel()
	e, rt, run := newSudoEnv(t)
	rt.setup.Store(true)
	var out bytes.Buffer
	code, err := e.sched.Sudo(t.Context(), run.ID, time.Now(), protocol.RunSudoParams{Argv: []string{"apt-get", "update"}, Dir: "/", NonInteractive: true}, nil, &out, io.Discard)
	if err != nil || code != 7 || out.String() != "ran\n" || len(rt.ran()) != 1 {
		t.Fatalf("Sudo = %d, %v, %q, execs %+v", code, err, out.String(), rt.ran())
	}
}

func TestSudoRefusesAnIsolatedRun(t *testing.T) {
	t.Parallel()
	e, rt, _ := newSudoEnv(t)
	isolated := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunRunning, Permission: domain.PermissionIsolated}
	if err := e.db.CreateRun(t.Context(), isolated); err != nil {
		t.Fatal(err)
	}
	_, err := e.sched.Sudo(t.Context(), isolated.ID, time.Now(), protocol.RunSudoParams{Argv: []string{"id"}, Dir: "/"}, nil, io.Discard, io.Discard)
	if refusal(t, err) != "an isolated session cannot run commands as root" || len(rt.ran()) != 0 || len(e.sched.PendingInputs(isolated.ID)) != 0 {
		t.Fatalf("Sudo = %v, execs %+v", err, rt.ran())
	}
}

func TestClosingASessionClearsItsSudoRequestFromRunInput(t *testing.T) {
	t.Parallel()
	e, _, run := newSudoEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	_, done := startSudo(t, e, ctx, run.ID, protocol.RunSudoParams{Argv: []string{"apt-get", "install", "-y", "jq"}, Dir: "/"})
	defer func() {
		cancel()
		<-done
	}()
	sub, err := e.bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Run: run.ID, Types: []events.Type{events.TypeRunInput}}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sub.Close() }()
	if err = e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-sub.Events():
		if p, ok := ev.Payload.(events.RunInputPayload); !ok || len(p.PendingInputs) != 0 {
			t.Fatalf("the close published %+v, want no request", ev.Payload)
		}
	case <-time.After(waitTimeout):
		t.Fatal("the close published no run.input")
	}
}

// The request stays for a Relaunch that thaws the same agent, where it can
// be answered again.
func TestASudoDecisionAfterTheCloseIsRefused(t *testing.T) {
	t.Parallel()
	e, rt, run := newSudoEnv(t)
	request, done := startSudo(t, e, t.Context(), run.ID, protocol.RunSudoParams{Argv: []string{"apt-get", "install", "-y", "jq"}, Dir: "/"})
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	err := e.sched.DecideSudo(t.Context(), run.ID, request.ID, true, e.member.ID)
	var perr *protocol.Error
	if !errors.As(err, &perr) || perr.Code != protocol.CodeDenied ||
		perr.Message != "session "+string(run.ID)+" is closed, so its sudo request cannot be answered" {
		t.Fatalf("decision on the closed session = %v, want it refused", err)
	}
	if len(rt.ran()) != 0 {
		t.Fatalf("execs = %+v, want none in the closed session", rt.ran())
	}
	if _, err = e.sched.Relaunch(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if err = e.sched.DecideSudo(t.Context(), run.ID, request.ID, true, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if got := <-done; got.err != nil || got.code != 7 || len(rt.ran()) != 1 {
		t.Fatalf("Sudo after the relaunch = %+v, execs %+v", got, rt.ran())
	}
}

// acpSudoRuntime is an Enhanced runtime that counts the sudo commands it
// runs.
type acpSudoRuntime struct {
	*acpRuntime
	ran   atomic.Int32
	setup atomic.Bool
	// asked, when set, runs as a sudo command arrives.
	asked func()
}

func (r *acpSudoRuntime) SettingUp(runtime.ID) bool {
	if r.asked != nil {
		r.asked()
	}
	return r.setup.Load()
}

// holdSudo starts a sudo command of run that stops on its way in until
// the returned release is called.
func holdSudo(t *testing.T, e *testEnv, rt *acpSudoRuntime, run domain.RunID) (release func(), done <-chan sudoOutcome) {
	t.Helper()
	asked, held := make(chan struct{}), make(chan struct{})
	rt.asked = func() {
		close(asked)
		<-held
	}
	out := make(chan sudoOutcome, 1)
	go func() {
		code, err := e.sched.Sudo(t.Context(), run, time.Now(), protocol.RunSudoParams{Argv: []string{"id"}, Dir: "/"}, nil, io.Discard, io.Discard)
		out <- sudoOutcome{code: code, err: err}
	}()
	<-asked
	return func() { close(held) }, out
}

// sudoAfterHold is how a held sudo command ends; a request it raised
// instead is allowed, and the test fails saying what ran.
func sudoAfterHold(t *testing.T, e *testEnv, rt *acpSudoRuntime, run domain.RunID, done <-chan sudoOutcome) sudoOutcome {
	t.Helper()
	var got sudoOutcome
	ended := false
	waitFor(t, "the sudo command to end or ask", func() bool {
		select {
		case got = <-done:
			ended = true
			return true
		default:
			return len(e.sched.PendingInputs(run)) != 0
		}
	})
	if !ended {
		inputs := e.sched.PendingInputs(run)
		err := e.sched.DecideSudo(t.Context(), run, inputs[0].ID, true, e.member.ID)
		got = <-done
		t.Fatalf("the request from the earlier sandbox waits: %+v; allowing it returned %v, Sudo %+v, %d commands ran", inputs, err, got, rt.ran.Load())
	}
	return got
}

func (r *acpSudoRuntime) ExecAttached(context.Context, runtime.ID, runtime.AttachedExec) (int, error) {
	r.ran.Add(1)
	return 0, nil
}

// A closed session whose sandbox stopped starts a new agent at its
// Relaunch, so a request from before the stop is gone even when its
// connection outlived the stop.
func TestASudoRequestFromBeforeASleepIsGoneAfterTheRelaunch(t *testing.T) {
	t.Parallel()
	var rt *acpSudoRuntime
	e, _ := newACPEnv(t, func(cfg *Config) {
		cfg.RunSleepAfter = time.Nanosecond
		cfg.sleepAnyAgent = true
		rt = &acpSudoRuntime{acpRuntime: cfg.Runtime.(*acpRuntime)}
		cfg.Runtime = rt
	})
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	request, done := startSudo(t, e, t.Context(), run.ID, protocol.RunSudoParams{Argv: []string{"id"}, Dir: "/"})
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	e.sleepRun(t, run.ID)
	if _, err := e.sched.Relaunch(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	err := e.sched.DecideSudo(t.Context(), run.ID, request.ID, true, e.member.ID)
	got := <-done
	if !errors.Is(err, ErrSudoNotPending) || got.err == nil || rt.ran.Load() != 0 {
		t.Fatalf("after the relaunch: decision = %v, Sudo = %+v, %d commands ran; want no request and nothing run", err, got, rt.ran.Load())
	}
	if msg := refusal(t, got.err); msg != "the session was relaunched, so this command's request was withdrawn" {
		t.Fatalf("refusal = %q", msg)
	}
	if inputs := e.sched.PendingInputs(run.ID); len(inputs) != 0 {
		t.Fatalf("pending = %+v, want none", inputs)
	}
}

// A sudo command that arrives while the session sleeps, or that the
// sandbox's stop and start overtook on its way in, asks nothing.
func TestASudoRequestAcrossASleepIsRefused(t *testing.T) {
	t.Parallel()
	for _, woken := range []bool{false, true} {
		var rt *acpSudoRuntime
		e, _ := newACPEnv(t, func(cfg *Config) {
			cfg.RunSleepAfter = time.Nanosecond
			cfg.sleepAnyAgent = true
			rt = &acpSudoRuntime{acpRuntime: cfg.Runtime.(*acpRuntime)}
			cfg.Runtime = rt
		})
		run := e.launchACP(t, "say pong")
		waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
		release, done := holdSudo(t, e, rt, run.ID)
		e.sleepRun(t, run.ID)
		if woken {
			if err := e.sched.WakeRun(t.Context(), run.ID, e.member.ID); err != nil {
				t.Fatal(err)
			}
		}
		release()
		got := sudoAfterHold(t, e, rt, run.ID, done)
		if msg := refusal(t, got.err); msg != sudoRestarted || rt.ran.Load() != 0 {
			t.Fatalf("woken %v: refusal = %q, %d commands ran; want %q and none", woken, msg, rt.ran.Load(), sudoRestarted)
		}
	}
}

// A sudo command on its way in when an account move replaces the sandbox
// asks nothing, and a request the move withdraws leaves the published set
// at once.
func TestASudoRequestAcrossAnAccountMoveIsRefused(t *testing.T) {
	t.Parallel()
	var rt *acpSudoRuntime
	e, _, notes := newFallbackEnv(t, func(cfg *Config) {
		delete(cfg.Harnesses, "claude")
		rt = &acpSudoRuntime{acpRuntime: cfg.Runtime.(*acpRuntime)}
		cfg.Runtime = rt
	})
	e.share(t)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix it", "claude", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Working, SessionID: "sess-1"}); err != nil {
		t.Fatal(err)
	}
	sub := e.subscribe(t)
	_, waiting := startSudo(t, e.testEnv, t.Context(), run.ID, protocol.RunSudoParams{Argv: []string{"id"}, Dir: "/"})
	release, done := holdSudo(t, e.testEnv, rt, run.ID)
	replacing, resume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.rt.createHook = func() {
		once.Do(func() {
			close(replacing)
			<-resume
		})
	}
	limit, ok := agentstatus.FromClaudeHook([]byte(`{"session_id":"sess-1","hook_event_name":"StopFailure","error":"rate_limit","last_assistant_message":"You've hit your session limit · resets 3pm (UTC)"}`))
	if !ok {
		t.Fatal("the StopFailure hook was not mapped")
	}
	if err = e.sched.ReportAgentState(t.Context(), run.ID, limit); err != nil {
		t.Fatal(err)
	}
	<-replacing
	var last *events.RunInputPayload
	for drained := false; !drained; {
		select {
		case ev := <-sub.Events():
			if p, ok := ev.Payload.(events.RunInputPayload); ok && ev.RunID == run.ID {
				last = &p
			}
		case <-time.After(200 * time.Millisecond):
			drained = true
		}
	}
	close(resume)
	if last == nil || len(last.PendingInputs) != 0 {
		t.Fatalf("published while the move replaces the sandbox: %+v, want an empty set", last)
	}
	if got := <-waiting; refusal(t, got.err) != "the session moved to another account's sandbox, so this command's request was withdrawn" {
		t.Fatalf("waiting request = %+v", got)
	}
	e.assertMovedToOwner(t, run.ID, notes)
	release()
	got := sudoAfterHold(t, e.testEnv, rt, run.ID, done)
	if msg := refusal(t, got.err); msg != sudoRestarted || rt.ran.Load() != 0 {
		t.Fatalf("refusal = %q, %d commands ran; want %q and none", msg, rt.ran.Load(), sudoRestarted)
	}
}

// A command whose connection was accepted before an account move replaced
// the sandbox does not run in the replacement, not even while its setup
// script runs without asking anyone. One from the replacement does.
func TestASudoCommandFromBeforeAnAccountMoveDoesNotRun(t *testing.T) {
	t.Parallel()
	var rt *acpSudoRuntime
	e, _, notes := newFallbackEnv(t, func(cfg *Config) {
		delete(cfg.Harnesses, "claude")
		rt = &acpSudoRuntime{acpRuntime: cfg.Runtime.(*acpRuntime)}
		cfg.Runtime = rt
	})
	e.share(t)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix it", "claude", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.sched.ReportAgentState(t.Context(), run.ID, agentstatus.Report{State: agentstatus.Working, SessionID: "sess-1"}); err != nil {
		t.Fatal(err)
	}
	accepted := time.Now()
	limit, ok := agentstatus.FromClaudeHook([]byte(`{"session_id":"sess-1","hook_event_name":"StopFailure","error":"rate_limit","last_assistant_message":"You've hit your session limit · resets 3pm (UTC)"}`))
	if !ok {
		t.Fatal("the StopFailure hook was not mapped")
	}
	if err = e.sched.ReportAgentState(t.Context(), run.ID, limit); err != nil {
		t.Fatal(err)
	}
	e.assertMovedToOwner(t, run.ID, notes)
	rt.setup.Store(true)
	p := protocol.RunSudoParams{Argv: []string{"id"}, Dir: "/"}
	_, err = e.sched.Sudo(t.Context(), run.ID, accepted, p, nil, io.Discard, io.Discard)
	if err == nil || rt.ran.Load() != 0 {
		t.Fatalf("the earlier sandbox's command: Sudo = %v, %d commands ran; want a refusal and none", err, rt.ran.Load())
	}
	if msg := refusal(t, err); msg != sudoRestarted {
		t.Fatalf("refusal = %q, want %q", msg, sudoRestarted)
	}
	if _, err = e.sched.Sudo(t.Context(), run.ID, time.Now(), p, nil, io.Discard, io.Discard); err != nil || rt.ran.Load() != 1 {
		t.Fatalf("the replacement's command: Sudo = %v, %d commands ran; want it run", err, rt.ran.Load())
	}
}

// While a sleep probes whether the session is busy, and while a wake takes
// up a sandbox whose processes kept running, nothing stopped: a process
// there that asks is asked about as at any other time.
func TestASudoRequestWhileTheSandboxKeepsRunningIsAsked(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"falling asleep", "waking"} {
		e, rt, run := newSudoEnv(t)
		e.sched.mu.Lock()
		entry := e.sched.runs[run.ID]
		if state == "falling asleep" {
			entry.sleeping = true
		} else {
			entry.asleepSince = time.Now().UTC()
		}
		e.sched.mu.Unlock()
		done := make(chan sudoOutcome, 1)
		go func() {
			code, err := e.sched.Sudo(t.Context(), run.ID, time.Now(), protocol.RunSudoParams{Argv: []string{"id"}, Dir: "/"}, nil, io.Discard, io.Discard)
			done <- sudoOutcome{code: code, err: err}
		}()
		var request domain.RunInputRequest
		waitFor(t, "the sudo command to ask or end", func() bool {
			if inputs := e.sched.PendingInputs(run.ID); len(inputs) == 1 {
				request = inputs[0]
				return true
			}
			return len(done) != 0
		})
		if request.ID == "" {
			t.Fatalf("%s: Sudo ended without asking anyone: %v", state, (<-done).err)
		}
		e.sched.mu.Lock()
		entry.sleeping, entry.asleepSince = false, time.Time{}
		e.sched.mu.Unlock()
		if err := e.sched.DecideSudo(t.Context(), run.ID, request.ID, true, e.member.ID); err != nil {
			t.Fatal(err)
		}
		if got := <-done; got.err != nil || len(rt.ran()) != 1 {
			t.Fatalf("%s: Sudo = %+v, %d commands ran; want it run", state, got, len(rt.ran()))
		}
	}
}

func newSudoSleepEnv(t *testing.T) (*testEnv, *acpSudoRuntime, *domain.Run) {
	t.Helper()
	var rt *acpSudoRuntime
	e, _ := newACPEnv(t, func(cfg *Config) {
		cfg.RunSleepAfter = time.Nanosecond
		cfg.sleepAnyAgent = true
		rt = &acpSudoRuntime{acpRuntime: cfg.Runtime.(*acpRuntime)}
		cfg.Runtime = rt
	})
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	return e, rt, run
}

// A sleep whose stop failed left the sandbox's processes running, so a
// request one of them raised as the stop began still waits.
func TestASudoRequestOutlivesASleepWhoseStopFailed(t *testing.T) {
	t.Parallel()
	e, rt, run := newSudoSleepEnv(t)
	var request domain.RunInputRequest
	var done <-chan sudoOutcome
	var once sync.Once
	e.rt.stopErr = errors.New("docker: inspect the container: connection refused")
	e.rt.stopHook = func() {
		once.Do(func() {
			request, done = startSudo(t, e, t.Context(), run.ID, protocol.RunSudoParams{Argv: []string{"id"}, Dir: "/"})
		})
	}
	e.sleepRun(t, run.ID)
	e.rt.stopErr, e.rt.stopHook = nil, nil
	select {
	case got := <-done:
		t.Fatalf("after a sleep whose stop failed: Sudo = %d, %v, pending %+v; want its request still waiting", got.code, got.err, e.sched.PendingInputs(run.ID))
	default:
	}
	if err := e.sched.DecideSudo(t.Context(), run.ID, request.ID, true, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if got := <-done; got.err != nil || rt.ran.Load() != 1 {
		t.Fatalf("Sudo = %+v, %d commands ran; want it run", got, rt.ran.Load())
	}
}

// A wake whose reattach fails stops the sandbox it started, so a request
// raised from that sandbox is withdrawn.
func TestASudoRequestFromAWakeWhoseReattachFailedIsWithdrawn(t *testing.T) {
	t.Parallel()
	e, rt, run := newSudoSleepEnv(t)
	e.sleepRun(t, run.ID)
	done := make(chan sudoOutcome, 1)
	var once sync.Once
	e.rt.mu.Lock()
	e.rt.attachHook = func(context.Context, runtime.ID) (runtime.Attachment, error) {
		once.Do(func() {
			go func() {
				code, err := e.sched.Sudo(t.Context(), run.ID, time.Now(), protocol.RunSudoParams{Argv: []string{"id"}, Dir: "/"}, nil, io.Discard, io.Discard)
				done <- sudoOutcome{code: code, err: err}
			}()
			for deadline := time.Now().Add(waitTimeout); len(e.sched.PendingInputs(run.ID)) == 0 && time.Now().Before(deadline); {
				time.Sleep(time.Millisecond)
			}
		})
		return nil, errors.New("fake runtime: attach refused")
	}
	e.rt.mu.Unlock()
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "wake"}, false, nil); err == nil {
		t.Fatal("the wake did not fail")
	}
	select {
	case got := <-done:
		if msg := refusal(t, got.err); msg != sudoRestarted || rt.ran.Load() != 0 {
			t.Fatalf("refusal = %q, %d commands ran; want %q and none", msg, rt.ran.Load(), sudoRestarted)
		}
	case <-time.After(waitTimeout):
		t.Fatalf("after the failed wake stopped the sandbox: pending = %+v; want the request withdrawn", e.sched.PendingInputs(run.ID))
	}
	if inputs := e.sched.PendingInputs(run.ID); len(inputs) != 0 {
		t.Fatalf("pending = %+v, want none", inputs)
	}
}

// saveSudoRuntime is a saving runtime that counts the sudo commands it runs.
type saveSudoRuntime struct {
	*saveRuntime
	ran atomic.Int32
}

func (r *saveSudoRuntime) SettingUp(runtime.ID) bool { return false }

func (r *saveSudoRuntime) ExecAttached(context.Context, runtime.ID, runtime.AttachedExec) (int, error) {
	r.ran.Add(1)
	return 0, nil
}

// A disk reclaim that drops a sleeping VM's saved state ends the processes
// the save kept, so their request is withdrawn before the next wake.
func TestASudoRequestIsWithdrawnWhenADiskReclaimDropsTheSavedState(t *testing.T) {
	t.Parallel()
	var rt *saveSudoRuntime
	e, _, _ := newSaveEnv(t, true, func(cfg *Config) {
		rt = &saveSudoRuntime{saveRuntime: cfg.Runtime.(*saveRuntime)}
		cfg.Runtime = rt
	})
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	request, done := startSudo(t, e, t.Context(), run.ID, protocol.RunSudoParams{Argv: []string{"id"}, Dir: "/"})
	saved := e.sched.savedByAge()
	if len(saved) != 1 {
		t.Fatalf("saved sessions = %d, want 1", len(saved))
	}
	waitFor(t, "the saved state dropped", func() bool {
		note, err := e.sched.dropSavedState(t.Context(), saved[0])
		if err != nil {
			t.Fatal(err)
		}
		return note != ""
	})
	err := e.sched.DecideSudo(t.Context(), run.ID, request.ID, true, e.member.ID)
	got := <-done
	if !errors.Is(err, ErrSudoNotPending) || rt.ran.Load() != 0 {
		t.Fatalf("after the saved state was dropped: decision = %v, Sudo = %+v, %d commands ran; want no request and nothing run", err, got, rt.ran.Load())
	}
	if msg := refusal(t, got.err); msg != sudoRestarted {
		t.Fatalf("refusal = %q, want %q", msg, sudoRestarted)
	}
}

// A decision sent while the close pauses the agent would take the request
// the Relaunch shows.
func TestASudoDecisionDuringTheCloseIsRefused(t *testing.T) {
	t.Parallel()
	e, rt, run := newSudoEnv(t)
	request, done := startSudo(t, e, t.Context(), run.ID, protocol.RunSudoParams{Argv: []string{"apt-get", "install", "-y", "jq"}, Dir: "/"})
	pausing, release := make(chan struct{}), make(chan struct{})
	rt.pauseHook = func() {
		close(pausing)
		<-release
	}
	closed := make(chan error, 1)
	go func() { closed <- e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged) }()
	<-pausing
	err := e.sched.DecideSudo(t.Context(), run.ID, request.ID, true, e.member.ID)
	close(release)
	if got := refusal(t, err); got != "session "+string(run.ID)+" is closing, so its sudo request cannot be answered" {
		t.Fatalf("decision during the close = %q", got)
	}
	if err = <-closed; err != nil {
		t.Fatal(err)
	}
	if _, err = e.sched.Relaunch(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if err = e.sched.DecideSudo(t.Context(), run.ID, request.ID, true, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if got := <-done; got.err != nil || got.code != 7 || len(rt.ran()) != 1 {
		t.Fatalf("Sudo after the relaunch = %+v, execs %+v", got, rt.ran())
	}
}

func TestASudoDecisionDuringADeleteIsRefused(t *testing.T) {
	t.Parallel()
	e, rt, run := newSudoEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	request, done := startSudo(t, e, ctx, run.ID, protocol.RunSudoParams{Argv: []string{"apt-get", "install", "-y", "jq"}, Dir: "/"})
	defer func() {
		cancel()
		<-done
	}()
	stopping, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	rt.stopHook = func() {
		once.Do(func() { close(stopping) })
		<-release
	}
	deleted := make(chan error, 1)
	go func() { deleted <- e.sched.DeleteRun(t.Context(), run.ID, e.member.ID) }()
	<-stopping
	err := e.sched.DecideSudo(t.Context(), run.ID, request.ID, true, e.member.ID)
	close(release)
	if got := refusal(t, err); got != "session "+string(run.ID)+" is being stopped, so its sudo request cannot be answered" {
		t.Fatalf("decision during the delete = %q", got)
	}
	if err = <-deleted; err != nil {
		t.Fatal(err)
	}
	if len(rt.ran()) != 0 {
		t.Fatalf("execs = %+v, want none in the deleted session", rt.ran())
	}
}

// A headless session cannot be relaunched, so the refusal must not offer it.
func TestAHeadlessCloseRefusesWithoutOfferingARelaunch(t *testing.T) {
	t.Parallel()
	e, rt := newSudoRuntimeEnv(t, nil)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "install jq", "fake", domain.LaunchHeadless)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	request, done := startSudo(t, e, ctx, run.ID, protocol.RunSudoParams{Argv: []string{"apt-get", "install", "-y", "jq"}, Dir: "/"})
	defer func() {
		cancel()
		<-done
	}()
	stopping, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	rt.stopHook = func() {
		once.Do(func() { close(stopping) })
		<-release
	}
	closed := make(chan error, 1)
	go func() { closed <- e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged) }()
	<-stopping
	err = e.sched.DecideSudo(t.Context(), run.ID, request.ID, true, e.member.ID)
	close(release)
	if got := refusal(t, err); got != "session "+string(run.ID)+" is closed, so its sudo request cannot be answered" {
		t.Fatalf("decision during the headless close = %q", got)
	}
	if err = <-closed; err != nil {
		t.Fatal(err)
	}
	if _, err = e.sched.Relaunch(t.Context(), run.ID, e.member.ID); err == nil {
		t.Fatal("Relaunch of the headless session succeeded")
	}
}

// After a restart the sudo request is gone from memory, but the last
// run.input still shows it.
func TestClosingARecoveredSessionClearsItsSudoRequestFromRunInput(t *testing.T) {
	t.Parallel()
	e, rt, run := newSudoEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	_, done := startSudo(t, e, ctx, run.ID, protocol.RunSudoParams{Argv: []string{"apt-get", "install", "-y", "jq"}, Dir: "/"})
	defer func() {
		cancel()
		<-done
	}()
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	pty := newFakePTY()
	pty.logDir = e.pty.logDir
	next := e.newScheduler(t, rt, pty)
	startScheduler(t, next)
	select {
	case <-next.RecoveryReady():
	case <-time.After(waitTimeout):
		t.Fatal("recovery did not finish")
	}
	sub, err := e.bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Run: run.ID, Types: []events.Type{events.TypeRunInput}}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sub.Close() }()
	if err = next.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-sub.Events():
		if p, ok := ev.Payload.(events.RunInputPayload); !ok || len(p.PendingInputs) != 0 {
			t.Fatalf("the close published %+v, want no request", ev.Payload)
		}
	case <-time.After(waitTimeout):
		t.Fatal("the close published no run.input")
	}
}

// cancelOnClearBus ends the close's caller just before the empty run.input,
// after the terminal row, and fails a publish on an ended context as the
// event log's write does.
type cancelOnClearBus struct {
	events.Bus
	cancel atomic.Pointer[context.CancelFunc]
}

func (b *cancelOnClearBus) Publish(ctx context.Context, ev events.Event) (events.Event, error) {
	if p, ok := ev.Payload.(events.RunInputPayload); ok && len(p.PendingInputs) == 0 {
		if cancel := b.cancel.Load(); cancel != nil {
			(*cancel)()
		}
	}
	if err := ctx.Err(); err != nil {
		return events.Event{}, err
	}
	return b.Bus.Publish(ctx, ev)
}

func TestACloseWhoseCallerLeavesStillClearsRunInput(t *testing.T) {
	t.Parallel()
	bus := &cancelOnClearBus{}
	e, _ := newSudoRuntimeEnv(t, func(cfg *Config) {
		bus.Bus = cfg.Bus
		cfg.Bus = bus
	})
	run, _ := e.launchFake(t, "install jq")
	sudoCtx, cancelSudo := context.WithCancel(t.Context())
	_, done := startSudo(t, e, sudoCtx, run.ID, protocol.RunSudoParams{Argv: []string{"apt-get", "install", "-y", "jq"}, Dir: "/"})
	defer func() {
		cancelSudo()
		<-done
	}()
	sub, err := e.bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Run: run.ID, Types: []events.Type{events.TypeRunInput}}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sub.Close() }()
	ctx, cancel := context.WithCancel(t.Context())
	bus.cancel.Store(&cancel)
	_ = e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunMerged)
	select {
	case ev := <-sub.Events():
		if p, ok := ev.Payload.(events.RunInputPayload); !ok || len(p.PendingInputs) != 0 {
			t.Fatalf("the close published %+v, want no request", ev.Payload)
		}
	case <-time.After(waitTimeout):
		t.Fatal("the close published no run.input")
	}
}

// A Delete whose stop fails leaves the session live with killRequested set,
// and its sudo requests can still be answered.
func TestASudoDecisionAfterAFailedDeleteIsAccepted(t *testing.T) {
	t.Parallel()
	e, rt, run := newSudoEnv(t)
	request, done := startSudo(t, e, t.Context(), run.ID, protocol.RunSudoParams{Argv: []string{"apt-get", "install", "-y", "jq"}, Dir: "/"})
	rt.stopErr = errors.New("docker: stop failed")
	if err := e.sched.DeleteRun(t.Context(), run.ID, e.member.ID); err == nil {
		t.Fatal("DeleteRun succeeded with a failing stop")
	}
	rt.stopErr = nil
	if err := e.sched.DecideSudo(t.Context(), run.ID, request.ID, true, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if got := <-done; got.err != nil || got.code != 7 || len(rt.ran()) != 1 {
		t.Fatalf("Sudo after the failed delete = %+v, execs %+v", got, rt.ran())
	}
}

// A revoke that stops a run no other account can take sets neither closing
// nor stopping, only finalizing.
func TestASudoDecisionDuringARevokeStopIsRefused(t *testing.T) {
	t.Parallel()
	var rt *sudoRuntime
	e := newShareEnv(t, func(cfg *Config) {
		rt = &sudoRuntime{fakeRuntime: cfg.Runtime.(*fakeRuntime)}
		cfg.Runtime = rt
	})
	e.share(t)
	writeHomeFiles(t, e.ownerHome, ".claude/.credentials.json")
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.owner.ID, "install jq", "claude", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	request, done := startSudo(t, e.testEnv, ctx, run.ID, protocol.RunSudoParams{Argv: []string{"apt-get", "install", "-y", "jq"}, Dir: "/"})
	defer func() {
		cancel()
		<-done
	}()
	stopping, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	rt.stopHook = func() {
		once.Do(func() { close(stopping) })
		<-release
	}
	if _, err = e.db.RevokeAccountShare(t.Context(), e.owner.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	e.sched.recoveryReadyOnce.Do(func() { close(e.sched.recoveryReady) })
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
	revoked := make(chan struct{})
	go func() {
		e.sched.leaveRevokedAccount(entry)
		close(revoked)
	}()
	<-stopping
	err = e.sched.DecideSudo(t.Context(), run.ID, request.ID, true, e.member.ID)
	close(release)
	<-revoked
	if got := refusal(t, err); got != "session "+string(run.ID)+" is being stopped, so its sudo request cannot be answered" {
		t.Fatalf("decision during the revoke = %q", got)
	}
	if got := e.waitStoreStatus(t, run.ID, domain.RunFailed); !strings.HasPrefix(got.Reason, "account share revoked: ") {
		t.Fatalf("reason = %q, want the revoke's", got.Reason)
	}
	if len(rt.ran()) != 0 {
		t.Fatalf("execs = %+v, want none in the revoked session", rt.ran())
	}
}
