package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

func TestIdleSince(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)
	if _, ok := idleSince(idleFacts{busy: "working", active: []time.Time{base}}); ok {
		t.Fatal("a busy run counted as idle")
	}
	last, ok := idleSince(idleFacts{active: []time.Time{base, base.Add(time.Minute), {}, base.Add(-time.Hour)}})
	if !ok || !last.Equal(base.Add(time.Minute)) {
		t.Fatalf("idleSince = %v, %v; want the latest activity", last, ok)
	}
}

func TestLiveFactsKeepWaitingRunsAwake(t *testing.T) {
	t.Parallel()
	s := &Scheduler{}
	for name, e := range map[string]*supervised{
		"pending input":  {status: domain.RunNeedsAttention, pendingInputs: []domain.RunInputRequest{{ID: "q1"}}},
		"in flight":      {status: domain.RunRunning, awake: 1},
		"working":        {status: domain.RunRunning, activity: domain.ActivityWorking},
		"process wait":   {status: domain.RunNeedsAttention, activity: domain.ActivityWaitingTools},
		"member paused":  {status: domain.RunRunning, paused: true},
		"mode switching": {status: domain.RunRunning, switching: domain.LaunchTUI},
		"ended":          {status: domain.RunCompleted},
	} {
		if s.liveFactsLocked(e).busy == "" {
			t.Errorf("%s: counted as idle", name)
		}
	}
	answered := &supervised{status: domain.RunNeedsAttention, activity: domain.ActivityNeedsYou}
	if busy := s.liveFactsLocked(answered).busy; busy != "" {
		t.Errorf("a run waiting for a person stays awake: %s", busy)
	}
}

func newSleepEnv(t *testing.T) (*testEnv, *acpRuntime) {
	t.Helper()
	return newACPEnv(t, func(cfg *Config) {
		cfg.RunSleepAfter = time.Nanosecond
		cfg.sleepAnyAgent = true
	})
}

// sleepRun runs the sleep sweep until run is asleep.
func (e *testEnv) sleepRun(t *testing.T, run domain.RunID) {
	t.Helper()
	waitFor(t, "the session asleep", func() bool {
		e.sched.sleepIdle(t.Context())
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		entry := e.sched.runs[run]
		return entry != nil && !entry.asleepSince.IsZero() && !entry.sleeping
	})
}

// closeFrozen closes run with the close's stop failing: its container stays
// frozen, and the run stays awake for the sleep sweep to stop.
func (e *testEnv) closeFrozen(t *testing.T, run domain.RunID) {
	t.Helper()
	e.rt.stopErr = errors.New("docker: stop timed out")
	err := e.sched.CloseRun(t.Context(), run, e.member.ID, domain.RunMerged)
	e.rt.stopErr = nil
	if err != nil {
		t.Fatal(err)
	}
	if state := e.sched.Sleep(run); state.AsleepSince != nil || containerState(e.container(t, run)) != "paused" {
		t.Fatalf("a closed session whose stop failed is %+v in a %s container, want awake and frozen", state, containerState(e.container(t, run)))
	}
}

// restartACP closes the scheduler and starts another over the same state,
// store and runtime, as a server restart does.
func (e *testEnv) restartACP(t *testing.T) *Scheduler {
	t.Helper()
	return e.restartAfter(t, func() {})
}

// restartAfter is restartACP with down run while no server does.
func (e *testEnv) restartAfter(t *testing.T, down func()) *Scheduler {
	t.Helper()
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	down()
	return e.startNextACP(t)
}

// startNextACP starts the scheduler a server restart starts, once the one
// before it is closed.
func (e *testEnv) startNextACP(t *testing.T) *Scheduler {
	t.Helper()
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	s2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	startScheduler(t, s2)
	<-s2.RecoveryReady()
	return s2
}

// awaitStartupSweep returns a wait for the end of the first cache sweep of
// the next scheduler started from e.cfg. The sweep holds each member's cache
// lock in turn, and a launch that finds it held leaves or misses the spare.
func (e *testEnv) awaitStartupSweep(t *testing.T) func() {
	swept := make(chan struct{})
	e.cfg.cachesSwept = sync.OnceFunc(func() { close(swept) })
	return func() {
		t.Helper()
		select {
		case <-swept:
		case <-time.After(waitTimeout):
			t.Fatal("the next server's first cache sweep did not end")
		}
	}
}

func (e *testEnv) container(t *testing.T, run domain.RunID) *fakeContainer {
	t.Helper()
	c := e.rt.byName(string(run))
	if c == nil {
		t.Fatalf("the container of %s is gone", run)
	}
	return c
}

func containerState(c *fakeContainer) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

