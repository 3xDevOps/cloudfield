package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/3xDevOps/cloudfield/internal/acphost"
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

// frozenHelpersRefuse makes the fakes answer for a frozen helper as the
// guest does: no commit starts in one, and the guest's thaw runs it on. It
// returns the count of the commits that ran.
func frozenHelpersRefuse(rt *acpRuntime, vms *fakeHelperVMs) *atomic.Int32 {
	commits := new(atomic.Int32)
	rt.mu.Lock()
	rt.execHandler = func(id runtime.ID, argv []string) (int, string, error) {
		if !slices.Contains(argv, helperCommitScript) {
			return 0, "", nil
		}
		c, err := rt.get(id)
		if err != nil {
			return 0, "", err
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.state == "paused" {
			return 0, "", status.Error(codes.FailedPrecondition, "the helper is frozen")
		}
		commits.Add(1)
		return 0, "", nil
	}
	rt.mu.Unlock()
	vms.guest.mu.Lock()
	vms.guest.fail = func(call string, _ int) error {
		if call != "thaw" {
			return nil
		}
		vms.mu.Lock()
		defer vms.mu.Unlock()
		for id := range vms.mains {
			if c, err := rt.get(id); err == nil {
				c.mu.Lock()
				c.state = "running"
				c.mu.Unlock()
			}
		}
		return nil
	}
	vms.guest.mu.Unlock()
	return commits
}

// sandboxOf is the ID the runtime knows run's sandbox, or its place beside
// a session, by.
func sandboxOf(e *testEnv, run domain.RunID) runtime.ID {
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	return e.sched.runs[run].containerID
}

// lifecycleFree reports that no operation holds run's lifecycle lock.
func lifecycleFree(e *testEnv, run domain.RunID) bool {
	entry := e.entry(run)
	if !entry.lifecycleMu.TryLock() {
		return false
	}
	entry.lifecycleMu.Unlock()
	return true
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

// A subsession stands still with its session's VM and is not paused or
// resumed on its own then. Its own record, which a client shows a Resume
// for, reads as it did: under its session's pause and after its resume.
func TestASubsessionIsNotPausedOrResumedWhileItsSessionIsPaused(t *testing.T) {
	t.Parallel()
	e, rt, _, parent, child := withHelper(t)
	if err := e.sched.Pause(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if e.sched.Paused(child.ID) || !e.sched.standsStill(child.ID) {
		t.Fatalf("under its session's pause the subsession reads paused = %v and stands still = %v; want its record as it was and no process started in it", e.sched.Paused(child.ID), e.sched.standsStill(child.ID))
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
	if e.sched.Paused(child.ID) || e.sched.standsStill(child.ID) {
		t.Fatalf("after its session's resume the subsession reads paused = %v and stands still = %v; want neither", e.sched.Paused(child.ID), e.sched.standsStill(child.ID))
	}
}

// A pause and a resume of a subsession hold its session's lifecycle lock
// no longer than a publish does: each gives up while another operation
// keeps the subsession's lock, and the session's lock is free again.
func TestAPauseOfASubsessionGivesUpWhileAnotherOperationHoldsIt(t *testing.T) {
	t.Parallel()
	for name, resume := range map[string]bool{"a pause": false, "a resume": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, _, _, parent, child := withHelper(t)
			ask := e.sched.Pause
			if resume {
				if err := e.sched.Pause(t.Context(), child.ID, e.member.ID); err != nil {
					t.Fatal(err)
				}
				ask = e.sched.Resume
			}
			entry := e.entry(child.ID)
			if !entry.lifecycleMu.TryLock() {
				t.Fatal("the subsession's lifecycle lock is held before the test holds it")
			}
			defer entry.lifecycleMu.Unlock()
			done := make(chan error, 1)
			go func() { done <- ask(context.WithoutCancel(t.Context()), child.ID, e.member.ID) }()
			select {
			case err := <-done:
				if err == nil || !strings.Contains(err.Error(), "did not finish in") {
					t.Fatalf("%s behind another operation = %v, want it to give up at its limit", name, err)
				}
			case <-time.After(defaultHelperLimits.Reach + waitTimeout):
				t.Fatalf("%s waits for the other operation with its session's lock held", name)
			}
			if !lifecycleFree(e, parent.ID) {
				t.Fatalf("the session's lifecycle lock is still held after %s gave up", name)
			}
			if e.sched.Paused(child.ID) != resume {
				t.Fatalf("after %s gave up the subsession reads paused = %v, want it as it was", name, !resume)
			}
		})
	}
}

// A pause or a resume of a subsession whose guest does not answer ends at
// its limit with the session's lifecycle lock free, and the subsession
// reads as it did.
func TestAPauseOfASubsessionEndsAtItsLimitWhenTheGuestDoesNotAnswer(t *testing.T) {
	t.Parallel()
	for name, resume := range map[string]bool{"a pause": false, "a resume": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, rt, _, parent, child := withHelper(t)
			cid := sandboxOf(e, child.ID)
			silent := func(ctx context.Context, id runtime.ID) error {
				if id != cid {
					return nil
				}
				<-ctx.Done()
				return ctx.Err()
			}
			ask := e.sched.Pause
			if resume {
				if err := e.sched.Pause(t.Context(), child.ID, e.member.ID); err != nil {
					t.Fatal(err)
				}
				ask = e.sched.Resume
			}
			rt.mu.Lock()
			rt.pauseBlock, rt.resumeBlock = silent, silent
			rt.mu.Unlock()
			done := make(chan error, 1)
			go func() { done <- ask(context.WithoutCancel(t.Context()), child.ID, e.member.ID) }()
			select {
			case err := <-done:
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("%s the guest does not answer = %v, want it to end at its limit", name, err)
				}
			case <-time.After(2*helperPauseLimit + waitTimeout):
				t.Fatalf("%s the guest does not answer has no limit", name)
			}
			if !lifecycleFree(e, parent.ID) {
				t.Fatalf("the session's lifecycle lock is still held after %s ended at its limit", name)
			}
			if _, subsession := frozenBeside(t, e, rt, parent.ID, child.ID); subsession != resume || e.sched.Paused(child.ID) != resume {
				t.Fatalf("after %s that failed the subsession is frozen = %v and reads paused = %v; want both %v", name, subsession, e.sched.Paused(child.ID), resume)
			}
		})
	}
}

