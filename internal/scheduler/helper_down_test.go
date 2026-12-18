package scheduler

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// newHelperVMEnv is newHelperEnv over session VMs whose checkouts are in
// them: a VM that does not run answers no helper call until an end boots
// it.
func newHelperVMEnv(t *testing.T) (*testEnv, *checkoutVMs, *fakeHelperVMs) {
	t.Helper()
	vms := &fakeHelperVMs{guest: &fakeHelperGuest{}, mains: map[runtime.ID]runtime.ExecSpec{}}
	e, vr, _, _ := newVMEnv(t, func(cfg *Config) {
		cfg.Helpers, cfg.PlaceHelpers, cfg.HelperRoom = vms, true, 4
		cfg.HelperSlots = cfg.Store.(storetest.Unscoped).DB
	})
	vms.rt, vms.down = vr.fakeRuntime, func(host domain.RunID) bool { return !vr.serves(host) }
	return e, vr, vms
}

// stopVM stops the VM of session run as a host's loss of it does.
func stopVM(t *testing.T, e *testEnv, vr *checkoutVMs, run domain.RunID) {
	t.Helper()
	sc, err := e.sched.readSidecar(run)
	if err != nil {
		t.Fatal(err)
	}
	c, err := vr.get(runtime.ID(sc.ContainerID))
	if err != nil {
		t.Fatal(err)
	}
	vr.setDown(c.id, true)
	c.exitNow(255)
}

// The end of a session whose VM stopped under a subsession beside it boots
// the VM before it asks the guest for anything: the helper's work is then
// committed and parked and the helper removed, as beside a session that
// runs, before the VM goes.
func TestASessionWhoseVMStoppedBootsItToEndItsSubsession(t *testing.T) {
	t.Parallel()
	e, vr, vms := newHelperVMEnv(t)
	parent := e.launchACP(t, "lead the work")
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, child.ID)
	sc, err := e.sched.readSidecar(child.ID)
	if err != nil {
		t.Fatal(err)
	}
	calls, boots := len(vms.guest.made()), vr.boots.Load()

	stopVM(t, e, vr, parent.ID)
	waitFor(t, "the session to end", func() bool {
		p, pErr := e.db.GetRun(t.Context(), parent.ID)
		return pErr == nil && p.Status.Terminal()
	})
	if got := vr.boots.Load() - boots; got == 0 {
		t.Fatal("the session's VM was not booted for its end")
	}
	if got, want := vms.guest.made(), []string{"quiesce", "park " + string(child.ID), "copy", "remove"}; !slices.Equal(got[calls:], want) {
		t.Fatalf("guest calls of the end = %v, want %v", got[calls:], want)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
		t.Fatalf("slot after the session's end = %+v, want removed", slot)
	}
	vms.rt.mu.Lock()
	committed := slices.ContainsFunc(vms.rt.execRunCalls, func(c fakeExecCall) bool {
		return c.id == runtime.ID(sc.ContainerID) && slices.Contains(c.argv, helperCommitScript)
	})
	vms.rt.mu.Unlock()
	if !committed {
		t.Error("the subsession's tree was not committed in the booted VM")
	}
}

// A session whose stopped VM cannot boot for its end still ends: the place
// of the subsession beside it is closed without a call to the guest, and
// the subsession is told its files stay with the checkout the end keeps.
func TestASessionWhoseVMCannotBootClosesItsSubsessionsPlace(t *testing.T) {
	t.Parallel()
	e, vr, vms := newHelperVMEnv(t)
	parent := e.launchACP(t, "lead the work")
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, child.ID)
	calls := len(vms.guest.made())
	vr.mu.Lock()
	vr.bootErr = errors.New("boot: no space left on device")
	vr.mu.Unlock()
	sub := e.subscribe(t)

	stopVM(t, e, vr, parent.ID)
	waitFor(t, "the session to end", func() bool {
		p, pErr := e.db.GetRun(t.Context(), parent.ID)
		return pErr == nil && p.Status.Terminal()
	})
	if got := vms.guest.made()[calls:]; len(got) != 0 {
		t.Fatalf("guest calls of an end whose VM did not boot = %v, want none", got)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
		t.Fatalf("slot after the session's end = %+v, want removed", slot)
	}
	for {
		note := waitTimelineEvent(t, sub, child.ID, events.TimelineNote).Payload.(events.TimelinePayload).Message
		if strings.Contains(note, "could not boot") && strings.Contains(note, string(parent.ID)) {
			break
		}
	}
}
