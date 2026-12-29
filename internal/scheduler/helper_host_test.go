package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// withHelper starts a session and a subsession beside it, whose first turn
// has ended.
func withHelper(t *testing.T, opts ...func(*Config)) (e *testEnv, rt *acpRuntime, vms *fakeHelperVMs, parent, child *domain.Run) {
	t.Helper()
	e, rt, vms = newHelperEnv(t, opts...)
	parent = e.launchACP(t, "lead the work")
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, child.ID)
	waitItems(t, e.sched, child.ID, "the subsession's turn", turnEnded("end_turn", 1))
	return e, rt, vms, parent, child
}

// endAgain makes the waiting end of run due, runs it and returns the end
// as that try left it: nil once the run has ended.
func (e *testEnv) endAgain(t *testing.T, run domain.RunID) *endIntent {
	t.Helper()
	e.sched.mu.Lock()
	entry := e.sched.runs[run]
	e.sched.mu.Unlock()
	if entry == nil {
		t.Fatalf("run %s has no end to run again", run)
	}
	e.sched.updateEnd(entry, func(i *endIntent) { i.RetryAt = time.Time{} })
	e.sched.mu.Lock()
	done := e.sched.goEndLocked(entry)
	e.sched.mu.Unlock()
	<-done
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	if e.sched.runs[run] != entry || entry.end == nil {
		return nil
	}
	end := *entry.end
	return &end
}

// A session that ends with a subsession beside it ends the subsession
// first, in the guest's order and without leaving work behind, while its
// own sandbox still runs: where the work is comes from the park's reply.
func TestASessionEndsTheSubsessionBesideItBeforeItself(t *testing.T) {
	t.Parallel()
	e, rt, vms, parent, child := withHelper(t)
	var atPark string
	agentAtQuiesce := true
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "0a1b2c3", Kept: "refs/cloudfield/kept/" + string(child.ID)}
	vms.guest.fail = func(call string, _ int) error {
		if call == "quiesce" {
			agentAtQuiesce = e.sched.acp.session(child.ID) != nil
		}
		if strings.HasPrefix(call, "park ") {
			atPark = "removed"
			rt.fakeRuntime.mu.Lock()
			if c := rt.containers["fc-1"]; c != nil {
				c.mu.Lock()
				atPark = c.state
				c.mu.Unlock()
			}
			rt.fakeRuntime.mu.Unlock()
		}
		return nil
	}
	vms.guest.mu.Unlock()
	sub := e.subscribe(t)

	if err := e.sched.Kill(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	tree := string(child.ID)
	if got, want := vms.guest.made()[2:], []string{"quiesce", "park " + tree, "copy", "remove"}; !slices.Equal(got, want) {
		t.Fatalf("guest calls of the end = %v, want %v", got, want)
	}
	if agentAtQuiesce {
		t.Error("the subsession's agent was not stopped before its helper was held still and removed")
	}
	if atPark != "running" {
		t.Fatalf("the session's sandbox was %s when the subsession's work was parked, want running", atPark)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
		t.Fatalf("slot after the end = %s, want removed", slot.State)
	}
	note := waitTimelineEvent(t, sub, child.ID, events.TimelineNote).Payload.(events.TimelinePayload).Message
	if !strings.Contains(note, "refs/cloudfield/kept/"+tree) || !strings.Contains(note, "0a1b2c3") {
		t.Fatalf("note on the subsession = %q, want the commit and the ref the park's reply named", note)
	}
	if got, err := e.db.GetRun(t.Context(), parent.ID); err != nil || !got.Status.Terminal() {
		t.Fatalf("session = %+v, %v; want ended", got, err)
	}
}

// A subsession whose work cannot be parked holds its session's end, which
// tries again, and the session's sandbox stays.
func TestASubsessionThatCannotBeParkedHoldsItsSessionsEnd(t *testing.T) {
	t.Parallel()
	e, rt, vms, parent, child := withHelper(t)
	vms.guest.mu.Lock()
	vms.guest.fail = func(call string, _ int) error {
		if strings.HasPrefix(call, "park ") {
			return status.Error(codes.FailedPrecondition, "park tree: the tree has uncommitted files")
		}
		return nil
	}
	vms.guest.mu.Unlock()

	_ = e.sched.Kill(t.Context(), parent.ID, e.member.ID)
	if got := vms.guest.made(); slices.Contains(got, "remove") || slices.ContainsFunc(got, func(c string) bool { return strings.HasPrefix(c, "park-discard") }) {
		t.Fatalf("guest calls = %v, want no removal and no work left behind", got)
	}
	rt.fakeRuntime.mu.Lock()
	_, session := rt.containers["fc-1"]
	rt.fakeRuntime.mu.Unlock()
	if !session {
		t.Fatal("the session's sandbox was removed with a subsession's work unparked")
	}
	if slot := e.slot(t, child.ID); slot.State == store.HelperRemoved {
		t.Fatal("the slot was freed though the helper is still in the VM")
	}
	e.sched.mu.Lock()
	end := e.sched.runs[parent.ID].end
	e.sched.mu.Unlock()
	if end == nil || end.Failures == 0 || !strings.Contains(end.RemoveError, string(child.ID)) {
		t.Fatalf("the session's end = %+v, want one that waits for its next try and names the subsession", end)
	}
}

func TestASessionWithASubsessionBesideItDoesNotSwitchModes(t *testing.T) {
	t.Parallel()
	e, _, _, parent, child := withHelper(t)
	e.sched.mu.Lock()
	host := e.sched.switchableLocked(e.sched.runs[parent.ID], domain.LaunchTUI)
	helper := e.sched.switchableLocked(e.sched.runs[child.ID], domain.LaunchTUI)
	e.sched.mu.Unlock()
	if !errors.Is(host, ErrInvalidTransition) || !strings.Contains(host.Error(), "shares its VM with a subsession, so it cannot switch modes") {
		t.Errorf("session: %v, want the refusal that names the subsession", host)
	}
	if !errors.Is(helper, ErrInvalidTransition) || !strings.Contains(helper.Error(), "runs in its parent session's VM, so it cannot switch modes") {
		t.Errorf("subsession: %v, want the refusal that names its parent's VM", helper)
	}
}

func TestASessionWithASubsessionBesideItDoesNotChangeAccount(t *testing.T) {
	t.Parallel()
	e, rt, _, parent, _ := withHelper(t)
	e.sched.UseSubscriptionServices(SubscriptionServices{})
	e.sched.mu.Lock()
	entry := e.sched.runs[parent.ID]
	e.sched.mu.Unlock()
	outcome, reason := e.sched.tryMove(t.Context(), entry, accountMove{actor: e.member.ID})
	if outcome != usageStopped || !strings.Contains(reason, "shares its VM with a subsession, so it cannot change account") {
		t.Fatalf("move = %v, %q; want the refusal that names the subsession", outcome, reason)
	}
	rt.fakeRuntime.mu.Lock()
	_, session := rt.containers["fc-1"]
	rt.fakeRuntime.mu.Unlock()
	if !session {
		t.Fatal("the session's sandbox was removed")
	}
}

func TestASessionWithASubsessionBesideItStartsNoNewSandbox(t *testing.T) {
	t.Parallel()
	e, rt, _, parent, _ := withHelper(t)
	e.sched.mu.Lock()
	err := e.sched.buildLocked(t.Context(), e.sched.runs[parent.ID])
	if !errors.Is(err, ErrInvalidTransition) || !strings.Contains(err.Error(), "shares its VM with a subsession, so it cannot start a new sandbox") {
		t.Fatalf("build: %v, want the refusal that names the subsession", err)
	}
	rt.fakeRuntime.mu.Lock()
	created := rt.seq
	rt.fakeRuntime.mu.Unlock()
	if created != 1 {
		t.Fatalf("%d sandboxes were created, want the session's alone", created)
	}
}

