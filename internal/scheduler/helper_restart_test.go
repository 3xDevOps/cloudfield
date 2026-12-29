package scheduler

import (
	"errors"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// leftHelper starts a session and a subsession beside it and restarts the
// server over what a server from before helpers were taken up again left:
// the subsession ended as interrupted, with no record, and its place
// `ending` until its session ends. The next server runs with change made
// to its configuration.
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
	left, err := e.db.GetRun(t.Context(), child.ID)
	if err != nil {
		t.Fatal(err)
	}
	left.Status, left.Reason = domain.RunInterrupted, "server restarted"
	if err = e.db.UpdateRun(t.Context(), left); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(e.sched.sidecarPath(child.ID)); err != nil {
		t.Fatal(err)
	}
	if err = e.cfg.HelperSlots.MoveHelperSlot(t.Context(), child.ID, e.slot(t, child.ID).Incarnation, store.HelperEnding, time.Now().UTC(), store.HelperPlaced); err != nil {
		t.Fatal(err)
	}
	if change != nil {
		change(&e.cfg)
	}
	next = e.startNextACP(t)
	return e, next, rt, vms, parent, child
}

// A place a restart left beside a session still counts: the session's VM
// is not moved or rebuilt while the guest holds the subsession's tree.
func TestASessionKeepsItsVMForASubsessionARestartLeft(t *testing.T) {
	t.Parallel()
	e, next, rt, _, parent, _ := leftHelper(t, nil)
	next.UseSubscriptionServices(SubscriptionServices{})
	next.mu.Lock()
	entry := next.runs[parent.ID]
	switched := next.switchableLocked(entry, domain.LaunchTUI)
	// buildLocked returns with the lock released.
	built := next.buildLocked(t.Context(), entry)
	if !errors.Is(switched, ErrInvalidTransition) || !strings.Contains(switched.Error(), "shares its VM with a subsession, so it cannot switch modes") {
		t.Errorf("switch: %v, want the refusal that names the subsession", switched)
	}
	if !errors.Is(built, ErrInvalidTransition) || !strings.Contains(built.Error(), "shares its VM with a subsession, so it cannot start a new sandbox") {
		t.Errorf("build: %v, want the refusal that names the subsession", built)
	}
	outcome, reason := next.tryMove(t.Context(), entry, accountMove{actor: e.member.ID})
	if outcome != usageStopped || !strings.Contains(reason, "shares its VM with a subsession, so it cannot change account") {
		t.Errorf("move = %v, %q; want the refusal that names the subsession", outcome, reason)
	}
	rt.fakeRuntime.mu.Lock()
	created := rt.seq
	rt.fakeRuntime.mu.Unlock()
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
	rt.fakeRuntime.mu.Lock()
	sandboxes := rt.seq
	rt.fakeRuntime.mu.Unlock()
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
	rt.fakeRuntime.mu.Lock()
	created := rt.seq
	rt.fakeRuntime.mu.Unlock()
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
	rt.fakeRuntime.mu.Lock()
	rt.destroyHook = func(runtime.ID) { destroyed.Add(1) }
	rt.fakeRuntime.mu.Unlock()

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
// not finish takes the session up first, ends the place in the guest once,
// though the subsession's own end and the end of the unfinished start both
// set out to, and the session is held for no subsession afterwards.
func TestARestartEndsAnUnfinishedStartOnceItsSessionIsTakenUp(t *testing.T) {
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
	next := e.startNextACP(t)
	waitFor(t, "the place of the unfinished start to be ended and the subsession's end", func() bool {
		next.mu.Lock()
		supervised := next.runs[child.ID] != nil
		next.mu.Unlock()
		return !supervised && e.slot(t, child.ID).State == store.HelperRemoved
	})
	if got := vms.guest.made()[calls:]; countOf(got, "quiesce") != 1 || countOf(got, "remove") != 1 {
		t.Fatalf("guest calls after the restart = %v, want the helper ended in the guest once", got)
	}
	next.mu.Lock()
	refusal := next.runs[parent.ID].sharedVMRefusalLocked("switch modes")
	next.mu.Unlock()
	if refusal != "" {
		t.Fatalf("the session is still held for the subsession that never started: %s", refusal)
	}
}

// The end of a place whose start did not finish holds the lifecycle lock
// of its subsession where the server supervises it, the lock the
// subsession's own end holds, so the two do not end the place at once.
func TestALeftStartIsEndedUnderItsSubsessionsLock(t *testing.T) {
	t.Parallel()
	e, _, vms := newHelperEnv(t)
	parent := e.launchACP(t, "lead the work")
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, child.ID)
	waitItems(t, e.sched, child.ID, "the subsession's turn", turnEnded("end_turn", 1))
	if err = e.cfg.HelperSlots.MoveHelperSlot(t.Context(), child.ID, e.slot(t, child.ID).Incarnation, store.HelperStarting, time.Now().UTC(), store.HelperPlaced); err != nil {
		t.Fatal(err)
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[child.ID]
	e.sched.mu.Unlock()
	var probed, held bool
	vms.guest.mu.Lock()
	vms.guest.fail = func(call string, _ int) error {
		if call == "quiesce" && !probed {
			probed = true
			if held = !entry.lifecycleMu.TryLock(); !held {
				entry.lifecycleMu.Unlock()
			}
		}
		return nil
	}
	vms.guest.mu.Unlock()
	e.sched.endLeftStarts(t.Context(), []*store.HelperSlot{e.slot(t, child.ID)})
	if !probed || !held {
		t.Fatalf("quiesce asked = %v, subsession's lifecycle lock held then = %v; want the place ended under that lock", probed, held)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
		t.Fatalf("slot = %+v, want removed", slot)
	}
}

// A place whose start did not finish is ended from its row, whatever
// became of its run: here an earlier server ended the run as interrupted,
// removed its record and stopped before it ended the place. The next one
// ends the place with the guest asked, and the session is held for no
// subsession afterwards.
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

	left, err := e.db.GetRun(t.Context(), child.ID)
	if err != nil {
		t.Fatal(err)
	}
	left.Status, left.Reason = domain.RunInterrupted, "server restarted"
	if err = e.db.UpdateRun(t.Context(), left); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(e.sched.sidecarPath(child.ID)); err != nil {
		t.Fatal(err)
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
	// The end records the removal before it drops the parent's VM hold.
	timeout := time.After(waitTimeout)
	next.drainOne(t.Context())
	var done <-chan struct{}
	next.mu.Lock()
	if child := next.runs[slots[0].Run]; child != nil {
		done = child.endDone
	}
	next.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-timeout:
			t.Fatal("timed out waiting for the failed start's end")
		}
	}
	if slot := e.slot(t, slots[0].Run); slot.State != store.HelperRemoved {
		t.Fatalf("slot after the restart = %s, want removed", slot.State)
	}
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

