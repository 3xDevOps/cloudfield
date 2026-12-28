package workercheck

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

// fakeSlice is one team's slice: frozen is what it is, whatever the fence
// believes.
type fakeSlice struct {
	frozen         bool
	freezes, thaws int
}

func (s *fakeSlice) Freeze(context.Context, teamkey.Key) error {
	s.freezes++
	s.frozen = true
	return nil
}

func (s *fakeSlice) Thaw(teamkey.Key) error {
	s.thaws++
	s.frozen = false
	return nil
}

// fakeTaps answers each call with the error set for it and counts it.
type fakeTaps struct {
	blockNew, cut, restore error
	blocks, cuts, restores int
}

func (p *fakeTaps) BlockNew(teamkey.Key) error {
	p.blocks++
	return p.blockNew
}

func (p *fakeTaps) Cut(teamkey.Key) error {
	p.cuts++
	return p.cut
}

func (p *fakeTaps) Restore(teamkey.Key) error {
	p.restores++
	return p.restore
}

func TestFenceHardDeadlineDuringAnOperation(t *testing.T) {
	const team = teamkey.Key("taaaaaaaaaaaa")
	const limit = 4 * time.Minute
	for _, hard := range []time.Duration{0, limit} {
		t.Run(hard.String(), func(t *testing.T) {
			times := DefaultFenceTimes
			times.HardAfter = hard
			slice, taps := &fakeSlice{}, &fakeTaps{}
			f, err := NewFence(times, slice, taps)
			if err != nil {
				t.Fatal(err)
			}
			f.Watch(team, t0)
			done, err := f.Begin(team)
			if err != nil {
				t.Fatal(err)
			}
			defer done()
			if err = f.Tick(t.Context(), t0.Add(limit-time.Second)); err != nil || slice.frozen || taps.cuts != 1 {
				t.Fatalf("before the deadline: frozen %t, cuts %d, %v", slice.frozen, taps.cuts, err)
			}
			if err = f.Tick(t.Context(), t0.Add(limit)); err != nil || slice.frozen != (hard > 0) {
				t.Fatalf("at the deadline: frozen %t, %v", slice.frozen, err)
			}
		})
	}
}

// A team whose taps do not take the block is still held once its grace is
// over, and Tick still returns what the taps answered.
func TestFenceHoldsATeamWhoseTapsDoNotBlock(t *testing.T) {
	const team = teamkey.Key("taaaaaaaaaaaa")
	ctx := context.Background()
	blockErr, cutErr := errors.New("the taps did not block"), errors.New("the taps did not cut")
	for what, inFlight := range map[string]bool{"nothing in flight": false, "an operation in flight": true} {
		t.Run(what, func(t *testing.T) {
			slice, taps := &fakeSlice{}, &fakeTaps{blockNew: blockErr, cut: cutErr}
			f, err := NewFence(DefaultFenceTimes, slice, taps)
			if err != nil {
				t.Fatal(err)
			}
			f.Watch(team, t0)
			done := func() {}
			if inFlight {
				if done, err = f.Begin(team); err != nil {
					t.Fatal(err)
				}
			}

			err = f.Tick(ctx, t0.Add(DefaultFenceTimes.BlockAfter))
			if !errors.Is(err, blockErr) || f.State(team) != FenceOpen || slice.freezes != 0 {
				t.Fatalf("control: before the grace is over: %v, state %d, %d freezes", err, f.State(team), slice.freezes)
			}

			err = f.Tick(ctx, t0.Add(DefaultFenceTimes.LinkGrace))
			if !errors.Is(err, blockErr) {
				t.Errorf("once the grace is over: %v, want what the taps answered, %v", err, blockErr)
			}
			if f.State(team) != FenceHeld || f.Forwarding(team) {
				t.Fatalf("once the grace is over: state %d, want held", f.State(team))
			}
			if inFlight {
				if !errors.Is(err, cutErr) || taps.cuts != 1 {
					t.Errorf("with an operation in flight: %v after %d cuts, want one cut and its answer, %v", err, taps.cuts, cutErr)
				}
				if slice.freezes != 0 {
					t.Fatalf("the slice was frozen %d times with an operation in flight", slice.freezes)
				}
				done()
				if err = f.Tick(ctx, t0.Add(DefaultFenceTimes.LinkGrace+time.Second)); err != nil {
					t.Errorf("once the operation ended: %v", err)
				}
			}
			if !slice.frozen || slice.freezes != 1 {
				t.Fatalf("the held team's slice: frozen %t after %d freezes, want one", slice.frozen, slice.freezes)
			}

			blocks := taps.blocks
			if err = f.Tick(ctx, t0.Add(DefaultFenceTimes.LinkGrace+2*time.Second)); err != nil {
				t.Errorf("a tick of the frozen team: %v", err)
			}
			if slice.freezes != 1 || taps.blocks != blocks {
				t.Errorf("a tick of the frozen team: %d freezes and %d more blocks, want none more", slice.freezes, taps.blocks-blocks)
			}
		})
	}
}

