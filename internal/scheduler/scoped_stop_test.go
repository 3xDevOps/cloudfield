package scheduler

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/repotoken"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

type scopedVMs struct{ *haltRuntime }

func (scopedVMs) SessionVMs() {}

// newScopedStopEnv's session VMs fall asleep at once, stay paused in
// memory for unloadAfter and are scoped.
func newScopedStopEnv(t *testing.T, unloadAfter time.Duration, opts ...func(*Config)) (*testEnv, *haltRuntime, runtime.ID) {
	t.Helper()
	var hr *haltRuntime
	e, _ := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime {
		hr = &haltRuntime{memoryRuntime: mr}
		return scopedVMs{hr}
	}, append([]func(*Config){func(cfg *Config) {
		cfg.VMSleepAfter, cfg.VMUnloadAfter, cfg.ScopedSessions = time.Nanosecond, unloadAfter, true
	}}, opts...)...)
	return e, hr, e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
}

func TestAScopedVMIsStoppedAtItsMarkAndWakesFromItsDisk(t *testing.T) {
	t.Parallel()
	e, hr, cid := newScopedStopEnv(t, 200*time.Millisecond)
	run := e.runOf(t, cid)
	sub := e.subscribe(t)
	e.sleepRun(t, run)
	if !hr.Halted(t.Context(), cid) || hr.isSaved(cid) {
		t.Fatal("the idle VM was not paused in memory first")
	}
	stopAtMark(t, e, e.sched, run)
	if hr.saveCount() != 0 || hr.isSaved(cid) {
		t.Fatalf("%d saves, saved %v; want no memory written", hr.saveCount(), hr.isSaved(cid))
	}
	for {
		msg := waitTimelineEvent(t, sub, run, events.TimelineNote).Payload.(events.TimelinePayload).Message
		if strings.HasPrefix(msg, "Stopped this idle session's VM and kept its disks") {
			break
		}
	}
	e.prompt(t, e.sched, run, "after the stop")
	if n := len(hr.all()); n != 2 {
		t.Fatalf("agents after the wake = %d, want a second one started from the disks", n)
	}
	waitItems(t, e.sched, run, "a turn after the wake", turnEnded("end_turn", 2))
	// The stop left no saved memory, so its wake reports no failed restore.
	e.sched.publishTimeline(t.Context(), e.ws.ID, run, "", events.TimelineNote, "the wake is over")
	for {
		msg := waitTimelineEvent(t, sub, run, events.TimelineNote).Payload.(events.TimelinePayload).Message
		if msg == "the wake is over" {
			break
		}
		if strings.Contains(msg, "could not restore") {
			t.Fatalf("the wake of a stopped VM noted %q", msg)
		}
	}
}

func TestAScopedVMStaysPausedWhereAStopWouldLoseSomething(t *testing.T) {
	t.Parallel()
	for name, lose := range map[string]func(*supervised){
		"a request waits for an answer":         func(entry *supervised) { entry.pendingInputs = []domain.RunInputRequest{{}} },
		"the agent recorded no conversation":    func(entry *supervised) { entry.agentSessionID = "" },
		"its terminal's conversation has no id": func(entry *supervised) { entry.launchMode, entry.agentSessionID = domain.LaunchTUI, "not an id" },
		"the agent resumes no conversation":     nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, hr, cid := newScopedStopEnv(t, time.Nanosecond, func(cfg *Config) { cfg.sleepAnyAgent = lose != nil })
			run := e.runOf(t, cid)
			e.sleepRun(t, run)
			e.sched.mu.Lock()
			entry := e.sched.runs[run]
			if lose != nil {
				if e.sched.staysPausedLocked(entry) {
					t.Error("the session would stay paused with nothing to lose")
				}
				lose(entry)
			}
			e.sched.mu.Unlock()
			if err := e.sched.unloadIdle(t.Context(), entry); err != errStayAwake {
				t.Fatalf("unloadIdle = %v, want the VM left as it is", err)
			}
			if !hr.Halted(t.Context(), cid) || hr.saveCount() != 0 {
				t.Fatalf("halted %v after %d saves; want the VM paused in memory", hr.Halted(t.Context(), cid), hr.saveCount())
			}
			if state := e.sched.Sleep(run); !state.InMemory {
				t.Fatalf("the session reads %+v, want it in memory", state)
			}
		})
	}
}

// stopAtMark waits for run's paused VM to be stopped with its disks kept.
func stopAtMark(t *testing.T, e *testEnv, s *Scheduler, run domain.RunID) {
	t.Helper()
	waitFor(t, "the paused VM stopped", func() bool {
		s.sleepIdle(t.Context())
		state := s.Sleep(run)
		return state.AsleepSince != nil && !state.Saved && !state.InMemory && containerState(e.container(t, run)) == "stopped"
	})
}

