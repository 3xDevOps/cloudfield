package scheduler

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// A capture boot that commits after its callers left leaves no boot error
// standing for a close to acknowledge and give the committed work up.
func TestACaptureBootThatCommitsLeavesNoBootErrorStanding(t *testing.T) {
	t.Parallel()
	e, vr, _, run, advance, _ := closeAVMThatCannotBoot(t)
	e.sched.cfg.captureAnswer = 5 * time.Second
	vg := e.sched.cfg.Git.(*vmCheckoutGit)
	release := make(chan struct{})
	vg.mu.Lock()
	vg.publishHook = func(ctx context.Context) error {
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	vg.mu.Unlock()
	vr.mu.Lock()
	vr.bootErr = nil
	vr.mu.Unlock()
	advance(cleanupRetryMax)
	if err := e.closeAnswered(t, run); err == nil || !strings.Contains(err.Error(), "committing its work") {
		t.Fatalf("close while the capture boot publishes = %v, want that it commits", err)
	}
	close(release)
	waitFor(t, "the committed boot's error cleared", func() bool {
		return !strings.HasPrefix(e.cleanupError(t, run), domain.WorkNotCapturedPrefix)
	})
}

// A close of a sleeping session whose wake failed after an earlier close
// answered does not wake it again: it ends the session asleep, as after a
// wake that fails while the close waits.
func TestACloseAfterAWakeThatFailedLateDoesNotWakeAgain(t *testing.T) {
	t.Parallel()
	e, vr, _, run := sleepingVMThatCannotWake(t, time.Minute)
	wakeEnds := make(chan error)
	vr.saveMu.Lock()
	vr.restoreErr, vr.restoreWait = nil, wakeEnds
	vr.saveMu.Unlock()
	if err := e.closeAnswered(t, run); err == nil || !strings.Contains(err.Error(), "still waking") {
		t.Fatalf("close while the wake runs = %v, want that the wake is under way", err)
	}
	wakeEnds <- errors.New("restore: monitor exited")
	waitFor(t, "the late wake failure recorded", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		entry := e.sched.runs[run]
		return entry != nil && entry.waking == nil && entry.wakeErr != nil
	})
	vr.saveMu.Lock()
	restores := vr.restores
	vr.saveMu.Unlock()
	if err := e.closeAnswered(t, run); err != nil && strings.Contains(err.Error(), "still waking") {
		t.Fatalf("close after the wake failed = %v, want it to end the session asleep", err)
	}
	vr.saveMu.Lock()
	defer vr.saveMu.Unlock()
	if vr.restores != restores {
		t.Fatalf("%d restores after the wake failed, want none", vr.restores-restores)
	}
}

// A close whose wake fails just before the close is to answer answers by
// then, not a capture boot's answer wait later.
func TestACloseWhoseWakeFailsLateAnswersByItsOwnDeadline(t *testing.T) {
	t.Parallel()
	e, vr, run := sleepingVMThatNeverAnswers(t, time.Minute)
	const answer = 15 * time.Second
	e.sched.cfg.captureAnswer = answer
	wakeEnds := make(chan error)
	vr.saveMu.Lock()
	vr.restoreErr, vr.restoreWait = nil, wakeEnds
	vr.saveMu.Unlock()
	start := time.Now()
	go func() {
		time.Sleep(answer - 2*time.Second)
		wakeEnds <- errors.New("restore: monitor exited")
	}()
	err := e.closeAnswered(t, run)
	if took := time.Since(start); took > answer+4*time.Second {
		t.Fatalf("close answered after %v, want by its own answer wait of %v", took, answer)
	}
	if err == nil || !strings.Contains(err.Error(), "gives up by") {
		t.Fatalf("close whose wake failed late = %v, want when the capture boot gives up", err)
	}
}

