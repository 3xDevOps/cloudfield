package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// sleepingVM is a session asleep in a saved VM, whose close answers after
// answer, and the evidence capture a restarted scheduler is given.
func sleepingVM(t *testing.T, answer time.Duration) (*testEnv, *checkoutVMs, domain.RunID, runtime.ID, *schedulerEvidenceCapture) {
	t.Helper()
	e, vr, _, capture := newVMEnv(t, func(cfg *Config) { cfg.captureAnswer = answer })
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	cid := e.cid(t, run.ID)
	if !vr.isSaved(cid) {
		t.Fatal("the sleeping VM was not saved")
	}
	return e, vr, run.ID, cid, capture
}

func (vr *checkoutVMs) restoreCount() int {
	vr.saveMu.Lock()
	defer vr.saveMu.Unlock()
	return vr.restores
}

func (e *testEnv) loadError(t *testing.T, run domain.RunID) string {
	t.Helper()
	r, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	info, err := e.sched.Retention(r)
	if err != nil {
		t.Fatal(err)
	}
	return info.BootError
}

func (e *testEnv) live(t *testing.T, run domain.RunID) bool {
	t.Helper()
	r, err := e.db.GetRun(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	return r.Status.Live()
}

// A close or kill of a sleeping session whose wake never gets an answer from
// its VM answers by its answer wait, saying since when Cloudfield wakes the
// VM and when it gives up; the wake goes on, and a later close joins it.
func TestACloseOfASleepingVMThatNeverWakesAnswersInTime(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"close", "kill"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			const answer = 2 * time.Second
			e, vr, run, cid, _ := sleepingVM(t, answer)
			vr.saveMu.Lock()
			vr.restoreHang = true
			vr.saveMu.Unlock()
			start := time.Now()
			err := answered(t, how, func() error { return e.end(t, run, how) })
			if took := time.Since(start); took > answer+3*time.Second {
				t.Fatalf("%s answered after %v, want by its answer wait of %v", how, took, answer)
			}
			if err == nil || !strings.Contains(err.Error(), "Cloudfield has been waking the VM since ") || !strings.Contains(err.Error(), "to end it, and gives up by ") {
				t.Fatalf("%s while the wake runs = %v, want since when it wakes and when it gives up", how, err)
			}
			if state := e.sched.Sleep(run); !state.Waking || state.WakingSince == nil {
				t.Fatalf("sleep state while the wake runs = %+v, want waking with its start", state)
			}
			if err := answered(t, how, func() error { return e.end(t, run, how) }); err == nil || !strings.Contains(err.Error(), "gives up by") {
				t.Fatalf("second %s = %v, want it to join the wake", how, err)
			}
			if n := vr.restoreCount(); n != 1 || !vr.isSaved(cid) || !e.live(t, run) {
				t.Fatalf("%d restores, saved %v, live %v; want one shared restore and the save kept", n, vr.isSaved(cid), e.live(t, run))
			}
		})
	}
}

// A parent's close or stop of a sleeping child a handoff detached from it
// is refused without waking the child's VM.
func TestARefusedParentEndOfASleepingChildDoesNotWakeIt(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"close", "stop"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			e, vr, run, cid, _ := sleepingVM(t, 2*time.Second)
			refuse := func() error { return detachedMeanwhile }
			var err error
			if how == "close" {
				err = e.sched.CloseForParent(t.Context(), run, e.member.ID, domain.RunAbandoned, refuse)
			} else {
				err = e.sched.StopForParent(t.Context(), run, "run-parent", refuse)
			}
			if !errors.Is(err, detachedMeanwhile) {
				t.Fatalf("%s of a detached sleeping child = %v, want %v", how, err, detachedMeanwhile)
			}
			if n := vr.restoreCount(); n != 0 || !vr.isSaved(cid) {
				t.Fatalf("%d restores, saved %v; want the child left asleep", n, vr.isSaved(cid))
			}
		})
	}
}

