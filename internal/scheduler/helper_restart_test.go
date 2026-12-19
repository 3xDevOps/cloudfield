package scheduler

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// leftHelper starts a session and a subsession beside it, restarts the
// server and waits for the subsession to end as interrupted. Its place
// stays until its session ends. The next server runs with change made to
// its configuration.
func leftHelper(t *testing.T, change func(*Config)) (e *testEnv, next *Scheduler, rt *acpRuntime, vms *fakeHelperVMs, parent, child *domain.Run) {
	t.Helper()
	e, rt, vms = newHelperEnv(t)
	parent = e.launchACP(t, "lead the work")
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, child.ID)
	if err = e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	if change != nil {
		change(&e.cfg)
	}
	next = e.startNextACP(t)
	waitFor(t, "the subsession to end as interrupted", func() bool {
		got, getErr := e.db.GetRun(t.Context(), child.ID)
		return getErr == nil && got.Status == domain.RunInterrupted
	})
	return e, next, rt, vms, parent, child
}

// A place a restart left beside a session still counts: the session's VM
// is not moved or rebuilt while the guest holds the subsession's tree.
func TestASessionKeepsItsVMForASubsessionARestartLeft(t *testing.T) {
	t.Parallel()
	e, next, rt, _, parent, _ := leftHelper(t, nil)
	next.mu.Lock()
	entry := next.runs[parent.ID]
	switched := next.switchableLocked(entry, domain.LaunchTUI)
	next.mu.Unlock()
	next.mu.Lock()
	// buildLocked returns with the lock released.
	built := next.buildLocked(t.Context(), entry)
	if !errors.Is(switched, ErrInvalidTransition) || !strings.Contains(switched.Error(), "shares its VM with a subsession, so it cannot switch modes") {
		t.Errorf("switch: %v, want the refusal that names the subsession", switched)
	}
	if !errors.Is(built, ErrInvalidTransition) || !strings.Contains(built.Error(), "shares its VM with a subsession, so it cannot start a new sandbox") {
		t.Errorf("build: %v, want the refusal that names the subsession", built)
	}
	outcome, reason := next.tryMove(t.Context(), entry, accountMove{actor: e.member.ID})
	if outcome != usageNoFallback || !strings.Contains(reason, "shares its VM with a subsession, so it cannot change account") {
		t.Errorf("move = %v, %q; want the refusal that names the subsession", outcome, reason)
	}
	rt.mu.Lock()
	created := rt.seq
	rt.mu.Unlock()
	if created != 1 {
		t.Fatalf("%d sandboxes were created, want the session's alone", created)
	}
}

