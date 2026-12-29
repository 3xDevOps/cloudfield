package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// parksCommit has the guest answer every park with a commit.
func parksCommit(vms *fakeHelperVMs) {
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
	vms.guest.mu.Unlock()
}

// A subsession beside its session leaves that session's VM before a
// handoff: its work is published, its tree removed and its place given
// back, and it stays open with no sandbox while its session runs on.
func TestAHandoffsMoveTakesASubsessionOutOfItsSessionsVM(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	recovered(e.sched)
	parksCommit(vms)
	before := len(vms.guest.made())

	if err := e.sched.MoveHelperOut(t.Context(), child.ID); err != nil {
		t.Fatalf("MoveHelperOut: %v", err)
	}
	tree := string(child.ID)
	want := []string{"quiesce", "park " + tree, "thaw", "quiesce", "park " + tree, "copy", "remove"}
	if got := vms.guest.made()[before:]; !slices.Equal(got, want) {
		t.Fatalf("guest calls of the move = %v, want %v", got, want)
	}
	published := tree + " from " + string(parent.ID) + " at 0a1b2c3"
	if got := e.helperPublished(); !slices.Equal(got, []string{published, published}) {
		t.Fatalf("published = %v, want the move's and the removal's", got)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved || slot.LeftBehind {
		t.Fatalf("slot after the move = %+v, want removed with nothing left behind", slot)
	}
	got, err := e.db.GetRun(t.Context(), child.ID)
	if err != nil || got.Status.Terminal() || got.SandboxReleasedAt == nil {
		t.Fatalf("subsession after the move = %+v, %v; want open with no sandbox", got, err)
	}
	if state := e.sched.Sandbox(child.ID); state.State != protocol.SandboxNone {
		t.Fatalf("sandbox of the subsession = %+v, want none", state)
	}
	e.sched.mu.Lock()
	host, entry := e.sched.runs[parent.ID], e.sched.runs[child.ID]
	shares, open, own := host.sharesVMLocked(), host.status.Live() && !host.endingLocked(), entry.helper == nil && entry.end == nil
	e.sched.mu.Unlock()
	if shares || !open || !own {
		t.Fatalf("after the move: session shares its VM %v, runs on %v, subsession a session of its own with no end %v", shares, open, own)
	}
	// A second handoff finds a session like any other.
	before = len(vms.guest.made())
	if err = e.sched.MoveHelperOut(t.Context(), child.ID); err != nil || len(vms.guest.made()) != before {
		t.Fatalf("a move of a subsession with no place = %v, guest calls %v; want nothing done", err, vms.guest.made()[before:])
	}
}

// A move whose park the guest refuses changes nothing: the subsession runs
// on beside its session, and the error says it was not handed off.
func TestAMoveThatCannotPublishLeavesTheSubsessionRunning(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	recovered(e.sched)
	tree := string(child.ID)
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
	vms.guest.fail = func(call string, _ int) error {
		if call == "park "+tree {
			return status.Error(codes.FailedPrecondition, "park tree: the tree holds 1 commits its branch does not")
		}
		return nil
	}
	vms.guest.mu.Unlock()
	before := len(vms.guest.made())

	err := e.sched.MoveHelperOut(t.Context(), child.ID)
	want := "subsession " + tree + " could not be moved out of the sandbox of session " + string(parent.ID) + ", so it was not handed off: "
	if err == nil || !strings.HasPrefix(err.Error(), want) || errors.Is(err, ErrHelperMoving) {
		t.Fatalf("MoveHelperOut = %v; want an error that starts %q", err, want)
	}
	if got, calls := vms.guest.made()[before:], []string{"quiesce", "park " + tree, "thaw"}; !slices.Equal(got, calls) {
		t.Fatalf("guest calls of the refused move = %v, want %v", got, calls)
	}
	e.sched.mu.Lock()
	entry := e.sched.runs[child.ID]
	left := entry.end == nil && !entry.finalizing && !entry.gone && entry.helper != nil
	e.sched.mu.Unlock()
	if slot := e.slot(t, child.ID); !left || slot.State != store.HelperPlaced {
		t.Fatalf("after the refused move: subsession as it was %v, slot %+v; want as it was and placed", left, slot)
	}
	if _, err = e.sched.Inject(t.Context(), child.ID, e.member.ID, domain.AgentPrompt{Text: "still there?"}, false, nil); err != nil {
		t.Fatalf("a prompt after the refused move: %v", err)
	}
	waitItems(t, e.sched, child.ID, "the turn after the refused move", turnEnded("end_turn", 2))
}

// A subsession or a session that an operator holds is not moved: the
// release would wait for the hold, so nothing is asked of the guest.
func TestAMoveLeavesWhatAnOperatorHolds(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	recovered(e.sched)
	parksCommit(vms)
	for _, held := range []domain.RunID{child.ID, parent.ID} {
		e.sched.mu.Lock()
		e.sched.operatorHolds[held] = store.RunHold{}
		e.sched.mu.Unlock()
		before := len(vms.guest.made())
		err := e.sched.MoveHelperOut(t.Context(), child.ID)
		if err == nil || !strings.Contains(err.Error(), "so it was not handed off") || len(vms.guest.made()) != before {
			t.Fatalf("a move with %s held = %v, guest calls %v; want it refused with none", held, err, vms.guest.made()[before:])
		}
		e.sched.mu.Lock()
		delete(e.sched.operatorHolds, held)
		e.sched.mu.Unlock()
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperPlaced {
		t.Fatalf("slot after the refused moves = %+v, want placed", slot)
	}
}

// A hold of the subsession or of its session, or a pause of the session,
// that lands while the move publishes refuses the move: no release is
// recorded and the subsession keeps its place.
func TestAMoveLeavesWhatIsHeldWhileItPublishes(t *testing.T) {
	t.Parallel()
	hold := func(e *testEnv, run domain.RunID) {
		e.sched.mu.Lock()
		e.sched.operatorHolds[run] = store.RunHold{}
		e.sched.mu.Unlock()
	}
	for name, c := range map[string]struct {
		lands func(t *testing.T, e *testEnv, parent, child domain.RunID)
		want  string
	}{
		"the subsession is held": {func(_ *testing.T, e *testEnv, _, child domain.RunID) { hold(e, child) }, "so it was not handed off: "},
		"the session is held":    {func(_ *testing.T, e *testEnv, parent, _ domain.RunID) { hold(e, parent) }, "so it was not handed off: that session is held"},
		"the session is paused": {func(t *testing.T, e *testEnv, parent, _ domain.RunID) {
			if err := e.sched.Pause(t.Context(), parent, e.member.ID); err != nil {
				t.Errorf("pause the session while the move publishes: %v", err)
			}
		}, "so it was not handed off: that session was paused or stopped running while the subsession's work was published"},
		// As when its VM's exit is seen and its end is not recorded yet.
		"the session's end is claimed": {func(_ *testing.T, e *testEnv, parent, _ domain.RunID) {
			e.sched.mu.Lock()
			e.sched.runs[parent].finalizing = true
			e.sched.mu.Unlock()
		}, "so it was not handed off: that session was paused or stopped running while the subsession's work was published"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, _, vms, parent, child := withHelper(t)
			recovered(e.sched)
			parksCommit(vms)
			e.git.mu.Lock()
			e.git.onHelperPublish = func(domain.RunID, domain.RunID) { c.lands(t, e, parent.ID, child.ID) }
			e.git.mu.Unlock()
			before := len(vms.guest.made())

			err := e.sched.MoveHelperOut(t.Context(), child.ID)
			if err == nil || !strings.Contains(err.Error(), c.want) || errors.Is(err, ErrHelperMoving) {
				t.Fatalf("the move = %v; want it refused with %q", err, c.want)
			}
			tree := string(child.ID)
			if got, calls := vms.guest.made()[before:], []string{"quiesce", "park " + tree, "thaw"}; !slices.Equal(got, calls) {
				t.Fatalf("guest calls of the refused move = %v, want %v", got, calls)
			}
			e.sched.mu.Lock()
			entry := e.sched.runs[child.ID]
			left := entry.end == nil && !entry.finalizing && !entry.gone && entry.helper != nil
			e.sched.runs[parent.ID].finalizing = false
			e.sched.mu.Unlock()
			if slot := e.slot(t, child.ID); !left || slot.State != store.HelperPlaced {
				t.Fatalf("after the refused move: subsession as it was %v, slot %+v; want as it was and placed", left, slot)
			}
		})
	}
}

// refusedClear refuses the next clearing of a recorded conversation once
// fail is set.
type refusedClear struct {
	store.Store
	fail atomic.Bool
}

func (s *refusedClear) SetRunAgentSession(ctx context.Context, id domain.RunID, session string) error {
	if session == "" && s.fail.CompareAndSwap(true, false) {
		return errors.New("store: the write was refused")
	}
	return s.Store.SetRunAgentSession(ctx, id, session)
}

// goneSlots reads no row once gone is set, as after the session a place
// was beside was deleted.
type goneSlots struct {
	store.HelperSlotStore
	gone atomic.Bool
}

func (g *goneSlots) GetHelperSlot(ctx context.Context, run domain.RunID) (*store.HelperSlot, error) {
	if g.gone.Load() {
		return nil, store.ErrNotFound
	}
	return g.HelperSlotStore.GetHelperSlot(ctx, run)
}

// unendedRelease moves a subsession out with a release that removes the
// tree and then fails to clear the conversation, and returns the answer of
// that move, which a later one repeats.
func unendedRelease(t *testing.T) (e *testEnv, vms *fakeHelperVMs, slots *goneSlots, parent, child *domain.Run, want string) {
	t.Helper()
	vms = &fakeHelperVMs{guest: &fakeHelperGuest{}, mains: map[runtime.ID]runtime.ExecSpec{}}
	clearing, slots := &refusedClear{}, &goneSlots{}
	e, rt := newACPEnv(t, func(cfg *Config) {
		cfg.Helpers, cfg.PlaceHelpers, cfg.HelperRoom = vms, true, 4
		slots.HelperSlotStore = cfg.Store.(storetest.Unscoped).DB
		cfg.HelperSlots = slots
		clearing.Store, cfg.Store = cfg.Store, clearing
	})
	vms.rt = rt.fakeRuntime
	recovered(e.sched)
	parent = e.launchACP(t, "lead the work")
	child, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, child.ID)
	waitItems(t, e.sched, child.ID, "the subsession's turn", turnEnded("end_turn", 1))
	parksCommit(vms)
	clearing.fail.Store(true)

	err = e.sched.MoveHelperOut(t.Context(), child.ID)
	e.sched.mu.Lock()
	if end := e.sched.runs[child.ID].end; end != nil && !end.RetryAt.IsZero() {
		want = "subsession " + string(child.ID) + " is not out of the sandbox of session " + string(parent.ID) + " yet: " + end.waitReason() +
			"; Cloudfield tries again from " + end.RetryAt.UTC().Format(time.RFC3339) + "; hand it off again once it is out"
	}
	e.sched.mu.Unlock()
	if !errors.Is(err, ErrHelperMoving) || err.Error() != want || want == "" {
		t.Fatalf("MoveHelperOut = %v; want %q, with the error of the try that did not end", err, want)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
		t.Fatalf("slot after the release that did not end = %+v, want removed", slot)
	}
	return e, vms, slots, parent, child, want
}

