package scheduler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// saveRuntime runs every container as a session VM: a save ends it as a
// stop does but keeps its execs, the agent's keeper among them, and a
// restore starts it again with them, paused if it was saved paused.
type saveRuntime struct {
	*acpRuntime

	saveMu sync.Mutex
	// saved holds the state each saved container was saved from.
	saved   map[runtime.ID]string
	saveErr error
	// saving, when set, receives each save as it starts, which then waits
	// for release.
	saving     chan struct{}
	release    chan struct{}
	restoreErr error
	// restoreLate fails a restore only after it deleted the saved state
	// and started the guest, as a failed clock set does.
	restoreLate bool
	// restoreLoses fails a restore that drops the saved state, wrapping
	// runtime.ErrNotSaved, as the VM runtime does once the guest wrote its
	// disks. restoreGone fails one whose saved state is gone with
	// restoreErr alone, as the VM runtime does when the saved state's
	// directory is missing.
	restoreLoses, restoreGone bool
	// restoreHang holds a restore until its ctx ends, keeping the saved
	// state, as a restore that never gets an answer from its VM does.
	restoreHang bool
	restores    int
	// onRestore, when set, sees each restore as it begins.
	onRestore func(runtime.ID)
	// restoreTime is what was left of the last restore's ctx as it began.
	restoreTime time.Duration
	// commands holds the command each container starts from its disk with.
	commands map[runtime.ID][]string
	// cachePaths records each cache host path a resume set, in order.
	cachePaths []cachePathCall
}

func (r *saveRuntime) Saves(runtime.ID) bool { return true }

// cacheSaveRuntime is a saveRuntime that is a runtime.CacheRuntime, which
// a resume needs to set a cache mount. The scheduler makes spare sessions
// on one, so only the test of that mount uses it.
type cacheSaveRuntime struct{ *saveRuntime }

func (cacheSaveRuntime) PublishCache(context.Context, runtime.ID) error { return nil }

func (r *saveRuntime) SetCacheMount(_ context.Context, id runtime.ID, m runtime.Mount) error {
	r.saveMu.Lock()
	defer r.saveMu.Unlock()
	r.cachePaths = append(r.cachePaths, cachePathCall{id, m})
	return nil
}

// cacheSetFor is the cache mount a resume last set on id, if any.
func (r *saveRuntime) cacheSetFor(id runtime.ID) (runtime.Mount, bool) {
	r.saveMu.Lock()
	defer r.saveMu.Unlock()
	for i := len(r.cachePaths) - 1; i >= 0; i-- {
		if r.cachePaths[i].id == id {
			return r.cachePaths[i].mount, true
		}
	}
	return runtime.Mount{}, false
}

func (r *saveRuntime) SetCommand(_ context.Context, id runtime.ID, command []string) error {
	r.saveMu.Lock()
	defer r.saveMu.Unlock()
	if r.commands == nil {
		r.commands = map[runtime.ID][]string{}
	}
	r.commands[id] = command
	return nil
}

func (r *saveRuntime) command(id runtime.ID) []string {
	r.saveMu.Lock()
	defer r.saveMu.Unlock()
	return r.commands[id]
}

func (r *saveRuntime) SavedMemory(_ context.Context, id runtime.ID) (uint64, error) {
	r.saveMu.Lock()
	defer r.saveMu.Unlock()
	if r.saved[id] == "" {
		return 0, nil
	}
	return 1 << 20, nil
}

func (r *saveRuntime) MemoryUse(context.Context) (map[runtime.ID]uint64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	use := map[runtime.ID]uint64{}
	for id := range r.containers {
		use[id] = 1 << 20
	}
	return use, nil
}

func (r *saveRuntime) Save(ctx context.Context, id runtime.ID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.saveMu.Lock()
	saving, release, saveErr := r.saving, r.release, r.saveErr
	r.saveMu.Unlock()
	if saving != nil {
		saving <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if saveErr != nil {
		return saveErr
	}
	c, err := r.get(id)
	if err != nil {
		return err
	}
	state := c.currentState()
	if state != "running" && state != "paused" {
		return errors.New("save from state " + state)
	}
	c.endProcess(137)
	r.saveMu.Lock()
	r.saved[id] = state
	r.saveMu.Unlock()
	return nil
}

func (r *saveRuntime) Restore(ctx context.Context, id runtime.ID) error {
	if r.onRestore != nil {
		r.onRestore(id)
	}
	r.saveMu.Lock()
	r.restores++
	if deadline, ok := ctx.Deadline(); ok {
		r.restoreTime = time.Until(deadline)
	}
	if r.restoreHang {
		r.saveMu.Unlock()
		<-ctx.Done()
		return ctx.Err()
	}
	err, late, saved := r.restoreErr, r.restoreLate, r.saved[id]
	if err == nil || late || r.restoreLoses || r.restoreGone {
		delete(r.saved, id)
	}
	loses := r.restoreLoses
	r.saveMu.Unlock()
	switch {
	case err != nil && late:
		return errors.Join(err, r.restart(ctx, id, saved))
	case err != nil && loses:
		return fmt.Errorf("%w; its guest wrote its disks, so its saved state is dropped: %w", err, runtime.ErrNotSaved)
	case err != nil:
		return err
	case saved == "":
		return runtime.ErrNotSaved
	}
	return r.restart(ctx, id, saved)
}

func (r *saveRuntime) restart(ctx context.Context, id runtime.ID, state string) error {
	if err := r.Start(ctx, id); err != nil || state != "paused" {
		return err
	}
	return r.Pause(ctx, id)
}

func (r *saveRuntime) Stop(ctx context.Context, id runtime.ID, grace time.Duration) error {
	r.saveMu.Lock()
	delete(r.saved, id)
	r.saveMu.Unlock()
	return r.acpRuntime.Stop(ctx, id, grace)
}

func (r *saveRuntime) isSaved(id runtime.ID) bool {
	return r.savedFrom(id) != ""
}

func (r *saveRuntime) savedFrom(id runtime.ID) string {
	r.saveMu.Lock()
	defer r.saveMu.Unlock()
	return r.saved[id]
}

// newSaveEnv's agents restore their conversation in a new process when
// resumable.
func newSaveEnv(t *testing.T, resumable bool, mutate ...func(*Config)) (*testEnv, *acpRuntime, *saveRuntime) {
	t.Helper()
	var sr *saveRuntime
	e, rt := newACPEnv(t, func(cfg *Config) {
		cfg.VMSleepAfter = time.Nanosecond
		cfg.sleepAnyAgent = resumable
		sr = &saveRuntime{acpRuntime: cfg.Runtime.(*acpRuntime), saved: map[runtime.ID]string{}}
		cfg.Runtime = sr
		for _, m := range mutate {
			m(cfg)
		}
	})
	e.idleGuestCPU()
	return e, rt, sr
}

// idleGuestCPU answers the sleep's CPU probe with an idle guest.
func (e *testEnv) idleGuestCPU() {
	e.rt.mu.Lock()
	defer e.rt.mu.Unlock()
	e.rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		if slices.Contains(argv, guestCPUScript) {
			return 0, "0\n", nil
		}
		return 0, "", nil
	}
}

