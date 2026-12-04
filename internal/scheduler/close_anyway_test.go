package scheduler

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

const bootFailure = "vsock connect to port 1024: EOF"

// closeAVMThatCannotBoot closes a sleeping session whose VM fails its
// capture boot with bootFailure, which fails the close.
func closeAVMThatCannotBoot(t *testing.T) (*testEnv, *checkoutVMs, *schedulerEvidenceCapture, domain.RunID, func(time.Duration), *atomic.Bool) {
	t.Helper()
	clock, advance := movableClock()
	short := &atomic.Bool{}
	e, vr, _, capture := newVMEnv(t, func(cfg *Config) {
		cfg.Now = clock
		memory := cfg.hostMemory
		cfg.hostMemory = func() (uint64, uint64, error) {
			if short.Load() {
				return 0, 0, errors.New("meminfo unreadable")
			}
			return memory()
		}
	})
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	vr.saveMu.Lock()
	vr.restoreErr = errors.New("restore: monitor exited")
	vr.saveMu.Unlock()
	vr.mu.Lock()
	vr.bootErr = errors.New("vm runtime: helper of VM " + string(run.ID) + " did not answer: guest: info: " + bootFailure + consoleTail)
	vr.mu.Unlock()
	if err := e.end(t, run.ID, "close"); err == nil || !strings.Contains(err.Error(), bootFailure) {
		t.Fatalf("close of a VM that cannot boot = %v, want the boot's error", err)
	}
	e.waitTerminal(t, run.ID)
	return e, vr, capture, run.ID, advance, short
}

func (e *testEnv) cleanupError(t *testing.T, run domain.RunID) string {
	t.Helper()
	return cleanupErrorOf(t, e.sched, run)
}

// Without the person's acknowledgement a close still waits for the boot,
// and what run.close_check reads names the boot's own error.
func TestACloseOfAVMThatCannotBootShowsTheBootError(t *testing.T) {
	t.Parallel()
	e, vr, _, run, _, _ := closeAVMThatCannotBoot(t)
	if got, want := e.cleanupError(t, run), domain.WorkNotCapturedPrefix; !strings.HasPrefix(got, want) || !strings.Contains(got, bootFailure) {
		t.Fatalf("cleanup error %q, want %q and the boot's error", got, want)
	}
	if err := e.sched.CloseRun(t.Context(), run, e.member.ID, domain.RunAbandoned); err == nil {
		t.Fatal("a second close without acknowledgement went ahead")
	}
	if got := e.cleanupError(t, run); !strings.Contains(got, bootFailure) {
		t.Fatalf("cleanup error %q after a close inside the backoff, want the boot's error kept", got)
	}
	if vr.boots.Load() != 1 {
		t.Fatalf("%d capture boots, want the backoff to hold the second", vr.boots.Load())
	}
}

func (e *testEnv) acknowledge(t *testing.T, run domain.RunID) error {
	t.Helper()
	return e.sched.CloseRunAnyway(t.Context(), run, e.member.ID, domain.RunAbandoned, e.cleanupError(t, run))
}

