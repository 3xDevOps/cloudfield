package scheduler

import (
	"context"
	"errors"
	"log/slog"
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
	vg := e.sched.cfg.Git.(refusalRecordingGit).GitEngine.(*vmCheckoutGit)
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
	vg := e.sched.cfg.Git.(refusalRecordingGit).GitEngine.(*vmCheckoutGit)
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

// logHook is a slog handler that calls hook with each record's message.
type logHook func(message string)

func (h logHook) Enabled(context.Context, slog.Level) bool { return true }
func (h logHook) Handle(_ context.Context, r slog.Record) error {
	h(r.Message)
	return nil
}
func (h logHook) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h logHook) WithGroup(string) slog.Handler      { return h }

// A close that waits for a killed session's finish while its capture boot
// fails gets a capture failure, not success: the finish records the
// failure before letting go.
func TestACloseBehindAFailingFinishCaptureGetsTheFailure(t *testing.T) {
	closeDone := make(chan struct{})
	// Holds the finish between its capture's failure and its record of it
	// until the close answers, or 2 s when the close waits for the record.
	holdFinish := sync.OnceFunc(func() {
		select {
		case <-closeDone:
		case <-time.After(2 * time.Second):
		}
	})
	previous := slog.Default()
	slog.SetDefault(slog.New(logHook(func(message string) {
		if message == "scheduler: retain run after evidence capture failure" {
			holdFinish()
		}
	})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	e, vr, _, run := sleepingVMThatCannotWake(t, time.Minute)
	booting, fail := make(chan struct{}), make(chan struct{})
	booted := sync.OnceFunc(func() { close(booting) })
	vr.mu.Lock()
	vr.bootHook = func(context.Context) error {
		booted()
		<-fail
		return errors.New("boot: no memory")
	}
	vr.mu.Unlock()
	if err := e.end(t, run, "kill"); err != nil {
		t.Fatalf("kill: %v", err)
	}
	waitFor(t, "the finish's capture boot", func() bool {
		select {
		case <-booting:
			return true
		default:
			return false
		}
	})
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	e.sched.mu.Unlock()
	closed := make(chan error, 1)
	go func() {
		closed <- e.end(t, run, "close")
		close(closeDone)
	}()
	waitFor(t, "the close waiting for the session", func() bool {
		if entry.lifecycleMu.TryLock() {
			entry.lifecycleMu.Unlock()
			return false
		}
		return true
	})
	close(fail)
	if err := answered(t, "close", func() error { return <-closed }); err == nil || !strings.Contains(err.Error(), "capture evidence") {
		t.Fatalf("close behind a failing finish capture = %v, want the capture's failure", err)
	}
}

// The memory guard leaves alone a VM whose capture boot started after the
// guard listed it: it checks again once it holds the session.
func TestTheMemoryGuardRechecksACandidateForACaptureBoot(t *testing.T) {
	t.Parallel()
	e, vr, _, run := sleepingVMThatCannotWake(t, time.Minute)
	cid := e.cid(t, run)
	vr.mu.Lock()
	vr.bootHook = func(ctx context.Context) error {
		if err := vr.Start(ctx, cid); err != nil {
			return err
		}
		return neverAnswers(ctx)
	}
	vr.mu.Unlock()
	if err := e.closeAnswered(t, run); err == nil {
		t.Fatal("close went ahead while the capture boot ran")
	}
	e.waitTerminal(t, run)
	waitFor(t, "the capture boot's VM running", func() bool { return containerState(e.container(t, run)) == "running" })
	e.sched.mu.Lock()
	listed := memoryCandidate{e: e.sched.runs[run], cid: cid, closed: true, asleep: true, idle: true, memory: 1 << 30}
	e.sched.mu.Unlock()
	if e.sched.saveCandidate(t.Context(), listed, false) {
		t.Fatal("the memory guard saved or stopped a VM during its capture boot")
	}
	if state := containerState(e.container(t, run)); state != "running" {
		t.Fatalf("the VM is %s after the memory guard's pass, want its capture boot running", state)
	}
}
