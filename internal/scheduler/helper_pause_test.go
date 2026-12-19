package scheduler

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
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
// session's. The fake guest's removal ends no process, so only the run
// that was ended is waited for.
func TestAPausedSubsessionEnds(t *testing.T) {
	t.Parallel()
	for name, own := range map[string]bool{"by its own end": true, "by its session's end": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, _, vms, parent, child := withHelper(t)
			if err := e.sched.Pause(t.Context(), child.ID, e.member.ID); err != nil {
				t.Fatal(err)
			}
			calls := len(vms.guest.made())
			ended := parent.ID
			if own {
				ended = child.ID
			}
			if err := e.sched.Kill(t.Context(), ended, e.member.ID); err != nil {
				t.Fatalf("the end of %s: %v", ended, err)
			}
			if got, want := vms.guest.made()[calls:], []string{"quiesce", "park " + string(child.ID), "copy", "remove"}; len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
				t.Fatalf("guest calls of the paused subsession's end = %v, want them to begin %v", got, want)
			}
			if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
				t.Fatalf("slot after the end = %+v, want removed", slot)
			}
			waitFor(t, "the ended run to read ended", func() bool {
				e.sched.drainOne(t.Context())
				got, err := e.db.GetRun(t.Context(), ended)
				return err == nil && got.Status.Terminal()
			})
			if !own {
				return
			}
			if err := e.sched.DeleteRun(t.Context(), child.ID, e.member.ID); err != nil {
				t.Fatalf("delete of the ended subsession: %v", err)
			}
		})
	}
}

// A message to a paused subsession beside its session is treated as one to
// a paused session with a sandbox of its own, and what both need of a
// member is held back alike.
func TestAMessageToAPausedSubsessionIsTreatedAsOneToAPausedSession(t *testing.T) {
	t.Parallel()
	e, _, _, _, child := withHelper(t)
	plain := e.launchACP(t, "work alone")
	var errs [2]error
	for i, run := range []domain.RunID{plain.ID, child.ID} {
		if err := e.sched.Pause(t.Context(), run, e.member.ID); err != nil {
			t.Fatal(err)
		}
		if _, held := e.sched.InputState(run); !held {
			t.Fatalf("what paused %s needs of a member is not held back", run)
		}
		_, errs[i] = e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "while paused"}, false, nil)
	}
	if (errs[0] == nil) != (errs[1] == nil) || errors.Is(errs[0], ErrInvalidTransition) != errors.Is(errs[1], ErrInvalidTransition) {
		t.Fatalf("a prompt to a paused session = %v, to a paused subsession beside its session = %v; want them alike", errs[0], errs[1])
	}
}

// An operator's hold of a session, and its release, leave a subsession
// that was paused on its own frozen and reading paused.
func TestAnOperatorsHoldOfASessionLeavesASubsessionPausedOnItsOwnPaused(t *testing.T) {
	t.Parallel()
	vms := &fakeHelperVMs{guest: &fakeHelperGuest{}, mains: map[runtime.ID]runtime.ExecSpec{}}
	e, rt := newACPEnv(t, withHolds, func(cfg *Config) {
		cfg.Helpers, cfg.PlaceHelpers, cfg.HelperRoom = vms, true, 4
		cfg.HelperSlots = cfg.Store.(storetest.Unscoped).DB
	})
	vms.rt = rt.fakeRuntime
	recovered(e.sched)
	parent := e.launchACP(t, "lead the work")
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, child.ID)
	waitItems(t, e.sched, child.ID, "the subsession's turn", turnEnded("end_turn", 1))
	if err = e.sched.Pause(t.Context(), child.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if err = e.sched.HoldForOperator(t.Context(), parent.ID, store.HoldProvider, "report 7"); err != nil {
		t.Fatalf("hold: %v", err)
	}
	if err = e.sched.ReleaseOperatorHold(t.Context(), parent.ID, HoldActor{}, "report withdrawn"); err != nil {
		t.Fatalf("release: %v", err)
	}
	if _, subsession := frozenBeside(t, e, rt, parent.ID, child.ID); !subsession || !e.sched.Paused(child.ID) {
		t.Fatalf("after the hold's release the subsession is frozen = %v and reads paused = %v; want both", subsession, e.sched.Paused(child.ID))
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
