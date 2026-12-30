package scheduler

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func (e *testEnv) holds(run domain.RunID) (helpers, held int) {
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	entry := e.sched.runs[run]
	return len(entry.helpers), entry.helperHolds
}

// From the moment a launch is let go of the lock its placement was decided
// under, and before its helper has a place, its session refuses what would
// move or rebuild the VM.
func TestASessionKeepsItsVMWhileALaunchHoldsAPlaceBesideIt(t *testing.T) {
	t.Parallel()
	e, _, _ := newHelperEnv(t)
	e.sched.UseSubscriptionServices(SubscriptionServices{})
	parent := e.launchACP(t, "lead the work")
	var switched, built error
	var moved string
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{
		HelperHost: parent.ID,
		Admitted: func() {
			e.sched.mu.Lock()
			entry := e.sched.runs[parent.ID]
			switched = e.sched.switchableLocked(entry, domain.LaunchTUI)
			e.sched.mu.Unlock()
			_, moved = e.sched.tryMove(t.Context(), entry, accountMove{actor: e.member.ID})
			e.sched.mu.Lock()
			built = e.sched.buildLocked(t.Context(), entry)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	const shared = "shares its VM with a subsession"
	if switched == nil || !strings.Contains(switched.Error(), shared) || !strings.Contains(moved, shared) || built == nil || !strings.Contains(built.Error(), shared) {
		t.Fatalf("before the helper had its place: switch = %v, move = %q, new sandbox = %v; want each refused for the shared VM", switched, moved, built)
	}
	if helpers, held := e.holds(parent.ID); helpers != 1 || held != 0 {
		t.Fatalf("after the start the session has %d helpers and %d held places, want 1 and 0", helpers, held)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperPlaced {
		t.Fatalf("slot = %s, want placed", slot.State)
	}
}

// A session a move or a mode switch has claimed takes no helper: the
// subsession gets a VM of its own, through the launch's own admission.
func TestALaunchBesideAClaimedSessionTakesAVMOfItsOwn(t *testing.T) {
	t.Parallel()
	for name, claim := range map[string]func(*supervised){
		"a move":          func(e *supervised) { e.finalizing, e.moving = true, true },
		"an account swap": func(e *supervised) { e.accountSwap = &accountSwap{} },
		"a replacement":   func(e *supervised) { e.replacing = true },
		"a mode switch":   func(e *supervised) { e.switching = domain.LaunchTUI },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, rt, _ := newHelperEnv(t)
			parent := e.launchACP(t, "lead the work")
			e.sched.mu.Lock()
			claim(e.sched.runs[parent.ID])
			e.sched.mu.Unlock()
			child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
			if err != nil {
				t.Fatal(err)
			}
			if _, slotErr := e.sched.cfg.HelperSlots.GetHelperSlot(t.Context(), child.ID); !errors.Is(slotErr, store.ErrNotFound) {
				t.Fatalf("the subsession's place = %v, want none", slotErr)
			}
			rt.fakeRuntime.mu.Lock()
			sandboxes := rt.seq
			rt.fakeRuntime.mu.Unlock()
			if helpers, held := e.holds(parent.ID); sandboxes != 2 || helpers != 0 || held != 0 {
				t.Fatalf("%d sandboxes, %d helpers and %d held places; want a sandbox of the subsession's own and nothing held", sandboxes, helpers, held)
			}
		})
	}
}

// Two launches for a VM's last place: the first holds it, and the second
// takes a VM of its own instead of failing where the row is written.
func TestTheSecondLaunchForAVMsLastPlaceTakesAVMOfItsOwn(t *testing.T) {
	t.Parallel()
	e, rt, _ := newHelperEnv(t)
	e.sched.cfg.HelperRoom = 1
	parent := e.launchACP(t, "lead the work")
	var second *domain.Run
	var secondErr error
	first, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{
		HelperHost: parent.ID,
		Admitted: func() {
			second, secondErr = e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong too", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
		},
	})
	if err != nil || secondErr != nil {
		t.Fatalf("launches = %v and %v, want both started", err, secondErr)
	}
	if slot := e.slot(t, first.ID); slot.State != store.HelperPlaced {
		t.Fatalf("the first launch's slot = %s, want placed", slot.State)
	}
	if _, slotErr := e.sched.cfg.HelperSlots.GetHelperSlot(t.Context(), second.ID); !errors.Is(slotErr, store.ErrNotFound) {
		t.Fatalf("the second launch's place = %v, want none", slotErr)
	}
	rt.fakeRuntime.mu.Lock()
	sandboxes := rt.seq
	rt.fakeRuntime.mu.Unlock()
	if sandboxes != 2 {
		t.Fatalf("%d sandboxes, want the session's and the second subsession's", sandboxes)
	}
}

// A session that changed what a helper shares with it between the
// launch's decision and the place sends the subsession to its own VM.
func TestALaunchBesideASessionThatChangedLoginTakesNoPlace(t *testing.T) {
	t.Parallel()
	e, rt, vms := newHelperEnv(t)
	parent := e.launchACP(t, "lead the work")
	if _, err := e.db.SetRunAccount(t.Context(), parent.ID, domain.Account{Member: e.member.ID, Login: "another"}, false, "", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	if rt.byName(string(child.ID)) == nil {
		t.Fatal("child did not get its own sandbox")
	}
	if got := vms.guest.made(); len(got) != 0 {
		t.Fatalf("guest calls = %v, want none", got)
	}
	if helpers, held := e.holds(parent.ID); helpers != 0 || held != 0 {
		t.Fatalf("the session has %d helpers and %d held places after the launch, want none", helpers, held)
	}
}

// The end of a session that begins while a helper is being started beside
// it waits for that start, and then ends the helper it made: it neither
// frees the place under the start nor leaves a helper on a freed place.
func TestASessionsEndWaitsForAHelperThatIsStarting(t *testing.T) {
	t.Parallel()
	e, _, vms := newHelperEnv(t)
	parent := e.launchACP(t, "lead the work")
	killed := make(chan error, 1)
	vms.guest.mu.Lock()
	vms.guest.fail = func(call string, _ int) error {
		if call == "start" {
			go func() { killed <- e.sched.Kill(t.Context(), parent.ID, e.member.ID) }()
			// Long enough for the end to reach the helper's place.
			time.Sleep(500 * time.Millisecond)
		}
		return nil
	}
	vms.guest.mu.Unlock()
	// The launch may fail or succeed: its session ends under it.
	_, _ = e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err := <-killed; err != nil {
		t.Fatal(err)
	}
	calls := vms.guest.made()
	start, cut, quiesce := slices.Index(calls, "start"), slices.IndexFunc(calls, func(c string) bool { return strings.HasPrefix(c, "cut ") }), slices.Index(calls, "quiesce")
	if start != 0 || cut != 1 || quiesce < cut || !slices.Contains(calls, "remove") {
		t.Fatalf("guest calls = %v, want the start finished before the end's quiesce, and the helper removed", calls)
	}
	slots, err := e.sched.cfg.HelperSlots.LiveHelperSlots(t.Context())
	if err != nil || len(slots) != 0 {
		t.Fatalf("live places after the session's end = %v, %v; want none", slots, err)
	}
	if got, getErr := e.db.GetRun(t.Context(), parent.ID); getErr != nil || !got.Status.Terminal() {
		t.Fatalf("session = %+v, %v; want ended", got, getErr)
	}
}
