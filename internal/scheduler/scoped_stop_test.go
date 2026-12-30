package scheduler

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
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
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/repotoken"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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
			// A mark the sweep in sleepRun cannot reach: it would stop the VM before lose runs.
			e, hr, cid := newScopedStopEnv(t, time.Hour, func(cfg *Config) { cfg.sleepAnyAgent = lose != nil })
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

// The operator's hold leaves a scoped session's VM as it stands at its stop
// mark: paused in memory, neither run again nor stopped, with nothing
// saved. The mark stops it once the hold is released.
func TestAHeldScopedVMStaysPausedAtItsStopMark(t *testing.T) {
	t.Parallel()
	e, hr, cid := newScopedStopEnv(t, time.Hour)
	holdsOn(e)
	ctx := t.Context()
	run := e.runOf(t, cid)
	e.sleepRun(t, run)
	if err := e.sched.HoldForOperator(ctx, run, store.HoldProvider, "report 1"); err != nil {
		t.Fatalf("hold: %v", err)
	}
	entry := e.entryOf(run)
	if err := e.sched.unloadIdle(ctx, entry); err != errStayAwake {
		t.Fatalf("unloadIdle of a held VM = %v, want the VM left as it is", err)
	}
	if state := e.sched.Sleep(run); !state.InMemory || !hr.Halted(ctx, cid) || containerState(e.container(t, run)) == "stopped" {
		t.Fatalf("the held session reads %+v, halted %v, its VM %s; want it paused in memory", state, hr.Halted(ctx, cid), containerState(e.container(t, run)))
	}
	if err := e.sched.ReleaseOperatorHold(ctx, run, HoldActor{}, "report 1 closed"); err != nil {
		t.Fatalf("release: %v", err)
	}
	if err := e.sched.unloadIdle(ctx, entry); err != nil {
		t.Fatalf("unloadIdle after the release: %v", err)
	}
	if state := e.sched.Sleep(run); state.InMemory || state.Saved || containerState(e.container(t, run)) != "stopped" || hr.unhalts.Load() != 0 || hr.saveCount() != 0 {
		t.Fatalf("after the release the session reads %+v, its VM %s after %d unhalts and %d saves; want it stopped as it stood, with its disks kept",
			state, containerState(e.container(t, run)), hr.unhalts.Load(), hr.saveCount())
	}
}

// A stop would lose the request a scoped session sleeps with, and none of
// its memory is saved: a wake that fails leaves its VM halted in memory
// with the request, and the same answer, sent again, reaches the agent
// once.
func TestAFailedWakeLeavesAScopedVMHaltedWithItsRequest(t *testing.T) {
	t.Parallel()
	e, hr, cid := newScopedStopEnv(t, time.Hour, func(cfg *Config) { cfg.SleepWaiting = true })
	ctx := t.Context()
	run := e.runOf(t, cid)
	e.prompt(t, e.sched, run, acpmock.PromptAskPermission)
	waitFor(t, "the agent's request", func() bool { return len(e.sched.PendingInputs(run)) == 1 })
	request := e.sched.PendingInputs(run)[0]
	e.sleepRun(t, run)
	if state := e.sched.Sleep(run); !state.InMemory || !hr.Halted(ctx, cid) || !e.sched.holdsCard(run) {
		t.Fatalf("the waiting session is %+v, halted %v, with its request %v; want it halted in memory with it", state, hr.Halted(ctx, cid), e.sched.holdsCard(run))
	}

	attachFails(hr, true)
	if err := e.answer(t, run, request.ID, "allow"); err == nil {
		t.Fatal("an answer was taken while the session could not wake")
	}
	if state := e.sched.Sleep(run); !state.InMemory || !hr.Halted(ctx, cid) || hr.saveCount() != 0 || hr.isSaved(cid) ||
		containerState(e.container(t, run)) == "stopped" || !e.sched.holdsCard(run) || len(e.sched.PendingInputs(run)) != 1 {
		t.Fatalf("the failed wake left the session %+v, halted %v after %d saves, its VM %s, with its request %v and %d pending; want it halted in memory with the request",
			state, hr.Halted(ctx, cid), hr.saveCount(), containerState(e.container(t, run)), e.sched.holdsCard(run), len(e.sched.PendingInputs(run)))
	}

	attachFails(hr, false)
	if err := e.answer(t, run, request.ID, "allow"); err != nil {
		t.Fatalf("the retry: %v", err)
	}
	items := waitItems(t, e.sched, run, "the turn that asked", turnEnded("end_turn", 2))
	if n := strings.Count(spoken(items, "assistant"), "permission: allow"); n != 1 {
		t.Fatalf("the agent got the answer %d times, want once", n)
	}
	if hr.saveCount() != 0 {
		t.Fatalf("%d saves of a scoped session's memory, want none", hr.saveCount())
	}
}

