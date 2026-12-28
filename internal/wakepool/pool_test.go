package wakepool

import (
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

const (
	teamA teamkey.Key = "taaaaaaaaaaaa"
	teamB teamkey.Key = "tbbbbbbbbbbbb"
)

var t0 = time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)

// hold is a attempt for a session at generation 1, which every session of
// these tests keeps from one wake to the next.
func hold(team teamkey.Key, session string, attempt uint64) Hold {
	return Hold{ID: ID{Team: team, Session: session}, Generation: 1, Attempt: attempt}
}

func sleeper(team teamkey.Key, session string) Resident {
	return Resident{Hold: hold(team, session, 0), State: Sleeping}
}

// up is a session awake since before the restart, as attempt 1.
func up(team teamkey.Key, session string) Resident {
	return Resident{Hold: hold(team, session, 1), State: Awake}
}

func start(team teamkey.Key, session string, attempt uint64) Ask {
	return Ask{Hold: hold(team, session, attempt), Kind: Start, Now: t0}
}

func wake(team teamkey.Key, session string, attempt uint64) Ask {
	return Ask{Hold: hold(team, session, attempt), Kind: Wake, Now: t0}
}

// newPool is a restored pool with that many floors of 500 millicores.
func newPool(t *testing.T, floors, allowance int64, residents ...Resident) *Pool {
	t.Helper()
	p, err := New(Settings{CapacityMillicores: floors * 500, FloorMillicores: 500, AllowanceThousandths: allowance})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Restore(residents, nil, nil); err != nil {
		t.Fatal(err)
	}
	return p
}

func acquire(t *testing.T, p *Pool, a Ask) Decision {
	t.Helper()
	d, err := p.Acquire(a)
	if err != nil {
		t.Fatalf("acquire %s of %s for attempt %d: %v", a.ID.Session, a.ID.Team, a.Attempt, err)
	}
	return d
}

func wantUse(t *testing.T, p *Pool, want Use) {
	t.Helper()
	got, err := p.Use()
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("use is %+v, want %+v", got, want)
	}
}

func wantWaits(t *testing.T, d Decision, reason Reason) {
	t.Helper()
	if d != (Decision{Reason: reason}) {
		t.Fatalf("decision is %+v, want a wait for %q", d, reason)
	}
}

func wantAdmitted(t *testing.T, d Decision) {
	t.Helper()
	if !d.Admitted || d.Reason != "" {
		t.Fatalf("decision is %+v, want admitted", d)
	}
}

func wantErr(t *testing.T, p *Pool, a Ask, want error) {
	t.Helper()
	if _, err := p.Acquire(a); !errors.Is(err, want) {
		t.Fatalf("acquire %s for attempt %d gave %v, want %v", a.ID.Session, a.Attempt, err, want)
	}
}