func TestEnhancedRunSleepsAndAPromptWakesIt(t *testing.T) {
	t.Parallel()
	e, rt := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	stored, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	conversation := stored.HarnessSessionID

	e.sleepRun(t, run.ID)
	c := e.container(t, run.ID)
	if state := containerState(c); state != "stopped" {
		t.Fatalf("an asleep session's container is %s, want stopped", state)
	}
	waitFor(t, "the agent stopped", rt.all()[0].exited)
	if e.sched.Paused(run.ID) {
		t.Fatal("an asleep session reads as paused")
	}
	time.Sleep(50 * time.Millisecond)
	if got, _ := e.db.GetRun(t.Context(), run.ID); got.Status.Terminal() {
		t.Fatalf("the sleep's container exit finished the session: %s", got.Status)
	}

	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "after sleep"}, false, nil); err != nil {
		t.Fatalf("a prompt to a sleeping session: %v", err)
	}
	if e.sched.Sleep(run.ID).AsleepSince != nil || containerState(c) != "running" {
		t.Fatal("the prompt did not wake the session")
	}
	execs := rt.all()
	if methods := execs[len(execs)-1].agent.Methods(); !slices.Contains(methods, acp.AgentMethodSessionResume) || slices.Contains(methods, acp.AgentMethodSessionNew) {
		t.Fatalf("woke with %v, want session/resume", methods)
	}
	waitItems(t, e.sched, run.ID, "a turn after the wake", turnEnded("end_turn", 2))
	if got, _ := e.db.GetRun(t.Context(), run.ID); got.HarnessSessionID != conversation {
		t.Fatalf("woke into conversation %q, want %q", got.HarnessSessionID, conversation)
	}
}

func TestSleepWaitsForAQuestion(t *testing.T) {
	t.Parallel()
	e, _ := newSleepEnv(t)
	run := e.launchACP(t, acpmock.PromptAskPermission)
	waitFor(t, "permission request", func() bool { return len(e.sched.PendingInputs(run.ID)) == 1 })
	e.sched.sleepIdle(t.Context())
	time.Sleep(50 * time.Millisecond)
	if e.sched.Sleep(run.ID).AsleepSince != nil {
		t.Fatal("a session with an open question fell asleep")
	}
}

func TestConcurrentWakesStartTheContainerOnce(t *testing.T) {
	t.Parallel()
	e, _ := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	var starts int
	var mu sync.Mutex
	e.rt.startHook = func(*fakeContainer) {
		mu.Lock()
		starts++
		mu.Unlock()
	}
	var wg sync.WaitGroup
	errs := make([]error, 3)
	for i := range errs {
		wg.Go(func() {
			if i == 2 {
				errs[i] = e.sched.WakeRun(t.Context(), run.ID, e.member.ID)
				return
			}
			_, errs[i] = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "wake"}, false, nil)
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("wake %d: %v", i, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if starts != 1 {
		t.Fatalf("three wakes started the container %d times, want once", starts)
	}
	waitItems(t, e.sched, run.ID, "both prompts answered", turnEnded("end_turn", 3))
}

func TestFailedWakeReturnsItsErrorAndKeepsTheRunAsleep(t *testing.T) {
	t.Parallel()
	e, _ := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	e.rt.startErr = errors.New("no space left on device")
	attempted := time.Now()
	_, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "wake"}, false, nil)
	if err == nil || !strings.Contains(err.Error(), "no space left on device") || !errors.Is(err, domain.ErrPromptNotSent) {
		t.Fatalf("Inject = %v, want the start's error and the prompt not sent", err)
	}
	state := e.sched.Sleep(run.ID)
	if state.AsleepSince == nil || !strings.Contains(state.WakeError, "no space left on device") {
		t.Fatalf("sleep state after a failed wake = %+v", state)
	}
	first := state.WakeErrorSince
	if first == nil || first.Before(attempted) {
		t.Fatalf("wakes fail since %v, want the time of the first failed wake, after %v", first, attempted)
	}
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "wake"}, false, nil); err == nil {
		t.Fatal("the second wake did not fail")
	}
	if since := e.sched.Sleep(run.ID).WakeErrorSince; since == nil || !since.Equal(*first) {
		t.Fatalf("wakes fail since %v after a second failure, want the first failure's %v", since, first)
	}
	e.rt.startErr = nil
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "wake"}, false, nil); err != nil {
		t.Fatalf("the next prompt: %v", err)
	}
	if state := e.sched.Sleep(run.ID); state.AsleepSince != nil || state.WakeError != "" {
		t.Fatalf("sleep state after a wake = %+v", state)
	}
	e.sleepRun(t, run.ID)
	e.rt.startErr = errors.New("no space left on device")
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "wake"}, false, nil); err == nil {
		t.Fatal("the wake of the second sleep did not fail")
	}
	if since := e.sched.Sleep(run.ID).WakeErrorSince; since == nil || !since.After(*first) {
		t.Fatalf("wakes fail since %v after a wake succeeded in between, want later than %v", since, first)
	}
}

