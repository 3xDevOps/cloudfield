package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// neverAnswers is the capture boot of a VM whose helper never answers: it
// ends only with its context, with the error the VM runtime gives then.
func neverAnswers(ctx context.Context) error {
	<-ctx.Done()
	return fmt.Errorf("vm runtime: helper of VM run did not answer: guest: info: %w", ctx.Err())
}

// sleepingVMThatNeverAnswers is a sleeping session whose VM cannot wake and
// whose capture boot never answers; that boot gives up after limit.
func sleepingVMThatNeverAnswers(t *testing.T, limit time.Duration) (*testEnv, *checkoutVMs, domain.RunID) {
	t.Helper()
	e, vr, _, _ := newVMEnv(t, func(cfg *Config) {
		cfg.captureAnswer = 200 * time.Millisecond
		cfg.CaptureBootLimit = limit
	})
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	vr.saveMu.Lock()
	vr.restoreErr = errors.New("restore: monitor exited")
	vr.saveMu.Unlock()
	vr.mu.Lock()
	vr.bootHook = neverAnswers
	vr.mu.Unlock()
	return e, vr, run.ID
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
	case <-time.After(10 * time.Second):
		t.Fatalf("%s did not answer while the capture boot runs", what)
		return nil
	}
}

func (e *testEnv) closeAnswered(t *testing.T, run domain.RunID) error {
	t.Helper()
	return answered(t, "close", func() error { return e.end(t, run, "close") })
}

// A close answers while the boot of a VM whose helper never answers runs,
// and says when that boot gives up.
func TestACloseOfAVMThatNeverAnswersAnswersInTime(t *testing.T) {
	t.Parallel()
	e, _, run := sleepingVMThatNeverAnswers(t, time.Minute)
	if err := e.closeAnswered(t, run); err == nil || !strings.Contains(err.Error(), "gives up by") {
		t.Fatalf("close while the capture boot runs = %v, want when the boot gives up", err)
	}
}

// A boot whose helper never answers gives up at the limit, and its error is
// the boot error a person acknowledges to close without booting again.
func TestABootThatNeverAnswersIsTheBootError(t *testing.T) {
	t.Parallel()
	e, vr, run := sleepingVMThatNeverAnswers(t, time.Second)
	if err := e.closeAnswered(t, run); err == nil {
		t.Fatal("close went ahead while the capture boot ran")
	}
	e.waitTerminal(t, run)
	waitFor(t, "the boot's timeout recorded as its error", func() bool {
		got := e.cleanupError(t, run)
		return strings.HasPrefix(got, domain.WorkNotCapturedPrefix) && strings.Contains(got, "did not answer") && strings.Contains(got, "deadline exceeded")
	})
	if err := answered(t, "acknowledged close", func() error { return e.acknowledge(t, run) }); err != nil {
		t.Fatalf("acknowledged close: %v", err)
	}
	if vr.boots.Load() != 1 {
		t.Fatalf("%d capture boots, want the acknowledged close to boot none", vr.boots.Load())
	}
}

// A second close while the boot runs waits for that boot and starts none.
func TestASecondCloseJoinsTheCaptureBoot(t *testing.T) {
	t.Parallel()
	e, vr, run := sleepingVMThatNeverAnswers(t, time.Minute)
	if err := e.closeAnswered(t, run); err == nil {
		t.Fatal("first close went ahead while the capture boot ran")
	}
	e.waitTerminal(t, run)
	if err := e.closeAnswered(t, run); err == nil || !strings.Contains(err.Error(), "gives up by") {
		t.Fatalf("second close = %v, want the running boot's", err)
	}
	if vr.boots.Load() != 1 {
		t.Fatalf("%d capture boots, want one", vr.boots.Load())
	}
}

// A server shutdown that ends the boot records no boot error and no backoff.
func TestAShutdownDuringTheCaptureBootRecordsNothing(t *testing.T) {
	t.Parallel()
	e, _, run := sleepingVMThatNeverAnswers(t, time.Minute)
	if err := e.closeAnswered(t, run); err == nil {
		t.Fatal("close went ahead while the capture boot ran")
	}
	e.waitTerminal(t, run)
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	sc, err := e.sched.readSidecar(run)
	if err != nil {
		t.Fatal(err)
	}
	e.sched.mu.Lock()
	_, backoff := e.sched.captureBoots[run]
	e.sched.mu.Unlock()
	if strings.HasPrefix(sc.CleanupError, domain.WorkNotCapturedPrefix) || backoff {
		t.Fatalf("cleanup error %q, backoff %t after a shutdown cut the boot; want neither", sc.CleanupError, backoff)
	}
}

// A delete while the boot runs is refused and keeps the VM.
func TestADeleteDuringTheCaptureBootKeepsTheVM(t *testing.T) {
	t.Parallel()
	e, _, run := sleepingVMThatNeverAnswers(t, time.Minute)
	if err := e.closeAnswered(t, run); err == nil {
		t.Fatal("close went ahead while the capture boot ran")
	}
	e.waitTerminal(t, run)
	err := answered(t, "delete", func() error { return e.sched.DeleteRun(t.Context(), run, e.member.ID) })
	if err == nil || !strings.Contains(err.Error(), "gives up by") {
		t.Fatalf("delete while the capture boot runs = %v, want it refused with when the boot gives up", err)
	}
	if e.rt.byName(string(run)) == nil {
		t.Fatal("the delete removed the VM while its capture boot ran")
	}
}
