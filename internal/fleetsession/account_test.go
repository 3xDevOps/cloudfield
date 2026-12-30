package fleetsession

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
	"github.com/cloudfield-ai/cloudfield/internal/wakepool"
)

const (
	accountTeamA = teamkey.Key("taaaaaaaaaaaa")
	accountTeamB = teamkey.Key("tbbbbbbbbbbbb")
)

// countOnce stands in for a machine's projection: a floor not yet up
// counts as awake for a placement, and no sleeper counts for weight.
func countOnce(team teamslice.Team, use wakepool.TeamUse) (admission, weight teamslice.Team, err error) {
	if team.Awake != use.Awake {
		return admission, weight, errors.New("the machine and the floors count other sessions awake")
	}
	admission, weight = team, team
	admission.Awake += use.InFlight
	weight.Paused, weight.Stopped = 0, 0
	return admission, weight, nil
}

// accountBench is a machine of round figures, with two floors a core.
type accountBench struct {
	t      *testing.T
	path   string
	basis  Basis
	shares map[teamkey.Key]Share
	census Census
}

func newAccountBench(t *testing.T, cores, allowance int64) *accountBench {
	t.Helper()
	return &accountBench{
		t: t, path: filepath.Join(t.TempDir(), "attempts.json"),
		basis: Basis{
			Revision: "r1",
			Machine:  teamslice.Machine{PhysicalCores: cores, MemoryBytes: 64 << 30, DiskBytes: 1 << 40},
			Settings: teamslice.Settings{
				SlotFloorMilliCores: 500, FloorOversell: 1000, WakeAllowance: allowance, SlotMemBytes: 4 << 30,
				PausedMemAllowance: 750, SandboxProtectedBytes: 1 << 30, DiskPlaceStop: 900,
			},
		},
		shares: map[teamkey.Key]Share{},
	}
}

func (b *accountBench) open() *Accounts {
	b.t.Helper()
	a, err := OpenAccounts(AccountParts{
		Path: b.path, Project: countOnce,
		Basis: func() (Basis, error) { return b.basis, nil },
		Share: func(team teamkey.Key) (Share, bool, error) {
			s, ok := b.shares[team]
			return s, ok, nil
		},
		Census: func(context.Context) (Census, error) { return b.census, nil },
	})
	if err != nil {
		b.t.Fatal(err)
	}
	return a
}

func (b *accountBench) has(vms ...VM) { b.census.Sessions = vms }

func accountAsk(team teamkey.Key, session, key string, kind wakepool.Kind) Ask {
	return Ask{ID: wakepool.ID{Team: team, Session: session}, Generation: 1, Kind: kind, Key: key, Sandboxes: 1, Now: time.Unix(100, 0)}
}

func accountVM(team teamkey.Key, session string, state VMState) VM {
	return VM{ID: wakepool.ID{Team: team, Session: session}, Generation: 1, State: state}
}

func wantUse(t *testing.T, a *Accounts, awake, inFlight, uncertain, sleepers int64) {
	t.Helper()
	use, err := a.Use()
	if err != nil || use.Awake != awake || use.InFlight != inFlight || use.Uncertain != uncertain || use.Sleepers != sleepers {
		t.Fatalf("the pool counts %+v, %v, want %d awake, %d in flight, %d unsettled and %d asleep", use, err, awake, inFlight, uncertain, sleepers)
	}
}

func TestAStartSentAgainHoldsOneFloor(t *testing.T) {
	b := newAccountBench(t, 2, 0)
	b.shares[accountTeamA] = Share{PartMilli: 2000, Revision: "r1"}
	a := b.open()
	ask := accountAsk(accountTeamA, "run-a", "create-1", wakepool.Start)

	first, err := a.Begin(ask)
	if err != nil || !first.Admitted || first.Again || first.Hold.Attempt != 1 {
		t.Fatalf("the start: %+v, %v", first, err)
	}
	again, err := a.Begin(ask)
	if err != nil || !again.Admitted || !again.Again || again.Hold != first.Hold {
		t.Fatalf("the start sent again: %+v, %v", again, err)
	}
	wantUse(t, a, 0, 1, 0, 0)
	weight, err := a.Team(accountTeamA)
	if err != nil || weight.Awake != 0 || weight.PartMilli != 2000 {
		t.Fatalf("the team before its session is up: %+v, %v", weight, err)
	}

	other := ask
	other.Key = "create-2"
	if _, err = a.Begin(other); !errors.Is(err, wakepool.ErrBusy) {
		t.Fatalf("another start of the session: %v, want ErrBusy", err)
	}
	if err = a.Up(first.Hold); err != nil {
		t.Fatal(err)
	}
	if err = a.Up(first.Hold); err != nil {
		t.Fatalf("up, said again: %v", err)
	}
	b.has(accountVM(accountTeamA, "run-a", VMAwake))
	wantUse(t, a, 1, 0, 0, 0)
	if again, err = a.Begin(ask); err != nil || !again.Again {
		t.Fatalf("the start sent again once up: %+v, %v", again, err)
	}
	wantUse(t, a, 1, 0, 0, 0)
	if weight, err = a.Team(accountTeamA); err != nil || weight.Awake != 1 {
		t.Fatalf("the team with its session up: %+v, %v", weight, err)
	}
	if err = a.Failed(first.Hold); !errors.Is(err, wakepool.ErrAwake) {
		t.Fatalf("giving up a session that is up: %v, want ErrAwake", err)
	}
}