// A release that removed the tree and could not finish is not done: every
// later move says the subsession is not out yet, with the error and the
// time of the next try, and asks the guest for nothing, also once the row
// of the place is gone. The move answers with no error only once the
// release ended.
func TestAMoveWaitsForAReleaseThatRemovedTheTreeAndDidNotEnd(t *testing.T) {
	t.Parallel()
	e, vms, slots, parent, child, want := unendedRelease(t)
	before := len(vms.guest.made())
	err := e.sched.MoveHelperOut(t.Context(), child.ID)
	if err == nil || err.Error() != want || len(vms.guest.made()) != before {
		t.Fatalf("a second move = %v, guest calls %v; want %q and none", err, vms.guest.made()[before:], want)
	}
	slots.gone.Store(true)
	err = e.sched.MoveHelperOut(t.Context(), child.ID)
	slots.gone.Store(false)
	if err == nil || err.Error() != want || len(vms.guest.made()) != before {
		t.Fatalf("a move with no row of the place = %v, guest calls %v; want %q and none", err, vms.guest.made()[before:], want)
	}
	// A try made due, as a resume of the session makes it, has no time.
	e.sched.mu.Lock()
	entry := e.sched.runs[child.ID]
	waits := entry.end
	due := *waits
	due.RetryAt = time.Time{}
	entry.end = &due
	err = e.sched.moveWaitsLocked(entry)
	entry.end = waits
	e.sched.mu.Unlock()
	dueNow := "subsession " + string(child.ID) + " is not out of the sandbox of session " + string(parent.ID) + " yet: " + due.waitReason() +
		"; its next try is due now; hand it off again once it is out"
	if !errors.Is(err, ErrHelperMoving) || err.Error() != dueNow {
		t.Fatalf("the answer while the next try is due = %v; want %q", err, dueNow)
	}
	if end := e.endAgain(t, child.ID); end != nil {
		t.Fatalf("the release after its next try = %+v, want it done", end)
	}
	if err = e.sched.MoveHelperOut(t.Context(), child.ID); err != nil {
		t.Fatalf("a move once the release is done = %v; want nothing left to do", err)
	}
	e.sched.mu.Lock()
	own := entry.helper == nil && entry.end == nil
	e.sched.mu.Unlock()
	if !own {
		t.Fatal("the subsession still has a place beside its session or a release that waits")
	}
}