// holdsTheAwakeSession reports whether run holds the one awake session the
// settings allow on s: it is listed awake, and another session's start is
// refused for it.
func holdsTheAwakeSession(t *testing.T, e *testEnv, s *Scheduler, run domain.RunID) bool {
	t.Helper()
	listed := slices.ContainsFunc(s.AwakeSessions(), func(h domain.AwakeSession) bool { return h.Run == run })
	hold, err := s.admitLaunch(t.Context(), domain.StartAsk{Run: "run-other", Member: e.member.ID})
	if err == nil {
		hold.release()
	}
	if refused := errors.Is(err, ErrAwakeLimit); refused != listed {
		t.Fatalf("the session is listed awake %v while another start is answered %v", listed, err)
	}
	return listed
}

func failingHalt() error { return errors.New("halt: made to fail") }

// attachFails makes every attach to one of hr's VMs fail while fail is set:
// a wake fails before it attaches a session to the agent's keeper.
func attachFails(hr *haltRuntime, fail bool) {
	hr.fakeRuntime.mu.Lock()
	defer hr.fakeRuntime.mu.Unlock()
	hr.attachHook = nil
	if fail {
		hr.attachHook = func(context.Context, runtime.ID) (runtime.Attachment, error) {
			return nil, errors.New("attach: made to fail")
		}
	}
}

// A scoped VM that sleeps with a request, whose wake failed and which
// could not be halted again, still runs: it holds an awake session until
// its answer wakes it, and the request is answered once.
func TestAScopedVMLeftRunningByAFailedWakeHoldsItsAwakeSession(t *testing.T) {
	t.Parallel()
	var git *watchFailGit
	e, hr, cid := newScopedStopEnv(t, time.Hour, func(cfg *Config) {
		cfg.SleepWaiting = true
		git = &watchFailGit{fakeGit: cfg.Git.(*fakeGit)}
		cfg.Git = git
	})
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 1})
	ctx := t.Context()
	run := e.runOf(t, cid)
	e.prompt(t, e.sched, run, acpmock.PromptAskPermission)
	waitFor(t, "the agent's request", func() bool { return len(e.sched.PendingInputs(run)) == 1 })
	request := e.sched.PendingInputs(run)[0]
	e.sleepRun(t, run)
	if !hr.Halted(ctx, cid) || holdsTheAwakeSession(t, e, e.sched, run) {
		t.Fatal("the VM halted in memory holds an awake session, or is not halted")
	}

	git.fail.Store(true)
	hr.beforeHalt = failingHalt
	if err := e.answer(t, run, request.ID, "allow"); err == nil {
		t.Fatal("an answer was taken while the session could not wake")
	}
	if hr.Halted(ctx, cid) || containerState(e.container(t, run)) != "running" {
		t.Fatalf("the VM is %s after the failed wake and halt; this test wants it left running", containerState(e.container(t, run)))
	}
	if !holdsTheAwakeSession(t, e, e.sched, run) {
		t.Fatal("the VM left running holds no awake session")
	}
	if len(e.sched.PendingInputs(run)) != 1 || hr.saveCount() != 0 {
		t.Fatalf("%d requests pending after %d saves; want the request kept and nothing saved", len(e.sched.PendingInputs(run)), hr.saveCount())
	}

	git.fail.Store(false)
	hr.beforeHalt = nil
	if err := e.answer(t, run, request.ID, "allow"); err != nil {
		t.Fatalf("the retry: %v", err)
	}
	items := waitItems(t, e.sched, run, "the turn that asked", turnEnded("end_turn", 2))
	if n := strings.Count(spoken(items, "assistant"), "permission: allow"); n != 1 {
		t.Fatalf("the agent got the answer %d times, want once", n)
	}
}