func TestAnAttemptKeepsItsFloorAcrossARestart(t *testing.T) {
	b := newAccountBench(t, 2, 0)
	b.shares[accountTeamA] = Share{PartMilli: 2000, Revision: "r1"}
	ask := accountAsk(accountTeamA, "run-a", "create-1", wakepool.Start)
	first, err := b.open().Begin(ask)
	if err != nil || !first.Admitted {
		t.Fatalf("the start: %+v, %v", first, err)
	}

	// The VM was made, and the machine stopped before it said the session
	// was up.
	b.has(accountVM(accountTeamA, "run-a", VMStopped))
	a := b.open()
	if holds := a.Unsettled(); len(holds) != 1 || holds[0] != first.Hold {
		t.Fatalf("unsettled after the restart: %+v", holds)
	}
	wantUse(t, a, 0, 0, 1, 0)
	again, err := a.Begin(ask)
	if err != nil || again.Admitted || !again.Unsettled || again.Hold != first.Hold {
		t.Fatalf("the start sent again after the restart: %+v, %v", again, err)
	}
	wantUse(t, a, 0, 0, 1, 0)
	if err = a.Up(first.Hold); err != nil {
		t.Fatal(err)
	}
	if len(a.Unsettled()) != 0 {
		t.Fatal("the attempt is still unsettled once up")
	}

	b.has(accountVM(accountTeamA, "run-a", VMAwake))
	a = b.open()
	wantUse(t, a, 1, 0, 0, 0)
	if hold, ok := a.Holding(first.Hold.ID); !ok || hold != first.Hold {
		t.Fatalf("the floor's attempt after a second restart: %+v, %v", hold, ok)
	}
	b.has(accountVM(accountTeamA, "run-a", VMPaused))
	if err = a.Slept(first.Hold, true); err != nil {
		t.Fatal(err)
	}

	a = b.open()
	wantUse(t, a, 0, 0, 0, 1)
	if _, err = a.Begin(ask); !errors.Is(err, wakepool.ErrStale) {
		t.Fatalf("the ended start sent again: %v, want ErrStale", err)
	}
	wake, err := a.Begin(accountAsk(accountTeamA, "run-a", "resume-1", wakepool.Wake))
	if err != nil || !wake.Admitted || !wake.Measured || wake.Hold.Attempt != 2 {
		t.Fatalf("the wake: %+v, %v", wake, err)
	}
	if err = a.Failed(wake.Hold); err != nil {
		t.Fatal(err)
	}
	wantUse(t, a, 0, 0, 0, 1)
}

func TestAnAwakeSessionWithNoAttemptIsCounted(t *testing.T) {
	b := newAccountBench(t, 2, 0)
	b.has(accountVM(accountTeamA, "run-a", VMAwake))
	a := b.open()
	wantUse(t, a, 1, 0, 0, 0)
	hold, ok := a.Holding(wakepool.ID{Team: accountTeamA, Session: "run-a"})
	if !ok || hold.Attempt != 1 {
		t.Fatalf("the session's attempt: %+v, %v", hold, ok)
	}
	wantUse(t, b.open(), 1, 0, 0, 0)
}