// A server that places no new subsessions still ends the one an earlier
// server placed: its session's end parks its tree and removes it in the
// guest.
func TestASessionEndsItsSubsessionOnceNoNewOnesArePlaced(t *testing.T) {
	t.Parallel()
	e, next, _, vms, parent, child := leftHelper(t, func(cfg *Config) { cfg.PlaceHelpers = false })
	if err := next.Kill(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	tree := string(child.ID)
	if got, want := vms.guest.made(), []string{"quiesce", "park " + tree, "copy", "remove"}; len(got) < len(want) || !slices.Equal(got[len(got)-len(want):], want) {
		t.Fatalf("guest calls = %v, want the session's end to end with %v", got, want)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
		t.Fatalf("slot after the session's end = %s, want removed", slot.State)
	}
	if p, err := e.db.GetRun(t.Context(), parent.ID); err != nil || !p.Status.Terminal() {
		t.Fatalf("session after its end = %+v, %v; want ended", p, err)
	}
}

// A server that reaches no VM closes the place an earlier server's
// subsession took, so its session ends.
func TestASessionEndsOnAServerThatReachesNoVM(t *testing.T) {
	t.Parallel()
	e, next, _, vms, parent, child := leftHelper(t, func(cfg *Config) { cfg.Helpers, cfg.PlaceHelpers = nil, false })
	calls := len(vms.guest.made())
	if err := next.Kill(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if got := vms.guest.made()[calls:]; len(got) != 0 {
		t.Fatalf("guest calls = %v, want none", got)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
		t.Fatalf("slot after the session's end = %s, want removed", slot.State)
	}
	if p, err := e.db.GetRun(t.Context(), parent.ID); err != nil || !p.Status.Terminal() {
		t.Fatalf("session after its end = %+v, %v; want ended", p, err)
	}
}

// With placement off a subsession asked for beside its session takes a
// sandbox of its own.
func TestASubsessionTakesAVMOfItsOwnWhileNoneArePlaced(t *testing.T) {
	t.Parallel()
	e, rt, _ := newHelperEnv(t)
	e.sched.cfg.PlaceHelpers = false
	parent := e.launchACP(t, "lead the work")
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, slotErr := e.cfg.HelperSlots.GetHelperSlot(t.Context(), child.ID); !errors.Is(slotErr, store.ErrNotFound) {
		t.Fatalf("the subsession's place = %v, want none", slotErr)
	}
	rt.mu.Lock()
	sandboxes := rt.seq
	rt.mu.Unlock()
	if sandboxes != 2 {
		t.Fatalf("%d sandboxes, want one of the subsession's own", sandboxes)
	}
}

// A subsession a restart left is not opened again in a sandbox of its own
// while the guest of its session's VM holds its helper.
func TestASubsessionWithAPlaceBesideItsSessionIsNotOpenedAgain(t *testing.T) {
	t.Parallel()
	e, next, rt, _, parent, child := leftHelper(t, nil)
	var err error
	waitFor(t, "the restart to let go of the subsession", func() bool {
		_, err = next.ResumeSession(t.Context(), child.ID, e.member.ID, ResumeOptions{})
		return err == nil || !strings.Contains(err.Error(), "is still ending")
	})
	if want := "still has a place in the VM of session " + string(parent.ID) + ", which must end first: end that session, or delete this subsession"; !errors.Is(err, ErrInvalidTransition) || !strings.Contains(err.Error(), want) {
		t.Fatalf("resume: %v, want the refusal that says %q", err, want)
	}
	rt.mu.Lock()
	created := rt.seq
	rt.mu.Unlock()
	if slot := e.slot(t, child.ID); created != 1 || slot.State != store.HelperEnding {
		t.Fatalf("%d sandboxes and a place %s; want the session's sandbox alone and the place as the restart left it", created, slot.State)
	}
}

// Deleting a subsession a restart left ends its helper in the guest first,
// and its session is then free of it.
func TestDeletingASubsessionARestartLeftEndsItsHelper(t *testing.T) {
	t.Parallel()
	e, next, _, vms, parent, child := leftHelper(t, nil)
	calls := len(vms.guest.made())
	if err := next.DeleteRun(t.Context(), child.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if got, want := vms.guest.made()[calls:], []string{"quiesce", "park " + string(child.ID), "copy", "remove"}; !slices.Equal(got, want) {
		t.Fatalf("guest calls of the delete = %v, want %v", got, want)
	}
	if _, err := e.cfg.HelperSlots.GetHelperSlot(t.Context(), child.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the deleted subsession's place = %v, want none", err)
	}
	next.mu.Lock()
	refusal := next.runs[parent.ID].sharedVMRefusalLocked("switch modes")
	next.mu.Unlock()
	if refusal != "" {
		t.Fatalf("the session is still held for the deleted subsession: %s", refusal)
	}
}

// A delete that cannot end the helper in the guest is refused with the
// reason, and keeps the subsession and its place.
func TestASubsessionWhoseHelperCannotBeEndedIsNotDeleted(t *testing.T) {
	t.Parallel()
	e, next, _, vms, parent, child := leftHelper(t, nil)
	vms.guest.mu.Lock()
	vms.guest.fail = func(call string, _ int) error {
		if call == "remove" {
			return errors.New("guest: the helper's processes still run")
		}
		return nil
	}
	vms.guest.mu.Unlock()
	err := next.DeleteRun(t.Context(), child.ID, e.member.ID)
	if !errors.Is(err, ErrInvalidTransition) || !strings.Contains(err.Error(), "the helper's processes still run") || !strings.Contains(err.Error(), string(parent.ID)) {
		t.Fatalf("delete: %v, want the refusal with the guest's reason and the session", err)
	}
	if _, getErr := e.db.GetRun(t.Context(), child.ID); getErr != nil {
		t.Fatalf("the subsession after a refused delete: %v, want it kept", getErr)
	}
	if slot := e.slot(t, child.ID); slot.State == store.HelperRemoved {
		t.Fatal("the place was closed while the guest holds the helper")
	}
}

// A subsession whose start fails while the guest does not answer keeps its
// run supervised: its place is recorded as ending, and is ended on a later
// try as a helper's, never as a sandbox to destroy.
func TestAStartThatFailedOutOfTheGuestsReachEndsItsPlaceLater(t *testing.T) {
	t.Parallel()
	e, rt, vms := newHelperEnv(t)
	parent := e.launchACP(t, "lead the work")
	var unreachable atomic.Bool
	vms.down = func(domain.RunID) bool { return unreachable.Load() }
	vms.guest.fail = func(call string, _ int) error {
		if strings.HasPrefix(call, "cut ") {
			unreachable.Store(true)
			return errors.New("guest: the checkout has that branch at another commit")
		}
		return nil
	}
	_, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err == nil || !strings.Contains(err.Error(), "another commit") {
		t.Fatalf("launch = %v, want the guest's refusal", err)
	}
	slots, err := e.cfg.HelperSlots.LiveHelperSlots(t.Context())
	if err != nil || len(slots) != 1 || slots[0].State != store.HelperEnding {
		t.Fatalf("live slots = %+v, %v; want the place of the failed start, ending", slots, err)
	}
	child := slots[0].Run
	e.sched.mu.Lock()
	entry := e.sched.runs[child]
	pending := entry != nil && entry.destroyPending
	e.sched.mu.Unlock()
	if !pending {
		t.Fatal("the run of the failed start is not kept for its place to be ended")
	}
	var destroyed atomic.Int32
	rt.mu.Lock()
	rt.destroyHook = func(runtime.ID) { destroyed.Add(1) }
	rt.mu.Unlock()

	unreachable.Store(false)
	e.sched.sweepRetained(t.Context())
	if got := vms.guest.made(); got[len(got)-1] != "remove" {
		t.Fatalf("guest calls = %v, want the helper removed on the later try", got)
	}
	if slot := e.slot(t, child); slot.State != store.HelperRemoved {
		t.Fatalf("slot after the later try = %+v, want removed", slot)
	}
	e.sched.mu.Lock()
	kept := e.sched.runs[child] != nil
	e.sched.mu.Unlock()
	if helpers, held := e.holds(parent.ID); destroyed.Load() != 0 || kept || helpers != 0 || held != 0 {
		t.Fatalf("%d sandbox destroys, run kept = %v, %d helpers and %d held places; want the place ended and nothing left", destroyed.Load(), kept, helpers, held)
	}
}

// A server that starts over a subsession whose start beside a session did
// not finish, and takes that subsession up before its session, ends the
// place in the guest once the session is there, and the session is held
// for no subsession afterwards.
func TestARestartEndsAnUnfinishedStartOnceItsSessionIsTakenUp(t *testing.T) {
	t.Parallel()
	e, rt, vms := newHelperEnv(t)
	parent := e.launchACP(t, "lead the work")
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, child.ID)
	if err = e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	if err = e.cfg.HelperSlots.MoveHelperSlot(t.Context(), child.ID, e.slot(t, child.ID).Incarnation, store.HelperStarting, time.Now().UTC(), store.HelperPlaced); err != nil {
		t.Fatal(err)
	}
	calls := len(vms.guest.made())
	// The session is taken up only after the subsession was.
	rt.mu.Lock()
	rt.inspectHook = func(runtime.ID) {
		for range 500 {
			if got, getErr := e.db.GetRun(context.Background(), child.ID); getErr == nil && got.Status == domain.RunInterrupted {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	rt.mu.Unlock()
	next := e.startNextACP(t)
	waitFor(t, "the place of the unfinished start to be ended", func() bool {
		return e.slot(t, child.ID).State == store.HelperRemoved
	})
	if got := vms.guest.made(); len(got) == calls || got[len(got)-1] != "remove" {
		t.Fatalf("guest calls after the restart = %v, want the helper removed in the guest", got[calls:])
	}
	next.mu.Lock()
	refusal := next.runs[parent.ID].sharedVMRefusalLocked("switch modes")
	next.mu.Unlock()
	if refusal != "" {
		t.Fatalf("the session is still held for the subsession that never started: %s", refusal)
	}
}

// A server that stops twice in a row over a subsession whose start beside a
// session did not finish still ends the place. The first server after the
// stop ends the run as interrupted, removes its record and stops before it
// ends any place; the next one ends the place from its row, with the guest
// asked, and the session is held for no subsession afterwards.
func TestARestartEndsAnUnfinishedStartAnEarlierRestartLeft(t *testing.T) {
	t.Parallel()
	e, _, vms := newHelperEnv(t)
	parent := e.launchACP(t, "lead the work")
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, child.ID)
	if err = e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	if err = e.cfg.HelperSlots.MoveHelperSlot(t.Context(), child.ID, e.slot(t, child.ID).Incarnation, store.HelperStarting, time.Now().UTC(), store.HelperPlaced); err != nil {
		t.Fatal(err)
	}
	calls := len(vms.guest.made())

	first, err := New(e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	left, err := e.db.GetRun(t.Context(), child.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !first.leaveHelper(t.Context(), left, false) {
		t.Fatal("the subsession was not left as one beside a session")
	}
	if err = first.Close(); err != nil {
		t.Fatal(err)
	}
	if got, getErr := e.db.GetRun(t.Context(), child.ID); getErr != nil || got.Status != domain.RunInterrupted {
		t.Fatalf("subsession after the first restart = %+v, %v; want interrupted", got, getErr)
	}
	if _, statErr := os.Stat(e.sched.sidecarPath(child.ID)); !os.IsNotExist(statErr) {
		t.Fatalf("the subsession's record after the first restart: %v, want it removed", statErr)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperStarting || len(vms.guest.made()) != calls {
		t.Fatalf("slot = %+v and guest calls %v after the first restart; want the place not ended yet", slot, vms.guest.made()[calls:])
	}

	next := e.startNextACP(t)
	waitFor(t, "the place of the unfinished start to be ended", func() bool {
		return e.slot(t, child.ID).State == store.HelperRemoved
	})
	if got := vms.guest.made(); len(got) == calls || got[len(got)-1] != "remove" {
		t.Fatalf("guest calls after the second restart = %v, want the helper removed in the guest", got[calls:])
	}
	next.mu.Lock()
	entry := next.runs[parent.ID]
	shares := entry.sharesVMLocked()
	switched := next.switchableLocked(entry, domain.LaunchTUI)
	next.mu.Unlock()
	if shares || switched != nil && strings.Contains(switched.Error(), "shares its VM") {
		t.Fatalf("shares its VM = %v, switch: %v; want the session free to sleep and to switch modes", shares, switched)
	}
}

// A server that starts ends the place of a subsession whose start an
// earlier server could not undo.
func TestARestartEndsThePlaceOfAStartThatFailed(t *testing.T) {
	t.Parallel()
	e, _, vms := newHelperEnv(t)
	parent := e.launchACP(t, "lead the work")
	var unreachable atomic.Bool
	vms.down = func(domain.RunID) bool { return unreachable.Load() }
	vms.guest.fail = func(call string, _ int) error {
		if strings.HasPrefix(call, "cut ") {
			unreachable.Store(true)
			return errors.New("guest: the checkout has that branch at another commit")
		}
		return nil
	}
	if _, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID}); err == nil {
		t.Fatal("the launch succeeded")
	}
	slots, err := e.cfg.HelperSlots.LiveHelperSlots(t.Context())
	if err != nil || len(slots) != 1 {
		t.Fatalf("live slots = %+v, %v; want the place of the failed start", slots, err)
	}
	if err = e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	unreachable.Store(false)
	next := e.startNextACP(t)
	waitFor(t, "the place of the failed start to be ended", func() bool {
		return e.slot(t, slots[0].Run).State == store.HelperRemoved
	})
	if got := vms.guest.made(); got[len(got)-1] != "remove" {
		t.Fatalf("guest calls = %v, want the helper removed", got)
	}
	next.mu.Lock()
	refusal := next.runs[parent.ID].sharedVMRefusalLocked("switch modes")
	next.mu.Unlock()
	if refusal != "" {
		t.Fatalf("the session is still held for the subsession that never started: %s", refusal)
	}
}