// The end of a session ends a helper the guest holds no record of by
// freeing its place: nothing of it is left in the VM to park or remove,
// so the end does not wait on it.
func TestASessionsEndFreesThePlaceOfAHelperTheGuestDoesNotHold(t *testing.T) {
	t.Parallel()
	e, rt, vms, parent, child := withHelper(t)
	unknown := status.Error(codes.NotFound, "helper "+string(child.ID))
	rt.fakeRuntime.mu.Lock()
	rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		if slices.Contains(argv, helperCommitScript) {
			return 0, "", unknown
		}
		return 0, "", nil
	}
	rt.fakeRuntime.mu.Unlock()
	vms.guest.mu.Lock()
	vms.guest.fail = func(call string, _ int) error {
		if call == "quiesce" || call == "thaw" {
			return unknown
		}
		return nil
	}
	vms.guest.mu.Unlock()
	sub := e.subscribe(t)

	if err := e.sched.Kill(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if note := waitTimelineEvent(t, sub, child.ID, events.TimelineNote).Payload.(events.TimelinePayload).Message; !strings.Contains(note, "held no record of this subsession's helper") {
		t.Errorf("note on the subsession = %q, want it to say the VM held no record of its helper", note)
	}
	if got := vms.guest.made(); slices.Contains(got, "remove") || slices.ContainsFunc(got, func(c string) bool { return strings.HasPrefix(c, "park") }) {
		t.Fatalf("guest calls = %v, want nothing parked or removed for a helper the guest does not hold", got)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
		t.Fatalf("slot after the session's end = %+v, want removed", slot)
	}
	if got, err := e.db.GetRun(t.Context(), parent.ID); err != nil || !got.Status.Terminal() {
		t.Fatalf("session = %+v, %v; want ended", got, err)
	}
}

// A saving end of a session leaves behind what a helper whose start did
// not finish holds, and does not wait on a tree the checkout cannot take:
// no subsession worked in it.
func TestASessionsEndDoesNotWaitOnAHelperWhoseStartDidNotFinish(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	if err := e.db.MoveHelperSlot(t.Context(), child.ID, e.slot(t, child.ID).Incarnation, store.HelperStarting, time.Now().UTC(), store.HelperPlaced); err != nil {
		t.Fatal(err)
	}
	vms.guest.mu.Lock()
	vms.guest.fail = func(call string, _ int) error {
		if call == "park "+string(child.ID) {
			return status.Error(codes.FailedPrecondition, "park tree: the tree has uncommitted files")
		}
		return nil
	}
	vms.guest.mu.Unlock()

	if err := e.sched.Kill(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if got := vms.guest.made(); !slices.Contains(got, "park-discard "+string(child.ID)) {
		t.Fatalf("guest calls = %v, want the unfinished helper's tree left behind", got)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
		t.Fatalf("slot of the unfinished helper after the session's end = %+v, want removed", slot)
	}
	if got, err := e.db.GetRun(t.Context(), parent.ID); err != nil || !got.Status.Terminal() {
		t.Fatalf("session = %+v, %v; want ended", got, err)
	}
}

// A saving end, the session's or the subsession's own, that finds the
// helper held still by an end that did not finish thaws it and commits
// what its tree holds now before the order runs again: files written
// since the first commit do not keep the end waiting.
func TestASavingEndThawsAHelperAnEarlierEndHeldStill(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		ends func(parent, child *domain.Run) domain.RunID
	}{
		{name: "the session's end", ends: func(parent, _ *domain.Run) domain.RunID { return parent.ID }},
		{name: "the subsession's own end", ends: func(_, child *domain.Run) domain.RunID { return child.ID }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, rt, vms, parent, child := withHelper(t)
			slot := e.slot(t, child.ID)
			if err := e.db.MoveHelperSlot(t.Context(), child.ID, slot.Incarnation, store.HelperEnding, time.Now().UTC(), store.HelperPlaced); err != nil {
				t.Fatal(err)
			}
			id := vms.HelperID(parent.ID, guest.HelperRef{Run: string(child.ID), Generation: slot.Generation, Incarnation: slot.Incarnation})
			var atCommit []string
			rt.fakeRuntime.mu.Lock()
			rt.execHandler = func(got runtime.ID, argv []string) (int, string, error) {
				if got == id && slices.Contains(argv, helperCommitScript) {
					atCommit = vms.guest.made()[2:]
				}
				return 0, "", nil
			}
			rt.fakeRuntime.mu.Unlock()

			if err := e.sched.Kill(t.Context(), tc.ends(parent, child), e.member.ID); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(atCommit, []string{"thaw"}) {
				t.Fatalf("guest calls before the commit in the helper = %v, want only its thaw", atCommit)
			}
			tree := string(child.ID)
			if got, want := vms.guest.made()[2:], []string{"thaw", "quiesce", "park " + tree, "copy", "remove"}; !slices.Equal(got, want) {
				t.Fatalf("guest calls of the end = %v, want %v", got, want)
			}
			if got := e.slot(t, child.ID); got.State != store.HelperRemoved {
				t.Fatalf("slot after the end = %+v, want removed", got)
			}
		})
	}
}

// A saving end whose commit the guest refuses, also after a thaw, parks
// the tree as it is and leaves nothing behind: a park the guest refuses
// holds the end. Only an end whose tries are spent goes on, and says on
// the subsession that its uncommitted files were not kept.
func TestASavingEndLeavesNothingBehindUntilItsTriesAreSpent(t *testing.T) {
	t.Parallel()
	e, rt, vms, parent, child := withHelper(t)
	commits := 0
	rt.fakeRuntime.mu.Lock()
	rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		if slices.Contains(argv, helperCommitScript) {
			commits++
			return 0, "", status.Error(codes.FailedPrecondition, "helper "+string(child.ID)+" takes no process")
		}
		return 0, "", nil
	}
	rt.fakeRuntime.mu.Unlock()
	tree := string(child.ID)
	var unreachable atomic.Bool
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
	vms.guest.fail = func(call string, _ int) error {
		switch {
		case call != "park "+tree:
			return nil
		case unreachable.Load():
			return status.Error(codes.Unavailable, "the guest does not answer")
		}
		return status.Error(codes.FailedPrecondition, "park tree: the tree has uncommitted files")
	}
	vms.guest.mu.Unlock()

	_ = e.sched.Kill(t.Context(), parent.ID, e.member.ID)
	if got, want := vms.guest.made()[2:], []string{"thaw", "quiesce", "park " + tree}; !slices.Equal(got, want) || commits != 2 {
		t.Fatalf("guest calls of the end = %v after %d tries of the commit; want %v after one try before the thaw and one after", got, commits, want)
	}
	if got := e.slot(t, child.ID); got.State != store.HelperEnding {
		t.Fatalf("slot after the refused park = %+v, want ending", got)
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[parent.ID]
	e.sched.mu.Unlock()
	if entry == nil || entry.end == nil || entry.end.Failures != 1 {
		t.Fatalf("the session's end = %+v, want one that waits for its next try", entry)
	}

	for try := 2; try <= captureTries; try++ {
		if end := e.endAgain(t, parent.ID); end == nil || end.Unsaved != try || end.UnsavedOf != child.ID {
			t.Fatalf("the session's end after try %d = %+v, want it to wait with that many tries counted for the subsession", try, end)
		}
	}
	// With the tries spent, a park that does not reach the guest is still
	// no refusal: nothing is left behind for it.
	unreachable.Store(true)
	if end := e.endAgain(t, parent.ID); end == nil || end.Unsaved != captureTries {
		t.Fatalf("the session's end after a park that did not reach the guest = %+v, want it to wait", end)
	}
	unreachable.Store(false)
	if got := vms.guest.made(); slices.Contains(got, "park-discard "+tree) {
		t.Fatalf("guest calls before the guest refuses with the tries spent = %v, want no park that leaves files behind", got)
	}
	sub := e.subscribe(t)
	e.endAgain(t, parent.ID)
	if got, want := vms.guest.made(), []string{"park " + tree, "park-discard " + tree, "copy", "remove"}; !slices.Equal(got[len(got)-len(want):], want) {
		t.Fatalf("guest calls of the end whose tries are spent = %v, want it to end with %v", got, want)
	}
	if got := e.slot(t, child.ID); got.State != store.HelperRemoved {
		t.Fatalf("slot after the session's end = %+v, want removed", got)
	}
	if note := waitTimelineEvent(t, sub, child.ID, events.TimelineNote).Payload.(events.TimelinePayload).Message; !strings.Contains(note, "commit 0a1b2c3") || !strings.Contains(note, "files it had not committed, and commits its branch did not hold") {
		t.Fatalf("note on the subsession = %q, want it to name the commit and say what was not kept", note)
	}
	if got, err := e.db.GetRun(t.Context(), parent.ID); err != nil || !got.Status.Terminal() {
		t.Fatalf("session = %+v, %v; want ended", got, err)
	}
}