// A wake refused for want of host capacity, again and again and across a
// server restart, never discards the saved memory without an
// acknowledgement: it is a boot error saying the memory could not be
// woken. The close goes ahead once a wake is admitted.
func TestARepeatedCapacityRefusalNeverDiscardsTheSave(t *testing.T) {
	t.Parallel()
	e, vr, run, cid, _ := sleepingVM(t, captureAnswerWait)
	vr.refuse.Store(true)
	check := func(when string) {
		t.Helper()
		for _, how := range []string{"close", "kill", "close"} {
			if err := answered(t, how, func() error { return e.end(t, run, how) }); err == nil || !strings.Contains(err.Error(), unwokenMemoryWarning) || !strings.Contains(err.Error(), "close it acknowledging this") {
				t.Fatalf("%s %s refused for capacity = %v, want the boot error to acknowledge", how, when, err)
			}
		}
		if !vr.isSaved(cid) || !e.live(t, run) || vr.boots.Load() != 0 {
			t.Fatalf("%s: saved %v, live %v, %d capture boots; want the session asleep with its save", when, vr.isSaved(cid), e.live(t, run), vr.boots.Load())
		}
		if got := e.loadError(t, run); !strings.HasPrefix(got, unwokenMemoryWarning) {
			t.Fatalf("%s: boot error %q of a capacity refusal, want one saying the memory could not be woken", when, got)
		}
	}
	check("before a restart")
	e.sched = e.restartACP(t)
	check("after a restart")
	vr.refuse.Store(false)
	if err := e.closeAnswered(t, run); err != nil {
		t.Fatalf("close once the wake is admitted: %v", err)
	}
	if vr.restoreCount() != 1 || vr.boots.Load() != 0 || len(e.git.commitsFor(run)) != 1 {
		t.Fatalf("%d restores, %d capture boots, commits %q; want the work committed in the restored VM", vr.restoreCount(), vr.boots.Load(), e.git.commitsFor(run))
	}
}

// A wake whose restore loaded the saved memory but could not reattach saves
// the VM again. A close or kill keeps that save, every time, and the
// failure is a boot error: a close that acknowledges it discards the save
// and commits the work from the VM's disk.
func TestAReattachErrorAfterARestoreIsABootErrorACloseAcknowledges(t *testing.T) {
	t.Parallel()
	e, vr, run, cid, _ := sleepingVM(t, captureAnswerWait)
	e.rt.mu.Lock()
	e.rt.attachHook = func(context.Context, runtime.ID) (runtime.Attachment, error) {
		return nil, errors.New("attach: the guest did not answer")
	}
	e.rt.mu.Unlock()
	if err := e.closeAnswered(t, run); err == nil || !strings.Contains(err.Error(), "the guest did not answer") || !strings.Contains(err.Error(), "close it acknowledging this") {
		t.Fatalf("close after a reattach error = %v, want the error to acknowledge", err)
	}
	for _, how := range []string{"close", "kill"} {
		if err := answered(t, how, func() error { return e.end(t, run, how) }); err == nil {
			t.Fatalf("%s inside the wake's backoff ended the session", how)
		}
	}
	if !vr.isSaved(cid) || !e.live(t, run) || vr.boots.Load() != 0 {
		t.Fatalf("saved %v, live %v, %d capture boots; want the session asleep with its save", vr.isSaved(cid), e.live(t, run), vr.boots.Load())
	}
	if got := e.loadError(t, run); !strings.HasPrefix(got, unwokenMemoryWarning) || !strings.Contains(got, "the guest did not answer") {
		t.Fatalf("boot error %q after a reattach error, want one saying the memory could not be woken, with the error", got)
	}
	if err := answered(t, "acknowledged close", func() error { return e.acknowledge(t, run) }); err != nil {
		t.Fatalf("acknowledged close: %v", err)
	}
	if vr.isSaved(cid) || e.live(t, run) {
		t.Fatalf("saved %v, live %v; want the save discarded and the session closed", vr.isSaved(cid), e.live(t, run))
	}
	waitFor(t, "the work committed by a capture boot", func() bool {
		return vr.boots.Load() == 1 && len(e.git.commitsFor(run)) == 1
	})
}