func (e *testEnv) cid(t *testing.T, run domain.RunID) runtime.ID {
	t.Helper()
	return e.container(t, run).id
}

// adopted reports that the launch's agent is the only one, and opened no
// conversation with session/resume or session/load since.
func adopted(rt *acpRuntime) bool {
	execs := rt.all()
	if len(execs) != 1 {
		return false
	}
	methods := execs[0].agent.Methods()
	return !slices.Contains(methods, acp.AgentMethodSessionResume) && !slices.Contains(methods, acp.AgentMethodSessionLoad)
}

func noticed(title, text string) func([]acphost.Item) bool {
	return func(items []acphost.Item) bool {
		return slices.ContainsFunc(items, func(it acphost.Item) bool {
			return it.Kind == acphost.KindNotice && it.Notice.Title == title && strings.Contains(it.Notice.Description, text)
		})
	}
}

func TestAVMSleepsBySavingAndWakesWithItsAgentRunning(t *testing.T) {
	t.Parallel()
	e, rt, sr := newSaveEnv(t, false)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))

	e.sleepRun(t, run.ID)
	if !sr.isSaved(e.cid(t, run.ID)) || !e.sched.Sleep(run.ID).Saved {
		t.Fatalf("an asleep VM was not saved: %+v", e.sched.Sleep(run.ID))
	}
	if rt.all()[0].exited() {
		t.Fatal("the sleep stopped the agent a save keeps")
	}
	time.Sleep(50 * time.Millisecond)
	if got, _ := e.db.GetRun(t.Context(), run.ID); got.Status.Terminal() {
		t.Fatalf("the save's exit finished the session: %s", got.Status)
	}

	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "after sleep"}, false, nil); err != nil {
		t.Fatalf("a prompt to a saved session: %v", err)
	}
	if state := e.sched.Sleep(run.ID); state.AsleepSince != nil || sr.restores != 1 {
		t.Fatalf("the prompt did not restore the session: %+v, %d restores", state, sr.restores)
	}
	if !adopted(rt) {
		t.Fatal("the wake started another agent or reopened the conversation instead of reattaching")
	}
	waitItems(t, e.sched, run.ID, "a turn after the wake", turnEnded("end_turn", 2))
	waitItems(t, e.sched, run.ID, "the wake's notice", noticed("Woke from sleep", "carry on where they were"))
}

// A resume sets the VM's cache mount to the pool derived from the session's
// member before it restores, so a cache operation uses the member's pool and
// not the host path the record stored at creation.
func TestAResumeSetsTheCachePoolFromTheMember(t *testing.T) {
	t.Parallel()
	e, _, sr := newSaveEnv(t, false, func(cfg *Config) {
		cfg.Runtime = cacheSaveRuntime{cfg.Runtime.(*saveRuntime)}
	})
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))

	e.sleepRun(t, run.ID)
	cid := e.cid(t, run.ID)
	if !sr.isSaved(cid) {
		t.Fatal("the session was not saved asleep")
	}
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "after sleep"}, false, nil); err != nil {
		t.Fatalf("a prompt to wake the session: %v", err)
	}
	if sr.restores != 1 {
		t.Fatalf("the prompt did not restore the session: %d restores", sr.restores)
	}
	want := filepath.Join(e.cfg.Homes.CacheRoot(), string(run.HomeMember()), "runs", "data")
	if got, ok := sr.cacheSetFor(cid); !ok || got.HostPath != want || got.Overlay != "" {
		t.Fatalf("the resume set cache mount %+v (set %v), want the member pool %q with no overlay", got, ok, want)
	}
}

// A save keeps every process, so a dev server keeps a VM awake only while
// it uses the CPU, whether the agent runs it as a background shell or a
// terminal has it in the foreground.
func TestOnlyBusyWorkKeepsAVMAwake(t *testing.T) {
	t.Parallel()
	e, _, sr := newSaveEnv(t, false)
	run := e.launchClaudeACP(t, acpmock.PromptDevServer)
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	var cpu atomic.Value
	cpu.Store("150")
	e.rt.mu.Lock()
	e.rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		switch {
		case slices.Contains(argv, guestCPUScript):
			return 0, cpu.Load().(string) + "\n", nil
		case slices.Contains(argv, foregroundJobScript):
			return 0, "next-server\n", nil
		}
		return 0, "", nil
	}
	e.rt.mu.Unlock()
	e.waitIdle(t, run.ID)
	e.stayAwake(t, run.ID, "the guest was busy")
	cpu.Store("20")
	e.sleepRun(t, run.ID)
	if !sr.isSaved(e.cid(t, run.ID)) {
		t.Fatal("the VM was not saved once idle")
	}
}

// Work the agent waits for, such as a workflow or a monitor, keeps a VM
// awake: a save would freeze it, and the turn that reports on it with it.
func TestWorkTheAgentWaitsForKeepsAVMAwake(t *testing.T) {
	t.Parallel()
	e, _, _ := newSaveEnv(t, false)
	run := e.launchClaudeACP(t, acpmock.PromptHold)
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	waitFor(t, "the workflow held", func() bool { return e.sched.acp.session(run.ID).State().Background })
	e.stayAwake(t, run.ID, "the agent waited for its workflow")
}