// A scoped VM a restart found running, which could not be paused, holds an
// awake session until it stops.
func TestAScopedVMRecoveryLeftRunningHoldsItsAwakeSession(t *testing.T) {
	t.Parallel()
	e, hr, cid := newScopedStopEnv(t, time.Hour)
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 1})
	ctx := t.Context()
	run := e.runOf(t, cid)
	e.sleepRun(t, run)
	s2 := e.restartAfter(t, func() {
		if err := hr.Unhalt(ctx, cid); err != nil {
			t.Fatal(err)
		}
		hr.beforeHalt = failingHalt
	})
	waitFor(t, "the running VM to hold an awake session", func() bool {
		return slices.ContainsFunc(s2.AwakeSessions(), func(h domain.AwakeSession) bool { return h.Run == run })
	})
	if hr.Halted(ctx, cid) || containerState(e.container(t, run)) != "running" || !holdsTheAwakeSession(t, e, s2, run) {
		t.Fatalf("the VM is %s after the restart; want it running and holding the awake session", containerState(e.container(t, run)))
	}

	hr.beforeHalt = nil
	s2.mu.Lock()
	entry := s2.runs[run]
	s2.mu.Unlock()
	if err := s2.unloadIdle(ctx, entry); err != nil {
		t.Fatalf("unloadIdle at the stop mark: %v", err)
	}
	if containerState(e.container(t, run)) != "stopped" || holdsTheAwakeSession(t, e, s2, run) {
		t.Fatalf("the VM is %s after its stop and still holds an awake session, or is not stopped", containerState(e.container(t, run)))
	}
}

// settlesOnceHalted halts run's VM, which a pause that got no reply left
// running, and reports through t that the session holds its awake session
// until the halt is seen and no longer. restarted says s recovered the
// session: its pass over halted VMs, which starts behind recovery, runs a
// VM it finds halted for as long as it takes to reattach to its agent.
func settlesOnceHalted(t *testing.T, e *testEnv, s *Scheduler, hr *haltRuntime, run domain.RunID, cid runtime.ID, restarted bool) {
	t.Helper()
	ctx := t.Context()
	s.mu.Lock()
	entry := s.runs[run]
	s.mu.Unlock()
	// settleUnstopped only tries the lifecycle lock, which the pause that
	// failed may still hold.
	entry.lifecycleMu.Lock()
	entry.lifecycleMu.Unlock() //nolint:staticcheck // only waits for the holder
	s.settleUnstopped(ctx)
	if hr.Halted(ctx, cid) || !holdsTheAwakeSession(t, e, s, run) {
		t.Fatal("the VM that still runs holds no awake session, or is halted")
	}
	if err := hr.Halt(ctx, cid); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the halted VM to give up its awake session", func() bool {
		s.settleUnstopped(ctx)
		return !slices.ContainsFunc(s.AwakeSessions(), func(h domain.AwakeSession) bool { return h.Run == run })
	})
	if restarted {
		// The pass may read the VM as halted only now. This one returns
		// with the VM taken up and halted again, by it or by that pass,
		// which then leaves a VM it holds as it is.
		s.takeUpHalted(ctx)
		if takenUp(t, s, run) == nil {
			t.Fatal("the halted VM was taken up without its agent's session")
		}
	}
	if state := s.Sleep(run); holdsTheAwakeSession(t, e, s, run) || !state.InMemory || hr.saveCount() != 0 || containerState(e.container(t, run)) != "paused" {
		t.Fatalf("the halted session is %+v in a %s VM after %d saves; want it asleep in memory, holding no awake session", state, containerState(e.container(t, run)), hr.saveCount())
	}
}

