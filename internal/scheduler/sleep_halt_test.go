package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// haltRuntime halts a VM as the VM runtime does: it keeps its memory and
// its execs, reads paused, and a save writes it as it stands.
type haltRuntime struct {
	*memoryRuntime
	unhalts atomic.Int32
	// beforeHalt, when set, runs in each Halt before the VM stops, and
	// its error fails the Halt with the VM still running.
	beforeHalt func() error
	// onUnhalt, when set, runs as each Unhalt starts.
	onUnhalt func()
	// recovered counts the RecoverExec calls by exec ID.
	recovered sync.Map
}

func (r *haltRuntime) RecoverExec(ctx context.Context, identity runtime.ExecIdentity) (runtime.ManagedExec, error) {
	n, _ := r.recovered.LoadOrStore(identity.ExecID, new(atomic.Int32))
	n.(*atomic.Int32).Add(1)
	return r.memoryRuntime.RecoverExec(ctx, identity)
}

func (r *haltRuntime) Halt(ctx context.Context, id runtime.ID) error {
	if r.beforeHalt != nil {
		if err := r.beforeHalt(); err != nil {
			return err
		}
	}
	return r.Pause(ctx, id)
}

func (r *haltRuntime) Unhalt(ctx context.Context, id runtime.ID) error {
	if r.onUnhalt != nil {
		r.onUnhalt()
	}
	r.unhalts.Add(1)
	if !r.Halted(ctx, id) {
		if c, err := r.get(id); err != nil || containerState(c) != "running" {
			return errors.New("unhalt: the VM does not run")
		}
		return nil
	}
	return r.Resume(ctx, id)
}

func (r *haltRuntime) Halted(_ context.Context, id runtime.ID) bool {
	c, err := r.get(id)
	return err == nil && containerState(c) == "paused"
}

// newHaltEnv's session VMs fall asleep at once and stay halted in memory
// for unloadAfter.
func newHaltEnv(t *testing.T, unloadAfter time.Duration) (*testEnv, *haltRuntime) {
	t.Helper()
	var hr *haltRuntime
	e, _ := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime {
		hr = &haltRuntime{memoryRuntime: mr}
		return hr
	}, func(cfg *Config) {
		cfg.VMSleepAfter, cfg.VMUnloadAfter = time.Nanosecond, unloadAfter
	})
	return e, hr
}

func (e *testEnv) prompt(t *testing.T, s *Scheduler, run domain.RunID, text string) {
	t.Helper()
	if _, err := s.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: text}, false, nil); err != nil {
		t.Fatalf("the prompt %q: %v", text, err)
	}
}

func TestAnIdleVMIsHaltedInMemoryAndAPromptRunsItAgainWithoutReattaching(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, time.Hour)
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	agent := e.sched.acp.session(run)

	e.sleepRun(t, run)
	if state := e.sched.Sleep(run); !state.InMemory || !state.Saved || !hr.Halted(t.Context(), cid) || hr.isSaved(cid) {
		t.Fatalf("an idle VM is %+v, halted %v, saved %v; want it asleep and halted in memory", state, hr.Halted(t.Context(), cid), hr.isSaved(cid))
	}
	if e.sched.acp.session(run) != agent {
		t.Fatal("the halt let go of the agent's session")
	}
	if c := e.sched.VMs(); c.Paused != 1 || c.Awake != 0 {
		t.Fatalf("the VMs count %+v, want the halted one paused", c)
	}

	e.prompt(t, e.sched, run, "after the halt")
	if state := e.sched.Sleep(run); state.AsleepSince != nil || hr.unhalts.Load() != 1 || hr.restores != 0 || hr.Halted(t.Context(), cid) {
		t.Fatalf("the prompt left the session %+v after %d unhalts and %d restores", state, hr.unhalts.Load(), hr.restores)
	}
	if e.sched.acp.session(run) != agent || !adopted(hr.acpRuntime) {
		t.Fatal("the wake of a halted VM reattached to the agent or started another")
	}
	waitItems(t, e.sched, run, "a turn after the halt", turnEnded("end_turn", 2))
	page, err := e.sched.ACPHistory(run, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if noticed("Woke from sleep", "")(page.Items) {
		t.Fatal("the wake of a halted VM, which lost nothing, was noted in the conversation")
	}
}

