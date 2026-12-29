package scheduler

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// newHelperVMEnv is newHelperEnv over session VMs whose checkouts are in
// them: a VM that does not run answers no helper call until an end boots
// it.
func newHelperVMEnv(t *testing.T, opts ...func(*Config)) (*testEnv, *checkoutVMs, *fakeHelperVMs) {
	t.Helper()
	vms := &fakeHelperVMs{guest: &fakeHelperGuest{}, mains: map[runtime.ID]runtime.ExecSpec{}}
	e, vr, _, _ := newVMEnv(t, func(cfg *Config) {
		cfg.Helpers, cfg.PlaceHelpers, cfg.HelperRoom = vms, true, 4
		cfg.HelperSlots = cfg.Store.(storetest.Unscoped).DB
		for _, opt := range opts {
			opt(cfg)
		}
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

// A server that starts over a session whose VM stopped with a subsession
// beside it ends both as interrupted through the end that boots the VM:
// the helper's work is parked before the VM, and the guest's record of the
// helper with it, is removed.
func TestAServerRestartBootsAStoppedVMToEndItsSubsession(t *testing.T) {
	t.Parallel()
	e, vr, vms := newHelperVMEnv(t)
	parent := e.launchACP(t, "lead the work")
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, child.ID)
	if err = e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	calls, boots := len(vms.guest.made()), vr.boots.Load()
	stopVM(t, e, vr, parent.ID)

	next := e.startNextACP(t)
	next.drainOne(t.Context())
	waitFor(t, "the session and its subsession to end as interrupted", func() bool {
		next.drainOne(t.Context())
		p, pErr := e.db.GetRun(t.Context(), parent.ID)
		c, cErr := e.db.GetRun(t.Context(), child.ID)
		return pErr == nil && cErr == nil && p.Status == domain.RunInterrupted && c.Status == domain.RunInterrupted
	})
	if got, getErr := e.db.GetRun(t.Context(), parent.ID); getErr != nil || !strings.Contains(got.Reason, "server restarted: container exited 255") {
		t.Fatalf("session after the restart = %+v, %v; want the reason a lost sandbox gets", got, getErr)
	}
	if got := vr.boots.Load() - boots; got == 0 {
		t.Fatal("the session's VM was not booted for its end")
	}
	if got, want := vms.guest.made(), []string{"quiesce", "park " + string(child.ID), "copy", "remove"}; !slices.Equal(got[calls:], want) {
		t.Fatalf("guest calls after the restart = %v, want the end's %v", got[calls:], want)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
		t.Fatalf("slot after the restart = %+v, want removed", slot)
	}
}

// A session's end that waits to try again, and whose VM stops meanwhile,
// finds on its next try that the VM stopped and boots it to end the
// subsession beside it. So does the end of a session a person had paused,
// which pauses its sandbox again for the wait.
func TestAWaitingEndWhoseVMStoppedBootsItOnItsNextTry(t *testing.T) {
	t.Parallel()
	for _, paused := range []bool{false, true} {
		t.Run(fmt.Sprintf("paused=%v", paused), func(t *testing.T) {
			t.Parallel()
			waitingEndBootsAStoppedVM(t, paused)
		})
	}
}

func waitingEndBootsAStoppedVM(t *testing.T, paused bool) {
	e, vr, vms := newHelperVMEnv(t)
	parent := e.launchACP(t, "lead the work")
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, child.ID)
	if paused {
		if err = e.sched.Pause(t.Context(), parent.ID, e.member.ID); err != nil {
			t.Fatal(err)
		}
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
	_ = e.sched.Kill(t.Context(), parent.ID, e.member.ID)
	e.sched.mu.Lock()
	entry := e.sched.runs[parent.ID]
	e.sched.mu.Unlock()
	if entry == nil || entry.end == nil || entry.end.Unsaved != 1 {
		t.Fatalf("the session's end = %+v, want one that waits for its next try", entry)
	}
	boots := vr.boots.Load()

	stopVM(t, e, vr, parent.ID)
	e.sched.updateEnd(entry, func(i *endIntent) { i.RetryAt = time.Time{} })
	e.sched.mu.Lock()
	done := e.sched.goEndLocked(entry)
	e.sched.mu.Unlock()
	<-done
	if got := vr.boots.Load() - boots; got == 0 {
		t.Fatal("the session's VM was not booted for its end")
	}
	if got, want := vms.guest.made(), []string{"park " + tree, "copy", "remove"}; !slices.Equal(got[len(got)-len(want):], want) {
		t.Fatalf("guest calls = %v, want the end in the booted VM to finish with %v", got, want)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
		t.Fatalf("slot after the session's end = %+v, want removed", slot)
	}
	if p, pErr := e.db.GetRun(t.Context(), parent.ID); pErr != nil || !p.Status.Terminal() {
		t.Fatalf("session = %+v, %v; want ended", p, pErr)
	}
}