func TestAScopedVMWhoseWakeFailsIsStoppedAgainAndNeverSaved(t *testing.T) {
	t.Parallel()
	e, hr, cid := newScopedStopEnv(t, time.Nanosecond)
	run := e.runOf(t, cid)
	e.sleepRun(t, run)
	stopAtMark(t, e, e.sched, run)
	hr.mu.Lock()
	hr.startErr = errors.New("the agent cannot start")
	hr.mu.Unlock()
	if _, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "into a wake that fails"}, false, nil); err == nil {
		t.Fatal("a wake whose agent cannot start took a prompt")
	}
	state := e.sched.Sleep(run)
	if state.AsleepSince == nil || state.Saved || hr.saveCount() != 0 || hr.isSaved(cid) || containerState(e.container(t, run)) != "stopped" {
		t.Fatalf("after the failed wake the session reads %+v in a %s VM after %d saves; want it stopped with no memory written",
			state, containerState(e.container(t, run)), hr.saveCount())
	}
	hr.mu.Lock()
	hr.startErr = nil
	hr.mu.Unlock()
	e.prompt(t, e.sched, run, "after the failed wake")
	if containerState(e.container(t, run)) != "running" {
		t.Fatal("the session did not start from its disk after the failed wake")
	}
}

type scopedBrakedVMs struct{ *brakedHaltRuntime }

func (scopedBrakedVMs) SessionVMs() {}

// A VM a restart finds running, here one the memory brake froze, is saved
// to disk by a server without scoped sessions.
func TestARestartLeavesAScopedVMInMemory(t *testing.T) {
	t.Parallel()
	var rt *brakedHaltRuntime
	e, _ := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime {
		rt = &brakedHaltRuntime{haltRuntime: &haltRuntime{memoryRuntime: mr}, frozenVMs: &frozenVMs{}}
		return scopedBrakedVMs{rt}
	}, func(cfg *Config) {
		cfg.VMSleepAfter, cfg.VMUnloadAfter, cfg.ScopedSessions = time.Nanosecond, time.Hour, true
	})
	cid := e.launchVM(t, rt.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)
	e.sleepRun(t, run)
	rt.mu.Lock()
	rt.frozen = []runtime.ID{cid}
	rt.mu.Unlock()

	s2 := e.restartACP(t)
	if state := s2.Sleep(run); rt.saveCount() != 0 || rt.isSaved(cid) || state.AsleepSince == nil || !state.InMemory || containerState(e.container(t, run)) != "paused" {
		t.Fatalf("the restart left the session %+v in a %s VM after %d saves; want it asleep in memory with nothing written",
			state, containerState(e.container(t, run)), rt.saveCount())
	}
}

// A scheduler given scoped sessions and no stop mark starts no session, and
// one it took over from a server that had a mark is never saved.
func TestAScopedVMIsNeverSavedWithoutAStopMark(t *testing.T) {
	t.Parallel()
	e, hr, cid := newScopedStopEnv(t, time.Hour, func(cfg *Config) { cfg.VMSleepAfter = time.Hour })
	run := e.runOf(t, cid)
	waitItems(t, e.sched, run, "the task's turn", turnEnded("end_turn", 1))
	e.cfg.VMSleepAfter, e.cfg.VMUnloadAfter = time.Nanosecond, 0
	s2 := e.restartACP(t)
	for range 20 {
		s2.sleepIdle(t.Context())
		time.Sleep(10 * time.Millisecond)
	}
	if state := s2.Sleep(run); state.AsleepSince != nil || hr.saveCount() != 0 || hr.isSaved(cid) {
		t.Fatalf("without a stop mark the idle session reads %+v after %d saves; want it awake with no memory written", state, hr.saveCount())
	}
}

// vmStateTokens gives made-up tokens and records the state of the VM as
// each is asked for.
type vmStateTokens struct {
	mu     sync.Mutex
	state  func() string
	states []string
}

func (b *vmStateTokens) Token(context.Context, string) (repotoken.Token, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.states = append(b.states, b.state())
	return repotoken.Token{Value: fmt.Sprintf("made-up-token-%d", len(b.states)), ExpiresAt: time.Now().Add(time.Hour)}, nil
}

func TestAScopedVMLosesItsTokenAtItsStopAndHasANewOneBeforeItStarts(t *testing.T) {
	t.Parallel()
	for name, mark := range map[string]time.Duration{"at its stop mark": 200 * time.Millisecond, "at its disk limit": time.Hour} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			scopedVMLosesItsToken(t, mark)
		})
	}
}