// A server that stopped after a subsession's report was recorded and
// before its work was published leaves the publish to the next server.
func TestARestartPublishesAReportTheLastServerDidNotPublish(t *testing.T) {
	t.Parallel()
	e, rt, vms, parent, child := withHelper(t)
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
	vms.guest.mu.Unlock()
	entry := e.entry(child.ID)
	if err := entry.lockLifecycle(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.FinishReported(t.Context(), child.ID, "report-1", domain.RunCompleted, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	entry.lifecycleMu.Unlock()
	if got := e.helperPublished(); len(got) != 0 {
		t.Fatalf("the server that stopped published %v, want nothing", got)
	}
	commits := commitsIn(rt)

	e.startNextACP(t)
	want := string(child.ID) + " from " + string(parent.ID) + " at 0a1b2c3"
	waitFor(t, "the next server to publish the report's work", func() bool { return slices.Equal(e.helperPublished(), []string{want}) })
	if got := commits(); len(got) != 1 || !strings.HasPrefix(got[0], completedCommitPrefix) {
		t.Fatalf("commits in the subsession's tree = %q, want one for a completed report", got)
	}
}

// A guest that answers no lookup does not hold a server's start: the
// subsession beside its session ends as interrupted, by an end that waits
// to try again, and no lookup is made without a limit.
func TestARestartDoesNotWaitOnAGuestThatDoesNotAnswer(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	vms.silent.Store(true)
	vms.unbounded.Store(0)
	next := e.beginNextACP(t)
	select {
	case <-next.RecoveryReady():
	case <-time.After(waitTimeout):
		t.Fatal("the server's start waits on a guest that does not answer")
	}
	waitFor(t, "the subsession's end to wait for its next try", func() bool {
		next.mu.Lock()
		defer next.mu.Unlock()
		entry := next.runs[child.ID]
		return entry != nil && entry.end != nil && !entry.end.RetryAt.IsZero()
	})
	if n := vms.unbounded.Load(); n != 0 {
		t.Errorf("%d lookups of the guest had no limit", n)
	}
	if slot := e.slot(t, child.ID); slot.State == store.HelperRemoved {
		t.Fatal("the place of a subsession whose guest did not answer was closed")
	}
	if got, err := e.db.GetRun(t.Context(), parent.ID); err != nil || got.Status.Terminal() {
		t.Fatalf("session after the restart = %+v, %v; want it open", got, err)
	}
}

// A report's publish does not wait without a limit on a guest that answers
// no lookup: the subsession is told its work was not published.
func TestAReportsPublishDoesNotWaitOnAGuestThatDoesNotAnswer(t *testing.T) {
	t.Parallel()
	e, _, vms, _, child := withHelper(t)
	vms.silent.Store(true)
	vms.unbounded.Store(0)
	sub := e.subscribe(t)
	if err := e.sched.FinishReported(t.Context(), child.ID, "report-1", domain.RunCompleted, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	note := waitTimelineEvent(t, sub, child.ID, events.TimelineNote).Payload.(events.TimelinePayload).Message
	if !strings.Contains(note, "not published") {
		t.Fatalf("note on the subsession = %q, want one that says its work was not published", note)
	}
	if n := vms.unbounded.Load(); n != 0 {
		t.Errorf("%d lookups of the guest had no limit", n)
	}
}

// A placed subsession whose record the starting server cannot read is not
// an unfinished start: its place and tree stay for its session's end,
// which saves its work, and nothing of it is left behind.
func TestARestartLeavesAPlacedSubsessionWhoseRecordCannotBeRead(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.sched.sidecarPath(child.ID), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	tree := string(child.ID)
	vms.guest.mu.Lock()
	vms.guest.fail = func(call string, _ int) error {
		if call == "park "+tree {
			return status.Error(codes.FailedPrecondition, "park tree: the tree has uncommitted files")
		}
		return nil
	}
	vms.guest.mu.Unlock()
	calls := len(vms.guest.made())

	next := e.startNextACP(t)
	waitFor(t, "the subsession to end as interrupted", func() bool {
		got, err := e.db.GetRun(t.Context(), child.ID)
		return err == nil && got.Status == domain.RunInterrupted
	})
	if got := vms.guest.made()[calls:]; !slices.Equal(got, []string{"quiesce"}) {
		t.Fatalf("guest calls of the restart = %v, want the helper held still and nothing else", got)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperPlaced {
		t.Fatalf("slot after the restart = %s, want placed", slot.State)
	}
	_ = next.Kill(t.Context(), parent.ID, e.member.ID)
	if got := vms.guest.made()[calls:]; slices.Contains(got, "park-discard "+tree) || !slices.Contains(got, "park "+tree) {
		t.Fatalf("guest calls up to the session's end = %v, want a park that leaves nothing behind", got)
	}
}

// A restart that finds the place of a subsession and no record of it or of
// its session ends both runs with no end pending. Where the runtime knows
// no VM of the session any more, the place is closed then, with a note on
// the subsession, and the subsession can be opened again. Where it still
// knows one, or cannot say, the place stays for the session's end, which
// the same start takes up.
func TestARestartClosesThePlaceOfASubsessionWhoseSessionEndedWithNoRecord(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ gone, unknown bool }{
		"the session's VM is gone":                 {gone: true},
		"the runtime still knows the session's VM": {},
		"the runtime does not say":                 {unknown: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			gone := tc.gone
			e, rt, vms, parent, child := withHelper(t)
			sub := e.subscribe(t)
			if err := e.sched.Close(); err != nil {
				t.Fatal(err)
			}
			for _, run := range []domain.RunID{parent.ID, child.ID} {
				if err := os.Remove(e.sched.sidecarPath(run)); err != nil {
					t.Fatal(err)
				}
			}
			var down atomic.Bool
			down.Store(true)
			vms.down = func(domain.RunID) bool { return down.Load() }
			if gone {
				id, err := rt.FindByCreationKey(t.Context(), string(parent.ID))
				if err == nil {
					err = rt.Destroy(t.Context(), id)
				}
				if err != nil {
					t.Fatal(err)
				}
			}

			if tc.unknown {
				// Recovery finds the VM and ends the session; the lookups
				// after that fail.
				rt.fakeRuntime.mu.Lock()
				rt.findFails = func(key string) bool {
					host, err := e.db.GetRun(t.Context(), domain.RunID(key))
					return err == nil && host.Status.Terminal()
				}
				rt.fakeRuntime.mu.Unlock()
			}

			next := e.startNextACP(t)
			for _, run := range []domain.RunID{parent.ID, child.ID} {
				if got, err := e.db.GetRun(t.Context(), run); err != nil || !got.Status.Terminal() {
					t.Fatalf("run %s after the restart = %+v, %v; want it ended", run, got, err)
				}
			}
			next.mu.Lock()
			err := next.placeBesideLocked(t.Context(), child.ID)
			next.mu.Unlock()
			if !gone {
				if slot := e.slot(t, child.ID); slot.State != store.HelperPlaced || err == nil {
					t.Fatalf("slot after the restart = %s, opening the subsession again = %v; want the place kept and the opening refused", slot.State, err)
				}
				if tc.unknown {
					return
				}
				// The same start took up the ended session's end, which ends
				// the helper beside it once the VM answers.
				down.Store(false)
				waitFor(t, "the session's end to close the place", func() bool {
					next.mu.Lock()
					entry := next.runs[parent.ID]
					next.mu.Unlock()
					if entry != nil {
						next.updateEnd(entry, func(i *endIntent) { i.RetryAt = time.Time{} })
						next.mu.Lock()
						done := next.goEndLocked(entry)
						next.mu.Unlock()
						if done != nil {
							<-done
						}
					}
					return e.slot(t, child.ID).State == store.HelperRemoved
				})
				if _, err = rt.FindByCreationKey(t.Context(), string(parent.ID)); !errors.Is(err, runtime.ErrNotFound) {
					t.Fatalf("the session's VM after its end: %v, want it removed", err)
				}
				return
			}
			if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved || err != nil {
				t.Fatalf("slot after the restart = %s, opening the subsession again = %v; want the place removed and the opening allowed", slot.State, err)
			}
			for limit := time.After(5 * time.Second); ; {
				select {
				case ev := <-sub.Events():
					tl, ok := ev.Payload.(events.TimelinePayload)
					if !ok || ev.RunID != child.ID || tl.Kind != events.TimelineNote || !strings.Contains(tl.Message, "had no sandbox any more") {
						continue
					}
				case <-limit:
					t.Fatal("no note on the subsession says its work went with the sandbox")
				}
				break
			}
		})
	}
}

// The end of a subsession that waited to try again when the server stopped
// is known to the next server as the end of the helper beside its session:
// that session's end ends the helper and makes the waiting end due.
func TestASessionsEndMakesDueASubsessionsEndTheLastServerLeft(t *testing.T) {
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
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}

	next := e.startNextACP(t)
	next.mu.Lock()
	entry := next.runs[child.ID]
	waits := entry != nil && entry.end != nil && entry.end.RetryAt.After(time.Now())
	next.mu.Unlock()
	if !waits {
		t.Fatal("the next server did not take over the subsession's end as one that waits")
	}
	if err := next.Kill(t.Context(), parent.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the subsession to end after its session's end", func() bool {
		next.drainOne(t.Context())
		got, err := e.db.GetRun(t.Context(), child.ID)
		return err == nil && got.Status.Terminal()
	})
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
		t.Fatalf("slot after the session's end = %s, want removed", slot.State)
	}
}

// A subsession is taken up after its session, however long that session's
// take-up takes.
func TestARestartTakesUpASubsessionAfterItsSlowSession(t *testing.T) {
	t.Parallel()
	e, _, _, parent, child := withHelper(t)
	cid := e.entry(parent.ID).containerID
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	e.rt.mu.Lock()
	e.rt.inspectHook = func(id runtime.ID) {
		if id == cid {
			time.Sleep(300 * time.Millisecond)
		}
	}
	e.rt.mu.Unlock()
	next := e.startNextACP(t)
	waitFor(t, "the subsession's agent to be reached again", func() bool { return next.acp.session(child.ID) != nil })
	if got, err := e.db.GetRun(t.Context(), child.ID); err != nil || got.Status.Terminal() {
		t.Fatalf("subsession after the restart = %+v, %v; want it open", got, err)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperPlaced {
		t.Fatalf("slot after the restart = %s, want placed", slot.State)
	}
}