// A wake logs its steps, then each part of taking up the saved VM's agent
// again. A failed wake puts its steps on its failure line, at INFO only for
// the first failure since an owed wake is retried without a bound, and each
// counts the wakes tried since the session fell asleep.
func TestAWakeLogsItsStepsAndAFailedOneOnItsFailureLine(t *testing.T) {
	e, _, sr := newSaveEnv(t, false)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	logs := captureLog(t)
	sr.saveMu.Lock()
	sr.restoreErr = errors.New("restore: monitor exited")
	sr.saveMu.Unlock()
	for range 2 {
		if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "wake"}, false, nil); err == nil {
			t.Fatal("the wake did not fail")
		}
	}
	sr.saveMu.Lock()
	sr.restoreErr = nil
	sr.saveMu.Unlock()
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "wake"}, false, nil); err != nil {
		t.Fatalf("the wake after the failures: %v", err)
	}
	for i, failed := range []struct{ msg, level string }{
		{"scheduler: a wake of a sleeping session failed; later failures log at debug until one succeeds", "INFO"},
		{"scheduler: wake a sleeping session", "DEBUG"},
	} {
		lines := logs.of(failed.msg, run.ID)
		if len(lines) != 1 || !strings.Contains(lines[0], " level="+failed.level+" ") || !strings.Contains(lines[0], fmt.Sprintf(" attempt=%d ", i+1)) ||
			!strings.Contains(lines[0], "monitor exited") || !strings.Contains(lines[0], " admission_ms=") {
			t.Errorf("failed wake %d logged %q as %q, want one line at %s with its attempt, error and steps", i+1, lines, failed.msg, failed.level)
		}
	}
	lines := logs.of("scheduler: wake steps", run.ID)
	if len(lines) != 1 {
		t.Fatalf("three wakes, two of them failed, logged %d steps lines: %q", len(lines), lines)
	}
	at := 0
	for _, want := range []string{" attempt=3 ", " admission_ms=", " reattach_ms=", " vm_resume_ms=", " attach_ms=", " agent_prep_ms=",
		" keeper_recover_ms=", " bridge_ms=", " adopt_ms=", " diff_watch_ms=", " terminals_ms=", " terminals=0"} {
		i := strings.Index(lines[0][at:], want)
		if i < 0 {
			t.Fatalf("the wake logged %q, which lacks %q after what comes before it", lines[0], want)
		}
		at += i
	}
	if strings.Contains(lines[0], " error=") {
		t.Errorf("the wake that succeeded logged an error: %q", lines[0])
	}
}

// logLines is the server's log as text, for a test that reads it.
type logLines struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func captureLog(t *testing.T) *logLines {
	l := &logLines{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(l, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return l
}

func (l *logLines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

// of is the lines logged as msg for run, oldest first.
func (l *logLines) of(msg string, run domain.RunID) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var lines []string
	for line := range strings.Lines(l.buf.String()) {
		if strings.Contains(line, fmt.Sprintf(" msg=%q ", msg)) && strings.Contains(line, " run="+string(run)+" ") {
			lines = append(lines, line)
		}
	}
	return lines
}

// When wakes began to fail is not kept across a server restart, and a later
// failure does not date them from the restart, also when the shutdown cut a
// wake short.
func TestAWakeFailingSinceBeforeARestartClaimsNoTime(t *testing.T) {
	t.Parallel()
	e, _ := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	e.rt.startErr = errors.New("no space left on device")
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "wake"}, false, nil); err == nil {
		t.Fatal("the wake did not fail")
	}
	// The count of failed wakes after it is this server process's.
	failed, _, _ := strings.Cut(e.sched.Sleep(run.ID).WakeError, ". Failed wakes in a row")
	e.sched.mu.Lock()
	e.sched.superCancel()
	e.sched.mu.Unlock()
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "wake"}, false, nil); err == nil {
		t.Fatal("the wake during the shutdown did not fail")
	}
	s2 := e.restartACP(t)
	for _, when := range []string{"after the restart", "after the next failed wake"} {
		if state := s2.Sleep(run.ID); !strings.HasPrefix(state.WakeError, failed) || state.WakeErrorSince != nil {
			t.Fatalf("sleep state %s = %+v, want the failed wake's error %q and no time", when, state, failed)
		}
		if _, err := s2.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "wake"}, false, nil); err == nil || !strings.Contains(err.Error(), "no space left on device") {
			t.Fatalf("the wake after the restart = %v, want the start's error", err)
		}
	}
}

// A sleep dates from when it began: a delivery during its probe waits for a
// wake.
func TestASleepDatesFromBeforeItsProbe(t *testing.T) {
	t.Parallel()
	e, _ := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	var mu sync.Mutex
	var probed time.Time
	e.onForegroundProbe(func() (string, error) {
		mu.Lock()
		defer mu.Unlock()
		probed = time.Now()
		return "", nil
	})
	e.sleepRun(t, run.ID)
	mu.Lock()
	defer mu.Unlock()
	if since := e.sched.Sleep(run.ID).AsleepSince; since == nil || !since.Before(probed) {
		t.Fatalf("asleep since %v, want before the sleep's probe at %v", since, probed)
	}
}

// A wake that cannot be recorded leaves the session asleep since its sleep
// began, not since the wake.
func TestAWakeThatCannotBeRecordedKeepsWhenTheSleepBegan(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root writes to a directory whatever its mode")
	}
	e, _ := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	slept := e.sched.Sleep(run.ID).AsleepSince
	if err := os.Chmod(e.cfg.StateDir, 0o500); err != nil {
		t.Fatal(err)
	}
	_, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "wake"}, false, nil)
	if cerr := os.Chmod(e.cfg.StateDir, 0o700); cerr != nil {
		t.Fatal(cerr)
	}
	if err == nil || !strings.Contains(err.Error(), "record the wake") {
		t.Fatalf("Inject = %v, want the wake's record to fail", err)
	}
	if since := e.sched.Sleep(run.ID).AsleepSince; since == nil || !since.Equal(*slept) {
		t.Fatalf("asleep since %v after the failed wake, want the sleep's %v", since, slept)
	}
	page, err := e.sched.ACPHistory(run.ID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if noticed("Woke from sleep", "")(page.Items) {
		t.Fatal("a wake that failed posted the wake's notice")
	}
}