// scopedVMLosesItsToken stops a paused scoped VM, at its stop mark when
// mark is short and else as one whose save would pass its disk limit.
func scopedVMLosesItsToken(t *testing.T, mark time.Duration) {
	tokens := &vmStateTokens{}
	e, hr, cid := newScopedStopEnv(t, mark, func(cfg *Config) { cfg.RepositoryTokens = tokens })
	run := e.runOf(t, cid)
	tokens.mu.Lock()
	tokens.state = func() string {
		c, err := hr.get(cid)
		if err != nil {
			return err.Error()
		}
		return containerState(c)
	}
	tokens.mu.Unlock()
	if err := e.sched.writeRepositoryToken(run, "example/alpha", repotoken.Token{Value: "made-up-token-0", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(e.sched.accountConfigRoot(), string(run), repositoryTokenDir)
	e.sleepRun(t, run)
	if len(holders(t, "made-up-token-0", dir)) != 2 {
		t.Fatal("a paused session lost its token")
	}
	if mark < time.Hour {
		stopAtMark(t, e, e.sched, run)
	} else {
		e.sched.mu.Lock()
		entry := e.sched.runs[run]
		e.sched.mu.Unlock()
		if err := entry.lockLifecycle(t.Context()); err != nil {
			t.Fatal(err)
		}
		err := e.sched.stopOverLimit(t.Context(), entry)
		entry.lifecycleMu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "the stopped VM's token removed", func() bool { return len(holders(t, "made-up-token", dir)) == 0 })
	e.prompt(t, e.sched, run, "after the stop")
	tokens.mu.Lock()
	states := tokens.states
	tokens.mu.Unlock()
	if len(states) != 1 || states[0] != "stopped" || len(holders(t, "made-up-token-1", dir)) != 2 {
		t.Fatalf("tokens were asked for with the VM %v; want one, before the VM started, and in the session's files", states)
	}
}

// A released sandbox takes the session's home and token with it, and the
// session's next sandbox starts on an empty home.
func TestAReleasedScopedSandboxLeavesNoHomeAndNoToken(t *testing.T) {
	t.Parallel()
	e, _, cid := newScopedStopEnv(t, time.Hour, func(cfg *Config) { cfg.VMSleepAfter = time.Hour })
	run := e.runOf(t, cid)
	waitItems(t, e.sched, run, "the task's turn", turnEnded("end_turn", 1))
	layer := filepath.Join(e.sched.scratchRoot(), string(run), "home")
	if err := os.WriteFile(filepath.Join(layer, ".written-in-the-session"), []byte("made-up\n"), 0o600); err != nil {
		t.Fatalf("the session's home: %v", err)
	}
	if err := e.sched.writeRepositoryToken(run, "example/alpha", repotoken.Token{Value: "made-up-token-0", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.Release(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("Release: %v", err)
	}
	e.waitReleased(t, run)
	for _, gone := range []string{layer, filepath.Join(e.sched.accountConfigRoot(), string(run))} {
		if _, err := os.Lstat(gone); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s after the release: %v, want it removed", gone, err)
		}
	}
	if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	waitAwake(t, e.sched, run)
	if left, err := os.ReadDir(layer); err != nil || len(left) != 0 {
		t.Fatalf("the next sandbox's home holds %v, %v; want it empty", left, err)
	}
}

// A sandbox planned before scoped sessions were turned on mounts the whole
// home: it is released as it sleeps, never woken, and the session's next
// sandbox is scoped.
func TestASandboxBuiltBeforeScopedSessionsIsReleasedAndNotWoken(t *testing.T) {
	t.Parallel()
	e, _, cid := newScopedStopEnv(t, time.Hour)
	run := e.runOf(t, cid)
	if sc, err := e.sched.readSidecar(run); err != nil || !sc.Scoped {
		t.Fatalf("the sandbox's record says scoped %v, %v", sc.Scoped, err)
	}
	e.sleepRun(t, run)
	e.sched.mu.Lock()
	e.sched.runs[run].scoped = false
	e.sched.mu.Unlock()
	if _, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "into the whole-home sandbox"}, false, nil); err == nil || !strings.Contains(err.Error(), "built before scoped sessions were turned on") {
		t.Fatalf("a prompt to a sandbox built unscoped: %v, want a refusal that says why", err)
	}
	e.releasePasses(t, run)
	e.waitReleased(t, run)
	if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	waitAwake(t, e.sched, run)
	e.sched.mu.Lock()
	scoped := e.sched.runs[run].scoped
	e.sched.mu.Unlock()
	if !scoped {
		t.Fatal("the session's next sandbox is not scoped")
	}
}

// A VM a server without scoped sessions halted in memory mounts the whole
// home: the next server, with them on, does not run it again to take it up.
func TestAHaltedSandboxBuiltBeforeScopedSessionsIsNotTakenUp(t *testing.T) {
	t.Parallel()
	for name, scoped := range map[string]bool{"scoped sessions turned on": true, "scoped sessions still off": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var hr *haltRuntime
			e, _ := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime {
				hr = &haltRuntime{memoryRuntime: mr}
				return scopedVMs{hr}
			}, func(cfg *Config) { cfg.VMSleepAfter, cfg.VMUnloadAfter = time.Nanosecond, time.Hour })
			cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
			run := e.runOf(t, cid)
			e.sleepRun(t, run)
			if !hr.Halted(t.Context(), cid) {
				t.Fatal("the idle VM was not halted in memory")
			}
			e.cfg.ScopedSessions = scoped
			s2 := e.restartACP(t)
			s2.takeUpHalted(t.Context())
			if n := hr.unhalts.Load(); scoped != (n == 0) {
				t.Fatalf("the next server ran the halted VM %d times with scoped sessions %v", n, scoped)
			}
			if scoped && !hr.Halted(t.Context(), cid) {
				t.Fatal("the whole-home VM runs")
			}
		})
	}
}