// A saved memory the runtime keeps but a wake cannot load becomes the boot
// error a person sees, across a restart and before recovery adopts the
// session: a close without it is refused with it, and inside the wake's
// backoff restores nothing; a close that acknowledges it discards the save
// and ends the session.
func TestASaveThatCannotLoadIsTheBootErrorACloseAcknowledges(t *testing.T) {
	t.Parallel()
	e, vr, run, cid, capture := sleepingVM(t, captureAnswerWait)
	vr.saveMu.Lock()
	vr.restoreErr = errors.New("restore: monitor exited\nconsole.log: panic")
	vr.saveMu.Unlock()
	want := lostMemoryWarning + "restore: monitor exited"
	if err := e.closeAnswered(t, run); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("close of a save that cannot load = %v, want %q", err, want)
	}
	if got := e.loadError(t, run); got != want {
		t.Fatalf("boot error %q, want %q", got, want)
	}
	if sc, err := e.sched.readSidecar(run); err != nil || sc.LoadError != want {
		t.Fatalf("sidecar load error %q (%v), want %q", sc.LoadError, err, want)
	}
	if err := e.closeAnswered(t, run); err == nil || !strings.Contains(err.Error(), want) || vr.restoreCount() != 1 {
		t.Fatalf("close inside the backoff = %v after %d restores, want it refused with no restore", err, vr.restoreCount())
	}
	if err := e.sched.WakeRun(context.WithValue(t.Context(), endWake{}, true), run, e.member.ID); err == nil || vr.restoreCount() != 1 {
		t.Fatalf("a close's wake that starts after the failure = %v after %d restores, want the failure with no restore", err, vr.restoreCount())
	}
	if err := e.end(t, run, "kill"); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("kill of a save that cannot load = %v, want %q", err, want)
	}
	if !vr.isSaved(cid) || !e.live(t, run) {
		t.Fatal("a close without the acknowledgement discarded the save")
	}
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	next, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close() })
	e.sched = next
	if got := e.loadError(t, run); got != want {
		t.Fatalf("boot error before recovery adopts the session %q, want %q", got, want)
	}
	startScheduler(t, next)
	<-next.RecoveryReady()
	e.sched.UseEvidence(capture)
	if got := e.loadError(t, run); got != want {
		t.Fatalf("boot error after a restart %q, want %q", got, want)
	}
	if err := answered(t, "acknowledged close", func() error { return e.acknowledge(t, run) }); err != nil {
		t.Fatalf("acknowledged close: %v", err)
	}
	if vr.isSaved(cid) || e.live(t, run) {
		t.Fatalf("saved %v, live %v; want the save discarded and the session closed", vr.isSaved(cid), e.live(t, run))
	}
	waitFor(t, "the work committed by a capture boot", func() bool {
		return vr.boots.Load() == 1 && len(e.git.commitsFor(run)) == 1
	})
}

// A restore that failed before it loaded the saved memory, as one whose
// host network could not be set up, says the memory could not be woken,
// not that it cannot be loaded.
func TestARestoreThatNeverLoadedIsNotALoadError(t *testing.T) {
	t.Parallel()
	e, vr, run, _, _ := sleepingVM(t, captureAnswerWait)
	vr.saveMu.Lock()
	vr.restoreErr = fmt.Errorf("vm runtime: restore VM run: %w: set up the host network: file exists", runtime.ErrNotLoaded)
	vr.saveMu.Unlock()
	if err := e.closeAnswered(t, run); err == nil {
		t.Fatal("close of a save that was never loaded ended the session")
	}
	if got := e.loadError(t, run); !strings.HasPrefix(got, unwokenMemoryWarning) || !strings.Contains(got, "set up the host network") {
		t.Fatalf("boot error %q, want one saying the memory could not be woken, with the error", got)
	}
}

