package scheduler

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// neverAnswers is the capture boot of a VM whose helper never answers: it
// ends only with its context, with the error the VM runtime gives then.
func neverAnswers(ctx context.Context) error {
	<-ctx.Done()
	return fmt.Errorf("vm runtime: helper of VM run did not answer: guest: info: %w", ctx.Err())
}

// sleepingVMThatCannotWake is a sleeping session whose VM cannot wake and
// whose saved state is gone, so ending it boots the VM to commit its work;
// that boot gives up after limit.
func sleepingVMThatCannotWake(t *testing.T, limit time.Duration) (*testEnv, *checkoutVMs, domain.RunID) {
	t.Helper()
	e, vr, _, _ := newVMEnv(t, func(cfg *Config) {
		cfg.captureAnswer = 5 * time.Second
		cfg.CaptureBootLimit = limit
	})
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	vr.saveMu.Lock()
	vr.restoreErr, vr.restoreGone = errors.New("restore: monitor exited"), true
	vr.saveMu.Unlock()
	return e, vr, run.ID
}

// sleepingVMThatNeverAnswers is sleepingVMThatCannotWake whose capture boot
// never answers.
func sleepingVMThatNeverAnswers(t *testing.T, limit time.Duration) (*testEnv, *checkoutVMs, domain.RunID) {
	t.Helper()
	e, vr, run := sleepingVMThatCannotWake(t, limit)
	vr.mu.Lock()
	vr.bootHook = neverAnswers
	vr.mu.Unlock()
	return e, vr, run
}

// answered is call's error, failing the test when call does not return
// within the time a client waits.
func answered(t *testing.T, what string, call func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- call() }()
	select {
	case err := <-done:
		return err
	case <-time.After(30 * time.Second):
		t.Fatalf("%s did not answer while the capture boot runs", what)
		return nil
	}
}

func (e *testEnv) closeAnswered(t *testing.T, run domain.RunID) error {
	t.Helper()
	return answered(t, "close", func() error { return e.end(t, run, "close") })
}

// The memory guard leaves alone the VM of a session that is ending while
// its boot runs: stopping it would end the boot.
func TestTheMemoryGuardLeavesAVMDuringItsCaptureBoot(t *testing.T) {
	t.Parallel()
	e, vr, run := sleepingVMThatNeverAnswers(t, time.Minute)
	if err := e.closeAnswered(t, run); err != nil {
		t.Fatalf("close: %v", err)
	}
	waitFor(t, "the end's boot", func() bool { return vr.boots.Load() == 1 })
	for _, c := range e.sched.memoryCandidates(t.Context()) {
		if c.e.runID == run {
			t.Fatalf("the memory guard would save or stop %+v while its capture boot runs", c)
		}
	}
}
