package workercheck

import (
	"context"
	"crypto/ed25519"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/workercheck/checktest"
	"github.com/3xDevOps/cloudfield/wire/signed"
)

// bedSlice is one team's slice, read and frozen from more than one
// goroutine. thawing, when set, runs inside each thaw.
type bedSlice struct {
	mu             sync.Mutex
	frozen         bool
	freezes, thaws int
	thawing        func()
}

func (s *bedSlice) Freeze(context.Context, teamkey.Key) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.freezes++
	s.frozen = true
	return nil
}

func (s *bedSlice) Thaw(teamkey.Key) error {
	s.mu.Lock()
	s.thaws++
	s.frozen = false
	thawing := s.thawing
	s.mu.Unlock()
	if thawing != nil {
		thawing()
	}
	return nil
}

func (s *bedSlice) read() (frozen bool, freezes, thaws int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.frozen, s.freezes, s.thaws
}

// displacedBed is twoMade with a fence that guards its worker, the team's
// slice and taps, and the team watched since t0.
type displacedBed struct {
	s     signers
	store *failingStore
	w     *Worker
	first *Link
	f     *Fence
	slice *bedSlice
	taps  *fakeTaps
	team  teamkey.Key
}

func newDisplacedBed(t *testing.T) *displacedBed {
	t.Helper()
	b := &displacedBed{slice: &bedSlice{}, taps: &fakeTaps{}, team: teamkey.Key(behindTeam)}
	b.s, b.store, b.w, b.first = twoMade(t)
	var err error
	if b.f, err = NewFence(DefaultFenceTimes, b.slice, b.taps); err != nil {
		t.Fatal(err)
	}
	b.f.Guard(b.w)
	b.f.Watch(b.team, t0)
	return b
}

// rise applies a serve order that raises the test team's epoch to epoch.
func (b *displacedBed) rise(t *testing.T, epoch int64, now time.Time) {
	t.Helper()
	order := checktest.Sign(b.s.identity, signed.ServeOrder, ServeOrder{
		Version: 1, Operator: "o", CellID: "c", WorkerID: "w", TeamID: behindTeam, Epoch: epoch, Action: ActionAssign, Address: "a:1", Seq: epoch, IssuedAt: signed.At(t0),
	})
	identity := []ed25519.PublicKey{b.s.identity.Public().(ed25519.PublicKey)}
	if err := b.w.ApplyAssignment(context.Background(), "o", "c", string(signed.ServeOrder), order, identity, now); err != nil {
		t.Fatal(err)
	}
}

// beat is one answered heartbeat of the team's controller and one move of
// the fence, at now.
func (b *displacedBed) beat(t *testing.T, now time.Time) {
	t.Helper()
	if err := b.f.Heartbeat(b.team, now, false); err != nil {
		t.Fatal(err)
	}
	if err := b.f.Tick(context.Background(), now); err != nil {
		t.Fatal(err)
	}
}

// wantFrozen fails unless the team is held and, within a few seconds, its
// slice frozen with that freeze confirmed.
func (b *displacedBed) wantFrozen(t *testing.T, what string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !b.f.Frozen(b.team); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s the team is %v and its freeze is not confirmed", what, b.f.State(b.team))
		}
	}
	if frozen, _, _ := b.slice.read(); b.f.State(b.team) != FenceHeld || !frozen {
		t.Fatalf("%s the team is %v, its slice frozen %v; want it held and frozen", what, b.f.State(b.team), frozen)
	}
}

func (b *displacedBed) wantRunning(t *testing.T, what string) {
	t.Helper()
	if frozen, _, _ := b.slice.read(); b.f.State(b.team) != FenceOpen || frozen || b.f.Frozen(b.team) {
		t.Fatalf("%s the team is %v, its slice frozen %v; want it open and running", what, b.f.State(b.team), frozen)
	}
}