// A wake whose restore failed with the saved state already gone records no
// boot error: there is nothing for a person to give up.
func TestAWakeOfASaveAlreadyGoneRecordsNoBootError(t *testing.T) {
	t.Parallel()
	e, vr, run, _, _ := sleepingVM(t, captureAnswerWait)
	vr.saveMu.Lock()
	vr.restoreErr, vr.restoreGone = errors.New("vm runtime: saved VM configuration: no such file or directory"), true
	vr.saveMu.Unlock()
	if err := e.sched.WakeRun(t.Context(), run, ""); err == nil {
		t.Fatal("the wake of a save already gone succeeded")
	}
	if got := e.loadError(t, run); got != "" {
		t.Fatalf("boot error %q of a save already gone, want none", got)
	}
	if sc, err := e.sched.readSidecar(run); err != nil || sc.LoadError != "" {
		t.Fatalf("sidecar load error %q (%v), want none", sc.LoadError, err)
	}
}

// A wake that runs after a boot error A and fails otherwise, here with the
// VM restored and running because neither its reattach nor its save again
// worked, replaces A: a close acknowledging A ends nothing.
func TestAnOlderBootErrorEndsNothing(t *testing.T) {
	t.Parallel()
	e, vr, run, cid, _ := sleepingVM(t, captureAnswerWait)
	vr.saveMu.Lock()
	vr.restoreErr = errors.New("restore: monitor exited")
	vr.saveMu.Unlock()
	if err := e.closeAnswered(t, run); err == nil {
		t.Fatal("close of a save that cannot load ended the session")
	}
	older := e.loadError(t, run)
	vr.saveMu.Lock()
	vr.restoreErr, vr.saveErr = nil, errors.New("save: no space left on device")
	vr.saveMu.Unlock()
	e.rt.mu.Lock()
	e.rt.attachHook = func(context.Context, runtime.ID) (runtime.Attachment, error) {
		return nil, errors.New("attach: the guest did not answer")
	}
	e.rt.mu.Unlock()
	if err := e.sched.WakeRun(t.Context(), run, e.member.ID); err == nil {
		t.Fatal("the wake with no reattach succeeded")
	}
	if got := e.loadError(t, run); got == older || !strings.Contains(got, "the guest did not answer") {
		t.Fatalf("boot error %q after a later wake failed otherwise, want that wake's error", got)
	}
	err := answered(t, "close acknowledging the older error", func() error {
		return e.sched.CloseRunAnyway(t.Context(), run, e.member.ID, domain.RunAbandoned, older)
	})
	if info, inspectErr := e.rt.Inspect(t.Context(), cid); err == nil || !e.live(t, run) || inspectErr != nil || info.Exited {
		t.Fatalf("close acknowledging the older error = %v, live %v, VM %+v (%v); want it refused and the VM running", err, e.live(t, run), info, inspectErr)
	}
}

// entryOf is the scheduler's entry of run.
func (e *testEnv) entryOf(run domain.RunID) *supervised {
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	return e.sched.runs[run]
}