// A move asked of a server that has not taken up its sessions yet waits
// for that: the release the last server left is known before it answers.
func TestAMoveWaitsForTheServerToTakeUpItsSessions(t *testing.T) {
	t.Parallel()
	e, _, _, _, child, _ := unendedRelease(t)
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	next, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close() })
	answer := make(chan error, 1)
	go func() { answer <- next.MoveHelperOut(t.Context(), child.ID) }()
	select {
	case err = <-answer:
		t.Fatalf("a move before the server took up its sessions = %v; want it to wait", err)
	case <-time.After(200 * time.Millisecond):
	}
	startScheduler(t, next)
	if err = <-answer; !errors.Is(err, ErrHelperMoving) {
		t.Fatalf("the move once the sessions are taken up = %v; want the answer of a release that is not done", err)
	}
}

// A subsession that starts beside the session while another is moved out
// keeps its place: the move frees the place of the one it moves only.
func TestAMoveLeavesASubsessionThatStartsBesideTheSession(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	recovered(e.sched)
	parksCommit(vms)
	// The second subsession takes its place while the move publishes, so
	// the release that follows finds both beside the session.
	var other *domain.Run
	var first sync.Once
	e.git.mu.Lock()
	e.git.onHelperPublish = func(domain.RunID, domain.RunID) {
		first.Do(func() {
			var err error
			other, err = e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong too", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
			if err != nil {
				t.Errorf("the start beside the session during the move: %v", err)
				return
			}
			e.opened(t, other.ID)
			waitFor(t, "the second subsession's place", func() bool {
				slot, gerr := e.cfg.HelperSlots.GetHelperSlot(t.Context(), other.ID)
				return gerr == nil && slot.State == store.HelperPlaced
			})
		})
	}
	e.git.mu.Unlock()
	if err := e.sched.MoveHelperOut(t.Context(), child.ID); err != nil {
		t.Fatalf("MoveHelperOut: %v", err)
	}
	if other == nil {
		t.Fatal("the move published nothing, so no subsession started beside the session meanwhile")
	}
	if moved, stays := e.slot(t, child.ID), e.slot(t, other.ID); moved.State != store.HelperRemoved || stays.State != store.HelperPlaced || stays.Host != parent.ID {
		t.Fatalf("slots after the move = %+v and %+v; want the moved one removed and the other placed beside the session", moved, stays)
	}
	e.sched.mu.Lock()
	_, tracked := e.sched.runs[parent.ID].helpers[other.ID]
	_, moved := e.sched.runs[parent.ID].helpers[child.ID]
	e.sched.mu.Unlock()
	if !tracked || moved {
		t.Fatalf("the session counts the subsession that started beside it %v and the moved one %v; want only the first", tracked, moved)
	}
}

