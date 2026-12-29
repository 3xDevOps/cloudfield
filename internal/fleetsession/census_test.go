package fleetsession

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
	"github.com/cloudfield-ai/cloudfield/internal/wakepool"
)

// The census reads every team's VM at the generation the checks record
// and the state the engine reads, with no link and no turn. A VM the
// checks record nothing of is an error, and a list that cannot be made is
// no census.
func TestTheCensusCountsEveryTeamsVMsOnce(t *testing.T) {
	h := newLot(t, true)
	census := h.service.Census(h.yard.List, nil)
	if got, err := census(t.Context()); err != nil || len(got.Sessions) != 0 {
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
		got, err := census(t.Context())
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
	h.stop()
	h.yard.mu.Lock()
	h.yard.vms[teamA+"-run-1"].Paused = false
	h.yard.mu.Unlock()
	if got := read(); got[a].State != VMStopped {
		t.Errorf("a stopped VM reads as %+v", got[a])
	}
	h.yard.mu.Lock()
	h.yard.vms[teamA+"-run-1"].UnitActive, h.yard.vms[teamA+"-run-1"].Exited = true, true
	h.yard.mu.Unlock()
	if got := read(); got[a].State != VMStopped {
		t.Errorf("a stopped VM whose unit lingers reads as %+v", got[a])
	}

	// A record whose VM the engine does not list is stopped, with no disk.
	h.yard.mu.Lock()
	gone := h.yard.vms[teamB+"-run-1"]
	delete(h.yard.vms, teamB+"-run-1")
	h.yard.mu.Unlock()
	got, err := census(t.Context())
	if err != nil || len(got.Sessions) != 2 || got.Sandboxes[teamkey.Key(teamB)] != 0 {
		t.Errorf("the census with a record and no VM = %+v, %v", got, err)
	}

	// A VM with no record is not left out.
	h.yard.mu.Lock()
	h.yard.vms[teamB+"-run-1"] = gone
	h.yard.vms[teamB+"-run-7"] = &vm.VM{Key: teamB + "-run-7", UnitActive: true}
	h.yard.mu.Unlock()
	if got, err = census(t.Context()); err == nil {
		t.Errorf("a VM the checks record nothing of was counted or dropped: %+v", got)
	}
	unread := errors.New("the engine cannot list its VMs")
	failing := h.service.Census(func(context.Context) ([]vm.VM, error) { return nil, unread }, nil)
	if _, err = failing(t.Context()); !errors.Is(err, unread) {
		t.Errorf("a census with no list = %v", err)
	}
}

// A session whose disks are staged counts as one sandbox of its team from
// then on: before a VM is made of them, while its create asks for a
// floor, and once the VM is listed. A create with no disks here adds its
// own. A listing that cannot be read is no census and no create.
func TestStagedDisksCountAsOneSandbox(t *testing.T) {
	h := newLot(t, true)
	var (
		mu      sync.Mutex
		disks   []Staged
		unread  error
		weighed = map[teamkey.Key]int64{}
	)
	staged := func() ([]Staged, error) {
		mu.Lock()
		defer mu.Unlock()
		return disks, unread
	}
	census := h.service.Census(h.yard.List, staged)
	b := newAccountBench(t, 2, 0)
	b.basis.Settings.SlotFloorMilliCores = 1000
	for _, team := range []string{teamA, teamB} {
		b.shares[teamkey.Key(team)] = Share{PartMilli: 1000, Revision: b.basis.Revision}
	}
	a, err := OpenAccounts(AccountParts{
		Path: b.path,
		Project: func(team teamslice.Team, use wakepool.TeamUse) (teamslice.Team, teamslice.Team, error) {
			mu.Lock()
			weighed[team.Key] = max(weighed[team.Key], team.Sandboxes)
			mu.Unlock()
			return ProjectFloors(team, use)
		},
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
	h.service.BindClaims(staged)

	disks = []Staged{{Team: teamkey.Key(teamA), Session: "run-1"}}
	got, err := census(t.Context())
	if err != nil || len(got.Sessions) != 0 || got.Sandboxes[teamkey.Key(teamA)] != 1 {
		t.Fatalf("the census of disks staged with no VM = %+v, %v", got, err)
	}
	if _, counted := got.MemberVMs[teamkey.Key(teamA)]; !counted {
		t.Errorf("a team with only staged disks is not in the census: %+v", got)
	}

	ctx, _ := h.on(teamA, firstOfA)
	other, _ := h.on(teamB, onlyOfB)
	mu.Lock()
	unread = errors.New("the claims cannot be read")
	mu.Unlock()
	if _, err = census(t.Context()); !errors.Is(err, unread) {
		t.Errorf("a census with no listing of staged disks = %v", err)
	}
	if reply, createErr := h.service.Create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); createErr == nil {
		t.Errorf("a create with no listing of staged disks was answered: %v", reply)
	}
	mu.Lock()
	unread = nil
	mu.Unlock()
	if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create over staged disks = %v", reply)
	}
	if reply := h.create(other, h.stated(teamB, onlyOfB, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create with no disks staged = %v", reply)
	}
	mu.Lock()
	ofA, ofB := weighed[teamkey.Key(teamA)], weighed[teamkey.Key(teamB)]
	mu.Unlock()
	if ofA != 1 || ofB != 1 {
		t.Errorf("the creates were weighed with %d and %d sandboxes, want one each", ofA, ofB)
	}
	if got, err = census(t.Context()); err != nil || got.Sandboxes[teamkey.Key(teamA)] != 1 || got.Sandboxes[teamkey.Key(teamB)] != 1 {
		t.Errorf("the census once the VMs are made = %+v, %v", got, err)
	}
}
