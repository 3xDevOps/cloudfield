package wakepool

import (
	"testing"
	"time"
)

func TestAnAttemptEndedBeforeTheLastIsRefused(t *testing.T) {
	p := newPool(t, 2, 1000, sleeper(teamA, "s"))
	for _, attempt := range []uint64{1, 2} {
		wantAdmitted(t, acquire(t, p, wake(teamA, "s", attempt)))
		if err := p.Awake(hold(teamA, "s", attempt)); err != nil {
			t.Fatal(err)
		}
		p.Sleep(hold(teamA, "s", attempt), true)
	}
	wantErr(t, p, wake(teamA, "s", 1), ErrStale)
	wantUse(t, p, Use{Sleepers: 1, Headroom: Headroom{Free: 2, Protected: 1}})
}

func TestAReleasedStartAskedAgainIsRefused(t *testing.T) {
	p := newPool(t, 2, 0)
	wantAdmitted(t, acquire(t, p, start(teamA, "new", 1)))
	if err := p.Release(hold(teamA, "new", 1)); err != nil {
		t.Fatal(err)
	}
	wantErr(t, p, start(teamA, "new", 1), ErrStale)
	wantUse(t, p, Use{Headroom: Headroom{Free: 2}})
}

func TestACancelledWaitAskedAgainIsRefused(t *testing.T) {
	p := newPool(t, 1, 0, up(teamA, "busy"))
	wantWaits(t, acquire(t, p, start(teamB, "new", 1)), ReasonNoFloor)
	if err := p.Release(hold(teamB, "new", 1)); err != nil {
		t.Fatal(err)
	}
	p.Sleep(hold(teamA, "busy", 1), false)
	wantErr(t, p, start(teamB, "new", 1), ErrStale)
	wantUse(t, p, Use{Headroom: Headroom{Free: 1}})
	if left := p.Waiting(); len(left) != 0 {
		t.Fatalf("%d attempts wait", len(left))
	}
}

func TestAnUnsettledAttemptAskedAgainIsNotAdmitted(t *testing.T) {
	p, err := New(Settings{CapacityMillicores: 1000, FloorMillicores: 500})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Restore([]Resident{{Hold: hold(teamA, "s", 1), State: Uncertain, SleptGeneration: 1}}, nil); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if d := acquire(t, p, wake(teamA, "s", 1)); d != (Decision{Unsettled: true}) {
			t.Fatalf("the unsettled attempt asked again gave %+v, want unsettled only", d)
		}
	}
	wantUse(t, p, Use{Uncertain: 1, Headroom: Headroom{Free: 1}})
}

// A wake for a later generation fails. The session sleeps at the
// generation it had, and every attempt up to the failed one has ended.
func TestAFailedWakeOfALaterGenerationLeavesTheSleeperAsItWas(t *testing.T) {
	p := newPool(t, 2, 1000, sleeper(teamA, "s"))
	later := wake(teamA, "s", 1)
	later.Generation = 3
	wantAdmitted(t, acquire(t, p, later))
	if err := p.Release(later.Hold); err != nil {
		t.Fatal(err)
	}
	wantErr(t, p, later, ErrStale)
	wantErr(t, p, wake(teamA, "s", 9), ErrStale)
	p.Drop(later.ID, 3)
	wantUse(t, p, Use{Sleepers: 1, Headroom: Headroom{Free: 2, Protected: 1}})

	later.Attempt = 2
	wantAdmitted(t, acquire(t, p, later))
	if err := p.Release(later.Hold); err != nil {
		t.Fatal(err)
	}
	p.Drop(later.ID, 1)
	wantUse(t, p, Use{Headroom: Headroom{Free: 2}})
}

func TestAnAttemptBeforeTheOneThatWaitsOrHoldsIsRefused(t *testing.T) {
	p := newPool(t, 1, 1000, up(teamA, "busy"), sleeper(teamB, "s"))
	wantWaits(t, acquire(t, p, wake(teamB, "s", 5)), ReasonNoFloor)
	wantErr(t, p, wake(teamB, "s", 4), ErrStale)
	wantErr(t, p, wake(teamB, "s", 6), ErrBusy)
	if left := p.Waiting(); len(left) != 1 || left[0].Hold != hold(teamB, "s", 5) {
		t.Fatalf("the attempts that wait are %+v, want attempt 5 only", left)
	}

	p.Sleep(hold(teamA, "busy", 1), false)
	wantAdmitted(t, acquire(t, p, wake(teamB, "s", 5)))
	wantErr(t, p, wake(teamB, "s", 4), ErrStale)
	wantErr(t, p, wake(teamB, "s", 6), ErrBusy)
	wantUse(t, p, Use{InFlight: 1})
}

func TestADroppedSleepersWaitHasEnded(t *testing.T) {
	p := newPool(t, 1, 1000, up(teamA, "busy"), sleeper(teamB, "s"))
	wantWaits(t, acquire(t, p, wake(teamB, "s", 2)), ReasonNoFloor)
	p.Drop(hold(teamB, "s", 0).ID, 1)
	p.Sleep(hold(teamA, "busy", 1), false)
	wantErr(t, p, start(teamB, "s", 2), ErrStale)
	wantAdmitted(t, acquire(t, p, start(teamB, "s", 3)))
}