func TestAStartNeedsEveryTeamsPart(t *testing.T) {
	b := newAccountBench(t, 2, 0)
	b.has(accountVM(accountTeamB, "run-b", VMPaused))
	a := b.open()
	ask := accountAsk(accountTeamA, "run-a", "create-1", wakepool.Start)
	for _, c := range []struct {
		name      string
		own, peer *Share
		want      error
	}{
		{"no part", nil, &Share{Revision: "r1"}, ErrNoShare},
		{"a part of zero", &Share{Revision: "r1"}, &Share{Revision: "r1"}, ErrNoPart},
		{"a part of other figures", &Share{PartMilli: 1000, Revision: "r0"}, &Share{Revision: "r1"}, ErrShareRevision},
		{"another team with no part", &Share{PartMilli: 1000, Revision: "r1"}, nil, ErrNoShare},
		{"another team's part of other figures", &Share{PartMilli: 1000, Revision: "r1"}, &Share{Revision: "r0"}, ErrShareRevision},
	} {
		b.shares = map[teamkey.Key]Share{}
		if c.own != nil {
			b.shares[accountTeamA] = *c.own
		}
		if c.peer != nil {
			b.shares[accountTeamB] = *c.peer
		}
		if _, err := a.Begin(ask); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
		wantUse(t, a, 0, 0, 0, 1)
	}

	// A part of zero starts nothing and lets what is here go on: the other
	// team's session wakes with no part read, and its own part of zero
	// does not stop the first team's start.
	b.shares = map[teamkey.Key]Share{accountTeamA: {PartMilli: 1000, Revision: "r1"}, accountTeamB: {Revision: "r1"}}
	if got, err := a.Begin(ask); err != nil || !got.Admitted {
		t.Fatalf("the start with every part known: %+v, %v", got, err)
	}
	delete(b.shares, accountTeamB)
	wake, err := a.Begin(accountAsk(accountTeamB, "run-b", "resume-1", wakepool.Wake))
	if err != nil || !wake.Admitted {
		t.Fatalf("the wake with no part: %+v, %v", wake, err)
	}
	if _, err = a.Team(accountTeamB); !errors.Is(err, ErrNoShare) {
		t.Fatalf("the weight of a team with no part: %v, want ErrNoShare", err)
	}
}

func TestTwoTeamsShareTheMachinesFloors(t *testing.T) {
	b := newAccountBench(t, 1, 500)
	b.shares[accountTeamA] = Share{PartMilli: 2000, Revision: "r1"}
	b.shares[accountTeamB] = Share{PartMilli: 1000, Revision: "r1"}
	b.has(accountVM(accountTeamB, "run-b", VMPaused))
	a := b.open()

	// Two floors, one kept for the sleeper's wake.
	first, err := a.Begin(accountAsk(accountTeamA, "run-a", "create-1", wakepool.Start))
	if err != nil || !first.Admitted {
		t.Fatalf("the first start: %+v, %v", first, err)
	}
	second := accountAsk(accountTeamA, "run-c", "create-2", wakepool.Start)
	waits, err := a.Begin(second)
	if err != nil || waits.Admitted || waits.Reason != wakepool.ReasonHeadroom {
		t.Fatalf("the second start: %+v, %v", waits, err)
	}

	a = b.open()
	wantUse(t, a, 0, 0, 1, 1)
	if waits, err = a.Begin(second); err != nil || waits.Admitted || waits.Reason != wakepool.ReasonHeadroom || waits.Hold.Attempt != 1 {
		t.Fatalf("the second start after a restart: %+v, %v", waits, err)
	}
	other := second
	other.Key = "create-3"
	// Another start of the session takes the place of the one that waits.
	if waits, err = a.Begin(other); err != nil || waits.Admitted || waits.Hold.Attempt != 2 {
		t.Fatalf("another start of the session that waits: %+v, %v", waits, err)
	}
	wake, err := a.Begin(accountAsk(accountTeamB, "run-b", "resume-1", wakepool.Wake))
	if err != nil || !wake.Admitted {
		t.Fatalf("the sleeper's wake: %+v, %v", wake, err)
	}
	wantUse(t, a, 0, 1, 1, 0)

	// A third start of the first team is past the machine's CPU line.
	var refused *teamslice.Refused
	if _, err = a.Begin(accountAsk(accountTeamA, "run-d", "create-4", wakepool.Start)); !errors.As(err, &refused) || refused.Class != teamslice.ClassCPU {
		t.Fatalf("a start past the line: %v, want a refusal for CPU", err)
	}
	if err = a.Failed(waits.Hold); err != nil {
		t.Fatal(err)
	}
	if _, err = a.Begin(other); !errors.Is(err, wakepool.ErrStale) {
		t.Fatalf("the start that was given up, sent again: %v, want ErrStale", err)
	}
}