// A server that stops after a move and before the owner changed leaves an
// open session with no sandbox: the next server asks the guest for nothing
// when the handoff is made again.
func TestARestartAfterAMoveLeavesASessionWithNoPlace(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	recovered(e.sched)
	parksCommit(vms)
	if err := e.sched.MoveHelperOut(t.Context(), child.ID); err != nil {
		t.Fatalf("MoveHelperOut: %v", err)
	}
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	next := e.startNextACP(t)
	waitFor(t, "the subsession to be taken up", func() bool {
		next.mu.Lock()
		defer next.mu.Unlock()
		entry := next.runs[child.ID]
		return entry != nil && entry.gone && entry.helper == nil && next.runs[parent.ID] != nil
	})
	before := len(vms.guest.made())
	if err := next.MoveHelperOut(t.Context(), child.ID); err != nil || len(vms.guest.made()) != before {
		t.Fatalf("a move after the restart = %v, guest calls %v; want nothing done", err, vms.guest.made()[before:])
	}
	if got, err := e.db.GetRun(t.Context(), child.ID); err != nil || got.Status.Terminal() || got.MemberID != e.member.ID {
		t.Fatalf("subsession after the restart = %+v, %v; want open and its owner's", got, err)
	}
}

// A move whose release waits to publish says the subsession is still being
// moved. A server that stops then goes on with the release when it starts:
// the tree is removed once its commit is published, and the subsession
// stays open.
func TestARestartGoesOnWithAMoveItsPublishHeld(t *testing.T) {
	t.Parallel()
	e, _, vms, parent, child := withHelper(t)
	recovered(e.sched)
	tree := string(child.ID)
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "0a1b2c3"}
	quiesces := 0
	// The move's own publish goes through; the publish before the removal
	// fails.
	vms.guest.fail = func(call string, _ int) error {
		if call == "quiesce" {
			if quiesces++; quiesces == 2 {
				e.git.mu.Lock()
				e.git.helperPublishErr = errors.New("git: the workspace's repository refused the push")
				e.git.mu.Unlock()
			}
		}
		return nil
	}
	vms.guest.mu.Unlock()

	err := e.sched.MoveHelperOut(t.Context(), child.ID)
	e.sched.mu.Lock()
	var want string
	if end := e.sched.runs[child.ID].end; end != nil && !end.RetryAt.IsZero() {
		want = "subsession " + tree + " is not out of the sandbox of session " + string(parent.ID) + " yet: " + end.waitReason() +
			"; Cloudfield tries again from " + end.RetryAt.UTC().Format(time.RFC3339) + "; hand it off again once it is out"
	}
	e.sched.mu.Unlock()
	if !errors.Is(err, ErrHelperMoving) || err.Error() != want || want == "" {
		t.Fatalf("MoveHelperOut = %v; want %q, with the error of the try that did not end", err, want)
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperEnding || slot.LeftBehind {
		t.Fatalf("slot after the held release = %+v, want ending with nothing left behind", slot)
	}
	// A handoff made again at once publishes nothing a second time.
	before := len(vms.guest.made())
	if err = e.sched.MoveHelperOut(t.Context(), child.ID); err == nil || err.Error() != want || len(vms.guest.made()) != before {
		t.Fatalf("a second move before the next try = %v, guest calls %v; want %q and none", err, vms.guest.made()[before:], want)
	}
	if err = e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	before = len(vms.guest.made())
	// The next server's try parks again and publishes that commit before
	// it removes anything.
	vms.guest.mu.Lock()
	vms.guest.parked = guest.Parked{Head: "1b2c3d4"}
	vms.guest.mu.Unlock()
	var publishes atomic.Int32
	var removedFirst atomic.Bool
	e.git.mu.Lock()
	e.git.helperPublishErr = nil
	e.git.onHelperPublish = func(domain.RunID, domain.RunID) {
		publishes.Add(1)
		if slices.Contains(vms.guest.made()[before:], "remove") {
			removedFirst.Store(true)
		}
	}
	e.git.mu.Unlock()

	next := e.startNextACP(t)
	var entry *supervised
	waitFor(t, "the release to be taken up", func() bool {
		next.mu.Lock()
		defer next.mu.Unlock()
		entry = next.runs[child.ID]
		return entry != nil && entry.end != nil && entry.end.Kind == endKindReleasing && entry.endDone == nil
	})
	next.updateEnd(entry, func(i *endIntent) { i.RetryAt = time.Time{} })
	next.mu.Lock()
	done := next.goEndLocked(entry)
	next.mu.Unlock()
	<-done
	if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved || slot.LeftBehind {
		t.Fatalf("slot after the next server's try = %+v, want removed with nothing left behind", slot)
	}
	published := tree + " from " + string(parent.ID) + " at 1b2c3d4"
	if got := e.helperPublished(); publishes.Load() == 0 || removedFirst.Load() || got[len(got)-1] != published {
		t.Fatalf("the next server's try published %d times, after the removal %v; published = %v, want the commit it parked before the removal", publishes.Load(), removedFirst.Load(), got)
	}
	next.mu.Lock()
	left := next.runs[child.ID] == entry && entry.gone && entry.end == nil && entry.helper == nil
	next.mu.Unlock()
	if !left {
		t.Fatal("the subsession is not left open with no sandbox and no place beside its session")
	}
	if made := vms.guest.made()[before:]; slices.Contains(made, "park-discard "+tree) || !slices.Contains(made, "remove") {
		t.Fatalf("guest calls after the restart = %v, want a removal and no park that leaves work behind", made)
	}
	if got, gerr := e.db.GetRun(t.Context(), child.ID); gerr != nil || got.Status.Terminal() || got.SandboxReleasedAt == nil {
		t.Fatalf("subsession after the restart = %+v, %v; want open with no sandbox", got, gerr)
	}
	if err = next.MoveHelperOut(t.Context(), child.ID); err != nil {
		t.Fatalf("a move once the release is done = %v; want nothing left to do", err)
	}
}