// An acknowledged close that waited for the session's lifecycle lock while
// a due capture boot was about to start gives nothing up once it gets the
// lock: that boot's outcome is not known yet.
func TestAnAcknowledgedCloseBehindADueCaptureBootGivesNothingUp(t *testing.T) {
	t.Parallel()
	e, vr, _, run, advance, _ := closeAVMThatCannotBoot(t)
	e.sched.cfg.captureAnswer = 5 * time.Second
	r, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	info, err := e.sched.Retention(r)
	if err != nil || info.BootError == "" {
		t.Fatalf("retention %+v, %v: want a boot error to acknowledge", info, err)
	}
	vr.mu.Lock()
	vr.bootErr, vr.bootHook = nil, neverAnswers
	vr.mu.Unlock()
	advance(cleanupRetryMax)
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	e.sched.mu.Unlock()
	// The sweep's lock, held before its capture boot starts.
	entry.lifecycleMu.Lock()
	acked := make(chan error, 1)
	go func() {
		acked <- e.sched.CloseRunAnyway(t.Context(), run, e.member.ID, domain.RunAbandoned, info.BootError)
	}()
	// Time for the close to wait for the lock; it waits either way.
	time.Sleep(200 * time.Millisecond)
	go func() { _ = e.sched.captureFinishEvidence(context.Background(), run, domain.RunAbandoned, "none") }()
	waitFor(t, "the due capture boot started", func() bool { return vr.boots.Load() == 2 })
	entry.lifecycleMu.Unlock()
	err = answered(t, "acknowledged close", func() error { return <-acked })
	if err == nil {
		t.Fatal("the acknowledged close gave the capture up while its boot ran")
	}
}

// A delete that finds no owner of a session while the checkout sweep
// captures it keeps its checkout and history when that capture boots the
// VM.
func TestADeleteDuringTheCheckoutSweepsCaptureBootKeepsTheSession(t *testing.T) {
	t.Parallel()
	e, vr, _, run, advance, _ := closeAVMThatCannotBoot(t)
	e.sched.cfg.captureAnswer = 5 * time.Second
	e.sched.cfg.CaptureBootLimit = time.Minute
	vr.mu.Lock()
	vr.bootErr, vr.bootHook = nil, neverAnswers
	vr.mu.Unlock()
	advance(cleanupRetryMax)
	e.sched.mu.Lock()
	delete(e.sched.runs, run)
	e.sched.mu.Unlock()
	e.sched.removeSidecar(run)
	capture := e.sched.evidence.(*schedulerEvidenceCapture)
	vg := e.sched.cfg.Git.(*vmCheckoutGit)
	reached, hold := make(chan struct{}), make(chan struct{})
	var once sync.Once
	capture.mu.Lock()
	capture.gitErr = func(id domain.RunID) error {
		once.Do(func() {
			close(reached)
			<-hold
		})
		return vg.evidenceErr(id)
	}
	capture.mu.Unlock()
	var removed atomic.Bool
	go func() {
		_ = e.sched.captureBeforeCleanupEvidence(context.Background(), run, "none", func(context.Context) error {
			removed.Store(true)
			return nil
		})
	}()
	<-reached
	deleted := make(chan error, 1)
	go func() { deleted <- e.sched.DeleteRun(t.Context(), run, e.member.ID) }()
	// Time for the delete to wait for the sweep; it waits either way.
	time.Sleep(200 * time.Millisecond)
	close(hold)
	err := answered(t, "delete", func() error { return <-deleted })
	if err == nil || !strings.Contains(err.Error(), "gives up by") {
		t.Fatalf("delete during the sweep's capture boot = %v, want it refused with when the boot gives up", err)
	}
	if removed.Load() || e.rt.byName(string(run)) == nil {
		t.Fatalf("checkout removed %t, VM kept %t during the capture boot; want both kept", removed.Load(), e.rt.byName(string(run)) != nil)
	}
}