// A subagent that still streams after its turn ended keeps a VM awake, and
// the memory guard does not take its session for idle, also when Claude Code
// reported no live task for it.
func TestAStreamingSubagentKeepsAVMAwake(t *testing.T) {
	t.Parallel()
	e, _, _ := newSaveEnv(t, false)
	run := e.launchClaudeACP(t, acpmock.PromptStraySubagent)
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.waitIdle(t, run.ID)
	if st := e.sched.acp.session(run.ID).State(); st.TurnInFlight || st.Background {
		t.Fatalf("the session state = %+v, want no turn and nothing held", st)
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
	if !e.sched.agentWorking(entry) {
		t.Fatal("a save takes the session for idle while its subagent streams")
	}
	e.stayAwake(t, run.ID, "its subagent streamed")
}

// waitIdle waits until nothing in run's own state keeps it awake, so a sweep
// reaches the probes of what runs in its container or VM.
func (e *testEnv) waitIdle(t *testing.T, run domain.RunID) {
	t.Helper()
	waitFor(t, "the session idle", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.liveFactsLocked(e.sched.runs[run]).busy == ""
	})
}

// A save that fails, as one of a VM that still shares a folder, leaves the
// session running with the agent it had.
func TestAFailedSaveLeavesTheSessionAwake(t *testing.T) {
	t.Parallel()
	e, rt, sr := newSaveEnv(t, false)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	sr.saveMu.Lock()
	sr.saveErr = errors.New("cannot save VM: it shares /workspace over virtio-fs")
	sr.saveMu.Unlock()
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
	var err error
	waitFor(t, "a save tried", func() bool {
		err = e.sched.sleepLive(t.Context(), entry)
		return !errors.Is(err, errStayAwake)
	})
	if err == nil || !strings.Contains(err.Error(), "virtio-fs") {
		t.Fatalf("sleepLive = %v, want the save's error", err)
	}
	if e.sched.Sleep(run.ID).AsleepSince != nil || containerState(e.container(t, run.ID)) != "running" {
		t.Fatal("a failed save left the session asleep or stopped")
	}
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "still here"}, false, nil); err != nil {
		t.Fatal(err)
	}
	if !adopted(rt) {
		t.Fatal("the agent was restarted after the failed save")
	}
	waitItems(t, e.sched, run.ID, "a turn after the failed save", turnEnded("end_turn", 2))
}

// A prompt that arrives while an idle VM falls asleep does not wait for the
// sleep: it ends it before the guest is paused, and the agent it had
// answers.
func TestAPromptEndsASleepThatHasNotPausedTheGuest(t *testing.T) {
	t.Parallel()
	e, rt, sr := newSaveEnv(t, false)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	sr.saveMu.Lock()
	sr.saving, sr.release = make(chan struct{}), make(chan struct{})
	sr.saveMu.Unlock()
	waitFor(t, "a sleep under way", func() bool {
		e.sched.sleepIdle(t.Context())
		select {
		case <-sr.saving:
			return true
		case <-time.After(20 * time.Millisecond):
			return false
		}
	})
	sr.saveMu.Lock()
	sr.saving = nil
	sr.saveMu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if _, err := e.sched.Inject(ctx, run.ID, e.member.ID, domain.AgentPrompt{Text: "not yet"}, false, nil); err != nil {
		t.Fatalf("a prompt to a session falling asleep: %v", err)
	}
	if state := containerState(e.container(t, run.ID)); state != "running" || !adopted(rt) {
		t.Fatalf("the prompt left the VM %s with %d agents, want it running with the one it had", state, len(rt.all()))
	}
	waitItems(t, e.sched, run.ID, "a turn after the ended sleep", turnEnded("end_turn", 2))
}