// A server that places no subsession beside a session moves none out
// either: a handoff of one placed earlier is refused as before.
func TestNoSubsessionIsMovedOnAServerThatPlacesNone(t *testing.T) {
	t.Parallel()
	e, _, vms, _, child := withHelper(t)
	parksCommit(vms)
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	e.cfg.PlaceHelpers = false
	next := e.startNextACP(t)
	waitFor(t, "the subsession to be taken up beside its session", func() bool {
		next.mu.Lock()
		defer next.mu.Unlock()
		entry := next.runs[child.ID]
		return entry != nil && entry.helper != nil && !entry.gone && entry.containerID != ""
	})
	// The server's own take-up may still thaw the helper.
	before := len(vms.guest.made())
	if err := next.MoveHelperOut(t.Context(), child.ID); err != nil || slices.Contains(vms.guest.made()[before:], "quiesce") {
		t.Fatalf("a move with the switch off = %v, guest calls %v; want nothing done", err, vms.guest.made()[before:])
	}
	if slot := e.slot(t, child.ID); slot.State != store.HelperPlaced {
		t.Fatalf("slot with the switch off = %+v, want placed", slot)
	}
}

func TestHelperPlacesAndMoves(t *testing.T) {
	for origin, name := range []string{"first", "second"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			onePlace := func(c *Config) { c.HelperRoom = 1 }
			a, _, av := newHelperEnv(t, onePlace)
			b, _, bv := newHelperEnv(t, onePlace)
			b.member.PublicKey = a.member.PublicKey
			if err := b.db.UpdateMember(ctx, b.member); err != nil {
				t.Fatal(err)
			}
			if origin == 1 {
				a, b = b, a
				av, bv = bv, av
			}
			recovered(a.sched)
			recovered(b.sched)
			parent := a.launchACP(t, "lead")
			other := b.launchACP(t, "lead")
			child, err := a.sched.LaunchWithOptions(ctx, a.ws.ID, a.member.ID, a.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: parent.ID})
			if err != nil {
				t.Fatal(err)
			}
			a.opened(t, child.ID)
			waitItems(t, a.sched, child.ID, "turn", turnEnded("end_turn", 1))
			if slot := a.slot(t, child.ID); slot.Host != parent.ID || slot.State != store.HelperPlaced {
				t.Fatalf("place = %+v", slot)
			}
			if a.sched.holdHelperPlace(parent.ID) || a.sched.holdHelperPlace(other.ID) {
				t.Fatal("unexpected free place")
			}
			if !b.sched.holdHelperPlace(other.ID) {
				t.Fatal("expected a free place")
			}
			b.sched.mu.Lock()
			b.sched.dropHelperHoldLocked(other.ID)
			b.sched.mu.Unlock()
			before := len(bv.guest.made())
			if err := b.sched.MoveHelperOut(ctx, child.ID); err != nil {
				t.Fatal(err)
			}
			if a.slot(t, child.ID).State != store.HelperPlaced {
				t.Fatal("place changed")
			}
			parksCommit(av)
			if err := a.sched.MoveHelperOut(ctx, child.ID); err != nil {
				t.Fatal(err)
			}
			if a.slot(t, child.ID).State != store.HelperRemoved || len(bv.guest.made()) != before {
				t.Fatal("unexpected move result")
			}
		})
	}
}