// A scoped VM whose pause got no reply and which halts later holds its
// awake session until the halt is seen: another session starts after it,
// and a request it sleeps with is still answered once.
func TestAScopedVMThatHaltsLateGivesUpItsAwakeSession(t *testing.T) {
	t.Parallel()
	t.Run("after a failed wake", func(t *testing.T) {
		t.Parallel()
		var git *watchFailGit
		e, hr, cid := newScopedStopEnv(t, time.Hour, func(cfg *Config) {
			cfg.SleepWaiting = true
			git = &watchFailGit{fakeGit: cfg.Git.(*fakeGit)}
			cfg.Git = git
		})
		e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 1})
		run := e.runOf(t, cid)
		e.prompt(t, e.sched, run, acpmock.PromptAskPermission)
		waitFor(t, "the agent's request", func() bool { return len(e.sched.PendingInputs(run)) == 1 })
		request := e.sched.PendingInputs(run)[0]
		e.sleepRun(t, run)

		git.fail.Store(true)
		hr.beforeHalt = failingHalt
		if err := e.answer(t, run, request.ID, "allow"); err == nil {
			t.Fatal("an answer was taken while the session could not wake")
		}
		git.fail.Store(false)
		hr.beforeHalt = nil
		settlesOnceHalted(t, e, e.sched, hr, run, cid, false)

		if len(e.sched.PendingInputs(run)) != 1 {
			t.Fatalf("%d requests pending once halted, want the request kept", len(e.sched.PendingInputs(run)))
		}
		if err := e.answer(t, run, request.ID, "allow"); err != nil {
			t.Fatalf("the retry: %v", err)
		}
		items := waitItems(t, e.sched, run, "the turn that asked", turnEnded("end_turn", 2))
		if n := strings.Count(spoken(items, "assistant"), "permission: allow"); n != 1 {
			t.Fatalf("the agent got the answer %d times, want once", n)
		}
	})
	t.Run("after a restart", func(t *testing.T) {
		t.Parallel()
		e, hr, cid := newScopedStopEnv(t, time.Hour)
		e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 1})
		ctx := t.Context()
		run := e.runOf(t, cid)
		e.sleepRun(t, run)
		s2 := e.restartAfter(t, func() {
			if err := hr.Unhalt(ctx, cid); err != nil {
				t.Fatal(err)
			}
			hr.beforeHalt = failingHalt
		})
		waitFor(t, "the running VM to hold an awake session", func() bool {
			return slices.ContainsFunc(s2.AwakeSessions(), func(h domain.AwakeSession) bool { return h.Run == run })
		})
		hr.beforeHalt = nil
		settlesOnceHalted(t, e, s2, hr, run, cid, true)
	})
}

