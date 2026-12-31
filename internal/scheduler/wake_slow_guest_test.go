package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// slowGuest is saveRuntime with a guest that, while slow is set, answers no
// question about an execution in time: the VM runtime keeps asking until
// its caller's time is up, then reports what the helper last said. A caller
// with no deadline asks once.
type slowGuest struct {
	*saveRuntime
	slow atomic.Bool
}

func (r *slowGuest) RecoverExec(ctx context.Context, identity runtime.ExecIdentity) (runtime.ManagedExec, error) {
	if !r.slow.Load() {
		return r.saveRuntime.RecoverExec(ctx, identity)
	}
	if _, bounded := ctx.Deadline(); bounded {
		<-ctx.Done()
	}
	return nil, fmt.Errorf("%w: cannot prove helper ownership: %w: helper status: guest: spawn control-1: start /usr/local/bin/cloudfield-internal: the program did not start within 10s",
		runtime.ErrExecUnavailable, runtime.ErrExecUnavailable)
}

func (r *slowGuest) restored() int {
	r.saveMu.Lock()
	defer r.saveMu.Unlock()
	return r.restores
}

// A wake whose guest is too slow to answer for the agent's keeper fails
// with the agent left running in the VM it saves again, where the server
// used to stop the agent and start another. Wakes nobody asked for then
// wait longer after each failure, where the coordination service's retry
// restored the VM every time; a member's message still wakes at once, and
// reaches the same agent once.
func TestAWakeThatCannotReachItsAgentKeepsItAndBacksOff(t *testing.T) {
	t.Parallel()
	var guest *slowGuest
	e, rt, sr := newSaveEnv(t, false, func(cfg *Config) {
		guest = &slowGuest{saveRuntime: cfg.Runtime.(*saveRuntime)}
		cfg.Runtime = guest
		cfg.reattachTimeout = 200 * time.Millisecond
	})
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	conversation := e.sched.acp.session(run.ID).SessionID()
	e.sleepRun(t, run.ID)
	cid := e.cid(t, run.ID)
	guest.slow.Store(true)

	unasked := func() error { return e.sched.WakeRun(t.Context(), run.ID, "") }
	keptAsleep := func(when string) {
		t.Helper()
		if !adopted(rt) || !e.asleep(run.ID) || !sr.isSaved(cid) {
			t.Fatalf("%s: %d agents, asleep %v, saved %v; want the one agent, in its VM saved again", when, len(rt.all()), e.asleep(run.ID), sr.isSaved(cid))
		}
		select {
		case <-rt.all()[0].done:
			t.Fatalf("%s: the agent was stopped", when)
		default:
		}
	}
	if err := unasked(); !errors.Is(err, errKeeperUnreached) {
		t.Fatalf("the wake in a slow guest = %v, want the keeper not reached", err)
	}
	keptAsleep("after the wake in a slow guest")
	if state := e.sched.Sleep(run.ID); !strings.Contains(state.WakeError, "Failed wakes in a row: 1.") || !strings.Contains(state.WakeError, "does not wake the session on its own again before") {
		t.Fatalf("the sleep state after a failed wake reads %q, want the count and when the next wake may run", state.WakeError)
	}

	restores := guest.restored()
	if err := unasked(); err == nil || !errors.Is(err, errKeeperUnreached) || !strings.Contains(err.Error(), "does not wake it on its own again before") {
		t.Fatalf("a wake nobody asked for right after a failed one = %v, want it refused with the last failure", err)
	}
	if got := guest.restored(); got != restores {
		t.Fatalf("a wake nobody asked for right after a failed one restored the VM (%d restores, was %d)", got, restores)
	}

	// The wait is over.
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	entry.wakeRetryAt = time.Now().Add(-time.Second)
	e.sched.mu.Unlock()
	if err := unasked(); !errors.Is(err, errKeeperUnreached) || guest.restored() != restores+1 {
		t.Fatalf("the wake once the wait was over = %v after %d restores, want it tried and failed", err, guest.restored()-restores)
	}
	keptAsleep("after the second failed wake")
	e.sched.mu.Lock()
	wait := time.Until(entry.wakeRetryAt)
	e.sched.mu.Unlock()
	if wait <= wakeRetryMin || wait > 2*wakeRetryMin {
		t.Fatalf("after two failed wakes the next waits %s, want twice the first's %s", wait.Round(time.Second), wakeRetryMin)
	}

	e.sched.cfg.reattachTimeout = 0
	guest.slow.Store(false)
	const text = "sent after the slow wakes"
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: text}, false, nil); err != nil {
		t.Fatalf("a member's message while wakes nobody asked for wait: %v", err)
	}
	items := waitItems(t, e.sched, run.ID, "the message's turn", turnEnded("end_turn", 2))
	if got := e.sched.acp.session(run.ID).SessionID(); got == "" || got != conversation {
		t.Fatalf("conversation after wake = %q, want %q", got, conversation)
	}
	if !adopted(rt) || agentsGot(rt, text) != 1 || hasNotice("Agent restarted")(items) {
		t.Fatalf("after the wake that worked: %d agents, the message reached them %d times, restarted notice %v; want the same agent, told once",
			len(rt.all()), agentsGot(rt, text), hasNotice("Agent restarted")(items))
	}
	if state := e.sched.Sleep(run.ID); state.AsleepSince != nil || state.WakeError != "" {
		t.Fatalf("sleep state after the wake = %+v", state)
	}
}

