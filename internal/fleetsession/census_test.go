package fleetsession

import (
	"context"
	"errors"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
	"github.com/3xDevOps/cloudfield/internal/wakepool"
)

// The census reads every team's VM at the generation the checks record
// and the state the engine reads, with no link and no turn. A VM the
// checks record nothing of is an error, and a list that cannot be made is
// no census.
func TestTheCensusCountsEveryTeamsVMsOnce(t *testing.T) {
	h := newLot(t, true)
	census := h.service.Census(h.yard.List)
	if got, err := census(); err != nil || len(got.Sessions) != 0 {
		t.Fatalf("the census of a machine with no VM = %+v, %v", got, err)
	}

	ctx, _ := h.on(teamA, firstOfA)
	other, _ := h.on(teamB, onlyOfB)
	if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("team A's create = %v", reply)
	}
	if reply := h.create(other, h.stated(teamB, onlyOfB, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("team B's create = %v", reply)
	}
	if reply := h.boot(ctx, bootCall("op-boot", 3)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("team A's first boot = %v", reply)
	}
	read := func() map[wakepool.ID]VM {
		t.Helper()
		got, err := census()
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Sessions) != 2 || got.Sandboxes[teamkey.Key(teamA)] != 1 || got.Sandboxes[teamkey.Key(teamB)] != 1 || len(got.MemberVMs) != 2 {
			t.Fatalf("the census = %+v", got)
		}
		byID := map[wakepool.ID]VM{}
		for _, v := range got.Sessions {
			byID[v.ID] = v
		}
		return byID
	}
	a, b := wakepool.ID{Team: teamA, Session: "run-1"}, wakepool.ID{Team: teamB, Session: "run-1"}
	if got := read(); got[a].State != VMAwake || got[a].Generation != 1 || got[b].State != VMStopped || got[b].Generation != 1 {
		t.Errorf("a VM that started and one that was only made read as %+v", got)
	}
	h.yard.mu.Lock()
	h.yard.vms[teamA+"-run-1"].Paused = true
	h.yard.mu.Unlock()
	if got := read(); got[a].State != VMPaused {
		t.Errorf("a paused VM reads as %+v", got[a])
	}
	h.stop(teamA)
	h.yard.mu.Lock()
	h.yard.vms[teamA+"-run-1"].Paused = false
	h.yard.mu.Unlock()
	if got := read(); got[a].State != VMStopped {
		t.Errorf("a stopped VM reads as %+v", got[a])
	}

	// A record whose VM the engine does not list is stopped, with no disk.
	h.yard.mu.Lock()
	gone := h.yard.vms[teamB+"-run-1"]
	delete(h.yard.vms, teamB+"-run-1")
	h.yard.mu.Unlock()
	got, err := census()
	if err != nil || len(got.Sessions) != 2 || got.Sandboxes[teamkey.Key(teamB)] != 0 {
		t.Errorf("the census with a record and no VM = %+v, %v", got, err)
	}

	// A VM with no record is not left out.
	h.yard.mu.Lock()
	h.yard.vms[teamB+"-run-1"] = gone
	h.yard.vms[teamB+"-run-7"] = &vm.VM{Key: teamB + "-run-7", UnitActive: true}
	h.yard.mu.Unlock()
	if got, err = census(); err == nil {
		t.Errorf("a VM the checks record nothing of was counted or dropped: %+v", got)
	}
	unread := errors.New("the engine cannot list its VMs")
	failing := h.service.Census(func(context.Context) ([]vm.VM, error) { return nil, unread })
	if _, err = failing(); !errors.Is(err, unread) {
		t.Errorf("a census with no list = %v", err)
	}
}