// A commit that fails in a helper's tree holds a saving end, which tries
// again, and nothing is left behind. Each such try is one of those the
// end has: once they are spent the tree is parked as it is.
func TestACommitThatFailsHoldsASavingEnd(t *testing.T) {
	t.Parallel()
	e, rt, vms, parent, child := withHelper(t)
	var unreachable atomic.Bool
	rt.fakeRuntime.mu.Lock()
	rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		switch {
		case !slices.Contains(argv, helperCommitScript):
			return 0, "", nil
		case unreachable.Load():
			return 0, "", status.Error(codes.Unavailable, "the guest does not answer")
		}
		return 128, "fatal: Unable to create index.lock: File exists", nil
	}
	rt.fakeRuntime.mu.Unlock()
	calls := len(vms.guest.made())
	_ = e.sched.Kill(t.Context(), parent.ID, e.member.ID)
	if got := vms.guest.made()[calls:]; len(got) != 0 {
		t.Fatalf("guest calls after a commit that failed = %v, want none", got)
	}
	if got := e.slot(t, child.ID); got.State != store.HelperPlaced {
		t.Fatalf("slot after the commit failed = %+v, want placed", got)
	}
	e.sched.mu.Lock()
	end := e.sched.runs[parent.ID].end
	e.sched.mu.Unlock()
	if end == nil || end.Failures != 1 || end.Unsaved != 1 || !strings.Contains(end.RemoveError, "git exited 128") {
		t.Fatalf("the session's end = %+v, want one that waits for its next try with git's error, counted", end)
	}
	for try := 2; try <= captureTries; try++ {
		if end = e.endAgain(t, parent.ID); end == nil || end.Unsaved != try {
			t.Fatalf("the session's end after try %d = %+v, want it to wait with that many tries counted", try, end)
		}
	}
	// With the tries spent, a commit that does not reach the guest is
	// still no refusal: the tree is not parked without it.
	unreachable.Store(true)
	if end = e.endAgain(t, parent.ID); end == nil || end.Unsaved != captureTries {
		t.Fatalf("the session's end after a commit that did not reach the guest = %+v, want it to wait", end)
	}
	unreachable.Store(false)
	if got := vms.guest.made()[calls:]; len(got) != 0 {
		t.Fatalf("guest calls before git refuses with the tries spent = %v, want none", got)
	}
	e.endAgain(t, parent.ID)
	if got, want := vms.guest.made()[calls:], []string{"quiesce", "park " + string(child.ID), "copy", "remove"}; !slices.Equal(got, want) {
		t.Fatalf("guest calls of the end whose tries are spent = %v, want %v", got, want)
	}
}

// A commit the VM starts no process for, as its kept values changed, is
// one no later try makes either: each try is one of those the end has,
// and once they are spent the tree is parked as it is.
func TestACommitTheVMStartsNoProcessForSpendsASavingEndsTries(t *testing.T) {
	t.Parallel()
	e, rt, vms, parent, child := withHelper(t)
	rt.fakeRuntime.mu.Lock()
	rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		if !slices.Contains(argv, helperCommitScript) {
			return 0, "", nil
		}
		return 0, "", fmt.Errorf("vm runtime: exec: %w", runtime.ErrValuesChanged)
	}
	rt.fakeRuntime.mu.Unlock()
	calls := len(vms.guest.made())
	_ = e.sched.Kill(t.Context(), parent.ID, e.member.ID)
	// Kill answers at its answer time, which can come before the try ends.
	e.sched.mu.Lock()
	trying := e.sched.runs[parent.ID].endDone
	e.sched.mu.Unlock()
	if trying != nil {
		<-trying
	}
	e.sched.mu.Lock()
	end := e.sched.runs[parent.ID].end
	e.sched.mu.Unlock()
	if end == nil || end.Unsaved != 1 || end.UnsavedOf != child.ID {
		t.Fatalf("the session's end = %+v, want one that waits for its next try, counted", end)
	}
	for try := 2; try <= captureTries; try++ {
		if end = e.endAgain(t, parent.ID); end == nil || end.Unsaved != try {
			t.Fatalf("the session's end after try %d = %+v, want it to wait with that many tries counted", try, end)
		}
	}
	if got := vms.guest.made()[calls:]; len(got) != 0 {
		t.Fatalf("guest calls before the tries are spent = %v, want none", got)
	}
	e.endAgain(t, parent.ID)
	if got, want := vms.guest.made()[calls:], []string{"quiesce", "park " + string(child.ID), "copy", "remove"}; !slices.Equal(got, want) {
		t.Fatalf("guest calls of the end whose tries are spent = %v, want %v", got, want)
	}
}