// An acknowledged close boots no more: it leaves the sandbox as a capture
// given up after its tries does, kept with its disk until the session is
// deleted, and goes ahead.
func TestAnAcknowledgedCloseOfAVMThatCannotBootKeepsItsDisk(t *testing.T) {
	t.Parallel()
	e, vr, capture, run, advance, _ := closeAVMThatCannotBoot(t)
	sub := e.subscribe(t)
	if err := e.acknowledge(t, run); err != nil {
		t.Fatalf("acknowledged close: %v", err)
	}
	if vr.boots.Load() != 1 {
		t.Fatalf("%d capture boots, want the acknowledged close to boot none", vr.boots.Load())
	}
	if note := timelineNote(t, sub, run, bootFailure); !strings.HasPrefix(note, "Kept this session's sandbox: its VM did not boot") || strings.Contains(note, "console.log") {
		t.Fatalf("timeline note %q, want the kept-sandbox note with the boot error's first line", note)
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	state := [3]bool{entry.evidencePending, entry.captureRetry.spent(), entry.captureWaived}
	e.sched.mu.Unlock()
	sc, err := e.sched.readSidecar(run)
	if err != nil {
		t.Fatal(err)
	}
	if state != [3]bool{true, true, false} || !sc.EvidencePending || sc.CaptureAttempts < captureTries || sc.CaptureWaived {
		t.Fatalf("pending, spent, waived %v, sidecar %+v; want the state of a capture given up after its tries", state, sc)
	}
	if got := e.cleanupError(t, run); !strings.HasPrefix(got, domain.WorkNotCapturedPrefix) || !strings.Contains(got, bootFailure) || strings.Contains(got, "console.log") {
		t.Fatalf("cleanup error %q, want the boot error's first line", got)
	}
	if got, err := e.db.GetRun(t.Context(), run); err != nil || strings.Contains(got.Reason, domain.WorkNotCapturedPrefix) {
		t.Fatalf("reason %+v, %v; want it unchanged", got, err)
	}
	advance(cleanupRetryMax)
	e.sched.sweepRetained(t.Context())
	if e.rt.byName(string(run)) == nil {
		t.Fatal("the VM went with its disk after the close")
	}
	if capture.packetCount() != 0 || vr.boots.Load() != 1 {
		t.Fatalf("%d packets and %d boots after the close", capture.packetCount(), vr.boots.Load())
	}
	if err := e.sched.DeleteRun(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("delete after the close: %v", err)
	}
	if e.rt.byName(string(run)) != nil {
		t.Fatal("delete kept the VM")
	}
}

// A VM that would boot by now is left to the delete, whose own try captures
// its work.
func TestAnAcknowledgedCloseLeavesTheCaptureToTheDelete(t *testing.T) {
	t.Parallel()
	e, vr, capture, run, _, _ := closeAVMThatCannotBoot(t)
	vr.mu.Lock()
	vr.bootErr = nil
	vr.mu.Unlock()
	if err := e.acknowledge(t, run); err != nil {
		t.Fatalf("acknowledged close: %v", err)
	}
	if vr.boots.Load() != 1 || capture.packetCount() != 0 {
		t.Fatalf("%d capture boots, %d packets after the acknowledged close; want none", vr.boots.Load(), capture.packetCount())
	}
	if err := e.sched.DeleteRun(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if got := e.git.commitsFor(run); len(got) != 1 || vr.boots.Load() != 2 {
		t.Fatalf("commits %q after %d capture boots; want the delete's boot to commit the work", got, vr.boots.Load())
	}
}

// A helper that never answers holds a boot for 90 seconds, past the
// dashboard's 60-second wait for run.close; an acknowledged close does not
// wait for one.
func TestAnAcknowledgedCloseDoesNotWaitForABoot(t *testing.T) {
	t.Parallel()
	e, vr, _, run, _, _ := closeAVMThatCannotBoot(t)
	vr.mu.Lock()
	vr.bootHook = func() error {
		time.Sleep(10 * time.Second)
		return errors.New(bootFailure)
	}
	vr.mu.Unlock()
	start := time.Now()
	if err := e.acknowledge(t, run); err != nil {
		t.Fatalf("acknowledged close: %v", err)
	}
	if took := time.Since(start); took > 5*time.Second || vr.boots.Load() != 1 {
		t.Fatalf("acknowledged close took %v and %d boots; want no boot", took, vr.boots.Load())
	}
}

// An acknowledgement of anything but the stored boot error, such as the
// warning of a cleanup still pending, is a plain close: it waits for host
// memory to boot the VM, and gives nothing up.
func TestAnAcknowledgementOfAnotherWarningIsAPlainClose(t *testing.T) {
	t.Parallel()
	e, vr, _, run, advance, short := closeAVMThatCannotBoot(t)
	advance(cleanupRetryMax)
	short.Store(true)
	pending := "Cleanup of its container and checkout is still pending"
	if err := e.sched.CloseRunAnyway(t.Context(), run, e.member.ID, domain.RunAbandoned, pending); !errors.Is(err, ErrCapacityUnknown) {
		t.Fatalf("close acknowledging %q while host memory is unknown = %v, want %v", pending, err, ErrCapacityUnknown)
	}
	e.sched.mu.Lock()
	spent := e.sched.runs[run].captureRetry.spent()
	e.sched.mu.Unlock()
	if spent || vr.boots.Load() != 1 {
		t.Fatalf("capture given up %t after %d boots; want it still tried", spent, vr.boots.Load())
	}
}

// An acknowledged close whose record cannot be written fails.
func TestAnAcknowledgedCloseThatCannotBeRecordedFails(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root writes to a directory whatever its mode")
	}
	e, _, _, run, _, _ := closeAVMThatCannotBoot(t)
	bootErr := e.cleanupError(t, run)
	if err := os.Chmod(e.cfg.StateDir, 0o500); err != nil {
		t.Fatal(err)
	}
	err := e.sched.CloseRunAnyway(t.Context(), run, e.member.ID, domain.RunAbandoned, bootErr)
	if cerr := os.Chmod(e.cfg.StateDir, 0o700); cerr != nil {
		t.Fatal(cerr)
	}
	if err == nil {
		t.Fatal("an acknowledged close whose record failed reported success")
	}
	e.sched.mu.Lock()
	spent := e.sched.runs[run].captureRetry.spent()
	e.sched.mu.Unlock()
	if spent {
		t.Fatal("the capture was given up although its record failed")
	}
}

// restartWithRemovalPending restarts e's scheduler and makes the removal of
// run's sandbox pending, as recovery does for one whose retention ran out
// while the server was down.
func restartWithRemovalPending(t *testing.T, e *testEnv, capture *schedulerEvidenceCapture, run domain.RunID) *Scheduler {
	t.Helper()
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	restarted, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	restarted.UseEvidence(capture)
	startScheduler(t, restarted)
	<-restarted.RecoveryReady()
	restarted.mu.Lock()
	restarted.markRetainedDestroyDueLocked(restarted.runs[run])
	restarted.mu.Unlock()
	return restarted
}

func cleanupErrorOf(t *testing.T, s *Scheduler, run domain.RunID) string {
	t.Helper()
	r, err := s.cfg.Store.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	info, err := s.Retention(r)
	if err != nil {
		t.Fatal(err)
	}
	return info.CleanupError
}

// After a restart whose recovery made the sandbox's removal pending, an
// acknowledged close still goes ahead and keeps the VM.
func TestAnAcknowledgedCloseAfterARestartKeepsTheVM(t *testing.T) {
	t.Parallel()
	e, _, capture, run, advance, _ := closeAVMThatCannotBoot(t)
	bootErr := e.cleanupError(t, run)
	restarted := restartWithRemovalPending(t, e, capture, run)
	if err := restarted.CloseRunAnyway(t.Context(), run, e.member.ID, domain.RunAbandoned, bootErr); err != nil {
		t.Fatalf("acknowledged close after the restart: %v", err)
	}
	advance(cleanupRetryMax)
	restarted.sweepRetained(t.Context())
	if e.rt.byName(string(run)) == nil {
		t.Fatal("the VM went after the acknowledged close")
	}
}

// There, an acknowledged close as the other outcome relabels the session.
func TestAnAcknowledgedCloseAsTheOtherOutcomeAfterARestart(t *testing.T) {
	t.Parallel()
	e, _, capture, run, advance, _ := closeAVMThatCannotBoot(t)
	bootErr := e.cleanupError(t, run)
	restarted := restartWithRemovalPending(t, e, capture, run)
	if err := restarted.CloseRunAnyway(t.Context(), run, e.member.ID, domain.RunMerged, bootErr); err != nil {
		t.Fatalf("acknowledged close as merged after the restart: %v", err)
	}
	if got, err := e.db.GetRun(t.Context(), run); err != nil || got.Status != domain.RunMerged {
		t.Fatalf("session %+v, %v; want it merged", got, err)
	}
	advance(cleanupRetryMax)
	restarted.sweepRetained(t.Context())
	if e.rt.byName(string(run)) == nil {
		t.Fatal("the VM went after the acknowledged close")
	}
}

// There, a retry of the removal whose boot fails keeps the boot's error, for
// a person to acknowledge.
func TestARemovalRetryKeepsTheBootError(t *testing.T) {
	t.Parallel()
	e, vr, capture, run, advance, _ := closeAVMThatCannotBoot(t)
	restarted := restartWithRemovalPending(t, e, capture, run)
	advance(cleanupRetryMax)
	restarted.sweepRetained(t.Context())
	if vr.boots.Load() != 2 {
		t.Fatalf("%d capture boots, want the removal retry to boot once", vr.boots.Load())
	}
	bootErr := cleanupErrorOf(t, restarted, run)
	if !strings.HasPrefix(bootErr, domain.WorkNotCapturedPrefix) || !strings.Contains(bootErr, bootFailure) {
		t.Fatalf("cleanup error %q after the removal retry, want the boot's error", bootErr)
	}
	if err := restarted.CloseRunAnyway(t.Context(), run, e.member.ID, domain.RunAbandoned, bootErr); err != nil {
		t.Fatalf("acknowledged close after the removal retry: %v", err)
	}
}

// Disk reclaim leaves the VM of a session closed without its work: its disk
// may hold the only copy, and only a delete removes it.
func TestDiskReclaimKeepsAVMClosedWithoutItsWork(t *testing.T) {
	t.Parallel()
	e, _, _, run, _, _ := closeAVMThatCannotBoot(t)
	if err := e.acknowledge(t, run); err != nil {
		t.Fatalf("acknowledged close: %v", err)
	}
	r, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	sandboxDisk(e, 100<<30, 1<<30, 79<<30, r)
	e.sched.reclaimDisk(t.Context(), "")
	if e.rt.byName(string(run)) == nil {
		t.Fatal("disk reclaim removed the VM of a session closed without its work")
	}
}

// consoleTail is what waitHelper appends to a boot error: the last lines of
// the VM's monitor and console logs.
var consoleTail = "\nconsole.log:\n" + strings.Repeat("[    0.712345] Speculative Return Stack Overflow: IBPB-extending microcode not applied!\n", 15)

// A server restart keeps the VM of a session closed without its work.
func TestARestartKeepsAVMClosedWithoutItsWork(t *testing.T) {
	t.Parallel()
	e, vr, capture, run, advance, _ := closeAVMThatCannotBoot(t)
	if err := e.acknowledge(t, run); err != nil {
		t.Fatalf("acknowledged close: %v", err)
	}
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	restarted, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	restarted.UseEvidence(capture)
	startScheduler(t, restarted)
	<-restarted.RecoveryReady()
	advance(cleanupRetryMax)
	restarted.sweepRetained(t.Context())
	restarted.mu.Lock()
	entry := restarted.runs[run]
	pending := entry != nil && entry.destroyPending
	restarted.mu.Unlock()
	if e.rt.byName(string(run)) == nil || pending {
		t.Fatalf("after a restart the VM of a session closed without its work is there %t, its destroy pending %t, after %d boots; want it kept",
			e.rt.byName(string(run)) != nil, pending, vr.boots.Load())
	}
}

// Closing it again as another outcome keeps the VM and the boot's error.
func TestARelabelKeepsTheWorkNotCapturedNote(t *testing.T) {
	t.Parallel()
	e, _, _, run, _, _ := closeAVMThatCannotBoot(t)
	if err := e.acknowledge(t, run); err != nil {
		t.Fatalf("acknowledged close: %v", err)
	}
	if err := e.sched.CloseRun(t.Context(), run, e.member.ID, domain.RunMerged); err != nil {
		t.Fatalf("close as merged: %v", err)
	}
	got, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.RunMerged || !strings.Contains(e.cleanupError(t, run), bootFailure) || e.rt.byName(string(run)) == nil {
		t.Fatalf("session %s, cleanup error %q, VM there %t; want merged, the boot's error and the VM kept",
			got.Status, e.cleanupError(t, run), e.rt.byName(string(run)) != nil)
	}
}

// A close cancelled during the boot records no boot failure, so a later
// acknowledged close cannot go without the work on its first failed boot.
func TestACancelledBootIsNoBootFailure(t *testing.T) {
	t.Parallel()
	e, vr, _, _ := newVMEnv(t, nil)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	vr.saveMu.Lock()
	vr.restoreErr = errors.New("restore: monitor exited")
	vr.saveMu.Unlock()
	ctx, cancel := context.WithCancel(t.Context())
	vr.mu.Lock()
	vr.bootHook = func() error {
		cancel()
		return ctx.Err()
	}
	vr.mu.Unlock()
	if err := e.sched.CloseRun(ctx, run.ID, e.member.ID, domain.RunAbandoned); err == nil {
		t.Fatal("a close cancelled during its boot went ahead")
	}
	if got := e.cleanupError(t, run.ID); strings.HasPrefix(got, domain.WorkNotCapturedPrefix) {
		t.Fatalf("cleanup error %q records a cancelled boot as a failed one", got)
	}
}