// A wake waits for the session's other operation only as long as the wake
// itself may take, which a shutdown ends at once.
func TestAWakeGivesUpWaitingForTheSessionsOtherOperation(t *testing.T) {
	t.Parallel()
	e, _ := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()

	entry.lifecycleMu.Lock()
	woke := make(chan error, 1)
	go func() { woke <- e.sched.WakeRun(t.Context(), run.ID, e.member.ID) }()
	waitFor(t, "the wake to start", func() bool { return e.sched.Sleep(run.ID).Waking })
	closed := make(chan error, 1)
	go func() { closed <- e.sched.Close() }()
	select {
	case err := <-woke:
		if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), string(run.ID)) {
			t.Errorf("the wake = %v, want the shutdown's error naming session %s", err, run.ID)
		}
	case <-time.After(10 * time.Second):
		t.Error("the wake still waited for the session's other operation after the shutdown")
	}
	entry.lifecycleMu.Unlock()
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if state := e.sched.Sleep(run.ID); state.AsleepSince == nil || state.Waking || state.WakeError != "" {
		t.Fatalf("sleep state after the wake gave up = %+v, want asleep with no failed wake", state)
	}
}

func TestSleepingRunSurvivesARestart(t *testing.T) {
	t.Parallel()
	e, rt := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	s2 := e.restartACP(t)
	if s2.Sleep(run.ID).AsleepSince == nil {
		t.Fatal("the restart lost the session's sleep")
	}
	time.Sleep(50 * time.Millisecond)
	if got, _ := e.db.GetRun(t.Context(), run.ID); got.Status.Terminal() {
		t.Fatalf("the restart finished a sleeping session: %s", got.Status)
	}
	c := e.container(t, run.ID)
	if state := containerState(c); state != "stopped" {
		t.Fatalf("container is %s after the restart, want stopped", state)
	}
	before := len(rt.all())
	if _, err := s2.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "after restart"}, false, nil); err != nil {
		t.Fatal(err)
	}
	if methods := rt.all()[before].agent.Methods(); !slices.Contains(methods, acp.AgentMethodSessionResume) {
		t.Fatalf("woke with %v, want session/resume", methods)
	}
	waitItems(t, s2, run.ID, "a turn after the restart", turnEnded("end_turn", 2))
}

// A closed session's container created for Enhanced stops at the close,
// whatever its agent, and is kept 30 days; Relaunch starts it, and an agent
// that cannot restore its conversation starts a new one. A Standard one,
// or one created for Standard and switched to Enhanced since, would run its
// task again on a start, so it stays frozen with its memory and is kept 7
// days.
func TestAClosedContainerStopsUnlessOnlyItsTaskCouldStartIt(t *testing.T) {
	t.Parallel()
	e := newSwitchEnv(t)
	rt := e.rt
	enhanced, switched := e.launchACP(t, "say pong"), e.launchACP(t, "say pong")
	for _, run := range []*domain.Run{enhanced, switched} {
		waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	}
	sc := e.container(t, switched.ID)
	sc.mu.Lock()
	delete(sc.spec.Env, coordtransport.EnhancedEnv)
	sc.mu.Unlock()
	standard := e.launch(t, "fix the flaky test", domain.LaunchTUI)
	c := e.container(t, standard.ID)
	waitFor(t, "the Standard container running", func() bool { return containerState(c) == "running" })
	forgetConversations(rt)
	for _, run := range []*domain.Run{enhanced, switched, standard} {
		if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
			t.Fatal(err)
		}
	}
	kept := func(run domain.RunID) time.Duration {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return time.Until(*e.sched.runs[run].retainedUntil).Round(time.Hour)
	}
	if state, days := containerState(e.container(t, enhanced.ID)), kept(enhanced.ID); state != "stopped" || days != DefaultRunContainerTTL {
		t.Fatalf("a closed Enhanced container is %s and kept %v, want stopped and kept 30 days", state, days)
	}
	for _, run := range []*domain.Run{switched, standard} {
		if state, days := containerState(e.container(t, run.ID)), kept(run.ID); state != "paused" || days != defaultFrozenTTL {
			t.Fatalf("a closed container created for Standard is %s and kept %v, want frozen and kept 7 days", state, days)
		}
	}
	if _, err := e.sched.Relaunch(t.Context(), enhanced.ID, e.member.ID); err != nil {
		t.Fatalf("Relaunch: %v", err)
	}
	execs := rt.all()
	if methods := execs[len(execs)-1].agent.Methods(); containerState(e.container(t, enhanced.ID)) != "running" || !slices.Contains(methods, acp.AgentMethodSessionNew) {
		t.Fatalf("the relaunched container is %s and its agent called %v, want running on session/new", containerState(e.container(t, enhanced.ID)), methods)
	}
	waitItems(t, e.sched, enhanced.ID, "the new conversation's notice", noticed("Started a new agent conversation", "could not be restored"))
	waitItems(t, e.sched, enhanced.ID, "the relaunch's notice", noticed("Relaunched", "restores its conversation if it can"))
}