// A park that left behind what the tree held beyond its branch is on the
// helper's row: a try that finds the helper removed, after a removal whose
// reply was lost, still says on the subsession what was not kept. The
// guest refuses the park here for commits the tree's branch does not hold.
func TestALaterTrySaysWhatAnEarlierParkLeftBehind(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	tree := string(child.ID)
	var removed atomic.Bool
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
	vms.guest.fail = func(call string, _ int) error {
		switch {
		case call == "park "+tree:
			return status.Error(codes.FailedPrecondition, "park tree: the tree holds 2 commits its branch does not")
		case call == "remove":
			removed.Store(true)
			return status.Error(codes.Unavailable, "the reply was lost")
		case (call == "quiesce" || call == "thaw") && removed.Load():
			return status.Error(codes.NotFound, "no such helper")
		}
		return nil
	}
	vms.guest.mu.Unlock()
	_ = e.sched.Kill(t.Context(), parent.ID, e.member.ID)
	for !removed.Load() {
		if end := e.endAgain(t, parent.ID); end == nil {
			t.Fatal("the session ended with its subsession's removal unanswered")
		}
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperEnding || !slot.LeftBehind || slot.Head != "0a1b2c3" {
		t.Fatalf("slot after the park = %+v, want it ending with the commit and what the park left behind", slot)
	}
	sub := e.subscribe(t)
	if end := e.endAgain(t, parent.ID); end != nil {
		t.Fatalf("the session's end = %+v, want the session ended", end)
	}
	if note := waitTimelineEvent(t, sub, child.ID, events.TimelineNote).Payload.(events.TimelinePayload).Message; !strings.Contains(note, "commit 0a1b2c3") || !strings.Contains(note, "commits its branch did not hold") {
		t.Fatalf("note on the subsession = %q, want it to name the commit and say what was not kept", note)
	}
}

// A try in which the guest was not reached, at the commit or at the park,
// or in which it gave up starting the commit, is not one of those a saving
// end has: after six of them, the guest's first refusal still holds the
// end and leaves nothing behind.
func TestATryThatDidNotReachTheGuestSpendsNoneOfASavingEndsTries(t *testing.T) {
	t.Parallel()
	for _, at := range []string{"commit", "start", "park"} {
		t.Run(at, func(t *testing.T) {
			t.Parallel()
			e, rt, vms, parent, child := withHelper(t)
			tree := string(child.ID)
			var refuses atomic.Bool
			unreachable := status.Error(codes.Unavailable, "the guest does not answer")
			rt.fakeRuntime.mu.Lock()
			rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
				switch {
				case !slices.Contains(argv, helperCommitScript) || refuses.Load():
				case at == "commit":
					return 0, "", unreachable
				case at == "start":
					// As the VM runtime returns a helper's command the guest
					// gave up starting.
					return 0, "", fmt.Errorf("vm runtime: exec: %w", &guest.StartError{Code: 126, TimedOut: true, Err: errors.New("guest: the program did not start within 10s")})
				}
				return 0, "", nil
			}
			rt.fakeRuntime.mu.Unlock()
			vms.guest.mu.Lock()
			vms.guest.fail = func(call string, _ int) error {
				switch {
				case call != "park "+tree:
					return nil
				case refuses.Load():
					return status.Error(codes.FailedPrecondition, "park tree: the tree has uncommitted files")
				case at == "park":
					return unreachable
				}
				return nil
			}
			vms.guest.mu.Unlock()
			_ = e.sched.Kill(t.Context(), parent.ID, e.member.ID)
			for range captureTries {
				if end := e.endAgain(t, parent.ID); end == nil || end.Unsaved != 0 {
					t.Fatalf("the session's end after a try that did not reach the guest = %+v, want it to wait with no try counted", end)
				}
			}
			refuses.Store(true)
			if end := e.endAgain(t, parent.ID); end == nil || end.Unsaved != 1 {
				t.Fatalf("the session's end after the guest's first refusal = %+v, want it to wait with one try counted", end)
			}
			if got := vms.guest.made(); slices.Contains(got, "park-discard "+tree) {
				t.Fatalf("guest calls = %v, want no park that leaves files behind", got)
			}
		})
	}
}

// While a server that starts has not taken up a session yet, the end of a
// subsession beside it waits: the place is not closed as beside a session
// whose VM runs no more.
func TestAnEndBesideASessionNotTakenUpYetWaits(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	e.sched.mu.Lock()
	entry := e.sched.runs[parent.ID]
	delete(e.sched.runs, parent.ID)
	e.sched.leftHelpers = map[domain.RunID][]domain.RunID{parent.ID: {child.ID}}
	e.sched.mu.Unlock()
	calls := len(vms.guest.made())
	err := e.sched.endHelper(t.Context(), child.ID)
	e.sched.mu.Lock()
	e.sched.runs[parent.ID], e.sched.leftHelpers = entry, nil
	e.sched.mu.Unlock()
	if slot := e.slot(t, child.ID); err == nil || !strings.Contains(err.Error(), "is not taken up yet") || slot.State != store.HelperPlaced || len(vms.guest.made()) != calls {
		t.Fatalf("end = %v, slot = %+v, guest calls = %v; want the end refused with the place as it was", err, slot, vms.guest.made()[calls:])
	}
}

// Each subsession beside a session has its own tries: the first one's,
// once spent, leave the second's untouched.
func TestEachSubsessionBesideASessionHasItsOwnTriesToSave(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, first := withHelper(t)
	second, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, second.ID)
	waitItems(t, e.sched, second.ID, "the second subsession's turn", turnEnded("end_turn", 1))
	vms.guest.mu.Lock()
	vms.guest.fail = func(call string, _ int) error {
		if call == "park "+string(first.ID) || call == "park "+string(second.ID) {
			return status.Error(codes.FailedPrecondition, "park tree: the tree has uncommitted files")
		}
		return nil
	}
	vms.guest.mu.Unlock()
	_ = e.sched.Kill(t.Context(), parent.ID, e.member.ID)
	discards := func() (n int) {
		for _, call := range vms.guest.made() {
			if strings.HasPrefix(call, "park-discard ") {
				n++
			}
		}
		return n
	}
	var end *endIntent
	for discards() == 0 {
		if end = e.endAgain(t, parent.ID); end == nil {
			t.Fatal("the session ended before both subsessions' tries were spent")
		}
	}
	if discards() != 1 || end.Unsaved != 1 {
		t.Fatalf("%d trees were parked with files left behind and the end = %+v; want one tree, and one try counted for the other subsession", discards(), end)
	}
	for try := 2; try <= captureTries; try++ {
		if end = e.endAgain(t, parent.ID); end == nil || end.Unsaved != try || discards() != 1 {
			t.Fatalf("the session's end after try %d for the other subsession = %+v with %d trees left behind; want it to wait", try, end, discards())
		}
	}
	if end = e.endAgain(t, parent.ID); end != nil || discards() != 2 {
		t.Fatalf("the session's end = %+v with %d trees left behind; want it ended with both", end, discards())
	}
}

// A thaw that fails leaves nothing behind either: the end parks the tree
// as it is, waits when the guest refuses that, and its next try commits.
func TestAFailedThawLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	e, rt, vms, parent, child := withHelper(t)
	commits := 0
	rt.fakeRuntime.mu.Lock()
	rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		if slices.Contains(argv, helperCommitScript) {
			if commits++; commits == 1 {
				return 0, "", status.Error(codes.FailedPrecondition, "helper "+string(child.ID)+" takes no process")
			}
		}
		return 0, "", nil
	}
	rt.fakeRuntime.mu.Unlock()
	tree := string(child.ID)
	vms.guest.mu.Lock()
	vms.guest.fail = func(call string, n int) error {
		switch {
		case call == "thaw" && n == 0:
			return errors.New("guest: thaw the helper: deadline exceeded")
		case call == "park "+tree && n == 0:
			return status.Error(codes.FailedPrecondition, "park tree: the tree has uncommitted files")
		}
		return nil
	}
	vms.guest.mu.Unlock()

	_ = e.sched.Kill(t.Context(), parent.ID, e.member.ID)
	if got := e.slot(t, child.ID); got.State != store.HelperEnding {
		t.Fatalf("slot after the refused park = %+v, want ending", got)
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[parent.ID]
	e.sched.mu.Unlock()
	e.sched.updateEnd(entry, func(i *endIntent) { i.RetryAt = time.Time{} })
	e.sched.mu.Lock()
	done := e.sched.goEndLocked(entry)
	e.sched.mu.Unlock()
	<-done
	got := vms.guest.made()
	if slices.Contains(got, "park-discard "+tree) || got[len(got)-1] != "remove" || commits != 2 {
		t.Fatalf("guest calls = %v after %d commits; want nothing left behind, and the second try to commit and remove the helper", got, commits)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
		t.Fatalf("slot after the session's end = %+v, want removed", slot)
	}
}

