package scheduler

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// withHelper starts a session and a subsession beside it, whose first turn
// has ended.
func withHelper(t *testing.T) (e *testEnv, rt *acpRuntime, vms *fakeHelperVMs, parent, child *domain.Run) {
	t.Helper()
	e, rt, vms = newHelperEnv(t)
	parent = e.launchACP(t, "lead the work")
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, child.ID)
	waitItems(t, e.sched, child.ID, "the subsession's turn", turnEnded("end_turn", 1))
	return e, rt, vms, parent, child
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
	vms.guest.parked = guest.Parked{Head: "0a1b2c3", Kept: "refs/aether/kept/" + string(child.ID)}
	vms.guest.fail = func(call string, _ int) error {
		if call == "quiesce" {
			agentAtQuiesce = e.sched.acp.session(child.ID) != nil
		}
		if strings.HasPrefix(call, "park ") {
			atPark = "removed"
			rt.mu.Lock()
			if c := rt.containers["fc-1"]; c != nil {
				c.mu.Lock()
				atPark = c.state
				c.mu.Unlock()
			}
			rt.mu.Unlock()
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
	if !strings.Contains(note, "refs/aether/kept/"+tree) || !strings.Contains(note, "0a1b2c3") {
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
			return errors.New("guest: the checkout cannot take the branch")
		}
		return nil
	}
	vms.guest.mu.Unlock()

	_ = e.sched.Kill(t.Context(), parent.ID, e.member.ID)
	if got := vms.guest.made(); slices.Contains(got, "remove") || slices.ContainsFunc(got, func(c string) bool { return strings.HasPrefix(c, "park-discard") }) {
		t.Fatalf("guest calls = %v, want no removal and no work left behind", got)
	}
	rt.mu.Lock()
	_, session := rt.containers["fc-1"]
	rt.mu.Unlock()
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
	e.sched.mu.Lock()
	entry := e.sched.runs[parent.ID]
	e.sched.mu.Unlock()
	outcome, reason := e.sched.tryMove(t.Context(), entry, accountMove{actor: e.member.ID})
	if outcome != usageNoFallback || !strings.Contains(reason, "shares its VM with a subsession, so it cannot change account") {
		t.Fatalf("move = %v, %q; want the refusal that names the subsession", outcome, reason)
	}
	rt.mu.Lock()
	_, session := rt.containers["fc-1"]
	rt.mu.Unlock()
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
	rt.mu.Lock()
	created := rt.seq
	rt.mu.Unlock()
	if created != 1 {
		t.Fatalf("%d sandboxes were created, want the session's alone", created)
	}
}
