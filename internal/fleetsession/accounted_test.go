package fleetsession

import (
	"path/filepath"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/wakepool"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
)

// accounted binds to h's machine accounts of one floor, kept over the
// machine's own census, in which each of teams has a part.
func accounted(t *testing.T, h *lot, teams ...string) (*Accounts, *accountBench) {
	t.Helper()
	b := newAccountBench(t, 1, 0)
	b.basis.Settings.SlotFloorMilliCores = 1000
	for _, team := range teams {
		b.shares[teamkey.Key(team)] = Share{PartMilli: 1000, Revision: b.basis.Revision}
	}
	census := h.service.Census(h.yard.List)
	a, err := OpenAccounts(AccountParts{
		Path: b.path, Project: countOnce,
		Basis: func() (Basis, error) { return b.basis, nil },
		Share: func(team teamkey.Key) (Share, bool, error) {
			s, ok := b.shares[team]
			return s, ok, nil
		},
		Census: census,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.service.BindAccounts(a)
	return a, b
}

// otherRecords is the sessions the checks record for team B.
func (h *lot) otherRecords() int {
	h.t.Helper()
	state, err := workercheck.FileStore{Path: filepath.Join(h.dir, "host", "checks.json")}.Load()
	if err != nil {
		h.t.Fatal(err)
	}
	n := 0
	for _, record := range state.VMs {
		if record.Team == teamB {
			n++
		}
	}
	return n
}

// A create asks the machine's accounts for its floor before the checks
// write it down, so one that gets none uses no generation, and keeps that
// floor through its first boot. A stop gives the floor up, and a later
// boot asks for one again, once however often it is sent.
func TestAStartHoldsOneFloorFromItsCreateToItsStop(t *testing.T) {
	h := newLot(t, true)
	a, _ := accounted(t, h, teamA, teamB)
	ctx, _ := h.on(teamA, firstOfA)
	other, _ := h.on(teamB, onlyOfB)
	idA := wakepool.ID{Team: teamA, Session: "run-1"}
	holds := func(when string, want bool) {
		t.Helper()
		if _, held := a.Holding(idA); held != want {
			t.Fatalf("%s the session holds a floor: %v, want %v", when, held, want)
		}
	}

	holds("before its create", false)
	if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create = %v", reply)
	}
	holds("once made", true)
	if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() {
		t.Fatalf("the same create again = %v", reply)
	}

	// The machine's one floor is held: another team's create gets none,
	// and the checks write nothing down for it.
	refused := h.create(other, h.stated(teamB, onlyOfB, nil), createCall("op-create", 2))
	if refused.GetStatus() != hostcall.StatusRefused || refused.GetRefusedClass() != string(hostcall.ClassCPU) || h.otherRecords() != 0 {
		t.Fatalf("a create with no floor left = %v, with %d records of its team", refused, h.otherRecords())
	}

	if reply := h.boot(ctx, bootCall("op-boot", 3)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the first boot = %v", reply)
	}
	holds("once up", true)
	stop := &hostpb.CallRequest{OpId: "op-stop", RunId: "run-1", Generation: 1, Seq: 4, Op: "stop"}
	if reply, err := h.service.Call(ctx, stop); err != nil || reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the stop = %v, %v", reply, err)
	}
	h.stop()
	holds("once stopped", false)

	// The floor is free: the other team's create, asked again, is made.
	if reply := h.create(other, h.stated(teamB, onlyOfB, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone || h.otherRecords() != 1 {
		t.Fatalf("the create once a floor is free = %v, with %d records of its team", reply, h.otherRecords())
	}
	// And the stopped session's boot gets none while that floor is held.
	if reply, err := h.service.Call(ctx, laterBoot("op-again", 5)); err != nil || reply.GetStatus() != hostcall.StatusRefused || reply.GetRefusedClass() == "" || h.starts(teamA) != 1 {
		t.Fatalf("a boot with no floor left = %v, %v, with %d starts", reply, err, h.starts(teamA))
	}
	holds("after a boot that got no floor", false)
}

// A team with no part of the machine starts nothing here, and what it
// asked for is written down nowhere.
func TestATeamWithNoPartOfTheMachineStartsNothing(t *testing.T) {
	h := newLot(t, true)
	_, b := accounted(t, h, teamA)
	other, _ := h.on(teamB, onlyOfB)
	refused := h.create(other, h.stated(teamB, onlyOfB, nil), createCall("op-create", 2))
	if refused.GetStatus() != hostcall.StatusRefused || refused.GetRefusedClass() != string(hostcall.ClassTeam) || h.otherRecords() != 0 {
		t.Fatalf("a create of a team with no part = %v, with %d records of its team", refused, h.otherRecords())
	}
	b.shares[teamkey.Key(teamB)] = Share{PartMilli: 1000, Revision: b.basis.Revision}
	if reply := h.create(other, h.stated(teamB, onlyOfB, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the same create once the team has a part = %v", reply)
	}
}

// A stop that was answered before, sent again after the session woke, is
// answered from the record and gives up nothing: the floor is the later
// wake's. The wake itself, sent again, asks for no second floor.
func TestAStopSentAgainAfterAWakeLeavesTheWakesFloor(t *testing.T) {
	h := newLot(t, true)
	a, _ := accounted(t, h, teamA)
	ctx, _ := h.on(teamA, firstOfA)
	id := wakepool.ID{Team: teamA, Session: "run-1"}
	if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create = %v", reply)
	}
	if reply := h.boot(ctx, bootCall("op-boot", 3)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the first boot = %v", reply)
	}
	stop := func() *hostpb.CallReply {
		t.Helper()
		reply, err := h.service.Call(ctx, &hostpb.CallRequest{OpId: "op-stop", RunId: "run-1", Generation: 1, Seq: 4, Op: "stop"})
		if err != nil || reply.GetStatus() != hostcall.StatusDone {
			t.Fatalf("the stop = %v, %v", reply, err)
		}
		return reply
	}
	stop()
	h.stop()
	if _, held := a.Holding(id); held {
		t.Fatal("a stopped session holds a floor")
	}
	wake := func() *hostpb.CallReply {
		t.Helper()
		reply, err := h.service.Call(ctx, laterBoot("op-again", 5))
		if err != nil || reply.GetStatus() != hostcall.StatusDone {
			t.Fatalf("the later boot = %v, %v", reply, err)
		}
		return reply
	}
	wake()
	woken, held := a.Holding(id)
	if !held {
		t.Fatal("a session that woke holds no floor")
	}

	if again := stop(); !again.GetRepeat() {
		t.Fatalf("the stop sent again was carried out: %v", again)
	}
	if now, still := a.Holding(id); !still || now != woken {
		t.Errorf("the stop sent again left the floor %+v, held: %v; the wake held %+v", now, still, woken)
	}
	if again := wake(); !again.GetRepeat() || h.starts(teamA) != 2 {
		t.Errorf("the wake sent again = %v, with %d starts", again, h.starts(teamA))
	}
	if now, still := a.Holding(id); !still || now != woken {
		t.Errorf("the wake sent again left the floor %+v, held: %v; it held %+v", now, still, woken)
	}
}