// A scoped VM whose stop for a reboot failed still runs: it holds an awake
// session until a stop succeeds.
func TestAScopedVMWhoseOperatorStopFailedHoldsItsAwakeSession(t *testing.T) {
	t.Parallel()
	e, hr, cid := newScopedStopEnv(t, time.Hour, func(cfg *Config) {
		cfg.Operator = &operator.Policy{VerifiedHold: func() (bool, bool) { return false, false }}
	})
	recovered(e.sched)
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 1})
	ctx := t.Context()
	run := e.runOf(t, cid)

	hr.stopErr = errors.New("stop: made to fail")
	if err := e.sched.PrepareReboot(ctx); err == nil {
		t.Fatal("the reboot was prepared over a VM that could not be stopped")
	}
	if containerState(e.container(t, run)) != "running" || !holdsTheAwakeSession(t, e, e.sched, run) {
		t.Fatalf("the VM is %s after the failed stop; want it running and holding the awake session", containerState(e.container(t, run)))
	}

	hr.stopErr = nil
	if err := e.sched.PrepareReboot(ctx); err != nil {
		t.Fatalf("PrepareReboot once the stop works: %v", err)
	}
	if containerState(e.container(t, run)) != "stopped" || holdsTheAwakeSession(t, e, e.sched, run) || hr.saveCount() != 0 {
		t.Fatalf("the VM is %s after %d saves and still holds an awake session, or is not stopped", containerState(e.container(t, run)), hr.saveCount())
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
	tokens := &vmStateTokens{}
	e, hr, cid := newScopedStopEnv(t, 200*time.Millisecond, func(cfg *Config) { cfg.RepositoryTokens = tokens })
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
	stopAtMark(t, e, e.sched, run)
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
// session's next sandbox starts with only its empty install directories.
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
	for _, name := range []string{".cloudfield-tools", "lib"} {
		entries, err := os.ReadDir(layer)
		if err != nil || len(entries) != 1 || entries[0].Name() != name || !entries[0].IsDir() {
			t.Fatalf("resumed home at %s: %v, %v; want only directory %s", layer, entries, err, name)
		}
		layer = filepath.Join(layer, name)
	}
	if left, err := os.ReadDir(layer); err != nil || len(left) != 0 {
		t.Fatalf("resumed install directory: %v, %v; want it empty", left, err)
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

// operatorScopedEnv is newScopedStopEnv with an operator whose compute
// pause paused sets, a session that is awake and idle and one paused in
// memory, each with a repository token.
func operatorScopedEnv(t *testing.T, paused *atomic.Bool, opts ...func(*Config)) (e *testEnv, hr *haltRuntime, awake, asleep domain.RunID) {
	t.Helper()
	e, hr, first := newScopedStopEnv(t, time.Hour, append([]func(*Config){func(cfg *Config) {
		cfg.RepositoryTokens = &vmStateTokens{state: func() string { return "" }}
		cfg.Operator = &operator.Policy{VerifiedHold: func() (bool, bool) { return paused.Load(), false }}
	}}, opts...)...)
	e.sched.recoveryReadyOnce.Do(func() { close(e.sched.recoveryReady) })
	asleep = e.runOf(t, first)
	e.sleepRun(t, asleep)
	if !hr.Halted(t.Context(), first) {
		t.Fatal("the idle VM was not paused in memory")
	}
	awake = e.runOf(t, e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30))
	for i, run := range []domain.RunID{awake, asleep} {
		if err := e.sched.writeRepositoryToken(run, "example/alpha", repotoken.Token{Value: fmt.Sprintf("made-up-token-%d", i), ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	return e, hr, awake, asleep
}

func tokenHolders(t *testing.T, e *testEnv, run domain.RunID) int {
	t.Helper()
	return len(holders(t, "made-up-token", filepath.Join(e.sched.accountConfigRoot(), string(run), repositoryTokenDir)))
}

// heldScopedEnv is a scoped session the operator holds, its VM paused in
// memory with a repository token. stops counts the stops of any VM, each
// of which runs the guest again first on the VM runtime.
func heldScopedEnv(t *testing.T, opts ...func(*Config)) (e *testEnv, hr *haltRuntime, run domain.RunID, stops *atomic.Int32) {
	t.Helper()
	stops = new(atomic.Int32)
	e, _ = newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime {
		mr.stopHook = func() { stops.Add(1) }
		hr = &haltRuntime{memoryRuntime: mr}
		return scopedVMs{hr}
	}, append([]func(*Config){withHolds, func(cfg *Config) {
		cfg.VMSleepAfter, cfg.VMUnloadAfter, cfg.ScopedSessions = time.Nanosecond, time.Hour, true
		cfg.RepositoryTokens = &vmStateTokens{state: func() string { return "" }}
	}}, opts...)...)
	recovered(e.sched)
	cid := e.launchVM(t, hr.memoryRuntime, "say pong", 1<<30)
	run = e.runOf(t, cid)
	if err := e.sched.writeRepositoryToken(run, "example/alpha", repotoken.Token{Value: "made-up-token-0", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	e.sleepRun(t, run)
	if err := e.sched.HoldForOperator(t.Context(), run, store.HoldProvider, "report 2"); err != nil {
		t.Fatalf("hold: %v", err)
	}
	if !hr.Halted(t.Context(), cid) || tokenHolders(t, e, run) == 0 {
		t.Fatalf("the held VM is halted %v with %d token files; want it paused in memory with its token", hr.Halted(t.Context(), cid), tokenHolders(t, e, run))
	}
	return e, hr, run, stops
}

// leftAsItStood fails unless run's held VM is still paused in memory with
// its token, never stopped, run again or saved.
func leftAsItStood(t *testing.T, e *testEnv, hr *haltRuntime, run domain.RunID, stops *atomic.Int32, tokens int) {
	t.Helper()
	cid := e.cid(t, run)
	if state := e.sched.Sleep(run); !state.InMemory || !hr.Halted(t.Context(), cid) || stops.Load() != 0 || hr.unhalts.Load() != 0 || hr.saveCount() != 0 || tokenHolders(t, e, run) != tokens {
		t.Fatalf("the held session reads %+v, halted %v after %d stops, %d unhalts and %d saves, with %d token files of %d; want it left paused in memory",
			state, hr.Halted(t.Context(), cid), stops.Load(), hr.unhalts.Load(), hr.saveCount(), tokenHolders(t, e, run), tokens)
	}
}

// A stop of a VM runs its guest again first, which the operator's hold
// does not allow: a compute pause leaves a held scoped session's VM paused
// in memory, and a reboot's preparation is refused with the hold. Once the
// hold is released each stops the VM, and neither saves its memory.
func TestAnOperatorPauseOrRebootLeavesAHeldScopedVMAsItStands(t *testing.T) {
	t.Parallel()
	for _, reboot := range []bool{false, true} {
		t.Run(fmt.Sprintf("reboot %v", reboot), func(t *testing.T) {
			t.Parallel()
			var paused atomic.Bool
			e, hr, run, stops := heldScopedEnv(t, func(cfg *Config) {
				cfg.Operator = &operator.Policy{VerifiedHold: func() (bool, bool) { return paused.Load(), false }}
			})
			ctx := t.Context()
			tokens := tokenHolders(t, e, run)
			act := func() error {
				if reboot {
					return e.sched.PrepareReboot(ctx)
				}
				paused.Store(true)
				return e.sched.SleepForOperator(ctx)
			}
			err := act()
			var held *HeldError
			if reboot && (!errors.As(err, &held) || held.Hold.Reason != "report 2") || !reboot && err != nil {
				t.Fatalf("with the session held: %v", err)
			}
			leftAsItStood(t, e, hr, run, stops, tokens)
			if err = e.sched.ReleaseOperatorHold(ctx, run, HoldActor{}, "report 2 closed"); err != nil {
				t.Fatalf("release: %v", err)
			}
			if err = act(); err != nil {
				t.Fatalf("after the release: %v", err)
			}
			if state := e.sched.Sleep(run); state.InMemory || state.Saved || containerState(e.container(t, run)) != "stopped" || hr.saveCount() != 0 || tokenHolders(t, e, run) != 0 {
				t.Fatalf("after the release the session reads %+v, its VM %s after %d saves, with %d token files; want it stopped with its disks kept",
					state, containerState(e.container(t, run)), hr.saveCount(), tokenHolders(t, e, run))
			}
		})
	}
}

// An operator's compute pause and reboot preparation write no memory of a
// scoped session to disk: a VM that is awake and one paused in memory are
// stopped with their disks kept, and neither keeps its repository token.
// Without scoped sessions both are saved.
func TestAnOperatorPauseOrRebootStopsScopedVMsAndSavesNone(t *testing.T) {
	t.Parallel()
	for _, reboot := range []bool{false, true} {
		for _, scoped := range []bool{true, false} {
			t.Run(fmt.Sprintf("reboot %v, scoped sessions %v", reboot, scoped), func(t *testing.T) {
				t.Parallel()
				var paused atomic.Bool
				e, hr, awake, asleep := operatorScopedEnv(t, &paused, func(cfg *Config) { cfg.ScopedSessions = scoped })
				if reboot {
					if err := e.sched.PrepareReboot(t.Context()); err != nil {
						t.Fatalf("PrepareReboot: %v", err)
					}
				} else {
					paused.Store(true)
					if err := e.sched.SleepForOperator(t.Context()); err != nil {
						t.Fatalf("SleepForOperator: %v", err)
					}
				}
				for name, run := range map[string]domain.RunID{"awake": awake, "paused in memory": asleep} {
					state := e.sched.Sleep(run)
					if !scoped {
						if state.AsleepSince == nil || !state.Saved {
							t.Errorf("without scoped sessions the session that was %s reads %+v; want it saved", name, state)
						}
						continue
					}
					if state.AsleepSince == nil || state.Saved || state.InMemory || containerState(e.container(t, run)) != "stopped" {
						t.Errorf("the session that was %s reads %+v with its VM %s; want it asleep, not saved, not in memory, its VM stopped", name, state, containerState(e.container(t, run)))
					}
					if n := tokenHolders(t, e, run); n != 0 {
						t.Errorf("the session that was %s keeps its repository token in %d files", name, n)
					}
				}
				if scoped && hr.saveCount() != 0 {
					t.Errorf("%d saves of a scoped session's memory; want none", hr.saveCount())
				}
			})
		}
	}
}

// A scoped session whose agent works, or whose stop would lose a request
// that waits for an answer, is not stopped: a compute pause pauses its VM
// in memory, saving nothing, and a reboot is refused and leaves the server
// taking starts.
func TestAnOperatorPausesInMemoryAScopedVMAStopWouldLoseFrom(t *testing.T) {
	t.Parallel()
	var paused atomic.Bool
	e, hr, awake, asleep := operatorScopedEnv(t, &paused)
	e.sched.mu.Lock()
	e.sched.runs[asleep].pendingInputs = []domain.RunInputRequest{{}}
	e.sched.mu.Unlock()
	working := e.runOf(t, e.launchVM(t, hr.memoryRuntime, acpmock.PromptWait, 1<<30))
	waitFor(t, "the agent working", func() bool {
		e.sched.mu.Lock()
		entry := e.sched.runs[working]
		e.sched.mu.Unlock()
		return e.sched.agentWorking(entry)
	})

	if err := e.sched.PrepareReboot(t.Context()); !errors.Is(err, ErrScopedSessions) {
		t.Fatalf("PrepareReboot = %v; want it refused over the sessions a stop would lose from", err)
	}
	if e.sched.rebooting.Load() {
		t.Fatal("the refused reboot left the server closed to starts")
	}
	if state := e.sched.Sleep(working); state.AsleepSince != nil {
		t.Fatalf("the refused reboot put the working session asleep: %+v", state)
	}

	paused.Store(true)
	// A pass leaves a session whose lifecycle something else holds for the
	// next pass, as the operator's loop runs it: only that is tried again.
	var err error
	waitFor(t, "a compute pause pass that leaves no session for the next", func() bool {
		err = e.sched.SleepForOperator(t.Context())
		var joined interface{ Unwrap() []error }
		if errors.As(err, &joined) {
			for _, failure := range joined.Unwrap() {
				if !errors.Is(failure, errStayAwake) {
					t.Fatalf("SleepForOperator: %v", err)
				}
			}
			t.Logf("SleepForOperator, tried again: %v", err)
			return false
		}
		return true
	})
	if err != nil {
		t.Fatalf("SleepForOperator: %v", err)
	}
	for name, run := range map[string]domain.RunID{"works": working, "waits for an answer": asleep} {
		// Sleep reads a VM paused in memory as saved: the entry says
		// whether its memory is on disk.
		state := e.sched.Sleep(run)
		e.sched.mu.Lock()
		onDisk := e.sched.runs[run].asleepSaved
		e.sched.mu.Unlock()
		if state.AsleepSince == nil || onDisk || !state.InMemory || containerState(e.container(t, run)) == "stopped" {
			t.Errorf("the session that %s reads %+v, its memory on disk %v, with its VM %s; want it paused in memory and nothing on disk", name, state, onDisk, containerState(e.container(t, run)))
		}
	}
	if state := e.sched.Sleep(awake); state.AsleepSince == nil || state.Saved || state.InMemory {
		t.Errorf("the idle session reads %+v; want its VM stopped", state)
	}
	if hr.saveCount() != 0 {
		t.Errorf("%d saves of a scoped session's memory; want none", hr.saveCount())
	}
}

// A compute pause pauses a working scoped session's VM in memory mid-turn.
// Its agent resumes conversations and has recorded one, so nothing but the
// turn keeps the VM from its stop mark: the mark leaves it paused, nothing
// is saved, and the wake after compute resumes runs the same VM on, its
// turn still in flight.
func TestAScopedVMPausedMidTurnKeepsItsTurnPastTheStopMark(t *testing.T) {
	t.Parallel()
	var paused atomic.Bool
	e, hr, _ := newScopedStopEnv(t, time.Nanosecond, func(cfg *Config) {
		cfg.Operator = &operator.Policy{VerifiedHold: func() (bool, bool) { return paused.Load(), false }}
	})
	e.sched.recoveryReadyOnce.Do(func() { close(e.sched.recoveryReady) })
	cid := e.launchVM(t, hr.memoryRuntime, acpmock.PromptWait, 1<<30)
	run := e.runOf(t, cid)
	agents := len(hr.all())
	paused.Store(true)
	if err := e.sched.SleepForOperator(t.Context()); err != nil {
		t.Fatalf("SleepForOperator: %v", err)
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	stays := e.sched.staysPausedLocked(entry)
	e.sched.mu.Unlock()
	if stays {
		t.Fatal("the session would stay paused whatever its turn; this test wants only the turn to keep it")
	}
	if state := e.sched.Sleep(run); !state.InMemory || !hr.Halted(t.Context(), cid) {
		t.Fatalf("after the compute pause the working session reads %+v, halted %v; want it paused in memory", state, hr.Halted(t.Context(), cid))
	}
	if err := e.sched.unloadIdle(t.Context(), entry); err != errStayAwake {
		t.Fatalf("unloadIdle at the stop mark = %v, want the VM left as it is", err)
	}
	if state := e.sched.Sleep(run); !state.InMemory || !hr.Halted(t.Context(), cid) || containerState(e.container(t, run)) == "stopped" {
		t.Fatalf("at its stop mark the session paused mid-turn reads %+v with its VM %s; want it still paused in memory", state, containerState(e.container(t, run)))
	}
	paused.Store(false)
	if err := e.sched.WakeRun(t.Context(), run, ""); err != nil {
		t.Fatalf("WakeRun after compute resumed: %v", err)
	}
	sess := e.sched.acp.session(run)
	if e.asleep(run) || hr.Halted(t.Context(), cid) || sess == nil || !sess.State().TurnInFlight {
		t.Fatalf("after the wake: asleep %v, halted %v, session %v; want the VM running with its turn in flight", e.asleep(run), hr.Halted(t.Context(), cid), sess != nil)
	}
	if n := len(hr.all()); n != agents {
		t.Fatalf("%d agents after the wake, %d before the pause; want the same VM run on, none started from disk", n, agents)
	}
	if hr.saveCount() != 0 {
		t.Fatalf("%d saves of a scoped session's memory; want none", hr.saveCount())
	}
}

// A scoped VM whose failed wake let go of its agent while the server listed
// no request is halted with the request the agent still waits on listed
// again, and its answer reaches the agent once.
func TestAScopedVMHaltedAfterAFailedWakeListsItsRequestAgain(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, prompt, option, said string
		values                     map[string]any
	}{
		{"permission", acpmock.PromptAskPermission, "allow", "permission: allow", nil},
		{"form", acpmock.PromptAskForm, "accept", "form: accept", map[string]any{"db": "postgres"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e, hr, cid := newScopedStopEnv(t, time.Hour, func(cfg *Config) { cfg.SleepWaiting = true })
			s, ctx := e.sched, t.Context()
			run := e.runOf(t, cid)
			e.prompt(t, s, run, c.prompt)
			waitFor(t, "the agent's request", func() bool { return len(s.PendingInputs(run)) == 1 })
			request := s.PendingInputs(run)[0]
			e.sleepRun(t, run)
			s.mu.Lock()
			entry := s.runs[run]
			s.mu.Unlock()

			entry.lifecycleMu.Lock()
			if err := hr.Unhalt(ctx, cid); err != nil {
				entry.lifecycleMu.Unlock()
				t.Fatal(err)
			}
			detachErr := s.acp.detach(ctx, run)
			_, reportErr := s.applyAgentReport(ctx, run, agentstatus.Report{InputUpdates: []domain.RunInputUpdate{{Operation: "replace"}}})
			listed, waiting := len(s.PendingInputs(run)), len(s.ACPPending(run))
			haltErr := s.haltAsleep(ctx, entry, cid)
			entry.lifecycleMu.Unlock()
			if err := errors.Join(detachErr, reportErr, haltErr); err != nil {
				t.Fatal(err)
			}
			if listed != 0 || waiting != 1 {
				t.Fatalf("%d requests listed and %d the agent waits on before the halt; this test wants 0 and 1", listed, waiting)
			}
			if got := s.PendingInputs(run); !slices.Equal(got, []domain.RunInputRequest{request}) {
				t.Fatalf("requests listed after the halt = %+v, want %+v", got, request)
			}
			if !hr.Halted(ctx, cid) || hr.saveCount() != 0 {
				t.Fatalf("the VM is halted %v after %d saves; want it halted and nothing saved", hr.Halted(ctx, cid), hr.saveCount())
			}

			if err := s.SettleSleep(ctx, run); err != nil {
				t.Fatal(err)
			}
			if err := s.ACPAnswer(run, request.ID, c.option, c.values); err != nil {
				t.Fatalf("the answer: %v", err)
			}
			items := waitItems(t, s, run, "the turn that asked", turnEnded("end_turn", 2))
			if n := strings.Count(spoken(items, "assistant"), c.said); n != 1 {
				t.Fatalf("the agent got the answer %d times, want once", n)
			}
			if err := s.ACPAnswer(run, request.ID, c.option, c.values); !errors.Is(err, acphost.ErrAlreadyAnswered) {
				t.Fatalf("a second answer: %v, want ErrAlreadyAnswered", err)
			}
		})
	}
}
