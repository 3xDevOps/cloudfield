package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/operator"
)

// A scoped VM that a failed wake halts again with its request is halted
// whether or not its agent's keeper answers: the halt waits for no answer
// from it, the request stays listed, nothing is saved, and the answer
// reaches the agent once.
func TestAScopedVMIsHaltedAfterAFailedWakeWithoutItsKeepersAnswer(t *testing.T) {
	t.Parallel()
	e, hr, cid := newScopedStopEnv(t, time.Hour, func(cfg *Config) { cfg.SleepWaiting = true })
	s, ctx := e.sched, t.Context()
	run := e.runOf(t, cid)
	e.prompt(t, s, run, acpmock.PromptAskPermission)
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
	hr.deafen()
	halted := make(chan error, 1)
	// As a failed wake calls it: nothing ends its context.
	go func() { halted <- s.haltAsleep(context.WithoutCancel(ctx), entry, cid) }()
	var haltErr error
	select {
	case haltErr = <-halted:
	case <-time.After(waitTimeout):
		t.Error("the halt still waits for the keeper's answer")
		// Ends that wait, for the test's cleanup.
		hr.mu.Lock()
		for _, b := range hr.attached {
			_ = b.conn.Close()
		}
		hr.mu.Unlock()
		haltErr = <-halted
	}
	entry.lifecycleMu.Unlock()
	if haltErr != nil {
		t.Fatal(haltErr)
	}
	if got := s.PendingInputs(run); !slices.Equal(got, []domain.RunInputRequest{request}) {
		t.Fatalf("requests listed after the halt = %+v, want %+v", got, request)
	}
	if !hr.Halted(ctx, cid) || hr.saveCount() != 0 {
		t.Fatalf("the VM is halted %v after %d saves; want it halted and nothing saved", hr.Halted(ctx, cid), hr.saveCount())
	}

	if err := e.answer(t, run, request.ID, "allow"); err != nil {
		t.Fatalf("the answer: %v", err)
	}
	items := waitItems(t, s, run, "the turn that asked", turnEnded("end_turn", 2))
	if n := strings.Count(spoken(items, "assistant"), "permission: allow"); n != 1 {
		t.Fatalf("the agent got the answer %d times, want once", n)
	}
	if err := s.ACPAnswer(run, request.ID, "allow", nil); !errors.Is(err, acphost.ErrAlreadyAnswered) {
		t.Fatalf("a second answer: %v, want ErrAlreadyAnswered", err)
	}
}

// A compute pause pauses in memory a scoped VM that sleeps with a request
// and still runs, as a failed wake whose halt failed left it. A pause that
// cannot halt it says so and the VM keeps its awake session. Once halted it
// gives that up, is neither run again nor stopped, nothing is saved, and
// the answer reaches the agent once after compute resumes.
func TestAComputePausePausesAScopedVMAFailedWakeLeftRunning(t *testing.T) {
	t.Parallel()
	var git *watchFailGit
	var paused atomic.Bool
	e, hr, cid := newScopedStopEnv(t, time.Hour, func(cfg *Config) {
		cfg.SleepWaiting = true
		git = &watchFailGit{fakeGit: cfg.Git.(*fakeGit)}
		cfg.Git = git
		cfg.Operator = &operator.Policy{VerifiedHold: func() (bool, bool) { return paused.Load(), false }}
	})
	recovered(e.sched)
	e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 1})
	s, ctx := e.sched, t.Context()
	run := e.runOf(t, cid)
	e.prompt(t, s, run, acpmock.PromptAskPermission)
	waitFor(t, "the agent's request", func() bool { return len(s.PendingInputs(run)) == 1 })
	request := s.PendingInputs(run)[0]
	e.sleepRun(t, run)

	git.fail.Store(true)
	hr.beforeHalt = failingHalt
	if err := e.answer(t, run, request.ID, "allow"); err == nil {
		t.Fatal("an answer was taken while the session could not wake")
	}
	git.fail.Store(false)
	if hr.Halted(ctx, cid) || !holdsTheAwakeSession(t, e, s, run) {
		t.Fatal("the VM is halted after the failed wake and halt, or holds no awake session; this test wants it left running")
	}
	agents, unhalts := len(hr.all()), hr.unhalts.Load()

	paused.Store(true)
	// A pass leaves a session whose lifecycle something else holds for the
	// next pass.
	pause := func() (err error) {
		waitFor(t, "a compute pause pass that reaches the session", func() bool {
			err = s.SleepForOperator(ctx)
			return !errors.Is(err, errStayAwake)
		})
		return err
	}
	if err := pause(); err == nil || hr.Halted(ctx, cid) || !holdsTheAwakeSession(t, e, s, run) {
		t.Errorf("a compute pause that cannot halt the VM: %v, halted %v; want its failure, the VM running with its awake session", err, hr.Halted(ctx, cid))
	}
	hr.beforeHalt = nil
	// The second pass finds the VM halted.
	for range 2 {
		if err := pause(); err != nil {
			t.Fatalf("SleepForOperator: %v", err)
		}
		if state := s.Sleep(run); !state.InMemory || containerState(e.container(t, run)) != "paused" || holdsTheAwakeSession(t, e, s, run) {
			t.Fatalf("after the compute pause the session reads %+v, its VM %s; want it paused in memory, holding no awake session", state, containerState(e.container(t, run)))
		}
	}
	if got := s.PendingInputs(run); !slices.Equal(got, []domain.RunInputRequest{request}) || hr.saveCount() != 0 || hr.unhalts.Load() != unhalts || len(hr.all()) != agents {
		t.Fatalf("the pause left %+v pending after %d saves, %d unhalts and %d agents started; want %+v kept, nothing saved, run again or started",
			got, hr.saveCount(), hr.unhalts.Load()-unhalts, len(hr.all())-agents, request)
	}

	paused.Store(false)
	if err := e.answer(t, run, request.ID, "allow"); err != nil {
		t.Fatalf("the answer after compute resumed: %v", err)
	}
	items := waitItems(t, s, run, "the turn that asked", turnEnded("end_turn", 2))
	if n := strings.Count(spoken(items, "assistant"), "permission: allow"); n != 1 {
		t.Fatalf("the agent got the answer %d times, want once", n)
	}
	if hr.saveCount() != 0 {
		t.Fatalf("%d saves of a scoped session's memory, want none", hr.saveCount())
	}
}