// ownerlessCloseWhoseBootTimesOut closes a session with no owner whose VM
// boots to commit its work and never answers; the boot gives up after the
// close answered.
func ownerlessCloseWhoseBootTimesOut(t *testing.T) (*testEnv, *checkoutVMs, domain.RunID) {
	t.Helper()
	e, vr, _, run, advance, _ := closeAVMThatCannotBoot(t)
	e.sched.cfg.captureAnswer = time.Second
	e.sched.cfg.CaptureBootLimit = 3 * time.Second
	vr.mu.Lock()
	vr.bootErr, vr.bootHook = nil, neverAnswers
	vr.mu.Unlock()
	advance(cleanupRetryMax)
	e.sched.mu.Lock()
	delete(e.sched.runs, run)
	e.sched.mu.Unlock()
	if err := e.sched.writeSidecar(sidecar{RunID: string(run), EvidencePending: true, EvidenceIdentity: "none", CleanupError: cleanupEvidenceError}); err != nil {
		t.Fatal(err)
	}
	if err := e.closeAnswered(t, run); err == nil {
		t.Fatal("close went ahead while the capture boot ran")
	}
	return e, vr, run
}

// A boot that times out after the close of a session with no owner
// answered is the session's boot error all the same.
func TestAnOwnerlessBootThatTimesOutIsTheBootError(t *testing.T) {
	t.Parallel()
	e, _, run := ownerlessCloseWhoseBootTimesOut(t)
	waitFor(t, "the boot's timeout recorded as its error", func() bool {
		got := e.cleanupError(t, run)
		return strings.HasPrefix(got, domain.WorkNotCapturedPrefix) && strings.Contains(got, "did not answer")
	})
}

// A delete of a session with no owner whose capture boot failed leaves
// nothing of that boot behind.
func TestADeleteAfterAnOwnerlessBootFailedForgetsTheBoot(t *testing.T) {
	t.Parallel()
	e, vr, run := ownerlessCloseWhoseBootTimesOut(t)
	waitFor(t, "the capture boot gave up", func() bool {
		vr.mu.Lock()
		defer vr.mu.Unlock()
		return len(vr.booting) == 0
	})
	if err := answered(t, "delete", func() error { return e.sched.DeleteRun(t.Context(), run, e.member.ID) }); err != nil {
		t.Fatalf("delete: %v", err)
	}
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	if _, backoff := e.sched.captureBoots[run]; backoff {
		t.Fatal("the deleted session's capture boot backoff stays")
	}
}

// A close of a sleeping session whose last wake was refused for want of
// host capacity wakes it again, instead of discarding its saved memory.
func TestACloseAfterAWakeRefusedForCapacityWakesAgain(t *testing.T) {
	t.Parallel()
	e, vr, _, _ := newVMEnv(t, nil)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	vr.refuse.Store(true)
	if err := e.sched.WakeRun(t.Context(), run.ID, e.member.ID); !IsCapacityRefusal(err) {
		t.Fatalf("wake refused by admission = %v, want a capacity refusal", err)
	}
	vr.refuse.Store(false)
	vr.saveMu.Lock()
	restores := vr.restores
	vr.saveMu.Unlock()
	if err := e.closeAnswered(t, run.ID); err != nil {
		t.Fatalf("close: %v", err)
	}
	vr.saveMu.Lock()
	defer vr.saveMu.Unlock()
	if vr.restores == restores {
		t.Fatal("the close discarded the saved session without waking it again")
	}
}

// A close of a session whose finish waits for the member's cache lock,
// which another start can hold through a VM boot, answers: the finish lets
// go of the session once its work is captured.
func TestACloseAnswersWhileTheFinishWaitsForTheCacheLock(t *testing.T) {
	t.Parallel()
	e, _, _, _ := newVMEnv(t, nil)
	run, c := e.launchFake(t, "exit")
	waitFor(t, "the VM running", func() bool { return containerState(c) == "running" })
	unlock := sync.OnceFunc(e.cfg.Homes.LockCaches(e.member.ID))
	t.Cleanup(unlock)
	c.exitNow(0)
	waitFor(t, "the VM destroyed", func() bool { return e.rt.byName(string(run.ID)) == nil })
	if err := e.closeAnswered(t, run.ID); err != nil {
		t.Fatalf("close: %v", err)
	}
}