// A close whose stop reports an error after the container stopped anyway,
// as one dockerd finishes after the request gave up, leaves the session
// asleep and relaunchable rather than taking the exit for the session's
// end.
func TestAClosedContainerThatStoppedDespiteAnErrorStaysRelaunchable(t *testing.T) {
	t.Parallel()
	e, _ := newACPEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	c := e.container(t, run.ID)
	e.rt.stopErr, e.rt.stopHook = errors.New("docker: context canceled"), func() { c.endProcess(137) }
	err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged)
	e.rt.stopErr, e.rt.stopHook = nil, nil
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if state := e.sched.Sleep(run.ID); state.AsleepSince == nil || e.rt.byName(string(run.ID)) == nil {
		t.Fatalf("the closed session is %+v, container kept %v; want it asleep with its container", state, e.rt.byName(string(run.ID)) != nil)
	}
	if _, err := e.sched.Relaunch(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Relaunch: %v", err)
	}
}

func TestClosedRunSleepsWithoutLosingItsContainer(t *testing.T) {
	t.Parallel()
	e, rt := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	e.sleepRun(t, run.ID)
	c := e.container(t, run.ID)
	time.Sleep(50 * time.Millisecond)
	if state := containerState(c); state != "stopped" {
		t.Fatalf("a sleeping closed session's container is %s, want stopped", state)
	}
	if e.rt.byName(string(run.ID)) == nil {
		t.Fatal("the retained container was destroyed when it stopped")
	}
	if err := e.sched.WakeRun(t.Context(), run.ID, e.member.ID); !errors.Is(err, ErrClosedAsleep) {
		t.Fatalf("WakeRun on a closed session = %v, want ErrClosedAsleep", err)
	}

	s2 := e.restartACP(t)
	if e.rt.byName(string(run.ID)) == nil || s2.Sleep(run.ID).AsleepSince == nil {
		t.Fatal("the restart lost the sleeping closed session's container")
	}
	before := len(rt.all())
	if _, err := s2.Relaunch(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Relaunch: %v", err)
	}
	if state := containerState(c); state != "running" {
		t.Fatalf("reopened container is %s, want running", state)
	}
	if methods := rt.all()[before].agent.Methods(); !slices.Contains(methods, acp.AgentMethodSessionResume) {
		t.Fatalf("reopened with %v, want session/resume", methods)
	}
	if _, err := s2.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "after reopen"}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitItems(t, s2, run.ID, "a turn after reopening", turnEnded("end_turn", 2))
}

func TestKillingASleepingRunFinishesIt(t *testing.T) {
	t.Parallel()
	e, _ := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	if err := e.sched.Kill(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the killed session finished", func() bool {
		got, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && got.Status == domain.RunAbandoned
	})
}