// A session that falls asleep again counts its failed wakes from none,
// also when the wakes that failed before it was closed and reopened never
// got one through.
func TestASessionAsleepAgainCountsItsFailedWakesAnew(t *testing.T) {
	t.Parallel()
	var guest *slowGuest
	e, _, _ := newSaveEnv(t, false, func(cfg *Config) {
		guest = &slowGuest{saveRuntime: cfg.Runtime.(*saveRuntime)}
		cfg.Runtime = guest
		cfg.reattachTimeout = 200 * time.Millisecond
	})
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	guest.slow.Store(true)
	if err := e.sched.WakeRun(t.Context(), run.ID, ""); err == nil {
		t.Fatal("the wake in a slow guest succeeded")
	}
	// With its saved state gone, as when the saved state's directory is
	// missing, the close ends the session asleep inside the wake's backoff,
	// and no wake got through.
	guest.saveMu.Lock()
	delete(guest.saved, e.cid(t, run.ID))
	guest.saveMu.Unlock()
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	guest.slow.Store(false)
	if _, err := e.sched.Relaunch(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Relaunch: %v", err)
	}
	if _, err := e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "go on"}, false, nil); err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "the reopened session's turn", turnEnded("end_turn", 2))
	e.sleepRun(t, run.ID)
	guest.slow.Store(true)
	if err := e.sched.WakeRun(t.Context(), run.ID, ""); err == nil {
		t.Fatal("the reopened session's wake in a slow guest succeeded")
	}
	if state := e.sched.Sleep(run.ID); !strings.Contains(state.WakeError, "Failed wakes in a row: 1.") {
		t.Fatalf("the first failed wake since the session fell asleep reads %q, want it counted as the first", state.WakeError)
	}
	e.sched.mu.Lock()
	wait := time.Until(e.sched.runs[run.ID].wakeRetryAt)
	e.sched.mu.Unlock()
	if wait > wakeRetryMin {
		t.Fatalf("after that one failed wake the next waits %s, want at most %s", wait.Round(time.Second), wakeRetryMin)
	}
}

// slowHaltedGuest is haltRuntime whose halted VM, while its guest is slow,
// does not run again for the server that halted it.
type slowHaltedGuest struct {
	*haltRuntime
	guest *slowGuest
}

func (r *slowHaltedGuest) Unhalt(ctx context.Context, id runtime.ID) error {
	if r.guest.slow.Load() {
		return errors.New("unhalt: the monitor did not answer")
	}
	return r.haltRuntime.Unhalt(ctx, id)
}

func (r *slowHaltedGuest) RecoverExec(ctx context.Context, identity runtime.ExecIdentity) (runtime.ManagedExec, error) {
	return r.guest.RecoverExec(ctx, identity)
}

// A VM halted in memory whose wake cannot run it again is woken by a
// reattach, and one that cannot reach the agent's keeper counts as one
// failed wake: the agent stays, the VM is saved, and wakes nobody asked for
// wait. A member's message then reaches the same agent.
func TestAHaltedVMsWakeThatCannotReachItsAgentKeepsItAndBacksOff(t *testing.T) {
	t.Parallel()
	var hr *slowHaltedGuest
	e, mr := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime {
		hr = &slowHaltedGuest{haltRuntime: &haltRuntime{memoryRuntime: mr}, guest: &slowGuest{saveRuntime: mr.saveRuntime}}
		return hr
	}, func(cfg *Config) {
		cfg.VMSleepAfter, cfg.VMUnloadAfter = time.Nanosecond, time.Hour
		cfg.reattachTimeout = 200 * time.Millisecond
	})
	cid := e.launchVM(t, mr, "say pong", 1<<30)
	run := e.runOf(t, cid)
	conversation := e.sched.acp.session(run).SessionID()
	e.sleepRun(t, run)
	if state := e.sched.Sleep(run); !state.InMemory {
		t.Fatalf("the idle VM is %+v, want it halted in memory", state)
	}
	hr.guest.slow.Store(true)

	unasked := func() error { return e.sched.WakeRun(t.Context(), run, "") }
	if err := unasked(); !errors.Is(err, errKeeperUnreached) {
		t.Fatalf("the wake of a halted VM in a slow guest = %v, want the keeper not reached", err)
	}
	state := e.sched.Sleep(run)
	if !strings.Contains(state.WakeError, "Failed wakes in a row: 1.") || state.InMemory || !mr.isSaved(cid) || len(mr.all()) != 1 {
		t.Fatalf("after the failed wake: %+v, saved %v, %d agents; want one failed wake counted and the one agent in its VM saved to disk", state, mr.isSaved(cid), len(mr.all()))
	}
	select {
	case <-mr.all()[0].done:
		t.Fatal("the failed wake stopped the agent")
	default:
	}
	restores := hr.guest.restored()
	if err := unasked(); err == nil || !strings.Contains(err.Error(), "does not wake it on its own again before") || hr.guest.restored() != restores {
		t.Fatalf("a wake nobody asked for right after the failed one = %v after %d restores, want it refused without one", err, hr.guest.restored()-restores)
	}

	e.sched.cfg.reattachTimeout = 0
	hr.guest.slow.Store(false)
	const text = "sent after the slow wake"
	e.prompt(t, e.sched, run, text)
	waitItems(t, e.sched, run, "the message's turn", turnEnded("end_turn", 2))
	if got := e.sched.acp.session(run).SessionID(); got == "" || got != conversation {
		t.Fatalf("conversation after wake = %q, want %q", got, conversation)
	}
	if !adopted(mr.acpRuntime) || agentsGot(mr.acpRuntime, text) != 1 {
		t.Fatalf("after the wake that worked: %d agents, the message reached them %d times; want the same agent, told once", len(mr.all()), agentsGot(mr.acpRuntime, text))
	}
	if state := e.sched.Sleep(run); state.AsleepSince != nil || state.WakeError != "" {
		t.Fatalf("sleep state after the wake = %+v", state)
	}
}