func TestNoAskBeforeRestore(t *testing.T) {
	p, err := New(Settings{CapacityMillicores: 1000, FloorMillicores: 500})
	if err != nil {
		t.Fatal(err)
	}
	wantErr(t, p, start(teamA, "new", 1), ErrNotRestored)
	if err := p.Restore(nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	wantAdmitted(t, acquire(t, p, start(teamA, "new", 1)))
}

func TestTwoTeamsDrawOnOneHeadroom(t *testing.T) {
	p := newPool(t, 2, 500, sleeper(teamA, "s"), sleeper(teamB, "s"))
	wantUse(t, p, Use{Sleepers: 2, Headroom: Headroom{Free: 2, Protected: 1}})

	wantAdmitted(t, acquire(t, p, start(teamA, "new", 1)))
	wantWaits(t, acquire(t, p, start(teamB, "new", 1)), ReasonHeadroom)
	wantUse(t, p, Use{InFlight: 1, Sleepers: 2, Headroom: Headroom{Free: 1, Protected: 1}})

	wantAdmitted(t, acquire(t, p, wake(teamB, "s", 1)))
	wantWaits(t, acquire(t, p, wake(teamA, "s", 1)), ReasonNoFloor)
	wantUse(t, p, Use{InFlight: 2, Sleepers: 1})

	p.Sleep(hold(teamB, "s", 1), true)
	wantAdmitted(t, acquire(t, p, wake(teamA, "s", 1)))
	wantUse(t, p, Use{InFlight: 2, Sleepers: 1})
}

func TestStartsLeaveTheHeadroomOfBeforeTheStart(t *testing.T) {
	p := newPool(t, 3, 1000, sleeper(teamA, "s1"), sleeper(teamB, "s2"))
	wantAdmitted(t, acquire(t, p, start(teamA, "n1", 1)))
	wantWaits(t, acquire(t, p, start(teamA, "n2", 1)), ReasonHeadroom)
	wantWaits(t, acquire(t, p, start(teamB, "n3", 1)), ReasonHeadroom)
	wantUse(t, p, Use{InFlight: 1, Sleepers: 2, Headroom: Headroom{Free: 2, Protected: 2}})
}

func TestAnAttemptAgainHoldsOneFloor(t *testing.T) {
	p := newPool(t, 4, 1000, sleeper(teamA, "s"))
	first := acquire(t, p, wake(teamA, "s", 1))
	if first != (Decision{Admitted: true, Measured: true}) {
		t.Fatalf("the first answer is %+v, want admitted with a measured wait of 0", first)
	}
	if again := acquire(t, p, wake(teamA, "s", 1)); again != (Decision{Admitted: true, Again: true}) {
		t.Fatalf("the attempt again gave %+v, want admitted and not measured", again)
	}
	wantUse(t, p, Use{InFlight: 1, Headroom: Headroom{Free: 3}})

	for range 2 {
		if err := p.Awake(hold(teamA, "s", 1)); err != nil {
			t.Fatal(err)
		}
	}
	if again := acquire(t, p, wake(teamA, "s", 1)); again != (Decision{Admitted: true, Again: true}) {
		t.Fatalf("the attempt again while awake gave %+v", again)
	}
	wantErr(t, p, wake(teamA, "s", 2), ErrBusy)
	wantUse(t, p, Use{Awake: 1, Headroom: Headroom{Free: 3}})

	p.Sleep(hold(teamA, "s", 1), true)
	p.Sleep(hold(teamA, "s", 1), true)
	wantUse(t, p, Use{Sleepers: 1, Headroom: Headroom{Free: 4, Protected: 1}})
	wantErr(t, p, wake(teamA, "s", 1), ErrStale)
	wantUse(t, p, Use{Sleepers: 1, Headroom: Headroom{Free: 4, Protected: 1}})
}

// A session sleeps and wakes twice at one generation. Nothing that names
// the first wake settles the second.
func TestAnEndedAttemptSettlesNothingOfTheNext(t *testing.T) {
	p := newPool(t, 2, 1000, sleeper(teamA, "s"))
	r1, r2 := hold(teamA, "s", 1), hold(teamA, "s", 2)
	wantAdmitted(t, acquire(t, p, wake(teamA, "s", 1)))
	if err := p.Awake(r1); err != nil {
		t.Fatal(err)
	}
	p.Sleep(r1, true)

	second := acquire(t, p, wake(teamA, "s", 2))
	if !second.Measured {
		t.Fatalf("the second wake gave %+v, want its own measure", second)
	}
	inFlight := Use{InFlight: 1, Headroom: Headroom{Free: 1}}
	if err := p.Awake(r1); !errors.Is(err, ErrNoHold) {
		t.Fatalf("awake for the ended attempt gave %v, want ErrNoHold", err)
	}
	if err := p.Release(r1); err != nil {
		t.Fatal(err)
	}
	p.Sleep(r1, false)
	p.Drop(r1.ID, 1)
	wantUse(t, p, inFlight)

	if err := p.Awake(r2); err != nil {
		t.Fatal(err)
	}
	if err := p.Release(r1); err != nil {
		t.Fatal(err)
	}
	p.Sleep(r1, true)
	wantUse(t, p, Use{Awake: 1, Headroom: Headroom{Free: 1}})
	if err := p.Release(r2); !errors.Is(err, ErrAwake) {
		t.Fatalf("release while awake gave %v, want ErrAwake", err)
	}
	wantUse(t, p, Use{Awake: 1, Headroom: Headroom{Free: 1}})
}

func TestAnotherTeamOrGenerationSettlesNothing(t *testing.T) {
	p := newPool(t, 4, 1000, sleeper(teamA, "s"), sleeper(teamB, "s"))
	wantAdmitted(t, acquire(t, p, wake(teamA, "s", 1)))
	inFlight := Use{InFlight: 1, Sleepers: 1, Headroom: Headroom{Free: 3, Protected: 1}}

	earlier, later := hold(teamA, "s", 1), hold(teamA, "s", 1)
	earlier.Generation, later.Generation = 0, 2
	for name, other := range map[string]Hold{
		"the other team":        hold(teamB, "s", 1),
		"an earlier generation": earlier,
		"a later generation":    later,
		"no such session":       hold(teamA, "none", 1),
	} {
		if err := p.Awake(other); !errors.Is(err, ErrNoHold) {
			t.Errorf("awake for %s gave %v, want ErrNoHold", name, err)
		}
		if err := p.Release(other); err != nil {
			t.Errorf("release for %s: %v", name, err)
		}
		p.Sleep(other, false)
	}
	wantUse(t, p, inFlight)

	for range 2 {
		if err := p.Release(hold(teamA, "s", 1)); err != nil {
			t.Fatal(err)
		}
	}
	wantUse(t, p, Use{Sleepers: 2, Headroom: Headroom{Free: 4, Protected: 2}})
	if err := p.Awake(hold(teamA, "s", 1)); !errors.Is(err, ErrNoHold) {
		t.Fatalf("awake after the release gave %v, want ErrNoHold", err)
	}
	wantErr(t, p, wake(teamA, "s", 1), ErrStale)
	wantAdmitted(t, acquire(t, p, wake(teamA, "s", 2)))
}

func TestAnAskForAnEarlierGenerationIsStale(t *testing.T) {
	p := newPool(t, 4, 1000, sleeper(teamA, "s"))
	next := wake(teamA, "s", 1)
	next.Generation = 3
	wantAdmitted(t, acquire(t, p, next))
	wantErr(t, p, wake(teamA, "s", 1), ErrStale)
	wantErr(t, p, wake(teamA, "s", 2), ErrStale)
	wantUse(t, p, Use{InFlight: 1, Headroom: Headroom{Free: 3}})
}

func TestAFailedStartIsForgotten(t *testing.T) {
	p := newPool(t, 1, 0)
	wantAdmitted(t, acquire(t, p, start(teamA, "new", 1)))
	wantWaits(t, acquire(t, p, start(teamB, "new", 1)), ReasonNoFloor)
	if err := p.Release(hold(teamA, "new", 1)); err != nil {
		t.Fatal(err)
	}
	wantAdmitted(t, acquire(t, p, start(teamB, "new", 1)))
	wantUse(t, p, Use{InFlight: 1})
}

func TestWaitingListsPeopleFirstAndAdmitsWhoeverAsks(t *testing.T) {
	p := newPool(t, 1, 1000, up(teamA, "busy"), sleeper(teamA, "helper"), sleeper(teamB, "lead1"), sleeper(teamA, "lead2"))
	helper := wake(teamA, "helper", 1)
	helper.Unattended = true
	for i, a := range []Ask{helper, wake(teamB, "lead1", 1), wake(teamA, "lead2", 1)} {
		a.Now = t0.Add(time.Duration(i) * time.Millisecond)
		wantWaits(t, acquire(t, p, a), ReasonNoFloor)
	}
	order := func() []string {
		var out []string
		for _, w := range p.Waiting() {
			out = append(out, w.ID.Session)
		}
		return out
	}
	if got, want := order(), []string{"lead1", "lead2", "helper"}; !slices.Equal(got, want) {
		t.Fatalf("attempts are listed %v, want %v", got, want)
	}

	p.Sleep(hold(teamA, "busy", 1), false)
	wantAdmitted(t, acquire(t, p, helper))
	if got, want := order(), []string{"lead1", "lead2"}; !slices.Equal(got, want) {
		t.Fatalf("attempts are listed %v, want %v", got, want)
	}
}

func TestAWakeThatWaitedIsMeasuredOnceFromItsFirstAsk(t *testing.T) {
	p := newPool(t, 1, 1000, up(teamA, "busy"), sleeper(teamB, "s"))
	a := wake(teamB, "s", 1)
	for _, after := range []time.Duration{0, 400 * time.Millisecond, time.Hour} {
		a.Now = t0.Add(after)
		wantWaits(t, acquire(t, p, a), ReasonNoFloor)
	}
	p.Sleep(hold(teamA, "busy", 1), false)
	a.Now = t0.Add(time.Hour + 1500*time.Millisecond)
	if d := acquire(t, p, a); d != (Decision{Admitted: true, Measured: true, Wait: time.Hour + 1500*time.Millisecond}) {
		t.Fatalf("the admitting answer is %+v, want the whole wait measured", d)
	}
	a.Now = t0.Add(2 * time.Hour)
	if again := acquire(t, p, a); again != (Decision{Admitted: true, Again: true}) {
		t.Fatalf("the attempt again gave %+v, want admitted and not measured", again)
	}

	p.Sleep(a.Hold, false)
	if d := acquire(t, p, start(teamA, "new", 1)); d != (Decision{Admitted: true}) {
		t.Fatalf("a start gave %+v, want admitted and not measured", d)
	}
}

func TestACancelledWaitEndsAndAnOlderCancelLeavesTheNextWait(t *testing.T) {
	p := newPool(t, 1, 1000, up(teamA, "busy"), sleeper(teamB, "s"))
	wantWaits(t, acquire(t, p, wake(teamB, "s", 1)), ReasonNoFloor)
	wantErr(t, p, wake(teamB, "s", 2), ErrBusy)
	if err := p.Release(hold(teamB, "s", 1)); err != nil {
		t.Fatal(err)
	}
	if left := p.Waiting(); len(left) != 0 {
		t.Fatalf("%d attempts wait after the cancel", len(left))
	}

	second := wake(teamB, "s", 2)
	second.Now = t0.Add(time.Second)
	wantWaits(t, acquire(t, p, second), ReasonNoFloor)
	if err := p.Release(hold(teamB, "s", 1)); err != nil {
		t.Fatal(err)
	}
	if left := p.Waiting(); len(left) != 1 || left[0].Hold != second.Hold || !left[0].Since.Equal(second.Now) {
		t.Fatalf("after the older cancel the attempts that wait are %+v", left)
	}

	p.Sleep(hold(teamA, "busy", 1), false)
	second.Now = t0.Add(3 * time.Second)
	if d := acquire(t, p, second); d != (Decision{Admitted: true, Measured: true, Wait: 2 * time.Second}) {
		t.Fatalf("the second wake gave %+v, want its own wait of 2s", d)
	}
	wantUse(t, p, Use{InFlight: 1})
}

func TestAStartThatWaitsForHeadroomDoesNotHoldAWake(t *testing.T) {
	p := newPool(t, 2, 1000, up(teamA, "busy"), sleeper(teamB, "s"))
	wantWaits(t, acquire(t, p, start(teamA, "new", 1)), ReasonHeadroom)
	wantAdmitted(t, acquire(t, p, wake(teamB, "s", 1)))
	wantWaits(t, acquire(t, p, start(teamA, "new", 1)), ReasonNoFloor)
}

// The caller holds a team to its own ceiling with what TeamUse counts. A
// team at its ceiling asks for nothing, and the other team's wake goes on.
func TestATeamAtItsOwnLimitHoldsNoOtherTeam(t *testing.T) {
	p := newPool(t, 4, 1000, up(teamA, "a1"), sleeper(teamA, "a2"), sleeper(teamB, "b1"))
	wantAdmitted(t, acquire(t, p, start(teamA, "a3", 1)))
	const ceiling = 2
	if u := p.TeamUse(teamA); u != (TeamUse{Awake: 1, InFlight: 1}) || u.Awake+u.InFlight < ceiling {
		t.Fatalf("team A holds %+v, want 1 awake and 1 in flight", u)
	}
	if u := p.TeamUse(teamB); u != (TeamUse{}) {
		t.Fatalf("team B holds %+v, want nothing", u)
	}
	wantAdmitted(t, acquire(t, p, wake(teamB, "b1", 1)))
	wantUse(t, p, Use{Awake: 1, InFlight: 2, Sleepers: 1, Headroom: Headroom{Free: 1, Protected: 1}})

	p.Sleep(hold(teamA, "a1", 1), true)
	if u := p.TeamUse(teamA); u != (TeamUse{InFlight: 1}) {
		t.Fatalf("team A holds %+v, want 1 in flight", u)
	}
	wantAdmitted(t, acquire(t, p, wake(teamA, "a2", 1)))
}

func TestRestoreChargesWhatARestartLeftUnsettled(t *testing.T) {
	p, err := New(Settings{CapacityMillicores: 2500, FloorMillicores: 500, AllowanceThousandths: 1000})
	if err != nil {
		t.Fatal(err)
	}
	waking := Resident{Hold: hold(teamA, "waking", 7), State: Uncertain, SleptGeneration: 1}
	starting := Resident{Hold: hold(teamB, "starting", 1), State: Uncertain}
	landed := Resident{Hold: hold(teamB, "landed", 2), State: Uncertain}
	residents := []Resident{up(teamA, "up"), sleeper(teamB, "asleep"), waking, starting, landed}
	ended := []Hold{hold(teamB, "asleep", 3), hold(teamA, "gone", 4), hold(teamA, "waking", 6)}
	for name, bad := range map[string]struct {
		residents []Resident
		ended     []Hold
	}{
		"a session listed twice":           {append(residents, up(teamA, "up")), nil},
		"a session awake for no attempt":   {[]Resident{{Hold: hold(teamA, "up", 0), State: Awake}}, nil},
		"a sleeper with an attempt":        {[]Resident{{Hold: hold(teamA, "s", 1), State: Sleeping}}, nil},
		"a session in no state":            {[]Resident{{Hold: hold(teamA, "up", 1)}}, nil},
		"a session at generation 0":        {[]Resident{{Hold: Hold{ID: up(teamA, "up").ID, Attempt: 1}, State: Awake}}, nil},
		"a wake that slept after its own":  {[]Resident{{Hold: hold(teamA, "s", 1), State: Uncertain, SleptGeneration: 2}}, nil},
		"an awake session to sleep again":  {[]Resident{{Hold: hold(teamA, "up", 1), State: Awake, SleptGeneration: 1}}, nil},
		"a sleeper to sleep again":         {[]Resident{{Hold: hold(teamA, "s", 0), State: Sleeping, SleptGeneration: 1}}, nil},
		"an ended attempt at generation 0": {nil, []Hold{{ID: up(teamA, "gone").ID, Attempt: 1}}},
		"an ended attempt listed twice":    {nil, []Hold{hold(teamA, "gone", 4), hold(teamA, "gone", 5)}},
		"an ended attempt 0":               {nil, []Hold{hold(teamA, "gone", 0)}},
		"a floor held by an ended attempt": {residents, []Hold{hold(teamA, "waking", 7)}},
	} {
		if err := p.Restore(bad.residents, bad.ended, nil); err == nil {
			t.Fatalf("%s was restored", name)
		}
	}
	if err := p.Restore(residents, ended, nil); err != nil {
		t.Fatal(err)
	}
	if err := p.Restore(residents, ended, nil); err == nil {
		t.Fatal("the pool was restored twice")
	}
	unsettled := Use{Awake: 1, Uncertain: 3, Sleepers: 1, Headroom: Headroom{Free: 1, Protected: 1}}
	wantUse(t, p, unsettled)
	if u := p.TeamUse(teamB); u != (TeamUse{InFlight: 2}) {
		t.Fatalf("team B holds %+v, want 2 in flight", u)
	}
	wantWaits(t, acquire(t, p, start(teamA, "new", 1)), ReasonHeadroom)

	for _, again := range []Ask{wake(teamA, "waking", 7), start(teamB, "starting", 1), start(teamB, "landed", 2)} {
		if d := acquire(t, p, again); d != (Decision{Unsettled: true}) {
			t.Fatalf("the unsettled attempt of %s asked again gave %+v, want unsettled only", again.ID.Session, d)
		}
	}
	if d := acquire(t, p, start(teamA, "up", 1)); d != (Decision{Admitted: true, Again: true}) {
		t.Fatalf("the awake session's attempt asked again gave %+v, want admitted again", d)
	}
	wantErr(t, p, wake(teamA, "waking", 8), ErrBusy)
	wantErr(t, p, wake(teamA, "waking", 6), ErrStale)
	wantErr(t, p, wake(teamB, "asleep", 3), ErrStale)
	wantErr(t, p, wake(teamB, "asleep", 2), ErrStale)
	wantErr(t, p, start(teamA, "gone", 4), ErrStale)
	wantErr(t, p, start(teamB, "landed", 1), ErrStale)
	for _, before := range []Hold{hold(teamA, "waking", 6), hold(teamB, "landed", 1), hold(teamB, "asleep", 3), hold(teamA, "gone", 4)} {
		if err := p.Awake(before); !errors.Is(err, ErrNoHold) {
			t.Fatalf("awake for attempt %d of %s from before the restart gave %v, want ErrNoHold", before.Attempt, before.ID.Session, err)
		}
		if err := p.Release(before); err != nil {
			t.Fatal(err)
		}
		p.Sleep(before, false)
	}
	wantUse(t, p, unsettled)

	if err := p.Awake(landed.Hold); err != nil {
		t.Fatal(err)
	}
	if d := acquire(t, p, start(teamB, "landed", 2)); d != (Decision{Admitted: true, Again: true}) {
		t.Fatalf("the settled attempt asked again gave %+v, want admitted again", d)
	}
	for range 2 {
		if err := p.Release(starting.Hold); err != nil {
			t.Fatal(err)
		}
		if err := p.Release(waking.Hold); err != nil {
			t.Fatal(err)
		}
	}
	wantUse(t, p, Use{Awake: 2, Sleepers: 2, Headroom: Headroom{Free: 3, Protected: 2}})
	wantErr(t, p, wake(teamA, "waking", 7), ErrStale)
	wantErr(t, p, start(teamB, "starting", 1), ErrStale)
	if d := acquire(t, p, wake(teamA, "waking", 8)); d != (Decision{Admitted: true, Measured: true}) {
		t.Fatalf("the next wake gave %+v, want admitted and measured", d)
	}
	if d := acquire(t, p, wake(teamB, "asleep", 4)); d != (Decision{Admitted: true, Measured: true}) {
		t.Fatalf("the sleeper's next wake gave %+v, want admitted and measured", d)
	}
	wantAdmitted(t, acquire(t, p, start(teamA, "gone", 5)))
}

func TestConfigurePutsNewFiguresIntoForce(t *testing.T) {
	p := newPool(t, 2, 1000, sleeper(teamA, "s1"), sleeper(teamB, "s2"))
	wantWaits(t, acquire(t, p, start(teamA, "new", 1)), ReasonHeadroom)
	set := Settings{CapacityMillicores: 1000, FloorMillicores: 500, AllowanceThousandths: 500}
	if err := p.Configure(set); err != nil {
		t.Fatal(err)
	}
	wantAdmitted(t, acquire(t, p, start(teamA, "new", 1)))

	set.MemberMillicores = 1000
	if err := p.Configure(set); err != nil {
		t.Fatal(err)
	}
	wantUse(t, p, Use{InFlight: 1, Sleepers: 2})
	wantWaits(t, acquire(t, p, wake(teamB, "s2", 1)), ReasonNoFloor)

	for name, change := range map[string]func(*Settings){
		"no floor":        func(s *Settings) { s.FloorMillicores = 0 },
		"allowance over":  func(s *Settings) { s.AllowanceThousandths = 1001 },
		"negative member": func(s *Settings) { s.MemberMillicores = -1 },
	} {
		bad := set
		change(&bad)
		if err := p.Configure(bad); err == nil {
			t.Errorf("%s: configured", name)
		}
		if _, err := New(bad); err == nil {
			t.Errorf("%s: made a pool", name)
		}
	}
}

func TestDropForgetsASleeperOfThatGenerationOnly(t *testing.T) {
	p := newPool(t, 2, 1000, up(teamA, "busy"), up(teamB, "up"), sleeper(teamA, "s"), sleeper(teamB, "going"))
	wantWaits(t, acquire(t, p, wake(teamB, "going", 1)), ReasonNoFloor)
	before := Use{Awake: 2, Sleepers: 2}
	p.Drop(hold(teamB, "going", 0).ID, 0)
	p.Drop(hold(teamB, "going", 0).ID, 2)
	p.Drop(hold(teamB, "up", 0).ID, 1)
	wantUse(t, p, before)
	if left := p.Waiting(); len(left) != 1 {
		t.Fatalf("%d attempts wait, want the one for the sleeper", len(left))
	}

	p.Drop(hold(teamB, "going", 0).ID, 1)
	wantUse(t, p, Use{Awake: 2, Sleepers: 1})
	if left := p.Waiting(); len(left) != 0 {
		t.Fatalf("%d attempts wait for a dropped session", len(left))
	}

	p.Sleep(hold(teamA, "busy", 1), false)
	wantAdmitted(t, acquire(t, p, wake(teamA, "s", 1)))
	p.Drop(hold(teamA, "s", 0).ID, 1)
	wantUse(t, p, Use{Awake: 1, InFlight: 1})
}

func TestAcquireRefusesAnAskItCannotPlace(t *testing.T) {
	p := newPool(t, 2, 1000, sleeper(teamA, "s"))
	for name, change := range map[string]func(*Ask){
		"no team":       func(a *Ask) { a.ID.Team = "" },
		"a bad team":    func(a *Ask) { a.ID.Team = "team-a" },
		"no session":    func(a *Ask) { a.ID.Session = "" },
		"no attempt":    func(a *Ask) { a.Attempt = 0 },
		"generation 0":  func(a *Ask) { a.Generation = 0 },
		"no kind":       func(a *Ask) { a.Kind = 0 },
		"unknown kind":  func(a *Ask) { a.Kind = 3 },
		"no time":       func(a *Ask) { a.Now = time.Time{} },
		"unknown wake":  func(a *Ask) { a.Kind = Wake },
		"resident":      func(a *Ask) { a.ID.Session = "s" },
		"other's sleep": func(a *Ask) { a.ID, a.Kind = hold(teamB, "s", 0).ID, Wake },
	} {
		a := start(teamA, "new", 1)
		change(&a)
		if _, err := p.Acquire(a); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	wantUse(t, p, Use{Sleepers: 1, Headroom: Headroom{Free: 2, Protected: 1}})
	if left := p.Waiting(); len(left) != 0 {
		t.Fatalf("%d refused asks wait", len(left))
	}
}

// Eight floors, six sleepers with a whole floor each: of twenty starts and
// six wakes asked at once, each from two goroutines, every wake gets a
// floor and the starts share the two outside the headroom.
func TestStartsAndWakesAtOnceSpendEachFloorOnce(t *testing.T) {
	const floors, sleepers, starts = 8, 6, 20
	teams := []teamkey.Key{teamA, teamB}
	var residents []Resident
	var asks []Ask
	for i := range sleepers {
		residents = append(residents, sleeper(teams[i%2], string(rune('a'+i))))
		asks = append(asks, wake(teams[i%2], string(rune('a'+i)), 1))
	}
	for i := range starts {
		asks = append(asks, start(teams[i%2], "new"+string(rune('a'+i)), 1))
	}
	p := newPool(t, floors, 1000, residents...)

	var mu sync.Mutex
	admitted := map[ID]int{}
	measured := map[ID]int{}
	for round := range 4 {
		var wg sync.WaitGroup
		for _, a := range asks {
			a.Now = t0.Add(time.Duration(round) * time.Second)
			for range 2 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					d, err := p.Acquire(a)
					if err != nil {
						t.Error(err)
						return
					}
					if d.Admitted && a.Kind == Wake {
						if err := p.Awake(a.Hold); err != nil {
							t.Error(err)
						}
					}
					mu.Lock()
					defer mu.Unlock()
					if d.Admitted {
						admitted[a.ID]++
					}
					if d.Measured {
						measured[a.ID]++
					}
				}()
			}
		}
		wg.Wait()
		u, err := p.Use()
		if err != nil {
			t.Fatal(err)
		}
		if u.Awake+u.InFlight > floors {
			t.Fatalf("round %d: %d floors held of %d", round, u.Awake+u.InFlight, floors)
		}
	}
	var wakes, started int
	for _, a := range asks {
		switch {
		case admitted[a.ID] == 0:
		case a.Kind == Wake:
			wakes++
			if measured[a.ID] != 1 {
				t.Errorf("wake %s was measured %d times", a.ID.Session, measured[a.ID])
			}
		default:
			started++
			if measured[a.ID] != 0 {
				t.Errorf("start %s was measured", a.ID.Session)
			}
		}
	}
	if wakes != sleepers || started != floors-sleepers {
		t.Fatalf("%d wakes and %d starts admitted, want %d and %d", wakes, started, sleepers, floors-sleepers)
	}
	wantUse(t, p, Use{Awake: sleepers, InFlight: floors - sleepers})
	if waiting := len(p.Waiting()); waiting != starts-(floors-sleepers) {
		t.Fatalf("%d starts wait, want %d", waiting, starts-(floors-sleepers))
	}
}
