package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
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

// sleepingVMThatCannotWake is a sleeping session whose VM cannot wake, so
// ending it boots the VM to commit its work; that boot gives up after
// limit.
func sleepingVMThatCannotWake(t *testing.T, limit time.Duration) (*testEnv, *checkoutVMs, *vmCheckoutGit, domain.RunID) {
	t.Helper()
	e, vr, vg, _ := newVMEnv(t, func(cfg *Config) {
		cfg.captureAnswer = 5 * time.Second
		cfg.CaptureBootLimit = limit
	})
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	vr.saveMu.Lock()
	vr.restoreErr = errors.New("restore: monitor exited")
	vr.saveMu.Unlock()
	return e, vr, vg, run.ID
}

// sleepingVMThatNeverAnswers is sleepingVMThatCannotWake whose capture boot
// never answers.
func sleepingVMThatNeverAnswers(t *testing.T, limit time.Duration) (*testEnv, *checkoutVMs, domain.RunID) {
	t.Helper()
	e, vr, _, run := sleepingVMThatCannotWake(t, limit)
	vr.mu.Lock()
	vr.bootHook = neverAnswers
	vr.mu.Unlock()
	return e, vr, run
}

// publicationHeld makes vg hold the publication after a capture boot until
// its ctx ends or release closes, and fail it then; deadline receives that
// publication's ctx deadline, zero for none.
func publicationHeld(vg *vmCheckoutGit) (release chan struct{}, deadline chan time.Time) {
	release, deadline = make(chan struct{}), make(chan time.Time, 1)
	vg.mu.Lock()
	vg.publishHook = func(ctx context.Context) error {
		at, _ := ctx.Deadline()
		select {
		case deadline <- at:
		default:
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return errors.New("fake git: push of an extra repository failed")
	}
	vg.mu.Unlock()
	return release, deadline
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

// A capture of a session while its capture boot runs, as a sweep's or a
// second close's, waits for that boot instead of reading the git service of
// a VM that is still booting.
func TestACaptureDuringTheCaptureBootReadsNoGuest(t *testing.T) {
	t.Parallel()
	e, _, run := sleepingVMThatNeverAnswers(t, time.Minute)
	if err := e.closeAnswered(t, run); err == nil {
		t.Fatal("close went ahead while the capture boot ran")
	}
	e.waitTerminal(t, run)
	err := answered(t, "capture", func() error { return e.sched.captureFinishEvidence(t.Context(), run, domain.RunAbandoned, "none") })
	if err == nil || !strings.Contains(err.Error(), "gives up by") {
		t.Fatalf("capture while the capture boot runs = %v, want the running boot's", err)
	}
}

// A close of a sleeping session whose wake never gets an answer from its VM
// answers while the wake goes on.
func TestACloseOfAVMThatNeverWakesAnswersInTime(t *testing.T) {
	t.Parallel()
	e, vr, _, run := sleepingVMThatCannotWake(t, time.Minute)
	vr.saveMu.Lock()
	vr.restoreErr, vr.restoreHang = nil, true
	vr.saveMu.Unlock()
	if err := e.closeAnswered(t, run); err == nil || !strings.Contains(err.Error(), "still waking") {
		t.Fatalf("close while the wake runs = %v, want that the wake is under way", err)
	}
}

// A delete of a live session whose exit needs a capture boot answers while
// that boot runs, and keeps the VM.
func TestADeleteOfALiveSessionAnswersDuringItsCaptureBoot(t *testing.T) {
	t.Parallel()
	e, _, run := sleepingVMThatNeverAnswers(t, time.Minute)
	err := answered(t, "delete", func() error { return e.sched.DeleteRun(t.Context(), run, e.member.ID) })
	if err == nil || !strings.Contains(err.Error(), "gives up by") {
		t.Fatalf("delete of a live session during its capture boot = %v, want when the boot gives up", err)
	}
	if e.rt.byName(string(run)) == nil {
		t.Fatal("the delete removed the VM while its capture boot ran")
	}
}

// A removal pending since before the capture boot does not destroy the VM
// while the boot publishes its work.
func TestARemovalPendingDuringTheCapturePublicationKeepsTheVM(t *testing.T) {
	t.Parallel()
	e, _, vg, run := sleepingVMThatCannotWake(t, time.Minute)
	publicationHeld(vg)
	if err := e.closeAnswered(t, run); err == nil || !strings.Contains(err.Error(), "committing its work") {
		t.Fatalf("close while the capture publishes = %v, want that it commits", err)
	}
	e.waitTerminal(t, run)
	e.sched.mu.Lock()
	e.sched.runs[run].destroyPending = true
	e.sched.mu.Unlock()
	if err := answered(t, "release", func() error { return e.sched.Release(t.Context(), run, e.member.ID) }); err == nil {
		t.Fatal("release went ahead while the capture published")
	}
	if e.rt.byName(string(run)) == nil {
		t.Fatal("the release removed the VM while its capture published")
	}
}

// A delete that finds no owner of the session's sandbox, as after a close
// of an unsupervised session, keeps its checkout and history while the
// capture boot runs.
func TestADeleteWithoutAnOwnerDuringTheCaptureBootKeepsTheVM(t *testing.T) {
	t.Parallel()
	e, _, run := sleepingVMThatNeverAnswers(t, time.Minute)
	if err := e.closeAnswered(t, run); err == nil {
		t.Fatal("close went ahead while the capture boot ran")
	}
	e.waitTerminal(t, run)
	e.sched.mu.Lock()
	delete(e.sched.runs, run)
	e.sched.mu.Unlock()
	e.sched.removeSidecar(run)
	err := answered(t, "delete", func() error { return e.sched.DeleteRun(t.Context(), run, e.member.ID) })
	if err == nil || !strings.Contains(err.Error(), "gives up by") {
		t.Fatalf("delete during the capture boot = %v, want it refused with when the boot gives up", err)
	}
	if e.rt.byName(string(run)) == nil {
		t.Fatal("the delete removed the VM while its capture boot ran")
	}
}

// The commit and publication after a capture boot have a deadline, which a
// close waiting for them names.
func TestTheCommitAfterACaptureBootGivesUp(t *testing.T) {
	t.Parallel()
	e, _, vg, run := sleepingVMThatCannotWake(t, time.Minute)
	_, deadline := publicationHeld(vg)
	err := e.closeAnswered(t, run)
	at := <-deadline
	if at.IsZero() || time.Until(at) > finalizeTimeout {
		t.Fatalf("the publication after the capture boot runs until %v, want within %v", at, finalizeTimeout)
	}
	if err == nil || !strings.Contains(err.Error(), "committing its work, and gives up by") {
		t.Fatalf("close while the capture publishes = %v, want when that gives up", err)
	}
}

// A close acknowledging a boot error while a later capture boot runs gives
// nothing up: that boot's outcome is not yet known.
func TestAnAcknowledgedCloseDuringTheCaptureBootGivesNothingUp(t *testing.T) {
	t.Parallel()
	e, vr, _, run, advance, _ := closeAVMThatCannotBoot(t)
	e.sched.cfg.captureAnswer = 5 * time.Second
	vr.mu.Lock()
	vr.bootHook = neverAnswers
	vr.mu.Unlock()
	advance(cleanupRetryMax)
	if err := e.closeAnswered(t, run); err == nil || !strings.Contains(err.Error(), "booting the VM") {
		t.Fatalf("close while a capture boot is due = %v, want the boot under way", err)
	}
	err := answered(t, "acknowledged close", func() error { return e.acknowledge(t, run) })
	if err == nil || !strings.Contains(err.Error(), "booting the VM") {
		t.Fatalf("acknowledged close during the capture boot = %v, want it refused while the boot runs", err)
	}
}

// A capture boot that fails after its callers left is the outcome of the
// next capture, which does not go ahead on the commit it made.
func TestAFailedPublicationAfterTheCallersLeftFailsTheNextCapture(t *testing.T) {
	t.Parallel()
	e, _, vg, run := sleepingVMThatCannotWake(t, time.Minute)
	release, _ := publicationHeld(vg)
	if err := e.closeAnswered(t, run); err == nil {
		t.Fatal("close went ahead while the capture published")
	}
	e.waitTerminal(t, run)
	close(release)
	waitFor(t, "the capture boot ended", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return e.sched.captureFailed[run] != nil
	})
	err := answered(t, "delete", func() error { return e.sched.DeleteRun(t.Context(), run, e.member.ID) })
	if err == nil || !strings.Contains(err.Error(), "publish the stopped VM's work") {
		t.Fatalf("delete after the capture boot failed to publish = %v, want that failure", err)
	}
	if e.rt.byName(string(run)) == nil {
		t.Fatal("the delete removed the VM whose work was not published")
	}
}

// A capture boot that fails with no caller waiting logs its whole error.
func TestAFailedCaptureBootIsLogged(t *testing.T) {
	handler := &recordingSlogHandler{}
	previous := slog.Default()
	slog.SetDefault(slog.New(handler))
	t.Cleanup(func() { slog.SetDefault(previous) })
	e, _, run := sleepingVMThatNeverAnswers(t, 3*time.Second)
	if err := e.closeAnswered(t, run); err == nil {
		t.Fatal("close went ahead while the capture boot ran")
	}
	waitFor(t, "the failed capture boot logged", func() bool {
		return handler.hasMessage("scheduler: the boot to commit a stopped VM's work failed")
	})
}

// The memory guard leaves alone a closed session's VM while its capture
// boot runs: stopping it would end the boot.
func TestTheMemoryGuardLeavesAVMDuringItsCaptureBoot(t *testing.T) {
	t.Parallel()
	e, _, run := sleepingVMThatNeverAnswers(t, time.Minute)
	if err := e.closeAnswered(t, run); err == nil {
		t.Fatal("close went ahead while the capture boot ran")
	}
	e.waitTerminal(t, run)
	for _, c := range e.sched.memoryCandidates(t.Context()) {
		if c.e.runID == run {
			t.Fatalf("the memory guard would save or stop %+v while its capture boot runs", c)
		}
	}
}

// A close while the VM stops after its capture boot failed answers with
// that failure, not with a boot about to start.
func TestACloseWhileAFailedCaptureBootStopsTheVMSaysTheBootFailed(t *testing.T) {
	t.Parallel()
	e, vr, _, run := sleepingVMThatCannotWake(t, time.Minute)
	vr.mu.Lock()
	vr.bootErr = errors.New(bootFailure)
	vr.mu.Unlock()
	stopping := make(chan struct{})
	t.Cleanup(func() { close(stopping) })
	e.rt.stopHook = func() {
		if vr.boots.Load() > 0 {
			<-stopping
		}
	}
	err := e.closeAnswered(t, run)
	if err == nil || !strings.Contains(err.Error(), "the boot failed: ") || !strings.Contains(err.Error(), bootFailure) || strings.Contains(err.Error(), "about to boot") {
		t.Fatalf("close while the VM stops after a failed capture boot = %v, want the boot's failure", err)
	}
}
