package scheduler

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/agentstatus"
	"github.com/3xDevOps/cloudfield/internal/coord"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

const lostVMReason = "VM monitor killed by signal 9"

// reviveEnv is a host whose sessions run in VMs that can die, with a real
// inbox. Mail wakes no session while held is set.
type reviveEnv struct {
	*testEnv
	mr   *memoryRuntime
	held atomic.Bool
}

func newReviveEnv(t *testing.T) *reviveEnv {
	t.Helper()
	r := &reviveEnv{}
	r.testEnv, r.mr = newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime {
		return lostHaltVM{&haltRuntime{memoryRuntime: mr}, new(atomic.Bool)}
	})
	r.mail(t, r.sched, &r.held)
	return r
}

// mail gives s a real inbox, whose mail wakes no session while held is set.
func (e *testEnv) mail(t *testing.T, s *Scheduler, held *atomic.Bool) *coord.Service {
	t.Helper()
	dir, err := os.MkdirTemp("", "rv-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	svc, err := coord.New(coord.Config{Dir: filepath.Join(dir, "coord"), Store: e.db, Mail: e.db, Bus: e.bus, Peers: noOverlaps{},
		Reports: s, Waker: s, MailWakes: s.MailWakes, SuccessStands: s.SuccessStands,
		WakeAdmission: func(_ context.Context, _ domain.RunID, dispatch func() error) error {
			if held.Load() {
				return errors.New("held")
			}
			return dispatch()
		}})
	if err != nil {
		t.Fatal(err)
	}
	if err = svc.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	s.UseCoordination(svc, filepath.Join(dir, "bin"))
	return svc
}

func (r *reviveEnv) kill(t *testing.T, run domain.RunID) {
	t.Helper()
	r.container(t, run).endProcess(255)
}

func (r *reviveEnv) entry(run domain.RunID) *supervised {
	r.sched.mu.Lock()
	defer r.sched.mu.Unlock()
	return r.sched.runs[run]
}

// waitAsleep waits for the revive to settle with its disks kept.
func (r *reviveEnv) waitAsleep(t *testing.T, run domain.RunID) {
	t.Helper()
	waitFor(t, "the session asleep on its disks", func() bool {
		state := r.sched.Sleep(run)
		return state.AsleepSince != nil && !state.Saved
	})
}

func (e *testEnv) inbox(t *testing.T, run domain.RunID) []*store.ListedRunMessage {
	t.Helper()
	page, err := e.db.ListRunMessages(t.Context(), store.RunMessageFilter{WorkspaceID: e.ws.ID, RunID: run})
	if err != nil {
		t.Fatal(err)
	}
	return page.Items
}

func (r *reviveEnv) wantOneNotice(t *testing.T, run domain.RunID) {
	t.Helper()
	if got := r.inbox(t, run); len(got) != 1 || !strings.Contains(got[0].Body, lostVMReason) {
		t.Fatalf("inbox = %+v, want one notice with the VM's cause", got)
	}
}

// A host with between one and two memory floors free lets a wake in, though
// the memory guard wakes nothing there.
func TestAVMThatDiedAwakeIsStartedAgainAndItsAgentTold(t *testing.T) {
	t.Parallel()
	r := newReviveEnv(t)
	cid := r.launchVM(t, r.mr, acpmock.PromptWait, 1<<30)
	run := r.runOf(t, cid)
	conversation := r.sched.acp.session(run).SessionID()
	r.mr.setAvailable(5 << 30)
	sub := r.subscribe(t)

	r.kill(t, run)
	waitTimelineNote(t, sub, run, "stopped while the session ran: "+lostVMReason)
	waitItems(t, r.sched, run, "the notice's turn", turnEnded("end_turn", 1))
	waitItems(t, r.sched, run, "the wake's notice", noticed("Woke from sleep", "This session's sandbox had stopped, so Cloudfield started the session again from its disk"))
	if state := r.sched.Sleep(run); state.AsleepSince != nil || r.cid(t, run) != cid {
		t.Fatalf("the session is %+v in %s, want it awake in %s", state, r.cid(t, run), cid)
	}
	if agents := r.mr.all(); len(agents) != 2 || r.sched.acp.session(run).SessionID() != conversation {
		t.Fatalf("%d agents, conversation %s; want a second one on %s", len(agents), r.sched.acp.session(run).SessionID(), conversation)
	}
	r.wantOneNotice(t, run)
	if last := r.sched.LastInterruption(run, true); last == nil || last.Reason != lostVMReason {
		t.Fatalf("last interruption %+v, want the VM's cause", last)
	}

	r.kill(t, run)
	if row := r.waitStoreStatus(t, run, domain.RunFailed); !strings.Contains(row.Reason, lostVMReason) {
		t.Fatalf("the session whose VM died twice within the hour ended %q, want the VM's cause", row.Reason)
	}
	r.wantOneNotice(t, run)
}