// A server that dies after recording a sleep and before stopping the
// container finds the run asleep at restart, and stops the container then.
func TestARestartFinishesAnInterruptedSleep(t *testing.T) {
	t.Parallel()
	e, _ := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
	if err := e.sched.markAsleep(entry, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	s2 := e.restartACP(t)
	if s2.Sleep(run.ID).AsleepSince == nil {
		t.Fatal("the restart lost the recorded sleep")
	}
	c := e.container(t, run.ID)
	waitFor(t, "the container stopped", func() bool { return containerState(c) == "stopped" })
	time.Sleep(50 * time.Millisecond)
	if got, _ := e.db.GetRun(t.Context(), run.ID); got.Status.Terminal() {
		t.Fatalf("the restart finished a session it found asleep: %s", got.Status)
	}
}

// A kill the server recorded for a sleeping run, and died before finishing,
// finishes at restart.
func TestARestartFinishesAKillRecordedWhileAsleep(t *testing.T) {
	t.Parallel()
	e, _ := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	entry.killRequested, entry.killActor = true, e.member.ID
	err := e.sched.writeSidecar(entry.sidecar())
	e.sched.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	e.restartACP(t)
	waitFor(t, "the killed session finished", func() bool {
		got, err := e.db.GetRun(t.Context(), run.ID)
		return err == nil && got.Status == domain.RunAbandoned
	})
}

// A closed run whose sleep was recorded but whose container was never
// stopped has it stopped at restart.
func TestARestartFinishesAnInterruptedClosedSleep(t *testing.T) {
	t.Parallel()
	e, _ := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.closeFrozen(t, run.ID)
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
	if err := e.sched.markAsleep(entry, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	s2 := e.restartACP(t)
	c := e.container(t, run.ID)
	waitFor(t, "the container stopped", func() bool { return containerState(c) == "stopped" })
	if s2.Sleep(run.ID).AsleepSince == nil {
		t.Fatal("the restart lost the closed session's sleep")
	}
}

// An Enhanced run whose container was created for Standard, and switched
// since, would rerun its launch command on start, so it stays awake.
func TestASwitchedRunStaysAwake(t *testing.T) {
	t.Parallel()
	e, _ := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	c := e.container(t, run.ID)
	c.mu.Lock()
	delete(c.spec.Env, coordtransport.EnhancedEnv)
	c.mu.Unlock()
	e.sched.sleepIdle(t.Context())
	time.Sleep(50 * time.Millisecond)
	if e.sched.Sleep(run.ID).AsleepSince != nil || containerState(c) != "running" {
		t.Fatal("a run whose container was created for Standard fell asleep")
	}
}

// Recovery that adopted a sleeping closed run does not stop the container
// a Relaunch started first.
func TestRecoveryKeepsAReopenedContainerRunning(t *testing.T) {
	t.Parallel()
	e, _ := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	e.sleepRun(t, run.ID)
	s2 := e.restartACP(t)
	s2.mu.Lock()
	adopted := s2.runs[run.ID]
	s2.mu.Unlock()
	if _, err := s2.Relaunch(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Relaunch: %v", err)
	}
	s2.stopRecoveredAsleep(t.Context(), adopted)
	if state := containerState(e.container(t, run.ID)); state != "running" {
		t.Fatalf("reopened container is %s after recovery's stop, want running", state)
	}
}

// stayAwake runs the sleep sweep and fails if run falls asleep.
func (e *testEnv) stayAwake(t *testing.T, run domain.RunID, why string) {
	t.Helper()
	for range 3 {
		e.sched.sleepIdle(t.Context())
		time.Sleep(30 * time.Millisecond)
	}
	if e.sched.Sleep(run).AsleepSince != nil {
		t.Fatalf("a session fell asleep while %s", why)
	}
}

func (e *testEnv) onForegroundProbe(answer func() (string, error)) {
	e.rt.mu.Lock()
	defer e.rt.mu.Unlock()
	e.rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		if !slices.Contains(argv, foregroundJobScript) {
			return 0, "", nil
		}
		stdout, err := answer()
		return 0, stdout, err
	}
}

func TestACommandInATerminalsForegroundKeepsTheSessionAwake(t *testing.T) {
	t.Parallel()
	e, _ := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.onForegroundProbe(func() (string, error) { return "vim", nil })
	e.stayAwake(t, run.ID, "vim ran in a shell tab")
	e.onForegroundProbe(func() (string, error) { return "", nil })
	e.sleepRun(t, run.ID)
}

// Claude Code's task frames name the dev server; only the claude harness
// reads them.
func TestAnAgentShellTaskKeepsTheSessionAwake(t *testing.T) {
	t.Parallel()
	e, _ := newSleepEnv(t)
	run := e.launchClaudeACP(t, acpmock.PromptDevServer)
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	if tasks := e.sched.acp.session(run.ID).State().Tasks; len(tasks) != 1 || tasks[0].ID != acpmock.DevServerTaskID {
		t.Fatalf("live tasks after the turn = %+v, want the dev server", tasks)
	}
	e.stayAwake(t, run.ID, "the agent's dev server ran")
}

// A turn the agent starts on its own while the sleep stops the terminals
// keeps the session awake instead of dying with the container.
func TestATurnStartedDuringTheSleepKeepsTheSessionAwake(t *testing.T) {
	t.Parallel()
	e, _ := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.onForegroundProbe(func() (string, error) {
		sess := e.sched.acp.session(run.ID)
		if _, err := sess.PromptIdle(context.Background(), []acp.ContentBlock{acp.TextBlock(acpmock.PromptWait)}, nil); err != nil {
			return "", err
		}
		return "", nil
	})
	waitFor(t, "the started turn", func() bool {
		e.sched.sleepIdle(t.Context())
		return e.sched.acp.session(run.ID).State().TurnInFlight
	})
	time.Sleep(100 * time.Millisecond)
	if e.sched.Sleep(run.ID).AsleepSince != nil || containerState(e.container(t, run.ID)) != "running" {
		t.Fatal("the sleep stopped a session whose agent had started a turn")
	}
	if !e.sched.acp.session(run.ID).State().TurnInFlight {
		t.Fatal("the agent's turn did not survive the abandoned sleep")
	}
}

// A prompt that arrives while the session is falling asleep waits for the
// sleep, wakes the session and is answered.
func TestAPromptDuringTheSleepWakesTheSession(t *testing.T) {
	t.Parallel()
	e, _ := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	probed, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.onForegroundProbe(func() (string, error) {
		once.Do(func() { close(probed) })
		<-release
		return "", nil
	})
	waitFor(t, "the sleep's probe", func() bool {
		e.sched.sleepIdle(t.Context())
		select {
		case <-probed:
			return true
		default:
			return false
		}
	})
	injected := make(chan error, 1)
	go func() {
		_, err := e.sched.Inject(context.Background(), run.ID, e.member.ID, domain.AgentPrompt{Text: "during the sleep"}, false, nil)
		injected <- err
	}()
	time.Sleep(50 * time.Millisecond)
	close(release)
	if err := <-injected; err != nil {
		t.Fatalf("a prompt during the sleep: %v", err)
	}
	waitItems(t, e.sched, run.ID, "the prompt's turn", turnEnded("end_turn", 2))
}

func TestWakeTriggers(t *testing.T) {
	t.Parallel()
	member := func(e *testEnv) control.Principal {
		return control.Principal{Kind: control.PrincipalMember, MemberID: e.member.ID}
	}
	for name, trigger := range map[string]func(*testEnv, domain.RunID){
		"an exec": func(e *testEnv, run domain.RunID) {
			if exec, err := e.sched.StartRunExec(t.Context(), run, member(e), RunExec{Argv: []string{"true"}}, func() error { return nil }); err == nil {
				_ = exec.Detach()
			}
		},
		"a browser operation": func(e *testEnv, run domain.RunID) {
			raw, _ := json.Marshal(protocol.DevBrowserOpenParams{DevRunParams: protocol.DevRunParams{RunID: string(run)}})
			_, _ = e.sched.CallDevelopment(t.Context(), run, member(e), protocol.MethodDevBrowserOpen, raw, func() error { return nil })
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, _ := newACPEnv(t, func(cfg *Config) {
				cfg.RunSleepAfter = time.Nanosecond
				cfg.sleepAnyAgent = true
				cfg.Control = control.New(control.Config{})
			})
			run := e.launchACP(t, "say pong")
			waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
			e.sleepRun(t, run.ID)
			trigger(e, run.ID)
			if e.sched.Sleep(run.ID).AsleepSince != nil || containerState(e.container(t, run.ID)) != "running" {
				t.Fatalf("%s did not wake the session", name)
			}
		})
	}
}

