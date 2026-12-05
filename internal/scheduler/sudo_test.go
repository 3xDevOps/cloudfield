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
		code, err := e.sched.Sudo(ctx, run, p, []byte("piped input"), &out, io.Discard)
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
	if _, err := e.sched.Sudo(t.Context(), run.ID, p, nil, io.Discard, io.Discard); refusal(t, err) != "a person must allow this command; -n cannot wait for one" {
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
	code, err := e.sched.Sudo(t.Context(), run.ID, protocol.RunSudoParams{Argv: []string{"apt-get", "update"}, Dir: "/", NonInteractive: true}, nil, &out, io.Discard)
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
	_, err := e.sched.Sudo(t.Context(), isolated.ID, protocol.RunSudoParams{Argv: []string{"id"}, Dir: "/"}, nil, io.Discard, io.Discard)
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
	ran atomic.Int32
}

func (r *acpSudoRuntime) SettingUp(runtime.ID) bool { return false }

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
