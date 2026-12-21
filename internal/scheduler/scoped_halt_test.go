package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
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
		hr.acpRuntime.mu.Lock()
		for _, b := range hr.attached {
			_ = b.conn.Close()
		}
		hr.acpRuntime.mu.Unlock()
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