// No call of a helper's end waits without a limit: finding the guest and
// the commit in the helper's tree have one, as the guest calls do.
func TestTheCallsOfAHelpersEndAreBounded(t *testing.T) {
	t.Parallel()
	e, rt, vms, parent, _ := withHelper(t)
	var budget time.Duration
	rt.fakeRuntime.mu.Lock()
	rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		if slices.Contains(argv, helperCommitScript) {
			budget = time.Duration(rt.execBudget.Load())
		}
		return 0, "", nil
	}
	rt.fakeRuntime.mu.Unlock()
	rt.execBudget.Store(0)
	vms.unbounded.Store(0)
	if err := e.sched.Kill(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if budget <= 0 || budget > finalCommitTimeout {
		t.Errorf("the commit in the helper's tree ran with %v, want a limit of at most %v", budget, finalCommitTimeout)
	}
	if n := vms.unbounded.Load(); n != 0 {
		t.Errorf("%d lookups of the guest had no limit", n)
	}
}

// pausedHostsAnswerNothing makes the fake guest of a session whose sandbox
// is paused refuse a helper call, as the VM runtime does.
func pausedHostsAnswerNothing(rt *acpRuntime, vms *fakeHelperVMs) {
	vms.down = func(host domain.RunID) bool {
		c := rt.byName(string(host))
		if c == nil {
			return false
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.state == "paused"
	}
}

// The end of a paused session with a subsession beside it resumes its
// sandbox for the helper's end, whose commit is a process in the helper,
// and pauses it again for its own.
func TestAPausedSessionsEndResumesItsSandboxToEndItsSubsession(t *testing.T) {
	t.Parallel()
	e, rt, vms, parent, child := withHelper(t)
	pausedHostsAnswerNothing(rt, vms)
	if err := e.sched.Pause(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	pauses := 0
	rt.fakeRuntime.mu.Lock()
	rt.pauseHook = func() { pauses++ }
	rt.fakeRuntime.mu.Unlock()

	if err := e.sched.Kill(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	tree := string(child.ID)
	if got, want := vms.guest.made()[2:], []string{"quiesce", "park " + tree, "copy", "remove"}; !slices.Equal(got, want) {
		t.Fatalf("guest calls of the paused session's end = %v, want %v", got, want)
	}
	if pauses != 1 {
		t.Fatalf("the sandbox was paused %d times after its helper's end, want once", pauses)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
		t.Fatalf("slot after the session's end = %+v, want removed", slot)
	}
	if got, err := e.db.GetRun(t.Context(), parent.ID); err != nil || !got.Status.Terminal() {
		t.Fatalf("session = %+v, %v; want ended", got, err)
	}
}

// A pause is lifted for the ends of the subsessions beside a session
// unless a hold is live: a session the disk guard or an operator holds
// stays as it is, and its end waits without spending its tries. Once the
// hold is dropped, as the guard drops its own for a session that ends, the
// end goes on.
func TestAHeldSessionsEndWaitsForTheHoldToLift(t *testing.T) {
	t.Parallel()
	for name, hold := range map[string]struct {
		actor      domain.MemberID
		hold, lift func(*testing.T, *Scheduler, *supervised)
	}{
		"the disk guard": {
			hold: func(_ *testing.T, s *Scheduler, e *supervised) {
				s.mu.Lock()
				e.diskHeld = true
				s.mu.Unlock()
			},
			lift: func(t *testing.T, s *Scheduler, _ *supervised) { s.releaseHeldVMs(t.Context()) },
		},
		"an operator": {
			actor: "person",
			hold: func(_ *testing.T, s *Scheduler, e *supervised) {
				s.mu.Lock()
				s.operatorHolds[e.runID] = store.RunHold{}
				s.mu.Unlock()
			},
			lift: func(_ *testing.T, s *Scheduler, e *supervised) {
				s.mu.Lock()
				delete(s.operatorHolds, e.runID)
				s.mu.Unlock()
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, rt, vms, parent, child := withHelper(t)
			pausedHostsAnswerNothing(rt, vms)
			actor := hold.actor
			if actor != "" {
				actor = e.member.ID
			}
			if err := e.sched.Pause(t.Context(), parent.ID, actor); err != nil {
				t.Fatal(err)
			}
			e.sched.mu.Lock()
			entry := e.sched.runs[parent.ID]
			e.sched.mu.Unlock()
			hold.hold(t, e.sched, entry)
			resumes := 0
			rt.fakeRuntime.mu.Lock()
			rt.resumeHook = func() { resumes++ }
			rt.fakeRuntime.mu.Unlock()
			calls := len(vms.guest.made())

			_ = e.sched.Kill(t.Context(), parent.ID, e.member.ID)
			if got := vms.guest.made()[calls:]; resumes != 0 || len(got) != 0 {
				t.Fatalf("%d resumes and guest calls %v; want a held sandbox left as it is", resumes, got)
			}
			if slot := e.slot(t, child.ID); slot.State != store.HelperPlaced {
				t.Fatalf("slot under the hold = %+v, want placed", slot)
			}
			e.sched.mu.Lock()
			end := entry.end
			e.sched.mu.Unlock()
			if end == nil || end.Failures != 0 || end.Unsaved != 0 || end.RetryAt.IsZero() || !strings.Contains(end.RemoveError, "waits for the hold to lift") {
				t.Fatalf("the session's end = %+v, want one that waits for the hold and has spent no try", end)
			}

			hold.lift(t, e.sched, entry)
			if end = e.endAgain(t, parent.ID); end != nil {
				t.Fatalf("the session's end after the hold was dropped = %+v, want the session ended", end)
			}
			if got, want := vms.guest.made()[calls:], []string{"quiesce", "park " + string(child.ID), "copy", "remove"}; resumes != 1 || !slices.Equal(got, want) {
				t.Fatalf("%d resumes and guest calls %v after the hold was dropped; want one resume and %v", resumes, got, want)
			}
		})
	}
}

// A sandbox whose pause after the ends failed, and whose VM's record still
// reads paused, stays recorded as paused: the next try resumes it and ends
// the subsession the first could not.
func TestASandboxWhoseRecordReadsPausedAfterAFailedPauseIsResumedByTheNextTry(t *testing.T) {
	t.Parallel()
	e, rt, vms, parent, child := withHelper(t)
	pausedHostsAnswerNothing(rt, vms)
	if err := e.sched.Pause(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	tree := string(child.ID)
	vms.guest.mu.Lock()
	vms.guest.fail = func(call string, made int) error {
		if call == "park "+tree && made == 0 {
			return status.Error(codes.FailedPrecondition, "park tree: the tree has uncommitted files")
		}
		return nil
	}
	vms.guest.mu.Unlock()
	// The freeze is recorded, and fails with no thaw that undoes it.
	rt.fakeRuntime.mu.Lock()
	rt.pauseErr = errors.New("runtime: the guest did not answer the freeze or the thaw")
	rt.pauseHook = func() {
		c := rt.byName(string(parent.ID))
		c.mu.Lock()
		c.state = "paused"
		c.mu.Unlock()
	}
	rt.fakeRuntime.mu.Unlock()

	_ = e.sched.Kill(t.Context(), parent.ID, e.member.ID)
	e.sched.mu.Lock()
	paused := e.sched.runs[parent.ID].paused
	e.sched.mu.Unlock()
	if slot := e.slot(t, child.ID); !paused || slot.State != store.HelperEnding {
		t.Fatalf("paused = %v and slot = %+v; want the session recorded as paused, as its VM's record reads, with its subsession's end unfinished", paused, slot)
	}
	rt.fakeRuntime.mu.Lock()
	rt.pauseErr, rt.pauseHook = nil, nil
	rt.fakeRuntime.mu.Unlock()
	if end := e.endAgain(t, parent.ID); end != nil {
		t.Fatalf("the session's end after its next try = %+v, want the session ended", end)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
		t.Fatalf("slot after the session's end = %+v, want removed", slot)
	}
}

// A sandbox that cannot be paused again after the ends of the subsessions
// beside its session runs, and is not recorded as paused: the end tries
// again.
func TestASandboxThatIsNotPausedAgainIsNotRecordedAsPaused(t *testing.T) {
	t.Parallel()
	e, rt, vms, parent, child := withHelper(t)
	pausedHostsAnswerNothing(rt, vms)
	if err := e.sched.Pause(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	rt.fakeRuntime.mu.Lock()
	rt.pauseErr = errors.New("runtime: the VM did not answer")
	rt.fakeRuntime.mu.Unlock()

	_ = e.sched.Kill(t.Context(), parent.ID, e.member.ID)
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
		t.Fatalf("slot after the helper's end = %+v, want removed", slot)
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[parent.ID]
	paused, end := entry.paused, entry.end
	e.sched.mu.Unlock()
	if paused || end == nil || end.Failures != 1 || !strings.Contains(end.RemoveError, "pause the sandbox again") {
		t.Fatalf("paused = %v and the end = %+v; want a sandbox recorded as running and an end that tries again", paused, end)
	}
}

// The end of a subsession beside a paused session waits, and runs as soon
// as the session is resumed.
func TestASubsessionsEndBesideAPausedSessionRunsWhenItIsResumed(t *testing.T) {
	t.Parallel()
	e, rt, vms, parent, child := withHelper(t)
	pausedHostsAnswerNothing(rt, vms)
	if err := e.sched.Pause(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	_ = e.sched.Kill(t.Context(), child.ID, e.member.ID)
	if slot := e.slot(t, child.ID); slot.State != store.HelperPlaced {
		t.Fatalf("slot while the session is paused = %+v, want it placed still", slot)
	}

	if err := e.sched.Resume(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the subsession to end once its session was resumed", func() bool {
		e.sched.drainOne(t.Context())
		got, err := e.db.GetRun(t.Context(), child.ID)
		return err == nil && got.Status.Terminal()
	})
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
		t.Fatalf("slot after the subsession's end = %+v, want removed", slot)
	}
	if got, err := e.db.GetRun(t.Context(), parent.ID); err != nil || got.Status.Terminal() {
		t.Fatalf("session = %+v, %v; want it open", got, err)
	}
}

// A subsession's own end that waited, and whose helper its session's end
// then removed, ends at the next poll without a second note.
func TestASubsessionsWaitingEndFinishesAfterItsSessionsEnd(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
	vms.guest.fail = func(call string, n int) error {
		if call == "quiesce" && n == 0 {
			return errors.New("guest: the helper does not hold still")
		}
		return nil
	}
	vms.guest.mu.Unlock()
	_ = e.sched.Kill(t.Context(), child.ID, e.member.ID)
	if got, err := e.db.GetRun(t.Context(), child.ID); err != nil || got.Status.Terminal() {
		t.Fatalf("subsession after its end failed = %+v, %v; want it waiting", got, err)
	}
	sub := e.subscribe(t)

	if err := e.sched.Kill(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the subsession to end after its session's end", func() bool {
		e.sched.drainOne(t.Context())
		got, err := e.db.GetRun(t.Context(), child.ID)
		return err == nil && got.Status.Terminal()
	})
	notes := 0
	for quiet := time.After(500 * time.Millisecond); ; {
		select {
		case ev := <-sub.Events():
			if tl, ok := ev.Payload.(events.TimelinePayload); ok && ev.RunID == child.ID && tl.Kind == events.TimelineNote && strings.Contains(tl.Message, "subsession's work") {
				notes++
			}
			continue
		case <-quiet:
		}
		break
	}
	if notes != 1 {
		t.Fatalf("the subsession got %d notes on where its work is, want the one of its session's end", notes)
	}
}

// An end whose RemoveHelper failed left the guest removing the helper,
// which refuses a quiesce. The next end makes the removal again and frees
// the place.
func TestAnEndFinishesARemovalThatFailedMidway(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	removing := false
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
	vms.guest.fail = func(call string, _ int) error {
		switch {
		case call == "remove" && !removing:
			removing = true
			return errors.New("guest: remove helper: clear its cgroup")
		case removing && (call == "quiesce" || call == "thaw"):
			return status.Error(codes.FailedPrecondition, "helper "+string(child.ID)+" is being removed")
		}
		return nil
	}
	vms.guest.mu.Unlock()
	_ = e.sched.Kill(t.Context(), child.ID, e.member.ID)
	if slot := e.slot(t, child.ID); slot.State != store.HelperEnding {
		t.Fatalf("slot after the removal failed = %+v, want ending", slot)
	}

	sub := e.subscribe(t)
	if err := e.sched.Kill(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if got := vms.guest.made(); got[len(got)-1] != "remove" {
		t.Fatalf("guest calls = %v, want the removal made again last", got)
	}
	if note := waitTimelineEvent(t, sub, child.ID, events.TimelineNote).Payload.(events.TimelinePayload).Message; !strings.Contains(note, "commit 0a1b2c3") {
		t.Fatalf("note on the subsession = %q, want the commit its park left", note)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
		t.Fatalf("slot after the session's end = %+v, want removed", slot)
	}
	if got, err := e.db.GetRun(t.Context(), parent.ID); err != nil || !got.Status.Terminal() {
		t.Fatalf("session = %+v, %v; want ended", got, err)
	}
}

// The timed release of a finished session takes neither a subsession
// beside its session nor the session it runs beside, whatever their clocks
// say: asleep, past their time and with a conversation to reopen, each is
// held by the VM it shares.
func TestATimedReleaseTakesNoSessionThatSharesAVM(t *testing.T) {
	t.Parallel()
	e, _, _, parent, child := withHelper(t)
	now := time.Now().UTC()
	at := now.Add(-2 * time.Hour)
	for run, want := range map[domain.RunID]string{
		parent.ID: "F3: a subsession runs beside it, in its sandbox",
		child.ID:  "F3: a subsession that runs beside its session, with no sandbox of its own",
	} {
		e.sched.mu.Lock()
		entry := e.sched.runs[run]
		activity, timed, used, asleep, session := entry.activity, entry.timed, entry.lastUsed, entry.asleepSince, entry.agentSessionID
		entry.activity, entry.timed, entry.lastUsed, entry.asleepSince = domain.ActivityFinished, timedClock{Finished: at}, at, at
		entry.agentSessionID = "conversation-1"
		due, hold := judgeTimed(e.sched.timedFactsLocked(entry, timedRead{rule: timedFinished, after: time.Hour, resumes: true}), now)
		entry.activity, entry.timed, entry.lastUsed, entry.asleepSince, entry.agentSessionID = activity, timed, used, asleep, session
		e.sched.mu.Unlock()
		if due.IsZero() || now.Before(due) || hold != want {
			t.Errorf("timed release of %s: due %v, held by %q; want it past its time and held by %q", run, due, hold, want)
		}
	}
}

// askedParks records the sessions whose saved checkout images are asked
// for, and holds none.
type askedParks struct {
	checkoutParks
	mu    sync.Mutex
	asked []domain.RunID
}

func (p *askedParks) HasParkedCheckouts(ctx context.Context, id domain.RunID) (bool, error) {
	_, err := p.SelectedParks(ctx, id)
	return false, err
}

func (p *askedParks) SelectedParks(_ context.Context, id domain.RunID) (map[domain.RunID]artifact.Park, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked = append(p.asked, id)
	return nil, nil
}

// A subsession beside its session has no checkout disk, so its start and
// its end ask for no saved image of one; its session's end does.
func TestASubsessionsStartAndEndAskForNoSavedCheckoutImage(t *testing.T) {
	t.Parallel()
	e, _, _ := newHelperEnv(t)
	parks := &askedParks{}
	e.sched.parks = parks
	parent := e.launchACP(t, "lead the work")
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, child.ID)
	waitItems(t, e.sched, child.ID, "the subsession's turn", turnEnded("end_turn", 1))
	if err = e.sched.Kill(t.Context(), child.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
		t.Fatalf("slot after the end = %s, want removed", slot.State)
	}
	if err = e.sched.Kill(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	parks.mu.Lock()
	defer parks.mu.Unlock()
	if !slices.Contains(parks.asked, parent.ID) || slices.Contains(parks.asked, child.ID) {
		t.Fatalf("saved checkout images were asked for %v, want for session %s and not for subsession %s", parks.asked, parent.ID, child.ID)
	}
}

// An end whose park left files behind and whose removal then failed is
// tried again. Until a thaw the row still says what was left behind.
// A saving end reports it in the note. An end that saves nothing asks
// for no thaw and omits that line. If the helper thaws, the commit takes
// the files still in its tree.
func TestARetriedEndKeepsWhatItsParkLeftBehind(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ saves, thaws, commitWaits bool }{
		"a saving end whose helper does not thaw":                      {saves: true},
		"a saving end whose helper thaws":                              {saves: true, thaws: true},
		"a saving end whose helper thaws and whose commit comes later": {saves: true, thaws: true, commitWaits: true},
		"an end that saves nothing":                                    {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, rt, vms, parent, child := withHelper(t)
			tree := string(child.ID)
			var flagged, takes, removeFailed, commitWaited atomic.Bool
			rt.fakeRuntime.mu.Lock()
			rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
				if c.commitWaits && takes.Load() && slices.Contains(argv, helperCommitScript) && !commitWaited.Swap(true) {
					return 0, "", status.Error(codes.Unavailable, "the guest does not answer")
				}
				return 0, "", nil
			}
			rt.fakeRuntime.mu.Unlock()
			vms.guest.mu.Lock()
			vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
			vms.guest.fail = func(call string, made int) error {
				switch {
				case call == "park "+tree && !takes.Load():
					return status.Error(codes.FailedPrecondition, "park tree: the tree has uncommitted files")
				case call == "park-discard "+tree:
					flagged.Store(true)
				case call == "thaw" && flagged.Load() && !c.thaws:
					return status.Error(codes.Unavailable, "the helper does not thaw")
				case call == "thaw" && flagged.Load():
					takes.Store(true)
				case call == "remove" && made < defaultHelperLimits.Tries:
					removeFailed.Store(true)
					return status.Error(codes.Unavailable, "the reply was lost")
				}
				return nil
			}
			vms.guest.mu.Unlock()
			if c.saves {
				_ = e.sched.Kill(t.Context(), parent.ID, e.member.ID)
				for !removeFailed.Load() {
					if end := e.endAgain(t, parent.ID); end == nil {
						t.Fatalf("the session ended before the removal failed: %v", vms.guest.made())
					}
				}
			} else if _, _, err := e.sched.endHelperWhere(t.Context(), child.ID, "", false, false, false, nil); err == nil || !removeFailed.Load() {
				t.Fatalf("the end whose removal fails = %v", err)
			}
			if slot := e.slot(t, child.ID); slot.State != store.HelperEnding || !slot.LeftBehind {
				t.Fatalf("slot after the park = %+v, want it ending with what the park left behind", slot)
			}
			before := len(vms.guest.made())
			if c.saves {
				if c.commitWaits {
					if end := e.endAgain(t, parent.ID); end == nil || !commitWaited.Load() {
						t.Fatalf("the try whose commit did not reach the guest = %+v, want the end to wait", end)
					}
				}
				sub := e.subscribe(t)
				if end := e.endAgain(t, parent.ID); end != nil {
					t.Fatalf("the session's end = %+v, want the session ended", end)
				}
				if note := waitTimelineEvent(t, sub, child.ID, events.TimelineNote).Payload.(events.TimelinePayload).Message; strings.Contains(note, "was not kept") == c.thaws {
					t.Fatalf("note after the retried end = %q, want what was not kept said = %v", note, !c.thaws)
				}
			} else {
				ended, _, err := e.sched.endHelperWhere(t.Context(), child.ID, "", false, false, false, nil)
				if got := vms.guest.made()[before:]; err != nil || !ended.Discarded || slices.Contains(got, "thaw") {
					t.Fatalf("the next try = %+v, %v after guest calls %v; want it to end with what was left behind and no thaw", ended, err, got)
				}
			}
			if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved || slot.LeftBehind == c.thaws {
				t.Fatalf("row after the retried end = %+v, want it removed with left behind = %v", slot, !c.thaws)
			}
		})
	}
}

// clearFails fails, once armed, the first write that clears what a park
// left behind.
type clearFails struct {
	store.HelperSlotStore
	armed atomic.Bool
}

func (c *clearFails) SetHelperSlotParked(ctx context.Context, run domain.RunID, incarnation, head, keptRef string, leftBehind bool, now time.Time) error {
	if !leftBehind && c.armed.Swap(false) {
		return errors.New("store: the database is busy")
	}
	return c.HelperSlotStore.SetHelperSlotParked(ctx, run, incarnation, head, keptRef, leftBehind, now)
}

// leftBehindAtARemovalThatFails ends child's helper up to a park that left
// files behind and a removal that failed: its row is ending and says so.
// A thaw after that park leaves a tree the plain park takes. With a commit
// message the end is the session's, which saves, with its tries spent.
func leftBehindAtARemovalThatFails(t *testing.T, e *testEnv, vms *fakeHelperVMs, parent, child *domain.Run, saves bool) {
	t.Helper()
	tree := string(child.ID)
	var flagged, takes, removeFailed atomic.Bool
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
	vms.guest.fail = func(call string, made int) error {
		switch {
		case call == "park "+tree && !takes.Load():
			return status.Error(codes.FailedPrecondition, "park tree: the tree has uncommitted files")
		case call == "park-discard "+tree:
			flagged.Store(true)
		case call == "thaw" && flagged.Load():
			takes.Store(true)
		case call == "remove" && made < defaultHelperLimits.Tries:
			removeFailed.Store(true)
			return status.Error(codes.Unavailable, "the reply was lost")
		}
		return nil
	}
	vms.guest.mu.Unlock()
	if saves {
		_ = e.sched.Kill(t.Context(), parent.ID, e.member.ID)
		for !removeFailed.Load() {
			if end := e.endAgain(t, parent.ID); end == nil {
				t.Fatalf("the session ended before the removal failed: %v", vms.guest.made())
			}
		}
	} else if _, _, err := e.sched.endHelperWhere(t.Context(), child.ID, "", false, false, false, nil); err == nil || !removeFailed.Load() {
		t.Fatalf("the end whose removal fails = %v", err)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperEnding || !slot.LeftBehind {
		t.Fatalf("slot after the park = %+v, want it ending with what the park left behind", slot)
	}
}

// A thaw that succeeds and whose write of the row then fails ends the try:
// nothing is parked or removed in a helper that runs again uncommitted.
// The next try thaws and clears again, commits, and parks the tree whole.
func TestAThawWhoseRowWriteFailsEndsTheTry(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	slots := &clearFails{HelperSlotStore: e.sched.cfg.HelperSlots}
	e.sched.cfg.HelperSlots = slots
	leftBehindAtARemovalThatFails(t, e, vms, parent, child, true)
	tree := string(child.ID)

	slots.armed.Store(true)
	before := len(vms.guest.made())
	if end := e.endAgain(t, parent.ID); end == nil || slots.armed.Load() {
		t.Fatalf("the try whose write failed = %+v, want the end to wait", end)
	}
	if got := vms.guest.made()[before:]; !slices.Equal(got, []string{"thaw"}) {
		t.Fatalf("guest calls of the try whose write failed = %v, want the thaw alone", got)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperEnding || !slot.LeftBehind {
		t.Fatalf("slot after that try = %+v, want it as it was", slot)
	}
	before = len(vms.guest.made())
	sub := e.subscribe(t)
	if end := e.endAgain(t, parent.ID); end != nil {
		t.Fatalf("the session's end = %+v, want the session ended", end)
	}
	if got, want := vms.guest.made()[before:], []string{"thaw", "quiesce", "park " + tree, "copy", "remove"}; !slices.Equal(got, want) {
		t.Fatalf("guest calls of the next try = %v, want %v", got, want)
	}
	note := waitTimelineEvent(t, sub, child.ID, events.TimelineNote).Payload.(events.TimelinePayload).Message
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved || slot.LeftBehind || strings.Contains(note, "was not kept") {
		t.Fatalf("after the next try the row = %+v and the note = %q, want it removed with nothing left behind", slot, note)
	}
}

// The thaw an end makes after a quiesce that failed clears what an earlier
// park left behind too: the next try, which asks for no thaw of its own,
// parks a tree the guest answers for anew.
func TestAThawAfterAQuiesceThatFailedClearsWhatAParkLeftBehind(t *testing.T) {
	t.Parallel()
	for name, commit := range map[string]string{
		"an end that saves nothing":                                  "",
		"a saving end of a subsession whose environment is not kept": "wip: subsession",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, _, vms, parent, child := withHelper(t)
			leftBehindAtARemovalThatFails(t, e, vms, parent, child, false)
			tree := string(child.ID)
			vms.mu.Lock()
			clear(vms.mains)
			vms.mu.Unlock()
			vms.guest.mu.Lock()
			rest := vms.guest.fail
			var quiesces atomic.Int32
			vms.guest.fail = func(call string, made int) error {
				if call == "quiesce" && int(quiesces.Add(1)) <= defaultHelperLimits.Tries {
					return status.Error(codes.Unavailable, "the guest does not answer")
				}
				return rest(call, made)
			}
			vms.guest.mu.Unlock()

			before := len(vms.guest.made())
			if _, _, err := e.sched.endHelperWhere(t.Context(), child.ID, commit, false, false, false, nil); !errors.Is(err, errQuiesce) {
				t.Fatalf("the try whose quiesce failed = %v, want %v", err, errQuiesce)
			}
			if slot := e.slot(t, child.ID); slot.State != store.HelperEnding || slot.LeftBehind {
				t.Fatalf("slot after the thaw = %+v, want it ending with nothing left behind", slot)
			}
			ended, up, err := e.sched.endHelperWhere(t.Context(), child.ID, commit, false, false, false, nil)
			if got, want := vms.guest.made()[before:], []string{"quiesce", "quiesce", "quiesce", "thaw", "quiesce", "park " + tree, "copy", "remove"}; err != nil || !slices.Equal(got, want) {
				t.Fatalf("the next try = %v after guest calls %v, want %v", err, got, want)
			}
			note := helperEndNote(parent.ID, ended, up)
			if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved || slot.LeftBehind || ended.Discarded || strings.Contains(note, "was not kept") {
				t.Fatalf("after the next try the row = %+v, the end = %+v and its note = %q; want nothing left behind", slot, ended, note)
			}
		})
	}
}

// budgetACPRuntime records the disk budgets told the sandboxes it runs.
type budgetACPRuntime struct {
	*acpRuntime
	mu  sync.Mutex
	got []budget
}

func (r *budgetACPRuntime) SetDiskBudget(_ context.Context, _ runtime.ID, limit, used int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, budget{limit, used})
	return nil
}