// A close that finds the lifecycle lock held while the session wakes or
// falls asleep answers by its answer wait, with what is under way, even
// when it acknowledges the session's boot error; once a wake ran past the
// time it gives up, it says so.
func TestACloseWaitingForTheLockAnswersInTime(t *testing.T) {
	t.Parallel()
	const answer = 2 * time.Second
	timed := func(t *testing.T, what string, call func() error) error {
		t.Helper()
		start := time.Now()
		err := answered(t, what, call)
		if took := time.Since(start); took > answer+3*time.Second {
			t.Fatalf("%s answered after %v, want by its answer wait of %v", what, took, answer)
		}
		return err
	}
	t.Run("acknowledged while a wake holds the lock", func(t *testing.T) {
		t.Parallel()
		e, vr, run, _, _ := sleepingVM(t, answer)
		vr.saveMu.Lock()
		vr.restoreErr = errors.New("restore: monitor exited")
		vr.saveMu.Unlock()
		if err := e.closeAnswered(t, run); err == nil {
			t.Fatal("close of a save that cannot load ended the session")
		}
		ack := e.loadError(t, run)
		entry := e.entryOf(run)
		entry.lifecycleMu.Lock()
		done := make(chan struct{})
		e.sched.mu.Lock()
		entry.waking, entry.wakingSince, entry.wakeBy = done, time.Now().Add(-time.Minute).UTC(), time.Now().Add(-10*time.Second).UTC()
		e.sched.mu.Unlock()
		unlock := time.AfterFunc(answer+4*time.Second, func() {
			e.sched.mu.Lock()
			entry.waking = nil
			e.sched.mu.Unlock()
			close(done)
			entry.lifecycleMu.Unlock()
		})
		defer unlock.Stop()
		err := timed(t, "acknowledged close", func() error {
			return e.sched.CloseRunAnyway(t.Context(), run, e.member.ID, domain.RunAbandoned, ack)
		})
		if err == nil || !strings.Contains(err.Error(), "Cloudfield has been waking the VM since ") || !strings.Contains(err.Error(), "it gave up at ") {
			t.Fatalf("acknowledged close while a wake holds the lock = %v, want since when it wakes and that it gave up", err)
		}
	})
	t.Run("acknowledged while a save holds the lock", func(t *testing.T) {
		t.Parallel()
		e, vr, run, _, _ := sleepingVM(t, answer)
		vr.saveMu.Lock()
		vr.restoreErr = errors.New("restore: monitor exited")
		vr.saveMu.Unlock()
		if err := e.closeAnswered(t, run); err == nil {
			t.Fatal("close of a save that cannot load ended the session")
		}
		ack := e.loadError(t, run)
		entry := e.entryOf(run)
		entry.lifecycleMu.Lock()
		unlock := time.AfterFunc(answer+4*time.Second, entry.lifecycleMu.Unlock)
		defer unlock.Stop()
		err := timed(t, "acknowledged close", func() error {
			return e.sched.CloseRunAnyway(t.Context(), run, e.member.ID, domain.RunAbandoned, ack)
		})
		if err == nil || !strings.Contains(err.Error(), "is asleep: wait for another operation on session") {
			t.Fatalf("acknowledged close while a save holds the lock = %v, want that it waited", err)
		}
	})
	t.Run("while the memory guard decides to save", func(t *testing.T) {
		t.Parallel()
		e, _, _, _ := newVMEnv(t, func(cfg *Config) { cfg.captureAnswer = answer })
		run := e.launchACP(t, "say pong").ID
		waitItems(t, e.sched, run, "the task's turn", turnEnded("end_turn", 1))
		entry := e.entryOf(run)
		entry.lifecycleMu.Lock()
		e.sched.mu.Lock()
		entry.sleeping, entry.sleepDone = true, make(chan struct{})
		e.sched.mu.Unlock()
		unlock := time.AfterFunc(answer+4*time.Second, func() {
			e.sched.endSleep(entry, false)
			entry.lifecycleMu.Unlock()
		})
		defer unlock.Stop()
		err := timed(t, "close", func() error { return e.end(t, run, "close") })
		if err == nil || !strings.Contains(err.Error(), "Cloudfield has been waking the VM since ") {
			t.Fatalf("close while the memory guard holds the lock = %v, want since when it wakes", err)
		}
	})
}

// A close that arrives while the memory guard saves the session answers by
// its answer wait with since when the wake, waiting for that save, began.
func TestACloseDuringTheMemoryGuardsSaveSaysSinceWhenItWakes(t *testing.T) {
	t.Parallel()
	e, vr, _, _ := newVMEnv(t, func(cfg *Config) { cfg.captureAnswer = 2 * time.Second })
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	vr.saveMu.Lock()
	vr.saving, vr.release = make(chan struct{}), make(chan struct{})
	vr.saveMu.Unlock()
	entry := e.entryOf(run.ID)
	cid := e.cid(t, run.ID)
	saved := make(chan bool)
	waitFor(t, "the memory guard's save under way", func() bool {
		go func() {
			done, _ := e.sched.heldSave(memoryCandidate{e: entry, cid: cid, idle: true}, false)
			saved <- done
		}()
		select {
		case <-vr.saving:
			return true
		case <-saved:
			return false
		}
	})
	err := e.closeAnswered(t, run.ID)
	close(vr.release)
	<-saved
	if err == nil || !strings.Contains(err.Error(), "Cloudfield has been waking the VM since ") {
		t.Fatalf("close during the memory guard's save = %v, want since when it wakes", err)
	}
}

