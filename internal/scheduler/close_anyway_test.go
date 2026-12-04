package scheduler

import (
	"context"
	"errors"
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
	r, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	info, err := e.sched.Retention(r)
	if err != nil {
		t.Fatal(err)
	}
	return info.CleanupError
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

// An acknowledged close boots once more at once; when that fails too, the
// close goes ahead and leaves the sandbox as a capture given up after its
// tries does: kept, its disk with it, until the session is deleted.
func TestAnAcknowledgedCloseOfAVMThatCannotBootKeepsItsDisk(t *testing.T) {
	t.Parallel()
	e, vr, capture, run, advance, _ := closeAVMThatCannotBoot(t)
	sub := e.subscribe(t)
	if err := e.sched.CloseRunAnyway(t.Context(), run, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatalf("acknowledged close: %v", err)
	}
	if vr.boots.Load() != 2 {
		t.Fatalf("%d capture boots, want one more try despite the backoff", vr.boots.Load())
	}
	if note := timelineNote(t, sub, run, bootFailure); !strings.HasPrefix(note, "Kept this session's sandbox") || strings.Contains(note, "console.log") {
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
	if capture.packetCount() != 0 || vr.boots.Load() != 2 {
		t.Fatalf("%d packets and %d boots after the close", capture.packetCount(), vr.boots.Load())
	}
	if err := e.sched.DeleteRun(t.Context(), run, e.member.ID); err != nil {
		t.Fatalf("delete after the close: %v", err)
	}
	if e.rt.byName(string(run)) != nil {
		t.Fatal("delete kept the VM")
	}
}

// A boot that works on the acknowledged try captures the work as usual.
func TestAnAcknowledgedCloseCapturesWhenTheBootWorks(t *testing.T) {
	t.Parallel()
	e, vr, capture, run, _, _ := closeAVMThatCannotBoot(t)
	vr.mu.Lock()
	vr.bootErr = nil
	vr.mu.Unlock()
	if err := e.sched.CloseRunAnyway(t.Context(), run, e.member.ID, domain.RunAbandoned); err != nil {
		t.Fatalf("acknowledged close: %v", err)
	}
	if got := e.git.commitsFor(run); len(got) != 1 || vr.boots.Load() != 2 || capture.packetCount() != 1 {
		t.Fatalf("commits %q, %d capture boots, %d packets; want the work committed by the second boot and captured", got, vr.boots.Load(), capture.packetCount())
	}
	got, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got.Reason, domain.WorkNotCapturedPrefix) {
		t.Fatalf("reason %q says the captured work was not captured", got.Reason)
	}
}

// Only a failed boot lets an acknowledged close go without the capture: one
// that waits for host memory is refused as before.
func TestAnAcknowledgedCloseWaitsForHostMemory(t *testing.T) {
	t.Parallel()
	e, vr, _, run, _, short := closeAVMThatCannotBoot(t)
	short.Store(true)
	if err := e.sched.CloseRunAnyway(t.Context(), run, e.member.ID, domain.RunAbandoned); !errors.Is(err, ErrCapacityUnknown) {
		t.Fatalf("acknowledged close while host memory is unknown = %v, want %v", err, ErrCapacityUnknown)
	}
	if vr.boots.Load() != 1 {
		t.Fatalf("%d capture boots, want none without the memory", vr.boots.Load())
	}
	got, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got.Reason, domain.WorkNotCapturedPrefix) {
		t.Fatalf("reason %q records the work as not captured before the boot was tried", got.Reason)
	}
}

// Disk reclaim leaves the VM of a session closed without its work: its disk
// may hold the only copy, and only a delete removes it.
func TestDiskReclaimKeepsAVMClosedWithoutItsWork(t *testing.T) {
	t.Parallel()
	e, _, _, run, _, _ := closeAVMThatCannotBoot(t)
	if err := e.sched.CloseRunAnyway(t.Context(), run, e.member.ID, domain.RunAbandoned); err != nil {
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
	if err := e.sched.CloseRunAnyway(t.Context(), run, e.member.ID, domain.RunAbandoned); err != nil {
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
	if err := e.sched.CloseRunAnyway(t.Context(), run, e.member.ID, domain.RunAbandoned); err != nil {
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
