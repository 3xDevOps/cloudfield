package scheduler

import (
	"errors"
	"strings"
	"testing"
)

// A session whose VM was saved with nothing uncommitted in its checkout
// ends asleep: the kill or close restores and boots nothing, makes no
// commit, and the branch is published and the evidence captured as for a
// session that ran.
func TestEndingASavedVMWithNothingUncommittedDoesNotWakeIt(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"kill", "close"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			e, vr, vg, capture := newVMEnv(t, nil)
			vg.committed.Store(true)
			run := e.launchACP(t, "say pong")
			waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
			e.sleepRun(t, run.ID)
			c := e.container(t, run.ID)
			if !vr.isSaved(c.id) || !vg.CheckoutSealed(run.ID) {
				t.Fatalf("the idle session is saved %v with its checkout sealed %v; want both", vr.isSaved(c.id), vg.CheckoutSealed(run.ID))
			}
			published := e.git.publishedCount(run.ID)
			if err := e.end(t, run.ID, how); err != nil {
				t.Fatalf("%s of a saved VM: %v", how, err)
			}
			e.waitTerminal(t, run.ID)
			waitFor(t, "the branch published and the evidence captured", func() bool {
				return e.git.publishedCount(run.ID) > published && capture.packetCount() == 1
			})
			if vr.restores != 0 || vr.boots.Load() != 0 || len(e.git.commitsFor(run.ID)) != 0 {
				t.Fatalf("the %s restored the VM %d times, booted it %d times and made commits %q; want none of them",
					how, vr.restores, vr.boots.Load(), e.git.commitsFor(run.ID))
			}
			if vr.isSaved(c.id) {
				t.Fatalf("the %s left the VM's saved memory on disk", how)
			}
		})
	}
}

// A wake takes the seal back and thaws the session the save froze, so the
// close that follows commits in the running VM.
func TestAWakeUnsealsTheCheckoutOfASavedVM(t *testing.T) {
	t.Parallel()
	e, vr, vg, _ := newVMEnv(t, nil)
	vg.committed.Store(true)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	c := e.container(t, run.ID)
	if err := e.sched.WakeRun(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if vg.CheckoutSealed(run.ID) || containerState(c) != "running" {
		t.Fatalf("after the wake the checkout is sealed %v in a %s VM; want it unsealed and running", vg.CheckoutSealed(run.ID), containerState(c))
	}
	if err := e.end(t, run.ID, "close"); err != nil {
		t.Fatal(err)
	}
	if got := e.git.commitsFor(run.ID); len(got) != 1 || vr.restores != 1 {
		t.Fatalf("the close after the wake made commits %q after %d restores; want one commit in the woken VM", got, vr.restores)
	}
}

// A save that fails after the checkout was sealed leaves the session awake,
// thawed and unsealed.
func TestAFailedSaveUnsealsTheCheckout(t *testing.T) {
	t.Parallel()
	e, vr, vg, _ := newVMEnv(t, nil)
	vg.committed.Store(true)
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	vr.saveMu.Lock()
	vr.saveErr = errors.New("save: no space left on device")
	vr.saveMu.Unlock()
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	e.sched.mu.Unlock()
	var err error
	waitFor(t, "a save tried", func() bool {
		err = e.sched.sleepLive(t.Context(), entry)
		return !errors.Is(err, errStayAwake)
	})
	if err == nil || !strings.Contains(err.Error(), "no space left") {
		t.Fatalf("sleepLive = %v, want the save's error", err)
	}
	c := e.container(t, run.ID)
	if state := e.sched.Sleep(run.ID); state.AsleepSince != nil || vg.CheckoutSealed(run.ID) || containerState(c) != "running" {
		t.Fatalf("after the failed save the session is %+v, sealed %v, in a %s VM; want awake, unsealed and running", state, vg.CheckoutSealed(run.ID), containerState(c))
	}
}