func TestAVMThatDiesAnHourAfterItsReviveIsStartedAgain(t *testing.T) {
	t.Parallel()
	r := newReviveEnv(t)
	run := r.runOf(t, r.launchVM(t, r.mr, "say pong", 1<<30))
	entry := r.entry(run)
	r.sched.mu.Lock()
	entry.revivedAt = time.Now().Add(-reviveInterval)
	r.sched.mu.Unlock()
	r.kill(t, run)
	waitItems(t, r.sched, run, "the notice's turn", turnEnded("end_turn", 2))
}

// The death fails the launch's open, so the agent never got the task and the
// start after it gives it.
func TestAVMThatDiesWhileItsAgentStartsStillGetsItsTask(t *testing.T) {
	t.Parallel()
	r := newReviveEnv(t)
	r.held.Store(true)
	r.mr.startErr = errors.New("the VM is gone")
	run := r.launchACP(t, "say pong")
	r.kill(t, run.ID)
	r.waitAsleep(t, run.ID)
	r.mr.mu.Lock()
	r.mr.startErr = nil
	r.mr.mu.Unlock()
	if err := r.sched.WakeRun(t.Context(), run.ID, r.member.ID); err != nil {
		t.Fatal(err)
	}
	waitItems(t, r.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
}

func TestAStandardVMThatDiedAwakeIsStartedAgain(t *testing.T) {
	t.Parallel()
	r := newReviveEnv(t)
	run, err := r.sched.Launch(t.Context(), r.ws.ID, r.member.ID, r.member.ID, "say pong", "fake", domain.LaunchTUI)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the container running", func() bool { return containerState(r.container(t, run.ID)) == "running" })
	r.held.Store(true)
	r.kill(t, run.ID)
	r.waitAsleep(t, run.ID)
	r.wantOneNotice(t, run.ID)
	if !r.sched.Wakeable(run.ID) {
		t.Fatal("the session takes no mail, so nothing starts it again")
	}
	if err = r.sched.Wake(t.Context(), run.ID, "mail"); err != nil {
		t.Fatal(err)
	}
	if state := containerState(r.container(t, run.ID)); state != "running" || r.sched.Sleep(run.ID).AsleepSince != nil {
		t.Fatalf("the VM is %s and the session %+v, want both running", state, r.sched.Sleep(run.ID))
	}
}

func TestADeadVMThatIsNotStartedAgain(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		change func(*Scheduler, *supervised)
		code   int
	}{
		"main exited 1": {code: 1},
		"on another machine": {code: 255, change: func(s *Scheduler, _ *supervised) {
			s.cfg.Runtime.(lostHaltVM).remote.Store(true)
		}},
		"a person stopped it": {code: 255, change: func(_ *Scheduler, e *supervised) {
			e.killRequested = true
		}},
		"paused": {code: 255, change: func(_ *Scheduler, e *supervised) { e.paused, e.personPaused = true, true }},
		"protected": {code: 255, change: func(s *Scheduler, e *supervised) {
			_ = s.cfg.Store.SetRunProtected(context.Background(), e.runID, true)
		}},
		"held by the operator": {code: 255, change: func(s *Scheduler, e *supervised) {
			s.operatorHolds = map[domain.RunID]store.RunHold{e.runID: {}}
		}},
		"scoped":         {code: 255, change: func(_ *Scheduler, e *supervised) { e.scoped = true }},
		"a helper in it": {code: 255, change: func(_ *Scheduler, e *supervised) { e.helpers = leftHelperSet([]domain.RunID{"run-helper"}) }},
		"background":     {code: 255, change: func(_ *Scheduler, e *supervised) { e.launchMode = domain.LaunchHeadless }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newReviveEnv(t)
			cid := r.launchVM(t, r.mr, "say pong", 1<<30)
			entry := r.entry(r.runOf(t, cid))
			r.sched.mu.Lock()
			if tc.change != nil {
				tc.change(r.sched, entry)
			}
			gen := entry.sleepGen
			// The wait's own claim would end the session under the check.
			entry.sleepGen++
			r.sched.mu.Unlock()
			r.container(t, entry.runID).endProcess(tc.code)
			r.sched.mu.Lock()
			entry.sleepGen = gen
			r.sched.mu.Unlock()
			entry.lifecycleMu.Lock()
			defer entry.lifecycleMu.Unlock()
			if r.sched.revive(t.Context(), entry, cid, gen, tc.code) {
				t.Fatal("the session was put to sleep, want its exit left to end it")
			}
		})
	}
}