// A thaw that the slice took and the taps did not leaves the team held and
// its freeze owed: the next Tick freezes the slice again with no new thaw.
func TestFenceFreezesAgainAfterAThawTheTapsDidNotTake(t *testing.T) {
	ctx := context.Background()
	s := keys(t)
	w := reopen(t, &failingStore{}, s)
	s.serve(t, w)
	l := s.link(t, w)
	slice, taps := &fakeSlice{}, &fakeTaps{}
	f, err := NewFence(DefaultFenceTimes, slice, taps)
	if err != nil {
		t.Fatal(err)
	}
	f.Watch(l.Team, t0)
	if err = f.Tick(ctx, t0.Add(DefaultFenceTimes.LinkGrace)); err != nil || f.State(l.Team) != FenceHeld || !slice.frozen {
		t.Fatalf("control: the silent team: %v, state %d, frozen %t", err, f.State(l.Team), slice.frozen)
	}

	taps.restore = errors.New("the taps were not restored")
	at := t0.Add(DefaultFenceTimes.LinkGrace + 10*time.Second)
	if err = f.Thaw(w, l, at); !errors.Is(err, taps.restore) {
		t.Fatalf("the thaw: %v, want %v", err, taps.restore)
	}
	if slice.frozen || slice.thaws != 1 {
		t.Fatalf("control: the slice after the thaw: frozen %t after %d thaws", slice.frozen, slice.thaws)
	}
	if f.State(l.Team) != FenceHeld || f.Forwarding(l.Team) {
		t.Fatalf("after the thaw the taps did not take: state %d, want held", f.State(l.Team))
	}
	if _, err = f.Begin(l.Team); err == nil {
		t.Error("an operation began on the held team")
	}

	if err = f.Tick(ctx, at.Add(time.Second)); err != nil {
		t.Errorf("the next tick: %v", err)
	}
	if !slice.frozen || slice.freezes != 2 || slice.thaws != 1 {
		t.Fatalf("after the next tick: frozen %t, %d freezes and %d thaws, want the slice frozen again with no new thaw", slice.frozen, slice.freezes, slice.thaws)
	}
	if err = f.Tick(ctx, at.Add(2*time.Second)); err != nil || slice.freezes != 2 {
		t.Errorf("a further tick: %v, %d freezes, want no more", err, slice.freezes)
	}

	taps.restore = nil
	if err = f.Thaw(w, l, at.Add(3*time.Second)); err != nil {
		t.Fatalf("the thaw once the taps take it: %v", err)
	}
	if f.State(l.Team) != FenceOpen || slice.frozen {
		t.Errorf("after the thaw: state %d, frozen %t, want open and running", f.State(l.Team), slice.frozen)
	}
	done, err := f.Begin(l.Team)
	if err != nil {
		t.Fatalf("an operation on the thawed team: %v", err)
	}
	done()
}

// gatedSlice freezes at once and answers only when confirm closes.
type gatedSlice struct {
	fakeSlice
	reached, confirm chan struct{}
}

func (s *gatedSlice) Freeze(ctx context.Context, team teamkey.Key) error {
	err := s.fakeSlice.Freeze(ctx, team)
	if s.confirm != nil {
		s.reached <- struct{}{}
		<-s.confirm
	}
	return err
}

// A freeze that is confirmed only after a thaw the slice took and the taps
// did not leaves the freeze owed: the next Tick freezes the slice again.
func TestFenceFreezesAgainAfterAThawDuringAFreeze(t *testing.T) {
	ctx := context.Background()
	s := keys(t)
	w := reopen(t, &failingStore{}, s)
	s.serve(t, w)
	l := s.link(t, w)
	slice := &gatedSlice{reached: make(chan struct{}), confirm: make(chan struct{})}
	taps := &fakeTaps{restore: errors.New("the taps were not restored")}
	f, err := NewFence(DefaultFenceTimes, slice, taps)
	if err != nil {
		t.Fatal(err)
	}
	f.Watch(l.Team, t0)
	ticked := make(chan error, 1)
	go func() { ticked <- f.Tick(ctx, t0.Add(DefaultFenceTimes.LinkGrace)) }()
	<-slice.reached
	if f.State(l.Team) != FenceHeld || !slice.frozen {
		t.Fatalf("control: the silent team: state %d, frozen %t", f.State(l.Team), slice.frozen)
	}

	at := t0.Add(DefaultFenceTimes.LinkGrace + 10*time.Second)
	if err = f.Thaw(w, l, at); !errors.Is(err, taps.restore) {
		t.Fatalf("the thaw: %v, want %v", err, taps.restore)
	}
	if slice.frozen || slice.thaws != 1 || f.State(l.Team) != FenceHeld {
		t.Fatalf("control: after the thaw: frozen %t after %d thaws, state %d", slice.frozen, slice.thaws, f.State(l.Team))
	}
	close(slice.confirm)
	if err = <-ticked; err != nil {
		t.Errorf("the tick whose freeze was confirmed late: %v", err)
	}
	slice.confirm = nil

	if err = f.Tick(ctx, at.Add(time.Second)); err != nil {
		t.Errorf("the next tick: %v", err)
	}
	if !slice.frozen || slice.freezes != 2 || slice.thaws != 1 {
		t.Fatalf("after the next tick: frozen %t, %d freezes and %d thaws, want the slice frozen again with no new thaw", slice.frozen, slice.freezes, slice.thaws)
	}
	if err = f.Tick(ctx, at.Add(2*time.Second)); err != nil || slice.freezes != 2 {
		t.Errorf("a further tick: %v, %d freezes, want no more", err, slice.freezes)
	}

	taps.restore = nil
	if err = f.Thaw(w, l, at.Add(3*time.Second)); err != nil {
		t.Fatalf("the thaw once the taps take it: %v", err)
	}
	if f.State(l.Team) != FenceOpen || slice.frozen {
		t.Errorf("after the thaw: state %d, frozen %t, want open and running", f.State(l.Team), slice.frozen)
	}
}