// Coordination mail whose delivery deadline passes during the wake still
// wakes the session, and the coordination service's retry delivers it.
func TestMailPastItsDeadlineStillWakesTheSession(t *testing.T) {
	t.Parallel()
	e, _ := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	expired, cancel := context.WithCancel(t.Context())
	cancel()
	if !e.sched.Wakeable(run.ID) {
		t.Fatal("a sleeping session is not wakeable for mail")
	}
	_ = e.sched.Wake(expired, run.ID, "you have mail")
	if e.sched.Sleep(run.ID).AsleepSince != nil {
		t.Fatal("mail past its deadline left the session asleep")
	}
	// The cut-off prompt may still have reached the agent; else the retry
	// delivers it.
	waitFor(t, "the mail delivered", func() bool {
		page, err := e.sched.ACPHistory(run.ID, 0, 0)
		return err == nil && turnEnded("end_turn", 2)(page.Items) || e.sched.Wake(t.Context(), run.ID, "you have mail") == nil
	})
	waitItems(t, e.sched, run.ID, "the mail's turn", turnEnded("end_turn", 2))
}

// A sleeping session whose container was deleted, as docker container prune
// does, gets a new sandbox on its next use and stays open.
func TestAWakeOfARemovedContainerBuildsAnother(t *testing.T) {
	t.Parallel()
	e, _ := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	pruned := e.container(t, run.ID)
	e.rt.mu.Lock()
	delete(e.rt.containers, pruned.id)
	e.rt.mu.Unlock()
	if err := e.sched.WakeRun(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("a wake of a pruned session = %v, want a new sandbox", err)
	}
	built := e.container(t, run.ID)
	got, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil || got.Status.Terminal() || got.SandboxReleasedAt != nil || built.id == pruned.id || e.sched.Sandbox(run.ID).State != protocol.SandboxAwake {
		t.Fatalf("after the wake: row %+v, %v, sandbox %+v in container %s; want the session open in a new sandbox", got, err, e.sched.Sandbox(run.ID), built.id)
	}
}