// A dead VM must not boot over and over: a wake that finds it dead again, or
// cannot start it, ends the session as any VM's death does.
func TestAReviveWhoseVMDiesInItsWakeEndsTheSession(t *testing.T) {
	t.Parallel()
	for name, fail := range map[string]func(*memoryRuntime, *atomic.Int32){
		"dies again": func(mr *memoryRuntime, starts *atomic.Int32) {
			mr.startHook = func(c *fakeContainer) { starts.Add(1); c.endProcess(255) }
		},
		"does not start": func(mr *memoryRuntime, _ *atomic.Int32) {
			mr.fakeRuntime.startErr = errors.New("start: the checkout does not mount")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newReviveEnv(t)
			run := r.runOf(t, r.launchVM(t, r.mr, "say pong", 1<<30))
			var starts atomic.Int32
			r.rt.mu.Lock()
			fail(r.mr, &starts)
			r.rt.mu.Unlock()
			r.kill(t, run)
			if row := r.waitStoreStatus(t, run, domain.RunFailed); !strings.Contains(row.Reason, lostVMReason) {
				t.Fatalf("the session ended %q, want the VM's cause", row.Reason)
			}
			if n := starts.Load(); n > 1 {
				t.Fatalf("the VM was started %d times after its death, want once", n)
			}
			r.wantOneNotice(t, run)
		})
	}
}

// The wake can come long after the death: when the host has room again, or a
// person writes to a finished session the next day.
func TestAReviveThatFailsHoursAfterTheDeathEndsTheSession(t *testing.T) {
	t.Parallel()
	r := newReviveEnv(t)
	run := r.runOf(t, r.launchVM(t, r.mr, "say pong", 1<<30))
	r.held.Store(true)
	r.kill(t, run)
	r.waitAsleep(t, run)
	entry := r.entry(run)
	r.sched.mu.Lock()
	entry.revivedAt = entry.revivedAt.Add(-2 * reviveInterval)
	entry.asleepSince = entry.revivedAt
	r.sched.mu.Unlock()
	r.rt.mu.Lock()
	r.mr.startHook = func(c *fakeContainer) { c.endProcess(255) }
	r.rt.mu.Unlock()
	if err := r.sched.WakeRun(t.Context(), run, r.member.ID); err == nil {
		t.Fatal("the wake of a VM that died in it succeeded")
	}
	if row := r.waitStoreStatus(t, run, domain.RunFailed); !strings.Contains(row.Reason, lostVMReason) {
		t.Fatalf("the session ended %q, want the VM's cause", row.Reason)
	}
	r.wantOneNotice(t, run)
}

// With nothing to wake it, a session put to sleep would read as working.
func TestAVMThatDiedWithNoNoticeStoredEndsTheSession(t *testing.T) {
	t.Parallel()
	r := newReviveEnv(t)
	run := r.runOf(t, r.launchVM(t, r.mr, "say pong", 1<<30))
	r.sched.mu.Lock()
	r.sched.coordination = nil
	r.sched.mu.Unlock()
	r.kill(t, run)
	if row := r.waitStoreStatus(t, run, domain.RunFailed); !strings.Contains(row.Reason, lostVMReason) {
		t.Fatalf("the session ended %q, want the VM's cause", row.Reason)
	}
}

func TestAFinishedSessionWhoseVMDiedSleepsUntilItsNextUse(t *testing.T) {
	t.Parallel()
	r := newReviveEnv(t)
	run := r.runOf(t, r.launchVM(t, r.mr, "say pong", 1<<30))
	if err := r.sched.FinishReported(t.Context(), run, "report-1", domain.RunCompleted, time.Now()); err != nil {
		t.Fatal(err)
	}
	r.kill(t, run)
	r.waitAsleep(t, run)
	if got := r.inbox(t, run); len(got) != 0 || !r.sched.SuccessStands(t.Context(), run) {
		t.Fatalf("inbox = %+v, success stands %v; want no notice and the report kept", got, r.sched.SuccessStands(t.Context(), run))
	}
	r.prompt(t, r.sched, run, "one more thing")
	waitItems(t, r.sched, run, "the prompt's turn", turnEnded("end_turn", 2))
}