func TestAnAdmittedStartIsSettledOnce(t *testing.T) {
	b := newAccountBench(t, 1, 0)
	b.shares[accountTeamA] = Share{PartMilli: 1000, Revision: "r1"}
	a := b.open()
	ask := accountAsk(accountTeamA, "run-a", "create-1", wakepool.Start)
	settle, again, err := a.Admit(ask)
	if err != nil || again {
		t.Fatalf("the start: again %v, %v", again, err)
	}
	if err = settle(OutcomePending); err != nil {
		t.Fatal(err)
	}
	wantUse(t, a, 0, 1, 0, 0)

	// The VM is made; the machine restarts before its first boot.
	b.has(accountVM(accountTeamA, "run-a", VMStopped))
	a = b.open()
	if settle, again, err = a.Admit(ask); err != nil || !again {
		t.Fatalf("the start after a restart: again %v, %v", again, err)
	}
	if err = settle(OutcomeUp); err != nil {
		t.Fatal(err)
	}
	b.has(accountVM(accountTeamA, "run-a", VMAwake))
	wantUse(t, a, 1, 0, 0, 0)

	if _, _, err = a.Admit(accountAsk(accountTeamA, "run-b", "create-2", wakepool.Start)); err != nil {
		t.Fatal(err)
	}
	var waits *Waits
	if _, _, err = a.Admit(accountAsk(accountTeamA, "run-c", "create-3", wakepool.Start)); !errors.As(err, &waits) || waits.Reason != wakepool.ReasonNoFloor {
		t.Fatalf("a start with every floor held: %v, want one that waits for a floor", err)
	}
	b.has(accountVM(accountTeamA, "run-a", VMPaused))
	if err = a.Ended(wakepool.ID{Team: accountTeamA, Session: "run-a"}, 1, true); err != nil {
		t.Fatal(err)
	}
	wantUse(t, a, 0, 1, 0, 1)
}

func TestStartsAtOnceTakeNoMoreThanTheFloors(t *testing.T) {
	b := newAccountBench(t, 1, 0)
	b.shares[accountTeamA] = Share{PartMilli: 8000, Revision: "r1"}
	b.shares[accountTeamB] = Share{PartMilli: 8000, Revision: "r1"}
	a := b.open()
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		admitted int
	)
	for i, team := range []teamkey.Key{accountTeamA, accountTeamB, accountTeamA, accountTeamB, accountTeamA, accountTeamB} {
		session := "run-" + string(rune('a'+i))
		for range 3 {
			wg.Go(func() {
				got, err := a.Begin(accountAsk(team, session, "create-"+session, wakepool.Start))
				var refused *teamslice.Refused
				if err != nil && !errors.As(err, &refused) {
					t.Errorf("session %s: %v", session, err)
				}
				if got.Admitted && !got.Again {
					mu.Lock()
					admitted++
					mu.Unlock()
				}
			})
		}
	}
	wg.Wait()
	if admitted != 2 {
		t.Fatalf("%d starts were admitted to two floors", admitted)
	}
	wantUse(t, a, 0, 2, 0, 0)
}

func TestPlacementCensusRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newAccountBench(t, 2, 0)
		b.shares[accountTeamA] = Share{PartMilli: 2000, Revision: "r1"}
		a := b.open()
		first := accountAsk(accountTeamA, "run-a", "create-1", wakepool.Start)
		held, err := a.Begin(first)
		if err != nil || !held.Admitted {
			t.Fatalf("first start = %+v, %v", held, err)
		}
		next := accountAsk(accountTeamA, "run-b", "create-2", wakepool.Start)
		read := a.parts.Census
		a.parts.Census = func(ctx context.Context) (Census, error) {
			if _, ok := ctx.Deadline(); !ok {
				t.Fatal("missing census deadline")
			}
			<-ctx.Done()
			return Census{}, nil
		}
		if got, err := a.Begin(next); !errors.Is(err, context.DeadlineExceeded) || got.Admitted {
			t.Fatalf("second start = %+v, %v", got, err)
		}
		wantUse(t, a, 0, 1, 0, 0)
		if got, err := a.Begin(first); err != nil || !got.Again || got.Hold != held.Hold {
			t.Fatalf("repeat = %+v, %v", got, err)
		}
		a.parts.Census = read
		if got, err := a.Begin(next); err != nil || !got.Admitted || got.Again {
			t.Fatalf("retry = %+v, %v", got, err)
		}
		wantUse(t, a, 0, 2, 0, 0)
	})
}