// A prompt that arrives while the sleep still asks the guest whether it is
// busy, before there is a save to end, ends the sleep once it gets there.
func TestAPromptBeforeTheSaveStartsEndsTheSleep(t *testing.T) {
	t.Parallel()
	e, rt, _ := newSaveEnv(t, false)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	probing, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.rt.mu.Lock()
	e.rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		if slices.Contains(argv, guestCPUScript) {
			once.Do(func() {
				close(probing)
				<-release
			})
			return 0, "0\n", nil
		}
		return 0, "", nil
	}
	e.rt.mu.Unlock()
	waitFor(t, "a sleep asking the guest", func() bool {
		e.sched.sleepIdle(t.Context())
		select {
		case <-probing:
			return true
		case <-time.After(20 * time.Millisecond):
			return false
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	sent := make(chan error, 1)
	go func() {
		_, err := e.sched.Inject(ctx, run.ID, e.member.ID, domain.AgentPrompt{Text: "not yet"}, false, nil)
		sent <- err
	}()
	waitFor(t, "the prompt waiting for the sleep", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.runs[run.ID].wakeWaits
	})
	sub := e.subscribe(t)
	close(release)
	if err := <-sent; err != nil {
		t.Fatalf("a prompt to a session about to fall asleep: %v", err)
	}
	if state := containerState(e.container(t, run.ID)); state != "running" || !adopted(rt) {
		t.Fatalf("the prompt left the VM %s with %d agents, want it running with the one it had", state, len(rt.all()))
	}
	waitItems(t, e.sched, run.ID, "a turn after the ended sleep", turnEnded("end_turn", 2))
	for {
		select {
		case ev := <-sub.Events():
			if p, ok := ev.Payload.(events.RunSleepPayload); ok && p.AsleepSince != nil {
				t.Fatalf("the session slept before the prompt reached it: %+v", ev.Payload)
			}
			continue
		default:
		}
		break
	}
}

// A save the memory guard makes is for memory the host lacks: a prompt that
// arrives during it waits for the save and restores the session.
func TestAPromptWaitsForASaveTheMemoryGuardMakes(t *testing.T) {
	t.Parallel()
	e, rt, sr := newSaveEnv(t, false)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	sr.saveMu.Lock()
	sr.saving, sr.release = make(chan struct{}), make(chan struct{})
	sr.saveMu.Unlock()
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
	cid := e.cid(t, run.ID)
	saved := make(chan bool)
	waitFor(t, "the memory guard's save under way", func() bool {
		go func() {
			done, _ := e.sched.heldSave(memoryCandidate{e: entry, cid: cid, idle: true}, false)
			saved <- done
		}()
		select {
		case <-sr.saving:
			return true
		case <-saved:
			return false
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	sent := make(chan error, 1)
	go func() {
		_, err := e.sched.Inject(ctx, run.ID, e.member.ID, domain.AgentPrompt{Text: "after the save"}, false, nil)
		sent <- err
	}()
	waitFor(t, "the prompt waiting for the save", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return entry.wakeWaits
	})
	close(sr.release)
	if !<-saved {
		t.Fatal("the prompt ended the memory guard's save")
	}
	if err := <-sent; err != nil {
		t.Fatalf("a prompt to a session the memory guard saves: %v", err)
	}
	sr.saveMu.Lock()
	restores := sr.restores
	sr.saveMu.Unlock()
	if restores != 1 || !adopted(rt) {
		t.Fatalf("the prompt restored the session %d times with %d agents, want once with the one it had", restores, len(rt.all()))
	}
	waitItems(t, e.sched, run.ID, "a turn after the wake", turnEnded("end_turn", 2))
}

// A server that shuts down while a VM is being saved lets the save finish
// instead of stopping the VM.
func TestAShutdownDuringASaveDoesNotStopTheVM(t *testing.T) {
	t.Parallel()
	e, _, sr := newSaveEnv(t, false)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	sr.saveMu.Lock()
	sr.saving, sr.release = make(chan struct{}), make(chan struct{})
	sr.saveErr = errors.New("the save was cut short")
	sr.saveMu.Unlock()
	waitFor(t, "a save started", func() bool {
		e.sched.sleepIdle(t.Context())
		select {
		case <-sr.saving:
			return true
		case <-time.After(20 * time.Millisecond):
			return false
		}
	})
	closed := make(chan error, 1)
	go func() { closed <- e.sched.Close() }()
	time.Sleep(50 * time.Millisecond)
	close(sr.release)
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if state := containerState(e.container(t, run.ID)); state != "running" {
		t.Fatalf("container is %s after a save the shutdown cut short, want running for the next server to save", state)
	}
	sc, err := e.sched.readSidecar(run.ID)
	if err != nil || sc.AsleepSince == nil {
		t.Fatalf("sidecar after the cut save = %+v, %v; want it asleep", sc, err)
	}
}

// Killing or closing a sleeping VM wakes it first, so its processes end and
// its work is committed as in a running session.
func TestKillingOrClosingASleepingVMWakesItFirst(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"kill", "close"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			e, _, sr := newSaveEnv(t, false)
			run := e.launchACP(t, "say pong")
			waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
			e.sleepRun(t, run.ID)
			c := e.container(t, run.ID)
			var mu sync.Mutex
			var committedUp []bool
			e.git.commitHook = func(_ domain.RunID, _ string) {
				mu.Lock()
				defer mu.Unlock()
				committedUp = append(committedUp, containerState(c) != "stopped" && !sr.isSaved(c.id))
			}
			var err error
			if how == "kill" {
				err = e.sched.Kill(t.Context(), run.ID, e.member.ID)
			} else {
				err = e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunAbandoned)
			}
			if err != nil {
				t.Fatalf("%s of a sleeping VM: %v", how, err)
			}
			if sr.restores != 1 {
				t.Fatalf("%s restored %d times, want once", how, sr.restores)
			}
			if how == "close" {
				mu.Lock()
				up := slices.Clone(committedUp)
				mu.Unlock()
				if len(up) == 0 || !up[0] || e.git.published[run.ID] == 0 {
					t.Fatalf("the close committed %v (true: the VM ran) and published %d times; want a commit made in the running VM and a published branch", up, e.git.published[run.ID])
				}
			}
			waitFor(t, "the session ended", func() bool {
				got, _ := e.db.GetRun(t.Context(), run.ID)
				return got.Status.Terminal()
			})
		})
	}
}

// A kill whose restore dropped the saved state, as the VM runtime does once
// the guest wrote its disks, starts the session again from its disk, with
// no boot error to acknowledge, and ends it.
func TestKillingASleepingVMThatCannotWakeEndsIt(t *testing.T) {
	t.Parallel()
	e, _, sr := newSaveEnv(t, false)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	sr.saveMu.Lock()
	sr.restoreErr, sr.restoreLoses = errors.New("restore: monitor exited"), true
	sr.saveMu.Unlock()
	if err := e.sched.Kill(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Kill of a VM that cannot wake: %v", err)
	}
	if sr.command(e.cid(t, run.ID)) == nil {
		t.Fatal("the kill did not start the session again from its disk")
	}
	waitFor(t, "the session ended", func() bool {
		got, _ := e.db.GetRun(t.Context(), run.ID)
		return got.Status.Terminal()
	})
}

// A sleeping Standard session VM takes no mail on its own, so mail wakes it.
func TestMailWakesASleepingStandardVM(t *testing.T) {
	t.Parallel()
	e, _, sr := newSaveEnv(t, false)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the container running", func() bool { return containerState(e.container(t, run.ID)) == "running" })
	e.sched.mu.Lock()
	e.sched.runs[run.ID].activity = domain.ActivityAnswered
	e.sched.mu.Unlock()
	e.sleepRun(t, run.ID)
	if !sr.isSaved(e.cid(t, run.ID)) {
		t.Fatal("a Standard VM was not saved")
	}
	if !e.sched.Wakeable(run.ID) {
		t.Fatal("a sleeping Standard VM is not wakeable for mail")
	}
	if err := e.sched.Wake(t.Context(), run.ID, "mail"); err != nil {
		t.Fatalf("Wake: %v", err)
	}
	if e.sched.Sleep(run.ID).AsleepSince != nil || sr.restores != 1 {
		t.Fatal("mail did not restore the Standard VM")
	}
}