func TestRetireForgetsEndedAttemptsOfASessionThatIsGone(t *testing.T) {
	p := newPool(t, 2, 1000, sleeper(teamA, "s"))
	wantAdmitted(t, acquire(t, p, start(teamB, "new", 4)))
	if p.Retire(hold(teamB, "new", 0).ID) {
		t.Fatal("a session that holds a floor was retired")
	}
	if p.Retire(hold(teamA, "s", 0).ID) {
		t.Fatal("a session that sleeps here was retired")
	}
	p.Sleep(hold(teamB, "new", 4), false)
	wantErr(t, p, start(teamB, "new", 4), ErrStale)

	wantAdmitted(t, acquire(t, p, start(teamA, "other", 1)))
	wantWaits(t, acquire(t, p, start(teamB, "new", 5)), ReasonHeadroom)
	if p.Retire(hold(teamB, "new", 0).ID) {
		t.Fatal("a session with an attempt that waits was retired")
	}
	if err := p.Release(hold(teamB, "new", 5)); err != nil {
		t.Fatal(err)
	}
	wantErr(t, p, start(teamB, "new", 5), ErrStale)

	if !p.Retire(hold(teamB, "new", 0).ID) {
		t.Fatal("a session that is gone was not retired")
	}
	p.Drop(hold(teamA, "s", 0).ID, 1)
	wantAdmitted(t, acquire(t, p, start(teamB, "new", 1)))
}

// A wake for a later generation fails, with and without a restart of the
// worker while it was under way. Either way the session sleeps at the
// generation it had before the wake.
func TestAFailedWakeEndsTheSameAcrossARestart(t *testing.T) {
	later := wake(teamA, "s", 1)
	later.Generation = 3

	straight := newPool(t, 1, 1000, sleeper(teamA, "s"))
	wantAdmitted(t, acquire(t, straight, later))

	restarted, err := New(Settings{CapacityMillicores: 500, FloorMillicores: 500, AllowanceThousandths: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if err := restarted.Restore([]Resident{{Hold: later.Hold, State: Uncertain, SleptGeneration: 1}}, nil); err != nil {
		t.Fatal(err)
	}

	for name, p := range map[string]*Pool{"no restart": straight, "restart": restarted} {
		if err := p.Release(later.Hold); err != nil {
			t.Fatal(err)
		}
		u, err := p.Use()
		if err != nil {
			t.Fatal(err)
		}
		if want := (Use{Sleepers: 1, Headroom: Headroom{Free: 1, Protected: 1}}); u != want {
			t.Errorf("%s: after the release use is %+v, want %+v", name, u, want)
		}
		p.Drop(later.ID, 3)
		if u, _ := p.Use(); u.Sleepers != 1 {
			t.Errorf("%s: a drop at the failed generation left %d sleepers, want 1", name, u.Sleepers)
		}
		p.Drop(later.ID, 1)
		if u, _ := p.Use(); u != (Use{Headroom: Headroom{Free: 1}}) {
			t.Errorf("%s: a drop at the generation it slept at left %+v, want nothing held", name, u)
		}
		if _, err := p.Acquire(later); err == nil {
			t.Errorf("%s: the failed attempt was taken again", name)
		}
	}
}

// restartedWithAWait is a worker that restarted while team B's wake,
// first asked at t0, waited for the one floor a team A session holds.
func restartedWithAWait(t *testing.T) (*Pool, Ask) {
	t.Helper()
	waits := wake(teamB, "s", 1)
	before := newPool(t, 1, 1000, up(teamA, "busy"), sleeper(teamB, "s"))
	wantWaits(t, acquire(t, before, waits), ReasonNoFloor)

	p, err := New(Settings{CapacityMillicores: 500, FloorMillicores: 500, AllowanceThousandths: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Restore([]Resident{up(teamA, "busy"), sleeper(teamB, "s")}, nil); err != nil {
		t.Fatal(err)
	}
	return p, waits
}

func TestAWaitCancelledAfterARestartHasEnded(t *testing.T) {
	p, waits := restartedWithAWait(t)
	if err := p.Release(waits.Hold); err != nil {
		t.Fatal(err)
	}
	p.Sleep(hold(teamA, "busy", 1), false)
	wantErr(t, p, waits, ErrStale)
	wantUse(t, p, Use{Sleepers: 1, Headroom: Headroom{Free: 1, Protected: 1}})
}

func TestAWaitKeepsItsFirstAskAcrossARestart(t *testing.T) {
	p, waits := restartedWithAWait(t)
	p.Sleep(hold(teamA, "busy", 1), false)
	waits.Now = t0.Add(2 * time.Second)
	d := acquire(t, p, waits)
	if d != (Decision{Admitted: true, Measured: true, Wait: 2 * time.Second}) {
		t.Fatalf("the wake that waited across the restart gave %+v, want a measured wait of 2s", d)
	}

	week := Week{Wakes: 98}
	week, err := week.Add(d.Wait)
	if err != nil {
		t.Fatal(err)
	}
	next, err := Allowance{Thousandths: 500}.Step(1, week, true)
	if err != nil {
		t.Fatal(err)
	}
	if next.Thousandths != 600 {
		t.Fatalf("a week of %+v left the allowance at %d, want 600", week, next.Thousandths)
	}
}