// A VM is displaced once its team's epoch rose above it and until its own
// controller links at that epoch: not while a second controller shares
// its epoch, not for a controller that raises the epoch with its own key,
// and for every other record across a restart.
func TestAVMIsDisplacedUntilItsOwnControllerLinksAtTheTeamsEpoch(t *testing.T) {
	s, store, w, _ := twoMade(t)
	displaced := func(w *Worker) []string {
		var sessions []string
		for _, d := range w.Displaced() {
			if d.Team != teamkey.Key(behindTeam) {
				t.Fatalf("a VM of team %q is read as displaced", d.Team)
			}
			sessions = append(sessions, d.Session)
		}
		return sessions
	}
	if _, err := s.linkAs(w, otherKey(), 1, t0); err != nil {
		t.Fatal(err)
	}
	if got := displaced(w); len(got) != 0 {
		t.Fatalf("with a second controller at the same epoch %q are displaced", got)
	}
	second, err := s.linkAs(w, otherKey(), 2, t0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.Create(second, s.grantAs(t, 30, otherKey(), 2, "s3", 1), ask("s3"), t0); err != nil {
		t.Fatal(err)
	}
	for _, read := range []*Worker{w, reopen(t, store, s)} {
		if got := displaced(read); !slices.Equal(got, []string{"s1", "s2"}) {
			t.Fatalf("after another key raised the epoch %q are displaced; want the first controller's two", got)
		}
	}
	// The first controller links at the team's epoch with its own key:
	// its VMs are its own again, also after a restart with no link open.
	if _, err = s.linkAs(w, make([]byte, ed25519.PublicKeySize), 2, t0); err != nil {
		t.Fatal(err)
	}
	for _, read := range []*Worker{w, reopen(t, store, s)} {
		if got := displaced(read); len(got) != 0 {
			t.Fatalf("with their own controller linked at the team's epoch %q are displaced", got)
		}
	}
	// It raises the epoch itself: the other controller's VM is displaced,
	// and none of its own.
	if _, err = s.linkAs(w, make([]byte, ed25519.PublicKeySize), 3, t0); err != nil {
		t.Fatal(err)
	}
	if got := displaced(w); !slices.Equal(got, []string{"s3"}) {
		t.Fatalf("after the first controller raised the epoch %q are displaced; want the other controller's one", got)
	}
}

// After a restart a team with a displaced VM stays held and frozen: the
// new controller's thaw is refused, its heartbeats change nothing, and a
// second start finds the same. Only once the controller that made the
// VMs links at the team's epoch with its own key is the team thawed.
func TestATeamWithADisplacedVMIsNotThawed(t *testing.T) {
	b := newDisplacedBed(t)
	ctx := context.Background()
	if err := b.f.Recover(ctx, []teamkey.Key{b.team}, t0); err != nil {
		t.Fatal(err)
	}
	later, err := b.s.linkAs(b.w, otherKey(), 2, t0)
	if err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= 3; n++ {
		now := t0.Add(time.Duration(n) * time.Second)
		if err = b.f.Thaw(b.w, later, now); !errors.Is(err, ErrDisplaced) {
			t.Fatalf("the new controller's thaw = %v", err)
		}
		b.beat(t, now)
		b.wantFrozen(t, "after the new controller's thaw and heartbeat")
	}
	if _, _, thaws := b.slice.read(); thaws != 0 {
		t.Fatalf("the slice was thawed %d times", thaws)
	}

	w := reopen(t, b.store, b.s)
	slice := &fakeSlice{}
	f, err := NewFence(DefaultFenceTimes, slice, &fakeTaps{})
	if err != nil {
		t.Fatal(err)
	}
	f.Guard(w)
	if err = f.Recover(ctx, []teamkey.Key{b.team}, t0); err != nil {
		t.Fatal(err)
	}
	if later, err = b.s.linkAs(w, otherKey(), 2, t0); err != nil {
		t.Fatal(err)
	}
	if err = f.Thaw(w, later, t0); !errors.Is(err, ErrDisplaced) || !slice.frozen || !f.Frozen(b.team) {
		t.Fatalf("after a second start the new controller's thaw = %v, frozen %v", err, slice.frozen)
	}
	if _, err = b.s.linkAs(w, make([]byte, ed25519.PublicKeySize), 2, t0); err != nil {
		t.Fatal(err)
	}
	if err = f.Thaw(w, later, t0); err != nil || slice.frozen || f.Frozen(b.team) {
		t.Fatalf("with their own controller linked the thaw = %v, frozen %v", err, slice.frozen)
	}
}

// An epoch that rises while the team runs, by a link or by a serve order,
// has the team held and its slice frozen at the fence's next move, with
// the new controller linked and answering heartbeats all the while. An
// operation in flight has the taps cut until the freeze is confirmed. A
// thaw that raced the rise is undone the same way. The controller that
// made the VMs, linked with its own key, has the team thawed.
func TestARiseThatDisplacesFreezesTheTeamAtTheNextMove(t *testing.T) {
	ctx := context.Background()
	for name, raise := range map[string]func(b *displacedBed) *Link{
		"a link of another key": func(b *displacedBed) *Link {
			l, err := b.s.linkAs(b.w, otherKey(), 2, t0)
			if err != nil {
				t.Fatal(err)
			}
			return l
		},
		"a serve order and a link of another key": func(b *displacedBed) *Link {
			b.rise(t, 2, t0)
			l, err := b.s.linkAs(b.w, otherKey(), 2, t0)
			if err != nil {
				t.Fatal(err)
			}
			return l
		},
	} {
		b := newDisplacedBed(t)
		b.beat(t, t0.Add(time.Second))
		b.wantRunning(t, "before the rise")
		done, err := b.f.Begin(b.team)
		if err != nil {
			t.Fatal(err)
		}
		later := raise(b)
		if err = b.w.Destroy(b.first, "s1", 1); !errors.Is(err, ErrLinkClosed) {
			t.Fatalf("after %s a call on the earlier link = %v", name, err)
		}
		// Held and its taps cut by the rise itself, before any move of
		// the fence, with its freeze owed while the operation runs. A
		// heartbeat reopens nothing.
		if b.f.State(b.team) != FenceHeld || b.taps.cuts == 0 || b.f.Frozen(b.team) {
			t.Fatalf("at %s, with an operation in flight, the team is %v with %d cuts, confirmed frozen %v", name, b.f.State(b.team), b.taps.cuts, b.f.Frozen(b.team))
		}
		if _, err = b.f.Begin(b.team); err == nil {
			t.Fatalf("after %s an operation began on the held team", name)
		}
		if err = b.f.Heartbeat(b.team, t0.Add(2*time.Second), false); err != nil {
			t.Fatal(err)
		}
		if b.f.State(b.team) != FenceHeld || b.taps.restores != 0 {
			t.Fatalf("after %s a heartbeat left the team %v with its taps restored %d times", name, b.f.State(b.team), b.taps.restores)
		}
		done()
		b.beat(t, t0.Add(3*time.Second))
		b.wantFrozen(t, "after "+name)
		if _, freezes, _ := b.slice.read(); freezes != 1 {
			t.Fatalf("after %s the slice was frozen %d times; want once", name, freezes)
		}
		for n := 4; n <= 6; n++ {
			if err = b.f.Thaw(b.w, later, t0.Add(time.Duration(n)*time.Second)); !errors.Is(err, ErrDisplaced) {
				t.Fatalf("after %s the new controller's thaw = %v", name, err)
			}
			b.beat(t, t0.Add(time.Duration(n)*time.Second))
			b.wantFrozen(t, "after "+name+" and the new controller's heartbeats")
		}

		own, err := b.s.linkAs(b.w, make([]byte, ed25519.PublicKeySize), 2, t0.Add(7*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		if err = b.f.Thaw(b.w, own, t0.Add(7*time.Second)); err != nil {
			t.Fatal(err)
		}
		b.beat(t, t0.Add(8*time.Second))
		b.wantRunning(t, "after "+name+" and their own controller's link")

		// With nothing in flight a rise freezes the team by itself, with
		// no move of the fence.
		if _, err = b.s.linkAs(b.w, otherKey(), 3, t0.Add(9*time.Second)); err != nil {
			t.Fatal(err)
		}
		b.wantFrozen(t, "after "+name+" and a second rise")
	}
}

// One controller's return does not thaw a team that still has another
// controller's displaced VM.
func TestATeamStaysHeldWhileAnyOfItsVMsIsDisplaced(t *testing.T) {
	b := newDisplacedBed(t)
	other, err := b.s.linkAs(b.w, otherKey(), 1, t0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.w.Create(other, b.s.grantAs(t, 40, otherKey(), 1, "s3", 1), ask("s3"), t0); err != nil {
		t.Fatal(err)
	}
	b.beat(t, t0.Add(time.Second))
	b.wantRunning(t, "with two controllers at one epoch")
	b.rise(t, 2, t0.Add(time.Second))
	b.wantFrozen(t, "after the rise")

	first, err := b.s.linkAs(b.w, make([]byte, ed25519.PublicKeySize), 2, t0.Add(3*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if err = b.f.Thaw(b.w, first, t0.Add(3*time.Second)); !errors.Is(err, ErrDisplaced) {
		t.Fatalf("the first controller's thaw, with the other's VM displaced = %v", err)
	}
	b.beat(t, t0.Add(4*time.Second))
	b.wantFrozen(t, "with only the first controller back")
	if _, err = b.s.linkAs(b.w, otherKey(), 2, t0.Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err = b.f.Thaw(b.w, first, t0.Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
	b.beat(t, t0.Add(6*time.Second))
	b.wantRunning(t, "with both controllers back")
}

// A link stores nothing unless its controller finds a VM of its own below
// the team's epoch. That one write must be stored for the link to open:
// with storage failing the link is refused and the VM stays displaced.
// Every later link of that controller at the same epoch, and every link
// of a controller with nothing to take back, writes nothing.
func TestALinkWritesOnlyToTakeBackItsOwnVMs(t *testing.T) {
	b := newDisplacedBed(t)
	own := make([]byte, ed25519.PublicKeySize)
	b.store.fail = true
	for name, key := range map[string][]byte{"its own controller": own, "a second controller": otherKey()} {
		if _, err := b.s.linkAs(b.w, key, 1, t0); err != nil {
			t.Fatalf("at the VMs' own epoch a link of %s needed a write: %v", name, err)
		}
	}
	b.store.fail = false
	b.rise(t, 2, t0)
	if got := b.w.Displaced(); len(got) != 2 {
		t.Fatalf("after the rise %+v are displaced; want both", got)
	}

	b.store.fail = true
	if _, err := b.s.linkAs(b.w, otherKey(), 2, t0); err != nil {
		t.Fatalf("a link of a controller with no VM here needed a write: %v", err)
	}
	if l, err := b.s.linkAs(b.w, own, 2, t0); err == nil {
		t.Fatalf("with nothing stored the VMs' own controller got the link %v", l)
	}
	if got := b.w.Displaced(); len(got) != 2 {
		t.Fatalf("after a link that was not stored %+v are displaced; want both still", got)
	}
	b.store.fail = false
	if got := reopen(t, b.store, b.s).Displaced(); len(got) != 2 {
		t.Fatalf("after a restart %+v are displaced; want both still", got)
	}
	first, err := b.s.linkAs(b.w, own, 2, t0)
	if err != nil {
		t.Fatal(err)
	}
	if got := b.w.Displaced(); len(got) != 0 {
		t.Fatalf("with their own controller's link stored %+v are displaced", got)
	}
	b.store.fail = true
	b.w.CloseLink(first)
	if _, err = b.s.linkAs(b.w, own, 2, t0); err != nil {
		t.Fatalf("the same controller's next link at the same epoch needed a write: %v", err)
	}
	b.store.fail = false
	again := reopen(t, b.store, b.s)
	b.store.fail = true
	if _, err = b.s.linkAs(again, own, 2, t0); err != nil || len(again.Displaced()) != 0 {
		t.Fatalf("after a restart the same controller's link: %v, with %+v displaced", err, again.Displaced())
	}
}

// A thaw that is under way when the team's epoch rises is undone by the
// rise: the checks tell the fence as they store it, and the team is held
// and frozen again with no move of the fence. A thaw asked for on the
// link the rise closed lifts nothing.
func TestAThawThatRacesARiseIsUndone(t *testing.T) {
	b := newDisplacedBed(t)
	if err := b.f.Recover(context.Background(), []teamkey.Key{b.team}, t0); err != nil {
		t.Fatal(err)
	}
	risen := make(chan error, 1)
	b.slice.mu.Lock()
	b.slice.thawing = func() {
		b.slice.mu.Lock()
		b.slice.thawing = nil
		b.slice.mu.Unlock()
		// The rise waits for the fence, which this thaw holds.
		go func() {
			_, err := b.s.linkAs(b.w, otherKey(), 2, t0)
			risen <- err
		}()
	}
	b.slice.mu.Unlock()
	if err := b.f.Thaw(b.w, b.first, t0.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := <-risen; err != nil {
		t.Fatal(err)
	}
	b.wantFrozen(t, "after a rise during a thaw")
	if err := b.f.Thaw(b.w, b.first, t0.Add(2*time.Second)); !errors.Is(err, ErrLinkClosed) {
		t.Fatalf("a thaw on the link the rise closed = %v", err)
	}
	b.wantFrozen(t, "after a thaw on a closed link")
}
