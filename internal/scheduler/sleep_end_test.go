package scheduler

import (
	"context"
	"errors"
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

// A wake refused for want of host capacity, again and again and across a
// server restart, never discards the saved memory nor becomes a boot error
// to acknowledge; the close goes ahead once a wake is admitted.
func TestARepeatedCapacityRefusalNeverDiscardsTheSave(t *testing.T) {
	t.Parallel()
	e, vr, run, cid, _ := sleepingVM(t, captureAnswerWait)
	vr.refuse.Store(true)
	check := func(when string) {
		t.Helper()
		for _, how := range []string{"close", "kill", "close"} {
			if err := answered(t, how, func() error { return e.end(t, run, how) }); err == nil || !strings.Contains(err.Error(), "its saved state is kept") {
				t.Fatalf("%s %s refused for capacity = %v, want the save kept", how, when, err)
			}
		}
		if !vr.isSaved(cid) || !e.live(t, run) || vr.boots.Load() != 0 {
			t.Fatalf("%s: saved %v, live %v, %d capture boots; want the session asleep with its save", when, vr.isSaved(cid), e.live(t, run), vr.boots.Load())
		}
		if got := e.loadError(t, run); got != "" {
			t.Fatalf("%s: boot error %q of a capacity refusal, want none", when, got)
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
// the VM again: a close keeps that save and shows no boot error.
func TestAReattachErrorAfterARestoreKeepsTheSave(t *testing.T) {
	t.Parallel()
	e, vr, run, cid, _ := sleepingVM(t, captureAnswerWait)
	e.rt.mu.Lock()
	e.rt.attachHook = func(context.Context, runtime.ID) (runtime.Attachment, error) {
		return nil, errors.New("attach: the guest did not answer")
	}
	e.rt.mu.Unlock()
	if err := e.closeAnswered(t, run); err == nil || !strings.Contains(err.Error(), "the guest did not answer") || !strings.Contains(err.Error(), "its saved state is kept") {
		t.Fatalf("close after a reattach error = %v, want the error and the save kept", err)
	}
	if !vr.isSaved(cid) || !e.live(t, run) || vr.boots.Load() != 0 {
		t.Fatalf("saved %v, live %v, %d capture boots; want the session asleep with its save", vr.isSaved(cid), e.live(t, run), vr.boots.Load())
	}
	if got := e.loadError(t, run); got != "" {
		t.Fatalf("boot error %q after a reattach error, want none", got)
	}
}

// A saved memory the runtime keeps but a wake cannot load becomes the boot
// error a person sees, across a restart: a close without it is refused with
// it, and inside the wake's backoff restores nothing; a close that
// acknowledges it discards the save and ends the session.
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
	if err := e.end(t, run, "kill"); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("kill of a save that cannot load = %v, want %q", err, want)
	}
	if !vr.isSaved(cid) || !e.live(t, run) {
		t.Fatal("a close without the acknowledgement discarded the save")
	}
	e.sched = e.restartACP(t)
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

// A close that arrives while the memory guard saves the session waits for
// that save and restores the VM before it ends the session in it.
func TestACloseRacingTheMemoryGuardsSaveRestoresFirst(t *testing.T) {
	t.Parallel()
	e, vr, _, _ := newVMEnv(t, nil)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	vr.saveMu.Lock()
	vr.saving, vr.release = make(chan struct{}), make(chan struct{})
	vr.saveMu.Unlock()
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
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
