package fleetsession

import (
	"errors"
	"math"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
	"github.com/cloudfield-ai/cloudfield/internal/wakepool"
)

func TestProjectFloors(t *testing.T) {
	team := teamslice.Team{Key: accountTeamA, PartMilli: 4500, Awake: 1, Paused: 2, Stopped: 3, MemberVMs: 1, Sandboxes: 8}
	admission, weight, err := ProjectFloors(team, wakepool.TeamUse{Awake: 2, InFlight: 2})
	wantAdmission, wantWeight := team, team
	wantAdmission.Awake = 4
	wantWeight.Paused, wantWeight.Stopped = 0, 0
	if err != nil || admission != wantAdmission || weight != wantWeight {
		t.Fatalf("admission %+v, weight %+v: %v", admission, weight, err)
	}
	for _, use := range []wakepool.TeamUse{{}, {Awake: -1}, {Awake: 1, InFlight: -1}, {Awake: 1, InFlight: math.MaxInt64 / 1000}, {Awake: math.MaxInt64, InFlight: 1}} {
		if _, _, err := ProjectFloors(team, use); err == nil {
			t.Errorf("accepted %+v", use)
		}
	}
}

func TestAnotherTeamStartsWhileAFinishedSessionHoldsRoom(t *testing.T) {
	b := newAccountBench(t, 1, 0)
	b.shares[accountTeamA] = Share{PartMilli: 1000, Revision: "r1"}
	b.shares[accountTeamB] = Share{PartMilli: 1000, Revision: "r1"}
	first := accountVM(accountTeamA, "run-a", VMAwake)
	b.has(first)
	a := b.open()
	first.State = VMStopped
	b.has(first)
	if w, err := a.Team(accountTeamA); err != nil || w.Awake != 0 {
		t.Fatalf("finished session weight %+v: %v", w, err)
	}
	ask := accountAsk(accountTeamB, "run-b", "create-b", wakepool.Start)
	b.basis.Machine.MemoryBytes = 7 << 30
	var refused *teamslice.Refused
	if _, err := a.Begin(ask); !errors.As(err, &refused) || refused.Class != teamslice.ClassMemory {
		t.Fatalf("two memory floors: %v", err)
	}
	b.basis.Machine.MemoryBytes = 8 << 30
	got, err := a.Begin(ask)
	if err != nil || !got.Admitted {
		t.Fatalf("second team: %+v, %v", got, err)
	}
	if err := a.Ended(first.ID, 2, false); err != nil {
		t.Fatal(err)
	}
	wantUse(t, a, 1, 1, 0, 0)
	for range 2 {
		if err := a.Ended(first.ID, 1, false); err != nil {
			t.Fatal(err)
		}
		wantUse(t, a, 0, 1, 0, 0)
	}
	b.has(accountVM(accountTeamB, "run-b", VMStopped))
	a = b.open()
	again, err := a.Begin(ask)
	if err != nil || !again.Unsettled || again.Hold != got.Hold {
		t.Fatalf("reopened start: %+v, %v", again, err)
	}
	wantUse(t, a, 0, 0, 1, 0)
	if w, err := a.Team(accountTeamB); err != nil || w.Awake != 0 {
		t.Fatalf("pending weight %+v: %v", w, err)
	}
	b.basis.Machine.MemoryBytes = 7 << 30
	if _, err := a.Begin(accountAsk(accountTeamA, "run-c", "create-c", wakepool.Start)); !errors.As(err, &refused) || refused.Class != teamslice.ClassMemory {
		t.Fatalf("memory with an unsettled start: %v", err)
	}
}