func (r *budgetACPRuntime) told() []budget {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.got)
}

// The end of a session at its disk limit lifts the limit before it commits
// the work of a subsession beside it, on a checkout disk the limit holds.
func TestTheEndOfASessionAtItsDiskLimitLiftsItBeforeAHelperCommits(t *testing.T) {
	t.Parallel()
	sizes := &diskSizes{sizes: map[domain.RunID]runtime.DiskParts{}}
	vms := &fakeHelperVMs{guest: &fakeHelperGuest{}, mains: map[runtime.ID]runtime.ExecSpec{}}
	var budgets *budgetACPRuntime
	e, rt := newACPEnv(t, func(cfg *Config) {
		cfg.Helpers, cfg.PlaceHelpers, cfg.HelperRoom = vms, true, 4
		cfg.HelperSlots = cfg.Store.(storetest.Unscoped).DB
		cfg.RunDiskBytes, cfg.SessionDisks = 10*gib, sizes.read
		budgets = &budgetACPRuntime{acpRuntime: cfg.Runtime.(*acpRuntime)}
		cfg.Runtime = budgets
	})
	vms.rt = rt.fakeRuntime
	parent := e.launchACP(t, "lead the work")
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, child.ID)
	waitItems(t, e.sched, child.ID, "the subsession's turn", turnEnded("end_turn", 1))
	sizes.set(parent.ID, 5*gib)
	e.sched.guardVMDisks(t.Context())
	sizes.set(parent.ID, 10*gib+1)
	e.sched.guardVMDisks(t.Context())
	atCommit := make(chan []budget, 1)
	rt.fakeRuntime.mu.Lock()
	rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		if slices.Contains(argv, helperCommitScript) {
			select {
			case atCommit <- budgets.told():
			default:
			}
		}
		return 0, "", nil
	}
	rt.fakeRuntime.mu.Unlock()
	e.git.mu.Lock()
	e.git.vm = true
	e.git.mu.Unlock()

	if err = e.sched.CloseRun(t.Context(), parent.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	e.waitEnded(t, parent.ID)
	select {
	case told := <-atCommit:
		if !slices.Equal(told, []budget{{10 * gib, 5 * gib}, {10 * gib, 10*gib + 1}, {}}) {
			t.Fatalf("budgets as the subsession's work was committed = %v; want the limit, then lifted", told)
		}
	default:
		t.Fatal("the end committed no subsession's work")
	}
}