func TestAVMWhoseStateCannotBeRestoredStartsFromItsDisk(t *testing.T) {
	t.Parallel()
	e, rt, sr := newSaveEnv(t, true)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	sr.saveMu.Lock()
	sr.restoreErr = errors.New("restore: the saved state was written by another kernel\nconsole.log:\nKernel panic")
	sr.saveMu.Unlock()
	sub := e.subscribe(t)

	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "after sleep"}, false, nil); err != nil {
		t.Fatalf("a prompt to a session whose state is lost: %v", err)
	}
	if state := containerState(e.container(t, run.ID)); state != "running" {
		t.Fatalf("container is %s after the fallback, want running", state)
	}
	execs := rt.all()
	if methods := execs[len(execs)-1].agent.Methods(); len(execs) != 2 || !slices.Contains(methods, acp.AgentMethodSessionResume) {
		t.Fatalf("fell back with %d agents, the last calling %v; want a second one resuming the conversation", len(execs), methods)
	}
	waitItems(t, e.sched, run.ID, "a turn after the fallback", turnEnded("end_turn", 2))
	waitItems(t, e.sched, run.ID, "the fallback's notice", noticed("Woke from sleep", "another kernel"))
	note := waitTimelineEvent(t, sub, run.ID, events.TimelineNote).Payload.(events.TimelinePayload).Message
	if !strings.Contains(note, "Processes and terminals that were running were stopped") || !strings.HasSuffix(note, "another kernel") {
		t.Fatalf("the timeline says %q of a wake that lost the session's processes", note)
	}
}

// A wake that started a session from its disk and then could not reattach
// to it saves it again with no processes: the timeline and the wake's error
// still say what was lost.
func TestAColdStartWhoseReattachFailsNotesTheLostProcesses(t *testing.T) {
	t.Parallel()
	e, rt, sr := newSaveEnv(t, true)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	sr.saveMu.Lock()
	sr.restoreErr = errors.New("restore: the saved state was written by another kernel\nconsole.log:\nKernel panic")
	sr.saveMu.Unlock()
	rt.mu.Lock()
	rt.startErr = errors.New("the agent did not start")
	rt.mu.Unlock()
	sub := e.subscribe(t)

	err := e.sched.WakeRun(t.Context(), run.ID, e.member.ID)
	if err == nil || !strings.Contains(err.Error(), "the agent did not start") || !strings.Contains(err.Error(), "without its processes, as its restore failed: restore: the saved state was written by another kernel") || strings.Contains(err.Error(), "Kernel panic") {
		t.Fatalf("WakeRun = %v; want the reattach's error and the first line of the restore's", err)
	}
	if !sr.isSaved(e.cid(t, run.ID)) {
		t.Fatal("the cold-started VM was not saved again")
	}
	note := waitTimelineEvent(t, sub, run.ID, events.TimelineNote).Payload.(events.TimelinePayload).Message
	if !strings.Contains(note, "Processes and terminals that were running were stopped") || !strings.HasSuffix(note, "another kernel") {
		t.Fatalf("the timeline says %q of a wake that lost the session's processes", note)
	}
}

// An agent that cannot restore its conversation in a new process keeps its
// saved state through a failed restore, for the next wake to try again.
func TestAFailedRestoreOfAnAgentThatCannotResumeKeepsItsState(t *testing.T) {
	t.Parallel()
	e, rt, sr := newSaveEnv(t, false)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	sr.saveMu.Lock()
	sr.restoreErr = errors.New("restore: monitor exited")
	sr.saveMu.Unlock()
	_, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "wake"}, false, nil)
	if err == nil || !strings.Contains(err.Error(), "monitor exited") || !strings.Contains(err.Error(), "cannot restore its conversation") {
		t.Fatalf("Inject = %v, want the restore's error and why it did not start from disk", err)
	}
	state := e.sched.Sleep(run.ID)
	if state.AsleepSince == nil || !state.Saved || !sr.isSaved(e.cid(t, run.ID)) || !strings.Contains(state.WakeError, "monitor exited") {
		t.Fatalf("sleep state after a failed restore = %+v", state)
	}
	sr.saveMu.Lock()
	sr.restoreErr = nil
	sr.saveMu.Unlock()
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "wake"}, false, nil); err != nil {
		t.Fatalf("the next prompt: %v", err)
	}
	if !adopted(rt) {
		t.Fatal("the second restore did not reattach to the saved agent")
	}
}

// A VM that stopped while asleep before it was saved, as one the kernel
// killed while a server restart had it waiting for its save, starts again
// from its disk on the next wake, whatever its agent.
func TestAWakeStartsAVMThatStoppedBeforeItWasSavedFromItsDisk(t *testing.T) {
	t.Parallel()
	e, _, sr := newSaveEnv(t, false)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	sr.saveMu.Lock()
	delete(sr.saved, e.cid(t, run.ID))
	sr.saveMu.Unlock()
	e.sched.mu.Lock()
	e.sched.runs[run.ID].asleepSaved = false
	e.sched.mu.Unlock()
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "wake"}, false, nil); err != nil {
		t.Fatalf("Inject = %v, want the VM started from its disk", err)
	}
	if got, _ := e.db.GetRun(t.Context(), run.ID); got.Status.Terminal() || containerState(e.container(t, run.ID)) != "running" {
		t.Fatalf("the session is %s in a %s VM, want it open and running", got.Status, containerState(e.container(t, run.ID)))
	}
}

// A restore that failed once the guest ran left the VM running with every
// process; the wake takes it up.
func TestAWakeTakesUpAGuestAFailedRestoreLeftRunning(t *testing.T) {
	t.Parallel()
	e, rt, sr := newSaveEnv(t, false)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	sr.saveMu.Lock()
	sr.restoreErr, sr.restoreLate = errors.New("restore: set the clock"), true
	sr.saveMu.Unlock()
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "wake"}, false, nil); err != nil {
		t.Fatalf("Inject: %v", err)
	}
	if !adopted(rt) {
		t.Fatal("the wake did not take up the running guest's agent")
	}
	waitItems(t, e.sched, run.ID, "a turn after the wake", turnEnded("end_turn", 2))
}