// OMP advertises /fresh as a local command after opening the conversation.
func (r *acpRuntime) useOMP() {
	r.fixture.Initialize = json.RawMessage(`{"protocolVersion":1,"agentCapabilities":{},"agentInfo":{"name":"omp","version":"19.5.1"}}`)
	r.fixture.SessionNew = json.RawMessage(`{"sessionId":"test","configOptions":[{"id":"model","category":"model","type":"select","currentValue":"openai-codex/fallback"}]}`)
	r.fixture.Prompt.Updates = []json.RawMessage{
		json.RawMessage(`{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"fresh","description":"Reset provider stream state without changing the local transcript"}]}`),
		json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"pong"}}`),
	}
}

func TestOMPWakeDoesNotPinATemporaryCodexFallback(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, time.Hour)
	hr.useOMP()
	const primary = "openai-codex/primary"
	run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "omp", domain.LaunchACP, domain.LaunchOptions{Model: primary})
	if err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "first turn", turnEnded("end_turn", 1))
	// The adapter reports a temporary fallback, not a composer selection.
	const fallback = "openai-codex/fallback"
	if err := e.sched.acp.session(run.ID).SetOption(t.Context(), "model", fallback); err != nil {
		t.Fatal(err)
	}
	e.sleepRun(t, run.ID)
	e.prompt(t, e.sched, run.ID, "after sleep")
	waitItems(t, e.sched, run.ID, "second turn", turnEnded("end_turn", 2))
	if got := hr.all()[0].wire.setOption(t, "model"); !slices.Equal(got, []any{primary, fallback}) {
		t.Fatalf("model selections %v: the wake made the temporary fallback permanent", got)
	}
}

func TestOMPWakeDoesNotSelectAnOpeningFallback(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, time.Hour)
	hr.useOMP()
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "omp", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "first turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	e.prompt(t, e.sched, run.ID, "after sleep")
	items := waitItems(t, e.sched, run.ID, "second turn", turnEnded("end_turn", 2))
	prompts := hr.all()[0].wire.prompts(t)
	if len(prompts) != 3 || !slices.Equal(textOf(prompts[1]), []string{"/fresh"}) || !slices.Equal(textOf(prompts[2]), []string{"after sleep"}) {
		t.Fatalf("want the local refresh then the first prompt, got %v", prompts)
	}
	if assistantSaid("Fresh provider session")(items) || e.sched.acp.session(run.ID).Turn() != 2 {
		t.Fatal("the local refresh leaked into chat or created a turn")
	}
	if got := hr.all()[0].wire.setOption(t, "model"); len(got) != 0 {
		t.Fatalf("the wake selected the agent's startup fallback: %v", got)
	}
}

func TestOMPWakeNeverSubmitsAnUnknownCommand(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, time.Hour)
	hr.useOMP()
	hr.fixture.Prompt.Updates[0] = json.RawMessage(`{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"fresh","description":"A different command"}]}`)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "omp", domain.LaunchACP)
	if err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "first turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	e.prompt(t, e.sched, run.ID, "after sleep")
	waitItems(t, e.sched, run.ID, "second turn", turnEnded("end_turn", 2))
	if got := hr.all()[0].wire.prompts(t); len(got) != 2 || !slices.Equal(textOf(got[1]), []string{"after sleep"}) {
		t.Fatalf("wake sent a prompt the user did not request: %v", got)
	}
}

func TestOMPWakeDoesNotChangeAnAdoptedOverride(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, time.Hour)
	hr.useOMP()
	e.sched.harnesses["omp"] = HarnessSpec{ACPArgs: []string{"other-acp"}, TUIArgs: []string{"other", "{task}"}}
	const model = "openai-codex/chosen"
	run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "omp", domain.LaunchACP, domain.LaunchOptions{Model: model})
	if err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "first turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	next := e.restartAfter(t, func() { delete(e.cfg.Harnesses, "omp") })
	takenUp(t, next, run.ID)
	e.prompt(t, next, run.ID, "after restart")
	waitItems(t, next, run.ID, "second turn", turnEnded("end_turn", 2))
	if got := hr.all()[0].wire.prompts(t); len(got) != 2 {
		t.Fatalf("the override received an extra prompt on wake: %v", got)
	}
}

// A guest that hangs at the provider refresh cannot answer a write. Closing
// just the attachment must unblock the wake, even with the agent still up.
type stuckRefresh struct {
	net.Conn
	armed  atomic.Bool
	wrote  chan struct{}
	closed chan struct{}
	once   sync.Once
}

func (c *stuckRefresh) Write(p []byte) (int, error) {
	if c.armed.Load() && bytes.Contains(p, []byte("/fresh")) {
		close(c.wrote)
		<-c.closed
		return 0, net.ErrClosed
	}
	return c.Conn.Write(p)
}

func (c *stuckRefresh) Close() error {
	c.once.Do(func() { close(c.closed) })
	return c.Conn.Close()
}

func TestOMPWakeReleasesAStuckRefreshWrite(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, time.Hour)
	hr.useOMP()
	stuck := &stuckRefresh{wrote: make(chan struct{}), closed: make(chan struct{})}
	hr.wrapBridge = func(conn net.Conn) net.Conn {
		if stuck.Conn != nil {
			return conn
		}
		stuck.Conn = conn
		return stuck
	}
	run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "omp", domain.LaunchACP, domain.LaunchOptions{Model: "openai-codex/chosen"})
	if err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "first turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	stuck.armed.Store(true)
	done := make(chan error, 1)
	go func() { done <- e.sched.WakeRun(t.Context(), run.ID, e.member.ID) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(15 * time.Second):
		_ = stuck.Close()
		t.Fatal("the refresh write held the wake past its deadline")
	}
	select {
	case <-stuck.wrote:
	default:
		t.Fatal("the wake did not reach the blocked write")
	}
}

func TestOMPWakesAfterAdmissionSavedItsIdleVM(t *testing.T) {
	t.Parallel()
	e, mr := newMemoryEnv(t)
	mr.useOMP()
	const model = "openai-codex/user-selection"
	run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "omp", domain.LaunchACP, domain.LaunchOptions{Model: model})
	if err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "first turn", turnEnded("end_turn", 1))
	e.waitIdle(t, run.ID)
	cid := e.cid(t, run.ID)
	waitFor(t, "the open letting go of the guest", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.guestsNeeded[cid] == 0
	})
	mr.memMu.Lock()
	mr.vm[cid] = 4 << 30
	mr.memMu.Unlock()
	mr.setAvailable(3 << 30)
	release, err := e.sched.reserveCapacity(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	release()
	if !mr.isSaved(cid) {
		t.Fatal("admission did not save the idle VM")
	}
	mr.setAvailable(24 << 30)
	e.prompt(t, e.sched, run.ID, "after admission")
	waitItems(t, e.sched, run.ID, "reply after admission", turnEnded("end_turn", 2))
	if got := mr.all()[0].wire.setOption(t, "model"); !slices.Equal(got, []any{model}) {
		t.Fatalf("wake changed the member's chosen model: %v", got)
	}
	if got := mr.all()[0].wire.prompts(t); len(got) != 3 || !slices.Equal(textOf(got[1]), []string{"/fresh"}) {
		t.Fatalf("admission save did not refresh the connection before delivery: %v", got)
	}
}

func TestAHaltedVMIsSavedToDiskAfterItsUnloadDelayAndStillWakes(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, 200*time.Millisecond)
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	e.sleepRun(t, run)
	if !hr.Halted(t.Context(), cid) || hr.isSaved(cid) {
		t.Fatal("the idle VM was not halted first")
	}
	waitFor(t, "the halted VM saved", func() bool {
		e.sched.sleepIdle(t.Context())
		state := e.sched.Sleep(run)
		return hr.isSaved(cid) && state.Saved && !state.InMemory
	})
	if from := hr.savedFrom(cid); from != "running" {
		t.Fatalf("the unload saved the VM %s; want it run again first, so its save syncs and trims the guest", from)
	}
	e.prompt(t, e.sched, run, "after the unload")
	if hr.restores != 1 || !adopted(hr.acpRuntime) {
		t.Fatalf("the wake did not restore the saved VM with its agent: %d restores", hr.restores)
	}
	waitItems(t, e.sched, run, "a turn after the unload", turnEnded("end_turn", 2))
}

// A launch the host has no memory for saves the VM halted longest, as it
// stands, and leaves the other in memory.
func TestALaunchShortOfMemorySavesTheVMHaltedLongest(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, time.Hour)
	older := e.launchVM(t, hr.memoryRuntime, "say pong", 5<<30)
	e.sleepRun(t, e.runOf(t, older))
	newer := e.launchVM(t, hr.memoryRuntime, "say pong", 5<<30)
	e.sleepRun(t, e.runOf(t, newer))

	hr.setAvailable(3 << 30)
	release, err := e.sched.reserveLaunch(t.Context(), "", false, nil)
	if err != nil {
		t.Fatalf("a launch with 10 GiB held by halted VMs was refused: %v", err)
	}
	release()
	if hr.savedFrom(older) != "paused" || hr.isSaved(newer) || !hr.Halted(t.Context(), newer) {
		t.Fatalf("the launch saved the older VM from %q and the newer %v; want only the older, as it stood", hr.savedFrom(older), hr.isSaved(newer))
	}
	if state := e.sched.Sleep(e.runOf(t, older)); !state.Saved || state.InMemory {
		t.Fatalf("the saved VM reads %+v", state)
	}
	// Room for the saved VM's memory, so its wake saves no other.
	hr.setAvailable(16 << 30)
	e.prompt(t, e.sched, e.runOf(t, older), "after the save")
	if hr.restores != 1 {
		t.Fatalf("the saved VM woke by %d restores", hr.restores)
	}
	waitItems(t, e.sched, e.runOf(t, older), "a turn after the save", turnEnded("end_turn", 2))
	e.prompt(t, e.sched, e.runOf(t, newer), "after the halt")
	if hr.restores != 1 {
		t.Fatal("the VM left in memory woke by a restore")
	}
	waitItems(t, e.sched, e.runOf(t, newer), "a turn after the halt", turnEnded("end_turn", 2))
}

// takenUp waits until s holds run's halted VM as the server that halted it
// does, and returns the agent's session it then holds.
func takenUp(t *testing.T, s *Scheduler, run domain.RunID) *acphost.Session {
	t.Helper()
	waitFor(t, "the halted VM taken up", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.runs[run].asleepHeld
	})
	return s.acp.session(run)
}

// A wake after a restart must cost what it cost before the restart: the
// next server reattaches to the agent of a halted VM behind its recovery,
// and the person sees nothing of it.
func TestARestartTakesUpAHaltedVMSoItsWakeOnlyRunsItAgain(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, time.Hour)
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	e.sleepRun(t, run)
	since := e.sched.Sleep(run).AsleepSince
	sub := e.subscribe(t)
	before, err := e.sched.ACPHistory(run, 0, 0)
	if err != nil {
		t.Fatal(err)
	}

	// A diff watch started on a guest that halts next can find it halted,
	// and then retries on a delay that outlasts the wake.
	var watches, watchesHalted atomic.Int32
	e.git.watchHook = func(domain.RunID) {
		watches.Add(1)
		if hr.Halted(context.Background(), cid) {
			watchesHalted.Add(1)
		}
	}
	s2 := e.restartACP(t)
	agent := takenUp(t, s2, run)
	if watches.Load() != 0 {
		t.Fatalf("the take-up started the diff watch %d times on a guest it halts next; want it left to the wake", watches.Load())
	}
	if page, err := s2.ACPHistory(run, 0, 0); err != nil || len(page.Items) != len(before.Items) {
		t.Fatalf("the take-up left %d items in the conversation, %d before it (%v); want nothing added", len(page.Items), len(before.Items), err)
	}
	state := s2.Sleep(run)
	if !state.InMemory || !state.AsleepSince.Equal(*since) || state.Waking || hr.isSaved(cid) || !hr.Halted(t.Context(), cid) {
		t.Fatalf("taken up, the session is %+v (asleep since %s before), saved %v, halted %v; want it asleep in memory as it was", state, since, hr.isSaved(cid), hr.Halted(t.Context(), cid))
	}
	if agent == nil || !adopted(hr.acpRuntime) || hr.restores != 0 {
		t.Fatalf("the take-up holds agent session %v of %d agents after %d restore calls; want the one agent adopted", agent, len(hr.all()), hr.restores)
	}
	for {
		select {
		case ev := <-sub.Events():
			if ev.RunID == run {
				t.Fatalf("the take-up published %T %+v about the session", ev.Payload, ev.Payload)
			}
			continue
		default:
		}
		break
	}

	unhalts := hr.unhalts.Load()
	e.prompt(t, s2, run, "after the restart")
	if s2.acp.session(run) != agent || hr.restores != 0 || hr.unhalts.Load() != unhalts+1 || hr.Halted(t.Context(), cid) {
		t.Fatalf("the wake after the take-up reattached or restored: %d restore calls, %d unhalts, halted %v", hr.restores, hr.unhalts.Load()-unhalts, hr.Halted(t.Context(), cid))
	}
	if watches.Load() != 1 || watchesHalted.Load() != 0 {
		t.Fatalf("the wake after the take-up started the diff watch %d times, %d of them with the guest halted; want once, with the guest running", watches.Load(), watchesHalted.Load())
	}
	items := waitItems(t, s2, run, "a turn after the restart", turnEnded("end_turn", 2))
	if !adopted(hr.acpRuntime) || hasNotice("Agent restarted")(items) || hasNotice("Woke from sleep")(items) {
		t.Fatalf("the take-up or the wake restarted the agent or noted a wake that lost nothing: %d agents", len(hr.all()))
	}
}

func TestAWakeDuringTheTakeUpOfAHaltedVMWaitsForItAndOnlyRunsTheVMAgain(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, time.Hour)
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	e.sleepRun(t, run)
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	reattached, halt := make(chan struct{}), make(chan struct{})
	var once sync.Once
	hr.beforeHalt = func() error {
		once.Do(func() {
			close(reattached)
			<-halt
		})
		return nil
	}
	s2 := e.startNextACP(t)
	<-reattached
	agent := s2.acp.session(run)
	sent := make(chan error, 1)
	go func() {
		_, err := s2.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "during the take-up"}, false, nil)
		sent <- err
	}()
	waitFor(t, "the wake waiting for the take-up", func() bool { return s2.Sleep(run).Waking })
	close(halt)
	if err := <-sent; err != nil {
		t.Fatalf("a prompt during the take-up: %v", err)
	}
	if agent == nil || s2.acp.session(run) != agent || hr.restores != 0 || hr.Halted(t.Context(), cid) {
		t.Fatalf("the wake did not use the take-up's agent session: %d restore calls, halted %v", hr.restores, hr.Halted(t.Context(), cid))
	}
	items := waitItems(t, s2, run, "a turn after the take-up", turnEnded("end_turn", 2))
	if !adopted(hr.acpRuntime) || hasNotice("Agent restarted")(items) {
		t.Fatalf("the wake during the take-up restarted the agent: %d agents", len(hr.all()))
	}
}

// The session stays asleep to everything but the take-up while its guest
// runs: a shells panel that lists its terminals then takes none up in the
// guest, which is halted again and would hold every later listing until it
// times out.
func TestAListingDuringTheTakeUpOfAHaltedVMTakesUpNoTerminal(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, time.Hour)
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	e.sleepRun(t, run)
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	shell := runtime.ExecIdentity{ContainerID: cid, ExecID: "shell-exec", CreationKey: "shell-key", ClaimToken: "shell-claim"}
	registry, err := json.Marshal(runTerminalSet{Version: 1, RunID: run, ContainerID: cid, Terminals: map[string]*runTerminal{
		"server": {ID: "server", Incarnation: "one", Identity: shell, State: runtime.ExecState{Running: true}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Dir(e.sched.runTerminalsPath(run)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(e.sched.runTerminalsPath(run), registry, 0o600); err != nil {
		t.Fatal(err)
	}
	reattached, halt := make(chan struct{}), make(chan struct{})
	var once sync.Once
	hr.beforeHalt = func() error {
		once.Do(func() {
			close(reattached)
			<-halt
		})
		return nil
	}
	s2 := e.startNextACP(t)
	<-reattached
	listed, err := terminalTestCall(t, s2, run, control.Principal{Kind: control.PrincipalRunAgent, RunID: run}, protocol.MethodDevTerminalList, protocol.DevTerminalListParams{})
	close(halt)
	if err != nil {
		t.Fatalf("listing the terminals during the take-up: %v", err)
	}
	if got := listed.(protocol.DevTerminalListResult).Terminals; len(got) != 1 {
		t.Fatalf("the listing during the take-up shows %+v; want the session's one terminal", got)
	}
	if n, ok := hr.recovered.Load(shell.ExecID); ok {
		t.Fatalf("the listing took the terminal up in the running guest by %d calls; want it left for the wake", n.(*atomic.Int32).Load())
	}
	if agent := takenUp(t, s2, run); agent == nil || !hr.Halted(t.Context(), cid) {
		t.Fatalf("the take-up holds agent session %v, halted %v", agent, hr.Halted(t.Context(), cid))
	}
}

// A take-up that cannot reach the agent starts none: the VM stays halted as
// recovery left it, and the wake restores the conversation as it always did.
func TestATakeUpThatFindsNoAgentLeavesTheHaltedVMToItsWake(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, time.Hour)
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	e.sleepRun(t, run)
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	hr.dropAdapters(t)
	halted := make(chan struct{})
	var once sync.Once
	hr.beforeHalt = func() error {
		once.Do(func() { close(halted) })
		return nil
	}
	s2 := e.startNextACP(t)
	<-halted
	waitFor(t, "the VM halted again", func() bool { return hr.Halted(t.Context(), cid) })
	page, err := s2.ACPHistory(run, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if state := s2.Sleep(run); !state.InMemory || len(hr.all()) != 1 || hasNotice("Agent restarted")(page.Items) {
		t.Fatalf("the failed take-up left the session %+v with %d agents; want it asleep in memory and no agent started", state, len(hr.all()))
	}
	e.prompt(t, s2, run, "after the failed take-up")
	waitItems(t, s2, run, "the wake's notice and the turn", func(items []acphost.Item) bool {
		return hasNotice("Agent restarted")(items) && turnEnded("end_turn", 2)(items)
	})
}

// A take-up whose VM does not halt again lets go of the agent it reattached
// to: a wake that found its session open would stop the agent to open it.
func TestATakeUpWhoseVMDoesNotHaltAgainLeavesItsAgentToTheWake(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, time.Hour)
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	e.sleepRun(t, run)
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	var failed atomic.Bool
	hr.beforeHalt = func() error {
		if failed.CompareAndSwap(false, true) {
			return errors.New("halt: the monitor did not answer")
		}
		return nil
	}
	s2 := e.startNextACP(t)
	waitFor(t, "the take-up's halt", failed.Load)
	e.prompt(t, s2, run, "after the failed take-up")
	items := waitItems(t, s2, run, "a turn after the failed take-up", turnEnded("end_turn", 2))
	if !adopted(hr.acpRuntime) || hasNotice("Agent restarted")(items) {
		t.Fatalf("the wake after a take-up that could not halt the VM restarted the agent: %d agents", len(hr.all()))
	}
}

func TestAVMThatDiedHaltedStartsFromItsDisk(t *testing.T) {
	t.Parallel()
	e, hr := newHaltEnv(t, time.Hour)
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	e.sleepRun(t, run)
	e.container(t, run).endProcess(137)
	e.prompt(t, e.sched, run, "after the VM died")
	if got, _ := e.db.GetRun(t.Context(), run); got.Status.Terminal() || containerState(e.container(t, run)) != "running" {
		t.Fatalf("the session is %s in a %s VM, want it open and started from its disk", got.Status, containerState(e.container(t, run)))
	}
	waitItems(t, e.sched, run, "the wake's notice", noticed("Woke from sleep", "started the session again from its disk"))
}

// brakedHaltRuntime is haltRuntime on a host whose memory brake froze VMs:
// a frozen monitor answers nothing, so one asked whether its VM is halted
// holds the caller until the call times out.
type brakedHaltRuntime struct {
	*haltRuntime
	*frozenVMs
	askedFrozen atomic.Bool
}

func (r *brakedHaltRuntime) Halted(ctx context.Context, id runtime.ID) bool {
	if slices.Contains(r.Frozen(), id) {
		r.askedFrozen.Store(true)
		return false
	}
	return r.haltRuntime.Halted(ctx, id)
}

func TestARestartSavesAHaltedVMTheBrakeFrozeWithoutAskingItsMonitor(t *testing.T) {
	t.Parallel()
	var rt *brakedHaltRuntime
	e, _ := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime {
		rt = &brakedHaltRuntime{haltRuntime: &haltRuntime{memoryRuntime: mr}, frozenVMs: &frozenVMs{}}
		return rt
	}, func(cfg *Config) {
		cfg.VMSleepAfter, cfg.VMUnloadAfter = time.Nanosecond, time.Hour
	})
	cid := e.launchVM(t, rt.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	e.sleepRun(t, run)
	rt.mu.Lock()
	rt.frozen = []runtime.ID{cid}
	rt.mu.Unlock()

	s2 := e.restartACP(t)
	if rt.askedFrozen.Load() {
		t.Fatal("recovery asked a frozen monitor whether its VM is halted, which holds recovery, and the memory guard behind it, for the call's 2 minutes")
	}
	if state := s2.Sleep(run); rt.savedFrom(cid) != "paused" || !state.Saved || state.InMemory {
		t.Fatalf("the restart left the frozen VM saved from %q and the session %+v; want it saved as it stood", rt.savedFrom(cid), state)
	}
}

// freezingHaltRuntime is haltRuntime with freezeRuntime's cgroup freezer.
type freezingHaltRuntime struct {
	*haltRuntime
	runtime.FreezeRuntime
}

// A frozen monitor does not say whether its VM is halted, so a file view of
// a halted VM the brake froze would wait for it instead of reading the last
// recorded snapshot.
func TestTheMemoryBrakeLeavesAHaltedVMThawed(t *testing.T) {
	t.Parallel()
	var hr *haltRuntime
	var fr *freezeRuntime
	e, _ := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime {
		hr = &haltRuntime{memoryRuntime: mr}
		fr = &freezeRuntime{memoryRuntime: mr, savedFrozen: map[runtime.ID]bool{}}
		return &freezingHaltRuntime{haltRuntime: hr, FreezeRuntime: fr}
	}, func(cfg *Config) {
		cfg.VMSleepAfter, cfg.VMUnloadAfter = time.Nanosecond, time.Hour
	})
	working := e.launchVM(t, hr.memoryRuntime, acpmock.PromptWait, 1<<30)
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)

	// The check lists the VM while it is awake, so the next one freezes it
	// although it was halted in between.
	e.brake(fr, 4<<30)
	e.sleepRun(t, run)
	for range 2 {
		e.brake(fr, 3<<30)
		if frozen := fr.Frozen(); !slices.Equal(frozen, []runtime.ID{working}) {
			t.Fatalf("frozen = %v, want only the working session's VM, not the halted one", frozen)
		}
	}
	if !hr.Halted(t.Context(), cid) || hr.isSaved(cid) {
		t.Fatal("the brake's checks did not leave the halted VM as it was")
	}

	hr.setAvailable(16 << 30)
	e.prompt(t, e.sched, run, "after the halt")
	waitItems(t, e.sched, run, "a turn after the halt", turnEnded("end_turn", 2))
	waitFor(t, "the woken VM frozen as any awake one", func() bool {
		e.brake(fr, 3<<30)
		return slices.Contains(fr.Frozen(), cid)
	})
}

func TestTheMemoryBrakeLeavesAHaltedVMThawedAfterARestart(t *testing.T) {
	t.Parallel()
	var hr *haltRuntime
	var fr *freezeRuntime
	e, _ := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime {
		hr = &haltRuntime{memoryRuntime: mr}
		fr = &freezeRuntime{memoryRuntime: mr, savedFrozen: map[runtime.ID]bool{}}
		return &freezingHaltRuntime{haltRuntime: hr, FreezeRuntime: fr}
	}, func(cfg *Config) {
		cfg.VMSleepAfter, cfg.VMUnloadAfter = time.Nanosecond, time.Hour
	})
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	e.sleepRun(t, e.runOf(t, cid))
	hr.setAvailable(3 << 30)
	s2 := e.restartACP(t)
	time.Sleep(3 * vmMemoryBrake)
	if frozen := fr.Frozen(); len(frozen) != 0 || !s2.Sleep(e.runOf(t, cid)).InMemory {
		t.Fatalf("frozen = %v, asleep %+v; want the VM the last server halted left thawed in memory", frozen, s2.Sleep(e.runOf(t, cid)))
	}
}

// A VM whose saved memory would take its sandbox past the disk limit is
// stopped instead of saved, at its sleep or after its halt, says so, and
// its next wake starts it from its disks.
func TestASaveThatWouldPassTheLimitIsAStop(t *testing.T) {
	t.Parallel()
	for _, halts := range []bool{false, true} {
		t.Run(map[bool]string{false: "at its sleep", true: "after its halt"}[halts], func(t *testing.T) {
			t.Parallel()
			sizes := &diskSizes{sizes: map[domain.RunID]runtime.DiskParts{}}
			e, mr := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime {
				if halts {
					return &haltRuntime{memoryRuntime: mr}
				}
				return mr
			}, func(cfg *Config) {
				cfg.VMSleepAfter, cfg.VMUnloadAfter = time.Nanosecond, 100*time.Millisecond
				cfg.RunDiskBytes, cfg.SessionDisks = 10*gib, sizes.read
			})
			sub := e.subscribe(t)
			cid := e.launchVM(t, mr, "say pong", 2<<30)
			run := e.runOf(t, cid)
			sizes.set(run, 9*gib)
			e.sched.guardVMDisks(t.Context())

			waitFor(t, "the VM stopped instead of saved", func() bool {
				e.sched.sleepIdle(t.Context())
				state := e.sched.Sleep(run)
				return state.AsleepSince != nil && !state.Saved && containerState(e.container(t, run)) == "stopped"
			})
			if mr.saveCount() != 0 || mr.isSaved(cid) {
				t.Fatalf("%d saves, saved %v; want the VM stopped, not saved", mr.saveCount(), mr.isSaved(cid))
			}
			for {
				msg := waitTimelineEvent(t, sub, run, events.TimelineNote).Payload.(events.TimelinePayload).Message
				if strings.HasPrefix(msg, "Stopped this idle session's VM") {
					if !strings.Contains(msg, "disk limit of 10.0 GB") {
						t.Fatalf("the stop's note %q does not name the limit", msg)
					}
					break
				}
			}
			e.prompt(t, e.sched, run, "after the stop")
			if n := len(mr.all()); n != 2 {
				t.Fatalf("agents after the wake = %d, want a second one started from the disks", n)
			}
			waitItems(t, e.sched, run, "a turn after the wake", turnEnded("end_turn", 2))
		})
	}
}
