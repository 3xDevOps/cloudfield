package teamslice

import (
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

const teamC teamkey.Key = "tcccccccccccc"

func takeIDs(takes []Take) []string {
	ids := make([]string, len(takes))
	for i, t := range takes {
		ids[i] = t.VM.ID
	}
	return ids
}

func TestMemoryOrder(t *testing.T) {
	at := func(minutes int) time.Time { return time.Unix(int64(minutes)*60, 0) }
	// Team A is 6 GiB over, team C 2 GiB over, team B inside.
	teams := []TeamMemory{
		{Key: teamA, UsedBytes: uint64(16 * gib), EntitledBytes: 10 * gib},
		{Key: teamB, UsedBytes: uint64(4 * gib), EntitledBytes: 10 * gib},
		{Key: teamC, UsedBytes: uint64(12 * gib), EntitledBytes: 10 * gib},
	}
	vms := []VM{
		{Team: teamB, ID: "b-working", State: AwakeWorking, MemoryBytes: 9 << 30},
		{Team: teamB, ID: "b-quiet", State: AwakeQuiet},
		{Team: teamB, ID: "b-paused-kept", State: Paused, PausedSince: at(1), KeepPaused: true},
		{Team: teamB, ID: "b-paused", State: Paused, PausedSince: at(2)},
		{Team: teamA, ID: "a-working-small", State: AwakeWorking, MemoryBytes: 1 << 30},
		{Team: teamC, ID: "c-working-large", State: AwakeWorking, MemoryBytes: 8 << 30},
		{Team: teamA, ID: "a-quiet", State: AwakeQuiet},
		{Team: teamC, ID: "c-quiet", State: AwakeQuiet},
		{Team: teamA, ID: "a-paused-new", State: Paused, PausedSince: at(50)},
		{Team: teamA, ID: "a-paused-kept", State: Paused, PausedSince: at(5), KeepPaused: true},
		{Team: teamA, ID: "a-paused-old", State: Paused, PausedSince: at(10)},
		{Team: teamC, ID: "c-paused-oldest", State: Paused, PausedSince: at(1)},
		{ID: "spare", State: Own},
	}
	takes := MemoryOrder(vms, teams)
	want := []string{
		"spare",
		"a-paused-old", "a-paused-new", "c-paused-oldest",
		"a-paused-kept",
		"a-quiet", "c-quiet",
		"c-working-large", "a-working-small",
		"b-paused", "b-paused-kept",
	}
	if got := takeIDs(takes); !slices.Equal(got, want) {
		t.Fatalf("order = %q\nwant    %q", got, want)
	}
	for _, take := range takes {
		wantAction := Stop
		if take.VM.KeepPaused || take.VM.State == AwakeWorking {
			wantAction = Save
		}
		// A memory image is only for a team over its entitlement: the
		// kept session of a team inside is named for the fault and left
		// as it is.
		if take.VM.ID == "b-paused-kept" {
			if take.Action == Save || take.Action == Stop || !take.OperatorFault {
				t.Errorf("%s: action %d, operator fault %v; want the fault and neither an image nor a stop", take.VM.ID, take.Action, take.OperatorFault)
			}
			continue
		}
		if take.Action != wantAction {
			t.Errorf("%s: action %d, want %d", take.VM.ID, take.Action, wantAction)
		}
		if take.OperatorFault != (take.VM.Team == teamB) {
			t.Errorf("%s: operator fault %v", take.VM.ID, take.OperatorFault)
		}
	}
}

// A team inside its entitlement loses no awake VM however short the
// machine is, and its paused VMs come only after every VM a team over its
// entitlement can give.
func TestMemoryOrderSparesATeamInsideItsEntitlement(t *testing.T) {
	teams := []TeamMemory{
		{Key: teamA, UsedBytes: uint64(64 * gib), EntitledBytes: 10 * gib},
		{Key: teamB, UsedBytes: uint64(10 * gib), EntitledBytes: 10 * gib},
	}
	var vms []VM
	for _, team := range []teamkey.Key{teamA, teamB} {
		for _, state := range []VMState{Paused, AwakeQuiet, AwakeWorking} {
			for _, id := range []string{"1", "2"} {
				vms = append(vms, VM{Team: team, ID: team.String() + "-" + id, State: state, Grew: true})
			}
		}
	}
	takes := MemoryOrder(vms, teams)
	lastA := -1
	for i, take := range takes {
		switch take.VM.Team {
		case teamA:
			lastA = i
			if take.OperatorFault {
				t.Fatalf("a VM of the team that is over is marked as an operator fault")
			}
		case teamB:
			if take.VM.State != Paused {
				t.Fatalf("an awake VM of a team inside its entitlement is in the order: %+v", take.VM)
			}
			if !take.OperatorFault {
				t.Fatalf("a paused VM of a team inside its entitlement is taken with no operator fault")
			}
			if i < 6 {
				t.Fatalf("team B's VM at place %d, before team A gave everything", i)
			}
		}
	}
	if lastA != 5 || len(takes) != 8 {
		t.Fatalf("%d takes, team A's last at %d", len(takes), lastA)
	}
}

// A key with no reading is no team that is over: nothing of it is taken
// but its paused VMs, as a fault.
func TestMemoryOrderWithNoTeamOver(t *testing.T) {
	vms := []VM{
		{Team: teamA, ID: "a-working", State: AwakeWorking},
		{Team: teamA, ID: "a-paused", State: Paused},
		{ID: "spare", State: Own},
	}
	takes := MemoryOrder(vms, nil)
	if got := takeIDs(takes); !slices.Equal(got, []string{"spare", "a-paused"}) || !takes[1].OperatorFault {
		t.Fatalf("takes = %+v", takes)
	}
}

func TestBrake(t *testing.T) {
	teams := []TeamMemory{
		{Key: teamA, UsedBytes: uint64(16 * gib), EntitledBytes: 10 * gib},
		{Key: teamB, UsedBytes: uint64(4 * gib), EntitledBytes: 10 * gib},
	}
	vms := []VM{
		{Team: teamA, ID: "a-grew", State: AwakeWorking, Grew: true},
		{Team: teamA, ID: "a-still", State: AwakeWorking},
		{Team: teamB, ID: "b-grew", State: AwakeWorking, Grew: true},
		{Team: teamB, ID: "b-still", State: AwakeWorking},
		{ID: "spare-grew", State: Own, Grew: true},
	}
	ids := func(vms []VM) []string {
		out := make([]string, len(vms))
		for i, v := range vms {
			out[i] = v.ID
		}
		return out
	}
	freeze, fault := Brake(vms, teams, false)
	if got := ids(freeze); !slices.Equal(got, []string{"a-grew"}) || fault {
		t.Fatalf("above half the floor: %q, fault %v", got, fault)
	}
	freeze, fault = Brake(vms, teams, true)
	if got := ids(freeze); !slices.Equal(got, []string{"a-grew", "b-grew", "spare-grew"}) || !fault {
		t.Fatalf("below half the floor: %q, fault %v", got, fault)
	}
	// Below half the floor is the machine's fault whoever grew.
	freeze, fault = Brake(vms[:2], teams, true)
	if got := ids(freeze); !slices.Equal(got, []string{"a-grew"}) || !fault {
		t.Fatalf("below half the floor, only the over team grew: %q, fault %v", got, fault)
	}
	freeze, fault = Brake(vms[:2], teams, false)
	if got := ids(freeze); !slices.Equal(got, []string{"a-grew"}) || fault {
		t.Fatalf("above half the floor, only the over team grew: %q, fault %v", got, fault)
	}
	// So is being there at all, on a check where nothing grew.
	if freeze, fault = Brake(vms[1:2], teams, true); len(freeze) != 0 || !fault {
		t.Fatalf("below half the floor with nothing grown: %v, fault %v", freeze, fault)
	}
	if freeze, fault = Brake(vms[1:2], teams, false); len(freeze) != 0 || fault {
		t.Fatalf("above half the floor with nothing grown: %v, fault %v", freeze, fault)
	}
}