// A pause the guest applied without its answer arriving is undone: the
// subsession runs on, as its record reads.
func TestAPauseOfASubsessionThatFailedAfterItFrozeIsUndone(t *testing.T) {
	t.Parallel()
	e, rt, _, parent, child := withHelper(t)
	cid := sandboxOf(e, child.ID)
	lost := errors.New("the guest's answer was lost")
	rt.mu.Lock()
	rt.pauseBlock = func(_ context.Context, id runtime.ID) error {
		if id != cid {
			return nil
		}
		c, err := rt.get(id)
		if err != nil {
			return err
		}
		c.mu.Lock()
		c.state = "paused"
		c.mu.Unlock()
		return lost
	}
	rt.mu.Unlock()
	if err := e.sched.Pause(t.Context(), child.ID, e.member.ID); !errors.Is(err, lost) {
		t.Fatalf("the pause = %v, want the guest's failure", err)
	}
	if _, subsession := frozenBeside(t, e, rt, parent.ID, child.ID); subsession || e.sched.Paused(child.ID) {
		t.Fatalf("after the pause that failed the subsession is frozen = %v and reads paused = %v; want neither", subsession, e.sched.Paused(child.ID))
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
// session's: no commit starts in a frozen helper, so it is thawed for the
// commit first. The fake guest's removal ends no process, so only the run
// that was ended is waited for.
func TestAPausedSubsessionEnds(t *testing.T) {
	t.Parallel()
	for name, own := range map[string]bool{"by its own end": true, "by its session's end": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, rt, vms, parent, child := withHelper(t)
			commits := frozenHelpersRefuse(rt, vms)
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
			if got, want := vms.guest.made()[calls:], []string{"thaw", "quiesce", "park " + string(child.ID), "copy", "remove"}; len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
				t.Fatalf("guest calls of the paused subsession's end = %v, want them to begin %v", got, want)
			}
			if got := commits.Load(); got != 1 {
				t.Fatalf("%d commits ran in the subsession's tree, want one, after the thaw", got)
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

// A paused subsession beside its session is treated as a paused session
// with a sandbox of its own: what it needs of a member is held back, mail
// starts no turn in it until its resume, and a member's prompt is sent to
// its agent, which takes it when it runs again.
func TestAMessageToAPausedSubsessionIsTreatedAsOneToAPausedSession(t *testing.T) {
	t.Parallel()
	e, _, _, _, child := withHelper(t)
	plain := e.launchACP(t, "work alone")
	waitItems(t, e.sched, plain.ID, "the session's turn", turnEnded("end_turn", 1))
	for _, run := range []domain.RunID{plain.ID, child.ID} {
		idle := func() bool { return e.sched.Wakeable(run) && e.sched.IdleEnhanced(run) }
		waitFor(t, "idle "+string(run)+" to take mail", idle)
		if err := e.sched.Pause(t.Context(), run, e.member.ID); err != nil {
			t.Fatal(err)
		}
		if _, held := e.sched.InputState(run); !held {
			t.Fatalf("what paused %s needs of a member is not held back", run)
		}
		if e.sched.Wakeable(run) || e.sched.IdleEnhanced(run) {
			t.Fatalf("paused %s is wakeable by mail", run)
		}
		if err := e.sched.WakeEnhanced(t.Context(), run, "you have mail"); err == nil {
			t.Fatalf("mail started a turn in paused %s", run)
		}
		if err := e.sched.Resume(t.Context(), run, e.member.ID); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "resumed "+string(run)+" to take mail again", idle)
		if err := e.sched.Pause(t.Context(), run, e.member.ID); err != nil {
			t.Fatal(err)
		}
		outcome, err := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "while paused"}, false, nil)
		if err != nil || outcome != acphost.OutcomeSent {
			t.Fatalf("a prompt to paused %s = %q, %v; want it sent", run, outcome, err)
		}
	}
}

// The end of a subsession an operator holds waits for the hold to lift
// without spending its tries, by its own end and by its session's: its
// commit is a process in it. Once the hold is dropped the end goes on.
func TestAHeldSubsessionsEndWaitsForTheHoldToLift(t *testing.T) {
	t.Parallel()
	for name, own := range map[string]bool{"its own end": true, "its session's end": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, rt, vms, parent, child := withHelper(t)
			commits := frozenHelpersRefuse(rt, vms)
			if err := e.sched.Pause(t.Context(), child.ID, e.member.ID); err != nil {
				t.Fatal(err)
			}
			e.sched.mu.Lock()
			e.sched.operatorHolds[child.ID] = store.RunHold{}
			e.sched.mu.Unlock()
			calls := len(vms.guest.made())
			ended := parent.ID
			if own {
				ended = child.ID
			}

			_ = e.sched.Kill(t.Context(), ended, e.member.ID)
			if _, subsession := frozenBeside(t, e, rt, parent.ID, child.ID); !subsession || commits.Load() != 0 || len(vms.guest.made()[calls:]) != 0 {
				t.Fatalf("under the hold: frozen %v, %d commits, guest calls %v; want the held subsession left as it is", subsession, commits.Load(), vms.guest.made()[calls:])
			}
			if slot := e.slot(t, child.ID); slot.State != store.HelperPlaced {
				t.Fatalf("slot under the hold = %+v, want placed", slot)
			}
			e.sched.mu.Lock()
			end := e.sched.runs[ended].end
			e.sched.mu.Unlock()
			if end == nil || end.Failures != 0 || end.Unsaved != 0 || end.RetryAt.IsZero() || !strings.Contains(end.RemoveError, "waits for the hold to lift") {
				t.Fatalf("the end = %+v, want one that waits for the hold and has spent no try", end)
			}

			e.sched.mu.Lock()
			delete(e.sched.operatorHolds, child.ID)
			e.sched.mu.Unlock()
			e.endAgain(t, ended)
			if got, want := vms.guest.made()[calls:], []string{"thaw", "quiesce", "park " + string(child.ID), "copy", "remove"}; len(got) < len(want) || !slices.Equal(got[:len(want)], want) || commits.Load() != 1 {
				t.Fatalf("after the hold was dropped: guest calls %v and %d commits; want them to begin %v, with one commit", got, commits.Load(), want)
			}
			if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
				t.Fatalf("slot after the end = %+v, want removed", slot)
			}
		})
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
	if err = e.sched.Resume(t.Context(), child.ID, e.member.ID); err == nil || !strings.Contains(err.Error(), "Paused by the operator: report 7") || strings.Contains(err.Error(), "resume that session first") {
		t.Fatalf("resume of the subsession beside a held session = %v, want it refused for the operator's hold", err)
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