func TestARestartDuringAReviveTellsTheAgentOnce(t *testing.T) {
	t.Parallel()
	r := newReviveEnv(t)
	run := r.runOf(t, r.launchVM(t, r.mr, "say pong", 1<<30))
	r.held.Store(true)
	r.kill(t, run)
	r.waitAsleep(t, run)
	r.sched = r.restartACP(t)
	r.held.Store(false)
	r.mail(t, r.sched, &r.held).WakeIdle(run)
	waitItems(t, r.sched, run, "the notice's turn", turnEnded("end_turn", 2))
	r.wantOneNotice(t, run)

	r.kill(t, run)
	if row := r.waitStoreStatus(t, run, domain.RunFailed); !strings.Contains(row.Reason, lostVMReason) {
		t.Fatalf("a second death after the restart ended %q, want the VM's cause", row.Reason)
	}
}

// The agent's connection can drop before its VM is seen dead, and its watch
// then spends seconds stopping an exec that cannot answer.
func TestTheWatchOfAnAgentWhoseVMDiedRecordsNoCauseOfItsOwn(t *testing.T) {
	t.Parallel()
	r := newReviveEnv(t)
	run := r.runOf(t, r.launchVM(t, r.mr, "say pong", 1<<30))
	r.held.Store(true)
	stopping, release := make(chan struct{}), make(chan struct{})
	r.mr.all()[0].onStop = func() { close(stopping); <-release }
	r.mr.mu.Lock()
	bridge := r.mr.attached[0]
	r.mr.mu.Unlock()
	_ = bridge.conn.Close()
	<-stopping
	r.kill(t, run)
	r.waitAsleep(t, run)
	close(release)
	time.Sleep(200 * time.Millisecond)
	if last := r.sched.LastInterruption(run, true); last != nil {
		t.Fatalf("the watch recorded %+v over the VM's death", last)
	}
	entry := r.entry(run)
	r.sched.mu.Lock()
	report := entry.agentReport
	r.sched.mu.Unlock()
	if report.State == agentstatus.Idle && disconnectedReason(report.Reason) {
		t.Fatalf("the sleeping session reads %q", report.Reason)
	}
}

// A VM that dies between turns leaves its session's refused turns as they
// were: the death's notice wakes nothing, and a person's wake finds the same
// conversation still refused. So does one that dies in a turn the agent
// started itself, also once the item log is closed, as the end of the
// agent's connection closes it. One that dies in a prompt's turn ends them.
func TestAVMThatDiedKeepsTheRefusedTurnsOfItsConversation(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ prompt, autonomous, logClosed bool }{
		"between turns":                             {},
		"in a prompt's turn":                        {prompt: true},
		"in an autonomous turn":                     {autonomous: true},
		"in an autonomous turn with its log closed": {autonomous: true, logClosed: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newReviveEnv(t)
			r.mr.fixture.ProviderRefuses = new(atomic.Bool)
			run := r.launchClaudeACP(t, "say pong").ID
			waitItems(t, r.sched, run, "the task's turn", turnEnded("end_turn", 1))
			conversation := r.sched.acp.session(run).SessionID()
			refuseTurns(t, r.testEnv, r.mr.acpRuntime, run)
			if tc.prompt {
				say(t, r.testEnv, r.sched, run, acpmock.PromptWait)
				r.waitAgentWorking(t, run)
				r.kill(t, run)
				waitItems(t, r.sched, run, "the notice's turn", turnEnded("end_turn", 2))
				if turns, _ := r.sched.ProviderRefused(run); turns != 0 {
					t.Fatalf("%d refused turns after a turn the VM's death cut off, want 0", turns)
				}
				return
			}
			sess := r.sched.acp.session(run)
			if tc.autonomous {
				r.mr.all()[0].agent.Say("a background task ended")
				waitFor(t, "the autonomous turn", func() bool { return sess.State().TurnInFlight })
			}
			if tc.logClosed {
				if err := sess.Log().Close(); err != nil {
					t.Fatal(err)
				}
			}
			r.kill(t, run)
			r.waitAsleep(t, run)
			r.wantOneNotice(t, run)
			if turns, _ := r.sched.ProviderRefused(run); turns != 3 || r.sched.Wakeable(run) {
				t.Fatalf("%d refused turns after the death, wakeable %v; want 3 and no wake for its notice", turns, r.sched.Wakeable(run))
			}
			if err := r.sched.WakeRun(t.Context(), run, r.member.ID); err != nil {
				t.Fatal(err)
			}
			waitRefusalReason(t, r.testEnv, r.sched, run, "The model provider refused 3 turns in a row")
			if turns, _ := r.sched.ProviderRefused(run); turns != 3 || r.sched.acp.session(run).SessionID() != conversation {
				t.Fatalf("%d refused turns on %s after the wake, want 3 on %s", turns, r.sched.acp.session(run).SessionID(), conversation)
			}
			say(t, r.testEnv, r.sched, run, "say pong")
			waitFor(t, "the count to start over", func() bool { turns, _ := r.sched.ProviderRefused(run); return turns == 0 })
		})
	}
}
