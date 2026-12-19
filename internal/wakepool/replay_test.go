package wakepool

import (
	"errors"
	"testing"
)

func TestARequestEndedBeforeTheLastIsRefused(t *testing.T) {
	p := newPool(t, 2, 1000, sleeper(teamA, "s"))
	for _, request := range []string{"r1", "r2"} {
		wantAdmitted(t, acquire(t, p, wake(teamA, "s", request)))
		if err := p.Awake(hold(teamA, "s", request)); err != nil {
			t.Fatal(err)
		}
		p.Sleep(hold(teamA, "s", request), true)
	}
	wantErr(t, p, wake(teamA, "s", "r1"), ErrStale)
	wantUse(t, p, Use{Sleepers: 1, Headroom: Headroom{Free: 2, Protected: 1}})
}

func TestAReleasedStartAskedAgainIsRefused(t *testing.T) {
	p := newPool(t, 2, 0)
	wantAdmitted(t, acquire(t, p, start(teamA, "new", "r1")))
	if err := p.Release(hold(teamA, "new", "r1")); err != nil {
		t.Fatal(err)
	}
	wantErr(t, p, start(teamA, "new", "r1"), ErrStale)
	wantUse(t, p, Use{Headroom: Headroom{Free: 2}})
}

func TestACancelledWaitAskedAgainIsRefused(t *testing.T) {
	p := newPool(t, 1, 0, up(teamA, "busy"))
	wantWaits(t, acquire(t, p, start(teamB, "new", "r1")), ReasonNoFloor)
	if err := p.Release(hold(teamB, "new", "r1")); err != nil {
		t.Fatal(err)
	}
	p.Sleep(hold(teamA, "busy", "r0"), false)
	wantErr(t, p, start(teamB, "new", "r1"), ErrStale)
	wantUse(t, p, Use{Headroom: Headroom{Free: 1}})
	if left := p.Waiting(); len(left) != 0 {
		t.Fatalf("%d requests wait", len(left))
	}
}

func TestAnUnsettledRequestAskedAgainIsNotAdmitted(t *testing.T) {
	p, err := New(Settings{CapacityMillicores: 1000, FloorMillicores: 500})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Restore([]Resident{{Hold: hold(teamA, "s", "r1"), State: Uncertain, Resumable: true}}); err != nil {
		t.Fatal(err)
	}
	d, err := p.Acquire(wake(teamA, "s", "r1"))
	if err != nil && !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	if d.Admitted {
		t.Fatalf("the unsettled request asked again gave %+v, want it left for the worker to settle", d)
	}
	wantUse(t, p, Use{Uncertain: 1, Headroom: Headroom{Free: 1}})
}