// A Relaunch that adopts a closed session recovery found asleep, and then
// fails, leaves recovery to stop the container a crash left frozen.
func TestRecoveryStopsAFrozenSleeperAFailedRelaunchAdopted(t *testing.T) {
	t.Parallel()
	e, _ := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.closeFrozen(t, run.ID)
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
	if err := e.sched.markAsleep(entry, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	c := e.container(t, run.ID)
	if state := containerState(c); state != "paused" {
		t.Fatalf("the closed session's container is %s, want paused", state)
	}
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	s2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	r, err := e.db.GetRun(t.Context(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	sc, err := s2.readSidecar(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The Relaunch adopts the run while recovery inspects its container.
	var once sync.Once
	e.rt.mu.Lock()
	e.rt.inspectHook = func(id runtime.ID) {
		if id != c.id {
			return
		}
		once.Do(func() {
			s2.mu.Lock()
			s2.runs[run.ID] = s2.entryFromSidecar(r, sc)
			s2.mu.Unlock()
		})
	}
	e.rt.mu.Unlock()
	s2.cleanupTerminalSidecars(t.Context())
	if state := containerState(c); state != "stopped" {
		t.Fatalf("the frozen sleeper's container is %s after recovery, want stopped", state)
	}
}

// A Relaunch of a closed session whose sleep a crash interrupted, with the
// container still frozen, stops it and starts it again.
func TestRelaunchFinishesAnInterruptedClosedSleep(t *testing.T) {
	t.Parallel()
	e, rt := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.closeFrozen(t, run.ID)
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
	if err := e.sched.markAsleep(entry, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	c := e.container(t, run.ID)
	if state := containerState(c); state != "paused" {
		t.Fatalf("the closed session's container is %s, want paused", state)
	}
	before := len(rt.all())
	if _, err := e.sched.Relaunch(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Relaunch: %v", err)
	}
	if state := containerState(c); state != "running" {
		t.Fatalf("reopened container is %s, want running", state)
	}
	if methods := rt.all()[before].agent.Methods(); !slices.Contains(methods, acp.AgentMethodSessionResume) {
		t.Fatalf("reopened with %v, want session/resume", methods)
	}
}

// A shell tab still running when a crash interrupted the sleep counts as
// ended once the container is stopped, so it does not block the wake.
func TestAWakeAfterAnInterruptedSleepEndsItsOldTerminals(t *testing.T) {
	t.Parallel()
	e, _ := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	c := e.container(t, run.ID)
	lock := e.sched.lockForShell(run.ID)
	lock.Lock()
	set, err := e.sched.loadRunTerminalsLocked(t.Context(), run.ID)
	if err == nil {
		set.ContainerID = c.id
		set.Terminals["web"] = &runTerminal{ID: "web", Incarnation: "before-sleep", State: runtime.ExecState{Running: true},
			Identity: runtime.ExecIdentity{ContainerID: c.id, ExecID: "gone", CreationKey: "terminal-before-sleep", ClaimToken: "claim"}}
		err = e.sched.persistRunTerminalsLocked(run.ID, set)
	}
	lock.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
	if err := e.sched.markAsleep(entry, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	s2 := e.restartACP(t)
	waitFor(t, "the container stopped", func() bool { return containerState(c) == "stopped" })
	if _, err := s2.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "after the crash"}, false, nil); err != nil {
		t.Fatalf("a prompt after an interrupted sleep: %v", err)
	}
	waitItems(t, s2, run.ID, "a turn after the crash", turnEnded("end_turn", 2))
}

// Resume that arrives while the session is falling asleep wakes it once the
// sleep finishes, instead of thawing a stopped container.
func TestResumeDuringTheSleepWakesTheSession(t *testing.T) {
	t.Parallel()
	e, _ := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	probed, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.onForegroundProbe(func() (string, error) {
		once.Do(func() { close(probed) })
		<-release
		return "", nil
	})
	waitFor(t, "the sleep's probe", func() bool {
		e.sched.sleepIdle(t.Context())
		select {
		case <-probed:
			return true
		default:
			return false
		}
	})
	resumed := make(chan error, 1)
	go func() { resumed <- e.sched.Resume(context.Background(), run.ID, e.member.ID) }()
	time.Sleep(50 * time.Millisecond)
	close(release)
	if err := <-resumed; err != nil {
		t.Fatalf("Resume during the sleep: %v", err)
	}
	if e.sched.Sleep(run.ID).AsleepSince != nil || containerState(e.container(t, run.ID)) != "running" {
		t.Fatal("Resume during the sleep left the session asleep")
	}
}

// Cancel during a sleep that the agent's own turn undoes waits for the
// sleep to settle and cancels that turn; inside control admission it never
// waits.
func TestCancelDuringAnUndoneSleepCancelsTheTurn(t *testing.T) {
	t.Parallel()
	e, _ := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	probed, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.onForegroundProbe(func() (string, error) {
		first := false
		once.Do(func() { first = true })
		if !first {
			return "", nil
		}
		if _, err := e.sched.acp.session(run.ID).PromptIdle(context.Background(), []acp.ContentBlock{acp.TextBlock(acpmock.PromptWait)}, nil); err != nil {
			return "", err
		}
		close(probed)
		<-release
		return "", nil
	})
	waitFor(t, "the sleep's probe", func() bool {
		e.sched.sleepIdle(t.Context())
		select {
		case <-probed:
			return true
		default:
			return false
		}
	})
	cancelled := make(chan error, 1)
	// As the run.acp.cancel handler does: settle outside control admission,
	// then cancel inside it without waiting.
	go func() {
		if err := e.sched.SettleSleep(context.Background(), run.ID); err != nil {
			cancelled <- err
			return
		}
		cancelled <- e.sched.ACPCancel(context.Background(), run.ID)
	}()
	time.Sleep(50 * time.Millisecond)
	close(release)
	if err := <-cancelled; err != nil {
		t.Fatalf("Cancel during the sleep: %v", err)
	}
	waitItems(t, e.sched, run.ID, "the cancelled turn", turnEnded("cancelled", 1))
	if e.sched.Sleep(run.ID).AsleepSince != nil {
		t.Fatal("the session fell asleep")
	}
}

func TestACPCallsInsideControlAdmissionDoNotWaitForASleep(t *testing.T) {
	t.Parallel()
	e, _ := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	entry.sleeping, entry.sleepDone = true, make(chan struct{})
	e.sched.mu.Unlock()
	if err := e.sched.ACPCancel(t.Context(), run.ID); !errors.Is(err, errFallingAsleep) {
		t.Fatalf("Cancel while falling asleep = %v, want errFallingAsleep", err)
	}
	if err := e.sched.ACPSetOption(t.Context(), run.ID, "model", "other"); !errors.Is(err, errFallingAsleep) {
		t.Fatalf("SetOption while falling asleep = %v, want errFallingAsleep", err)
	}
	e.sched.mu.Lock()
	entry.sleeping = false
	close(entry.sleepDone)
	e.sched.mu.Unlock()
}

// A wake stops waiting on a container that exited under it, and says so.
func TestAWakeStopsWaitingOnAContainerThatExited(t *testing.T) {
	t.Parallel()
	e, _ := newSleepEnv(t)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	c := e.container(t, run.ID)
	ctx, stop := e.sched.untilExit(t.Context(), c.id)
	defer stop()
	c.exitNow(3)
	select {
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the wait outlived the container")
	}
	if cause := context.Cause(ctx); !strings.Contains(cause.Error(), "exited with status 3") {
		t.Fatalf("cause = %v, want the container's exit", cause)
	}
}