// A closed VM keeps its disks and no memory, and Relaunch starts it from
// them with a command that does not run the task again.
func TestAClosedVMKeepsOnlyItsDisksAndRelaunchStartsItFromThem(t *testing.T) {
	t.Parallel()
	e, rt, sr := newSaveEnv(t, false)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	cid := e.cid(t, run.ID)
	if state := e.sched.Sleep(run.ID); state.AsleepSince == nil || state.Saved || sr.isSaved(cid) || containerState(e.container(t, run.ID)) != "stopped" {
		t.Fatalf("a closed VM was not stopped without saved memory at the close: %+v, container %s", state, containerState(e.container(t, run.ID)))
	}

	s2 := e.restartACP(t)
	if state := s2.Sleep(run.ID); state.AsleepSince == nil || state.Saved {
		t.Fatalf("the restart lost the closed session's stop: %+v", state)
	}
	before := len(rt.all())
	if _, err := s2.Relaunch(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Relaunch: %v", err)
	}
	if containerState(e.container(t, run.ID)) != "running" || !slices.Equal(sr.command(cid), wrapTUICommand(coordtransport.MountDir, nil)) {
		t.Fatalf("Relaunch left the VM %s with the command %q, want it running a bare shell", containerState(e.container(t, run.ID)), sr.command(cid))
	}
	if methods := rt.all()[before].agent.Methods(); !slices.Contains(methods, acp.AgentMethodSessionResume) {
		t.Fatalf("reopened with %v, want session/resume", methods)
	}
	if _, err := s2.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "after reopen"}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitItems(t, s2, run.ID, "a turn after reopening", turnEnded("end_turn", 2))
	waitItems(t, s2, run.ID, "the relaunch's notice", noticed("Relaunched", "from its disk"))
}

// forgetConversations makes every agent started from now on refuse to
// restore a conversation, as omp's does.
func forgetConversations(rt *acpRuntime) {
	fix := bytes.Replace(rt.fixture.Initialize, []byte(`"loadSession": true`), []byte(`"loadSession": false`), 1)
	rt.fixture.Initialize = bytes.Replace(fix, []byte(`"resume": {}`), []byte(`"list": {}`), 1)
}

// An agent that cannot restore its conversation starts a new one in a VM
// that started from its disk with no saved memory to go back to: a closed
// session's, and an open one's whose saved memory is gone.
func TestAVMStartedFromItsDiskStartsANewConversationWhenTheAgentCannotRestoreIts(t *testing.T) {
	t.Parallel()
	for _, closed := range []bool{true, false} {
		t.Run(map[bool]string{true: "closed", false: "asleep"}[closed], func(t *testing.T) {
			t.Parallel()
			e, rt, sr := newSaveEnv(t, false)
			run := e.launchACP(t, "say pong")
			waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
			forgetConversations(rt)
			var err error
			if closed {
				if err = e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err == nil {
					_, err = e.sched.Relaunch(t.Context(), run.ID, e.member.ID)
				}
			} else {
				e.sleepRun(t, run.ID)
				if err = sr.Stop(t.Context(), e.cid(t, run.ID), 0); err == nil {
					_, err = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "wake"}, false, nil)
				}
			}
			if err != nil {
				t.Fatalf("starting the session from its disk: %v", err)
			}
			execs := rt.all()
			if methods := execs[len(execs)-1].agent.Methods(); !slices.Contains(methods, acp.AgentMethodSessionNew) {
				t.Fatalf("the agent started from disk called %v, want session/new", methods)
			}
			waitItems(t, e.sched, run.ID, "the new conversation's notice", noticed("Started a new agent conversation", "could not be restored"))
			if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "carry on"}, false, nil); err != nil {
				t.Fatalf("a prompt to the new conversation: %v", err)
			}
		})
	}
}

// A closed Standard VM starts from its disk with the agent's terminal on the
// conversation it reported and nothing behind it for when that is gone,
// and never with its launch command, which holds the task.
func TestARelaunchedStandardVMReopensItsConversationInsteadOfRunningItsTask(t *testing.T) {
	t.Parallel()
	var sr *saveRuntime
	e := newSwitchEnv(t, func(cfg *Config) {
		sr = &saveRuntime{acpRuntime: cfg.Runtime.(*acpRuntime), saved: map[runtime.ID]string{}}
		cfg.Runtime = sr
	})
	run := e.launch(t, "fix the flaky test", domain.LaunchTUI)
	waitFor(t, "the container running", func() bool { return containerState(e.container(t, run.ID)) == "running" })
	e.sched.mu.Lock()
	// No idle wake, as a session launched by a server that recorded none.
	e.sched.runs[run.ID].agentSessionID, e.sched.runs[run.ID].idleWake = "sess-1", false
	e.sched.mu.Unlock()
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sched.Relaunch(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Relaunch: %v", err)
	}
	sc, err := e.sched.readSidecar(run.ID)
	if err != nil || !sc.IdleWake || sc.ConversationError != "" {
		t.Fatalf("sidecar %+v (%v), want the idle wake the new terminal loads and an agent that runs", sc, err)
	}
	command := sr.command(e.cid(t, run.ID))
	if len(command) < 3 || !slices.Equal(command[:len(command)-3], wrapTUICommand(coordtransport.CloudfieldMountDir, nil)) {
		t.Fatalf("the VM starts from its disk with %q, want the supervisor running a script", command)
	}
	if script := command[len(command)-1]; strings.Contains(script, "fix the flaky test") || !strings.Contains(script, "exec 'omp' '--auto-approve'") || !strings.Contains(script, "'--resume=sess-1'") {
		t.Fatalf("the script is %q, want omp without the task, resuming the conversation", script)
	}
	if next, err := os.ReadFile(filepath.Join(e.coord.root, string(run.ID), coordtransport.NextCommandName)); err == nil {
		t.Fatalf("the boot left a next command %q, want none: a resume that fails leaves a shell", next)
	}
	if got, _ := e.db.GetRun(t.Context(), run.ID); got.Status != domain.RunNeedsAttention || containerState(e.container(t, run.ID)) != "running" {
		t.Fatalf("the relaunched session is %s in a %s VM", got.Status, containerState(e.container(t, run.ID)))
	}
}

