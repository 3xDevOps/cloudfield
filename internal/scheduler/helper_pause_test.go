package scheduler

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// frozenBeside reports which of a session and the subsession beside it
// the runtime holds frozen, each under its own ID.
func frozenBeside(t *testing.T, e *testEnv, rt *acpRuntime, parent, child domain.RunID) (session, subsession bool) {
	t.Helper()
	var out [2]bool
	for i, run := range []domain.RunID{parent, child} {
		e.sched.mu.Lock()
		cid := e.sched.runs[run].containerID
		e.sched.mu.Unlock()
		c, err := rt.get(cid)
		if err != nil {
			t.Fatal(err)
		}
		c.mu.Lock()
		out[i] = c.state == "paused"
		c.mu.Unlock()
	}
	return out[0], out[1]
}

// A pause of a subsession beside its session freezes that subsession
// alone and its resume thaws it: the session runs on and stays held awake
// for it. While it is paused its work is not published and its tree is
// not cleaned, as both end with a thaw.
func TestAPauseOfASubsessionBesideItsSessionFreezesItAlone(t *testing.T) {
	t.Parallel()
	e, rt, vms, parent, child := withHelper(t)
	calls := len(vms.guest.made())
	if err := e.sched.Pause(t.Context(), child.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if session, subsession := frozenBeside(t, e, rt, parent.ID, child.ID); session || !subsession {
		t.Fatalf("frozen after the subsession's pause: session %v, subsession %v; want the subsession alone", session, subsession)
	}
	if !e.sched.Paused(child.ID) || e.sched.Paused(parent.ID) {
		t.Fatalf("paused: subsession %v, session %v; want the subsession alone", e.sched.Paused(child.ID), e.sched.Paused(parent.ID))
	}
	e.sched.mu.Lock()
	awake := heldAwakeLocked(e.sched.runs[parent.ID])
	hold := e.sched.cleanHoldLocked(e.sched.runs[child.ID], time.Now().UTC().Add(time.Hour))
	e.sched.mu.Unlock()
	if !strings.Contains(awake, "subsession") {
		t.Fatalf("the session is held awake for %q, want for the paused subsession beside it", awake)
	}
	if hold != "it is paused" {
		t.Fatalf("the paused subsession's tree is kept for %q, want for its pause", hold)
	}
	if beside, err := e.sched.PublishHelper(t.Context(), child.ID); !beside || err == nil || !strings.Contains(err.Error(), "the subsession is paused") {
		t.Fatalf("publish of a paused subsession = %v, %v; want it refused as paused", beside, err)
	}
	if err := e.sched.Pause(t.Context(), child.ID, e.member.ID); err == nil || !strings.Contains(err.Error(), "already paused") {
		t.Fatalf("a second pause = %v, want it refused as already paused", err)
	}
	if got := vms.guest.made()[calls:]; len(got) != 0 {
		t.Fatalf("guest calls while the subsession was paused = %v, want none: nothing quiesces or thaws it", got)
	}

	if err := e.sched.Resume(t.Context(), child.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if session, subsession := frozenBeside(t, e, rt, parent.ID, child.ID); session || subsession {
		t.Fatalf("frozen after the resume: session %v, subsession %v; want neither", session, subsession)
	}
	if e.sched.Paused(child.ID) {
		t.Fatal("the resumed subsession reads paused")
	}
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
	vms.guest.mu.Unlock()
	if beside, err := e.sched.PublishHelper(t.Context(), child.ID); !beside || err != nil {
		t.Fatalf("publish of the resumed subsession = %v, %v; want it published", beside, err)
	}
}

// A subsession stands still with its session's VM: it reads paused under
// its session's pause, and is not paused or resumed on its own then.
func TestASubsessionIsNotPausedOrResumedWhileItsSessionIsPaused(t *testing.T) {
	t.Parallel()
	e, rt, _, parent, child := withHelper(t)
	if err := e.sched.Pause(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if !e.sched.Paused(child.ID) {
		t.Fatal("the subsession does not read paused under its session's pause")
	}
	for how, err := range map[string]error{
		"pause":  e.sched.Pause(t.Context(), child.ID, e.member.ID),
		"resume": e.sched.Resume(t.Context(), child.ID, e.member.ID),
	} {
		if err == nil || !strings.Contains(err.Error(), "session "+string(parent.ID)+", which this subsession runs beside, is paused") {
			t.Fatalf("%s of the subsession under its session's pause = %v, want it refused for that pause", how, err)
		}
	}
	if session, subsession := frozenBeside(t, e, rt, parent.ID, child.ID); !session || subsession {
		t.Fatalf("frozen: session %v, subsession %v; want the session's VM alone", session, subsession)
	}
	if err := e.sched.Resume(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if e.sched.Paused(child.ID) {
		t.Fatal("the subsession reads paused after its session's resume")
	}
}

// A session's pause and resume leave a subsession that was paused on its
// own as it was: still paused.
func TestASessionsResumeLeavesASubsessionPausedOnItsOwnPaused(t *testing.T) {
	t.Parallel()
	e, rt, _, parent, child := withHelper(t)
	if err := e.sched.Pause(t.Context(), child.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.Pause(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.Resume(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if session, subsession := frozenBeside(t, e, rt, parent.ID, child.ID); session || !subsession {
		t.Fatalf("frozen after the session's resume: session %v, subsession %v; want the subsession alone", session, subsession)
	}
	if !e.sched.Paused(child.ID) {
		t.Fatal("the subsession no longer reads paused after its session's resume")
	}
}

// A paused subsession ends in the guest's order, by its own end and by its
// session's, and a delete of it removes its run.
func TestAPausedSubsessionEnds(t *testing.T) {
	t.Parallel()
	for name, ended := range map[string]func(parent, child domain.RunID) domain.RunID{
		"by its own end":       func(_, child domain.RunID) domain.RunID { return child },
		"by its session's end": func(parent, _ domain.RunID) domain.RunID { return parent },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, _, vms, parent, child := withHelper(t)
			if err := e.sched.Pause(t.Context(), child.ID, e.member.ID); err != nil {
				t.Fatal(err)
			}
			calls := len(vms.guest.made())
			_ = e.sched.Kill(t.Context(), ended(parent.ID, child.ID), e.member.ID)
			waitFor(t, "the paused subsession to end", func() bool {
				e.sched.drainOne(t.Context())
				got, err := e.db.GetRun(t.Context(), child.ID)
				return err == nil && got.Status.Terminal()
			})
			if got, want := vms.guest.made()[calls:], []string{"quiesce", "park " + string(child.ID), "copy", "remove"}; len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
				t.Fatalf("guest calls of the paused subsession's end = %v, want them to begin %v", got, want)
			}
			if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
				t.Fatalf("slot after the end = %+v, want removed", slot)
			}
			if err := e.sched.DeleteRun(t.Context(), child.ID, e.member.ID); err != nil {
				t.Fatalf("delete of the ended subsession: %v", err)
			}
		})
	}
}

// A server that starts again holds a subsession its record reads as paused
// still, where it thaws any other, and a resume then reaches its agent.
func TestAServerRestartKeepsAPausedSubsessionPaused(t *testing.T) {
	t.Parallel()
	e, _, vms, _, child := withHelper(t)
	if err := e.sched.Pause(t.Context(), child.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	calls := len(vms.guest.made())
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	next := e.startNextACP(t)
	waitFor(t, "the restart to hold the paused subsession still", func() bool {
		return slices.Contains(vms.guest.made()[calls:], "freeze")
	})
	if got := vms.guest.made()[calls:]; slices.Contains(got, "thaw") {
		t.Fatalf("the restart made the guest calls %v, want no thaw of a paused subsession", got)
	}
	waitFor(t, "the subsession to read paused after the restart", func() bool { return next.Paused(child.ID) })
	if got, err := e.db.GetRun(t.Context(), child.ID); err != nil || got.Status.Terminal() {
		t.Fatalf("subsession after the restart = %+v, %v; want it open", got, err)
	}
	if err := next.Resume(t.Context(), child.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the resumed subsession's agent to be reached", func() bool { return next.acp.session(child.ID) != nil })
	if next.Paused(child.ID) {
		t.Fatal("the resumed subsession reads paused")
	}
}