// A close that arrives while the memory guard saves the session waits for
// the save, then restores the VM and commits the work in it.
func TestACloseRacingTheMemoryGuardsSaveRestoresFirst(t *testing.T) {
	t.Parallel()
	e, vr, _, _ := newVMEnv(t, nil)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	vr.saveMu.Lock()
	vr.saving, vr.release = make(chan struct{}), make(chan struct{})
	vr.saveMu.Unlock()
	entry := e.entryOf(run.ID)
	cid := e.cid(t, run.ID)
	saved := make(chan bool)
	waitFor(t, "the memory guard's save under way", func() bool {
		go func() {
			done, _ := e.sched.heldSave(memoryCandidate{e: entry, cid: cid, idle: true}, false)
			saved <- done
		}()
		select {
		case <-vr.saving:
			return true
		case <-saved:
			return false
		}
	})
	closed := make(chan error, 1)
	go func() { closed <- e.closeAnswered(t, run.ID) }()
	waitFor(t, "the close waiting for the save", func() bool {
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		return entry.wakeWaits
	})
	close(vr.release)
	if !<-saved {
		t.Fatal("the close ended the memory guard's save")
	}
	if err := <-closed; err != nil {
		t.Fatalf("close during the memory guard's save: %v", err)
	}
	if vr.restoreCount() != 1 || vr.boots.Load() != 0 || len(e.git.commitsFor(run.ID)) != 1 {
		t.Fatalf("%d restores, %d capture boots, commits %q; want the VM restored and its work committed in it", vr.restoreCount(), vr.boots.Load(), e.git.commitsFor(run.ID))
	}
}

// A close that waits for the lifecycle lock while a wake fails sees that
// wake's boot error once it has the lock, not the one before it.
func TestAFailedWakeRecordsItsBootErrorBeforeLettingTheLockGo(t *testing.T) {
	t.Parallel()
	e, vr, run, _, _ := sleepingVM(t, captureAnswerWait)
	vr.saveMu.Lock()
	vr.restoreErr = errors.New("restore: monitor exited")
	vr.saveMu.Unlock()
	if err := e.closeAnswered(t, run); err == nil {
		t.Fatal("close of a save that cannot load ended the session")
	}
	older := e.loadError(t, run)
	vr.saveMu.Lock()
	vr.restoreErr = nil
	vr.saveMu.Unlock()
	attaching, fail := make(chan struct{}), make(chan struct{})
	e.rt.mu.Lock()
	e.rt.attachHook = func(context.Context, runtime.ID) (runtime.Attachment, error) {
		close(attaching)
		<-fail
		return nil, errors.New("attach: the guest did not answer")
	}
	e.rt.mu.Unlock()
	woke := make(chan error, 1)
	go func() { woke <- e.sched.WakeRun(t.Context(), run, e.member.ID) }()
	<-attaching
	if sc, err := e.sched.readSidecar(run); err != nil || sc.LoadError != "" {
		t.Fatalf("sidecar load error %q (%v) while a wake runs, want none: a restart would apply it to the state this wake leaves", sc.LoadError, err)
	}
	entry := e.entryOf(run)
	seen := make(chan string, 1)
	go func() {
		entry.lifecycleMu.Lock()
		e.sched.mu.Lock()
		seen <- entry.loadErr
		e.sched.mu.Unlock()
		entry.lifecycleMu.Unlock()
	}()
	close(fail)
	if err := <-woke; err == nil {
		t.Fatal("the wake with no reattach succeeded")
	}
	if got := <-seen; got == older || !strings.Contains(got, "the guest did not answer") {
		t.Fatalf("boot error %q once the wake let the lock go, want that wake's error, not %q", got, older)
	}
}