// A Standard VM that starts from its disk with no conversation Cloudfield
// can bring back runs a login shell under one line that says why, and the
// session says its agent is not running: no new conversation starts by
// itself.
func TestABootWithNoRecordedConversationIsAShellWithALine(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, agent, session, why, line string }{
		{"none recorded", "omp", "", "no conversation was recorded",
			"no agent was started: no conversation was recorded. omp's own resume command opens earlier conversations."},
		{"no resume command", "pi", "sess-1", "Cloudfield has no resume command for pi",
			"no agent was started: Cloudfield has no resume command for pi. The recorded conversation is sess-1. pi's own resume command opens earlier conversations."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var sr *saveRuntime
			e := newSwitchEnv(t, func(cfg *Config) {
				sr = &saveRuntime{acpRuntime: cfg.Runtime.(*acpRuntime), saved: map[runtime.ID]string{}}
				cfg.Runtime = sr
			})
			installInHome(t, e.testEnv, tc.agent)
			run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "fix the flaky test", tc.agent, domain.LaunchTUI)
			if err != nil {
				t.Fatal(err)
			}
			e.sup.run = run.ID
			waitFor(t, "the container running", func() bool { return containerState(e.container(t, run.ID)) == "running" })
			e.sched.mu.Lock()
			e.sched.runs[run.ID].agentSessionID, e.sched.runs[run.ID].idleWake = tc.session, true
			e.sched.mu.Unlock()
			if err = e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
				t.Fatal(err)
			}
			// What the supervisor of a boot with no command writes.
			e.sup.setState("shell\n")
			reply, err := e.sched.Relaunch(t.Context(), run.ID, e.member.ID)
			if err != nil {
				t.Fatalf("Relaunch: %v", err)
			}
			if reply.Status != domain.RunNeedsAttention || reply.Reason != agentNotRunningReason+tc.why {
				t.Fatalf("Relaunch answered %s (%q), want the row that says no agent runs", reply.Status, reply.Reason)
			}
			if command := sr.command(e.cid(t, run.ID)); !slices.Equal(command, wrapShell(coordtransport.CloudfieldMountDir, tc.line)) {
				t.Fatalf("the VM starts from its disk with %q, want a login shell under %q", command, tc.line)
			}
			if ran := e.sup.ran(); len(ran) != 0 {
				t.Fatalf("the boot swapped in %q, want no agent started", ran)
			}
			sc, err := e.sched.readSidecar(run.ID)
			if err != nil || sc.IdleWake || sc.ConversationError != tc.why || sc.Resumable {
				t.Fatalf("sidecar %+v (%v), want no idle wake and the agent not running: %s", sc, err, tc.why)
			}
			if got, _ := e.db.GetRun(t.Context(), run.ID); got.Status != domain.RunNeedsAttention || got.Reason != agentNotRunningReason+tc.why {
				t.Fatalf("the relaunched session is %s (%q), want it parked with why no agent runs", got.Status, got.Reason)
			}
			if state := e.sched.Sleep(run.ID); state.ConversationError != tc.why || state.ConversationResumable {
				t.Fatalf("the session's record = %+v, want the agent not running and no Resume", state)
			}
			e.pty.mu.Lock()
			noted := slices.ContainsFunc(e.pty.annotations, func(a fakeInject) bool {
				return a.run == run.ID && strings.Contains(a.message, "No agent was started: "+tc.why+". The agent's terminal runs a shell.")
			})
			e.pty.mu.Unlock()
			if !noted {
				t.Fatal("the terminal was not told that no agent was started")
			}
		})
	}
}

// A failed Relaunch of a closed VM rolls back and can be retried. Its
// agent starts again from the disks, so a request the closed agent had open
// is gone, even from the sidecar the rollback saves.
func TestARelaunchOfAClosedVMThatFailsCanBeRetried(t *testing.T) {
	t.Parallel()
	e, _, sr := newSaveEnv(t, false)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	e.sched.mu.Lock()
	e.sched.runs[run.ID].pendingInputs = []domain.RunInputRequest{{ID: "permission-1", SessionID: "session-1", Kind: "permission"}}
	e.sched.mu.Unlock()
	e.rt.mu.Lock()
	e.rt.attachHook = func(context.Context, runtime.ID) (runtime.Attachment, error) {
		return nil, errors.New("attach refused")
	}
	e.rt.mu.Unlock()
	if _, err := e.sched.Relaunch(t.Context(), run.ID, e.member.ID); err == nil {
		t.Fatal("Relaunch succeeded with its attach refused")
	}
	if state := e.sched.Sleep(run.ID); state.AsleepSince == nil || sr.isSaved(e.cid(t, run.ID)) || containerState(e.container(t, run.ID)) != "stopped" {
		t.Fatalf("the failed Relaunch left the closed VM %s, %+v; want it stopped on its disks again", containerState(e.container(t, run.ID)), state)
	}
	e.sched.mu.Lock()
	kept := e.sched.runs[run.ID].pendingInputs
	e.sched.mu.Unlock()
	if sc, err := e.sched.readSidecar(run.ID); err != nil || len(sc.PendingInputs) != 0 || len(kept) != 0 {
		t.Fatalf("after the failed Relaunch: requests %v in memory, sidecar %+v (%v); want none", kept, sc.PendingInputs, err)
	}
	e.rt.mu.Lock()
	e.rt.attachHook = nil
	e.rt.mu.Unlock()
	if _, err := e.sched.Relaunch(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Relaunch after a failed one: %v", err)
	}
	if containerState(e.container(t, run.ID)) != "running" {
		t.Fatal("the second Relaunch left the VM stopped")
	}
}

// A closed VM whose close could not stop it stays awake for the sleep sweep
// and the memory guard to stop. A restart that finds one marked asleep and
// still up, as a server stopped mid-stop leaves it, stops it without saving
// its memory.
func TestARestartStopsAClosedVMWithoutSavingIt(t *testing.T) {
	t.Parallel()
	e, _, sr := newSaveEnv(t, false)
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
	waitFor(t, "the closed VM stopped", func() bool { return containerState(e.container(t, run.ID)) == "stopped" })
	if state := s2.Sleep(run.ID); state.AsleepSince == nil || state.Saved || sr.isSaved(e.cid(t, run.ID)) {
		t.Fatalf("the restart left the closed VM %+v, saved %v; want it asleep on its disks", state, sr.isSaved(e.cid(t, run.ID)))
	}
}

func TestASavedRunWakesWithItsAgentAfterARestart(t *testing.T) {
	t.Parallel()
	e, rt, sr := newSaveEnv(t, false)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	s2 := e.restartACP(t)
	if state := s2.Sleep(run.ID); state.AsleepSince == nil || !state.Saved {
		t.Fatalf("the restart lost the session's sleep: %+v", state)
	}
	if _, err := s2.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "after restart"}, false, nil); err != nil {
		t.Fatal(err)
	}
	if sr.restores != 1 || !adopted(rt) {
		t.Fatalf("the wake after a restart did not reattach to the saved agent: %d restores, %d agents", sr.restores, len(rt.all()))
	}
	if state := containerState(e.container(t, run.ID)); state != "running" {
		t.Fatalf("the wake left the VM, saved paused, %s", state)
	}
	waitItems(t, s2, run.ID, "a turn after the restart", turnEnded("end_turn", 2))
}

// A stop that cuts a wake short while it reattaches to the agent's keeper
// leaves the keeper running and recorded, and the next server's wake adopts
// it instead of starting another agent beside it.
func TestAStopDuringAWakesReattachKeepsTheAgentForTheNextServer(t *testing.T) {
	t.Parallel()
	e, rt, _ := newSaveEnv(t, false)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	rt.mu.Lock()
	rt.onAttach = func() error {
		e.sched.superCancel()
		return context.Canceled
	}
	rt.mu.Unlock()
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "during the stop"}, false, nil); err == nil {
		t.Fatal("a wake the stop cut short reported success")
	}
	rt.mu.Lock()
	rt.onAttach = nil
	rt.mu.Unlock()
	if sc, err := e.sched.readSidecar(run.ID); err != nil || sc.AgentKeeper == nil || len(rt.all()) != 1 || rt.all()[0].exited() {
		t.Fatalf("the cut wake left the sidecar %+v, %v and %d agents, the first exited %v; want the keeper recorded and running alone",
			sc, err, len(rt.all()), rt.all()[0].exited())
	}

	s2 := e.restartACP(t)
	if _, err := s2.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "after restart"}, false, nil); err != nil {
		t.Fatal(err)
	}
	if !adopted(rt) {
		t.Fatalf("the next server's wake did not adopt the keeper: %d agents", len(rt.all()))
	}
	waitItems(t, s2, run.ID, "a turn after the restart", turnEnded("end_turn", 2))
}

// Low disk takes a closed session's VM, whose work is on its branch, before
// the saved memory of an open one, and leaves one a Relaunch is starting:
// its capacity reservation is what runs the reclaim.
func TestDiskReclaimRemovesAClosedVMBeforeAnOpenSessionsSavedMemory(t *testing.T) {
	t.Parallel()
	e, _, sr := newSaveEnv(t, true)
	open := e.launchACP(t, "say pong")
	waitItems(t, e.sched, open.ID, "the open session's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, open.ID)
	var closed [2]*domain.Run
	for i := range closed {
		closed[i] = e.launchACP(t, "say pong")
		waitItems(t, e.sched, closed[i].ID, "the closed session's turn", turnEnded("end_turn", 1))
		if err := e.sched.CloseRun(t.Context(), closed[i].ID, e.member.ID, domain.RunMerged); err != nil {
			t.Fatal(err)
		}
	}
	e.sched.mu.Lock()
	e.sched.runs[closed[0].ID].relaunching++
	e.sched.mu.Unlock()
	sandboxDisk(e, 100<<30, 1<<30, 79<<30, closed[1])
	e.sched.reclaimDisk(t.Context(), "")
	if e.rt.byName(string(closed[1].ID)) != nil || e.rt.byName(string(closed[0].ID)) == nil || !sr.isSaved(e.cid(t, open.ID)) {
		t.Fatalf("reclaim left the closed VM %t, the one being relaunched %t and the open session's saved memory %t; want only the VM of the closed session nobody is relaunching freed",
			e.rt.byName(string(closed[1].ID)) != nil, e.rt.byName(string(closed[0].ID)) != nil, sr.isSaved(e.cid(t, open.ID)))
	}
}

func TestDiskReclaimDropsASavedStateAndTheWakeStartsFromDisk(t *testing.T) {
	t.Parallel()
	e, rt, sr := newSaveEnv(t, true)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	saved := e.sched.savedByAge()
	if len(saved) != 1 {
		t.Fatalf("saved sessions = %d, want 1", len(saved))
	}
	// The sleep holds the run's lifecycle lock a moment after it is
	// recorded, and reclaim skips a run whose lock is held.
	var note string
	waitFor(t, "the saved state dropped", func() bool {
		var err error
		note, err = e.sched.dropSavedState(t.Context(), saved[0])
		if err != nil {
			t.Fatal(err)
		}
		return note != ""
	})
	if !strings.Contains(note, "starts again from its disk") {
		t.Fatalf("dropSavedState note = %q", note)
	}
	if sr.isSaved(e.cid(t, run.ID)) || e.sched.Sleep(run.ID).Saved || len(e.sched.savedByAge()) != 0 {
		t.Fatal("the saved state was not dropped")
	}
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "after reclaim"}, false, nil); err != nil {
		t.Fatal(err)
	}
	if len(rt.all()) != 2 {
		t.Fatalf("agents after the cold start = %d, want a second one", len(rt.all()))
	}
	waitItems(t, e.sched, run.ID, "a turn after the cold start", turnEnded("end_turn", 2))
}
