package fleetsession

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/teamslice"
	"github.com/cloudfield-ai/cloudfield/internal/wakepool"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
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
	return reopened(t, h, b), b
}

// reopened opens b's accounts again over h's machine as it is now, as a
// restart of the machine's service does, and binds them.
func reopened(t *testing.T, h *lot, b *accountBench) *Accounts {
	t.Helper()
	a, err := OpenAccounts(AccountParts{
		Path: b.path, Project: countOnce,
		Basis: func() (Basis, error) { return b.basis, nil },
		Share: func(team teamkey.Key) (Share, bool, error) {
			s, ok := b.shares[team]
			return s, ok, nil
		},
		Census: h.service.Census(h.yard.List, nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	h.service.BindAccounts(a)
	return a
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

// parted sets a team's limits only with the part the machine's accounts
// give for it, as the machine's own enforcer does.
type parted struct {
	*machine
	mu      sync.Mutex
	part    func(teamkey.Key) (teamslice.Team, error)
	weighed map[teamkey.Key]teamslice.Team
}

func (p *parted) TeamLimits(ctx context.Context, team teamkey.Key, l operator.Limits) error {
	p.mu.Lock()
	part := p.part
	p.mu.Unlock()
	if part == nil {
		return errors.New("the machine's accounts are not open")
	}
	t, err := part(team)
	if err != nil {
		return err
	}
	p.mu.Lock()
	p.weighed[team] = t
	p.mu.Unlock()
	return p.machine.TeamLimits(ctx, team, l)
}

// A machine that restarts with stored limits for two teams and their VMs
// opens its accounts over the records that start loaded, before it puts
// any limits in force: each team's slice is weighed from them. A team
// whose part is missing then leaves the start not in force, with no part
// made up for it, and the machine settles by itself once the part is
// there, and starts.
func TestARestartWeighsEachTeamFromAccountsOpenedBeforeItsLimits(t *testing.T) {
	h := newLot(t, true)
	ctx, _ := h.on(teamA, firstOfA)
	other, _ := h.on(teamB, onlyOfB)
	if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("team A's create = %v", reply)
	}
	if reply := h.boot(ctx, bootCall("op-boot", 3)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("team A's first boot = %v", reply)
	}
	if reply := h.create(other, h.stated(teamB, onlyOfB, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("team B's create = %v", reply)
	}
	h.s.Close()

	b := newAccountBench(t, 4, 0)
	b.shares[teamkey.Key(teamA)] = Share{PartMilli: 2000, Revision: b.basis.Revision}
	enforcer := &parted{machine: h.machine, weighed: map[teamkey.Key]teamslice.Team{}}
	opened := 0
	parts := h.parts()
	parts.Enforcer, parts.Statements = enforcer, true
	parts.Loaded = func(records func() []workercheck.Resident) error {
		opened++
		a, err := OpenAccounts(AccountParts{
			Path: b.path, Project: countOnce,
			Basis: func() (Basis, error) { return b.basis, nil },
			Share: func(team teamkey.Key) (Share, bool, error) {
				s, ok := b.shares[team]
				return s, ok, nil
			},
			Census: CensusOf(records, h.yard.List, nil),
		})
		if err != nil {
			return err
		}
		enforcer.mu.Lock()
		enforcer.part = a.Team
		enforcer.mu.Unlock()
		return nil
	}

	// Team B has a VM here and no part: nothing is made up for it.
	if s, err := Start(t.Context(), h.dir, h.joined, parts); !errors.Is(err, ErrNotInForce) || s != nil || opened != 1 {
		t.Fatalf("a restart with a team that has no part = %v, %v, accounts opened %d times", s, err, opened)
	}
	if _, weighed := enforcer.weighed[teamkey.Key(teamB)]; weighed {
		t.Fatal("a team with no part was given a slice")
	}

	g, err := startSettling(t.Context(), h.dir, h.joined, parts, nil)
	if err != nil || settled(g) || opened != 2 {
		t.Fatalf("settling with a team that has no part = %v, settled: %v, accounts opened %d times", err, g != nil && settled(g), opened)
	}
	b.shares[teamkey.Key(teamB)] = Share{PartMilli: 1000, Revision: b.basis.Revision}
	if err = g.reconcile(t.Context()); err != nil || !settled(g) {
		t.Fatalf("settling once the team has a part = %v, settled: %v", err, settled(g))
	}

	s, err := Start(t.Context(), h.dir, h.joined, parts)
	if err != nil || opened != 3 {
		t.Fatalf("the start after settling = %v, accounts opened %d times", err, opened)
	}
	t.Cleanup(s.Close)
	if a, bt := enforcer.weighed[teamkey.Key(teamA)], enforcer.weighed[teamkey.Key(teamB)]; a.PartMilli != 2000 || a.Awake != 1 || bt.PartMilli != 1000 || bt.Awake != 0 || bt.Stopped != 0 {
		t.Errorf("the teams were weighed as %+v and %+v", a, bt)
	}
}

// At a restart each attempt that was admitted and is not known to be up
// is settled from its VM as it is: a VM that is up keeps its floor as up,
// one that was made and never started keeps it for its first boot, and
// any other gives it up.
func TestARestartSettlesEachOpenAttemptFromItsVM(t *testing.T) {
	h := newLot(t, true)
	_, b := accounted(t, h, teamA, teamB)
	b.basis.Machine.PhysicalCores = 4
	reopened(t, h, b)
	ctx, _ := h.on(teamA, firstOfA)
	id := wakepool.ID{Team: teamA, Session: "run-1"}
	open := func(a *Accounts) int { return len(a.Unsettled()) }
	settle := func() {
		t.Helper()
		if err := h.service.SettleAccounts(t.Context(), h.yard.List); err != nil {
			t.Fatal(err)
		}
	}

	// Made and never started: the floor stays, for the first boot.
	if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create = %v", reply)
	}
	a := reopened(t, h, b)
	if open(a) != 1 {
		t.Fatalf("after a restart with a VM made and not started, %d attempts are open", open(a))
	}
	settle()
	if _, held := a.Holding(id); !held || open(a) != 1 {
		t.Fatalf("a VM made and never started lost its floor: held %v, %d open", held, open(a))
	}
	if reply := h.boot(ctx, bootCall("op-boot", 3)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the first boot after the restart = %v", reply)
	}
	if _, held := a.Holding(id); !held || open(a) != 0 {
		t.Fatalf("once up after the restart: held %v, %d open", held, open(a))
	}

	// A wake that was admitted and did not start anything is given up.
	if reply, err := h.service.Call(ctx, &hostpb.CallRequest{OpId: "op-stop", RunId: "run-1", Generation: 1, Seq: 4, Op: "stop"}); err != nil || reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the stop = %v, %v", reply, err)
	}
	h.stop()
	wake := Ask{ID: id, Generation: 1, Kind: wakepool.Wake, Key: "a wake that never ran", Now: h.clock}
	if _, _, err := a.Admit(wake); err != nil {
		t.Fatal(err)
	}
	a = reopened(t, h, b)
	if open(a) != 1 {
		t.Fatalf("after a restart with a wake admitted, %d attempts are open", open(a))
	}
	settle()
	if _, held := a.Holding(id); held || open(a) != 0 {
		t.Fatalf("a wake whose VM is still off kept its floor: held %v, %d open", held, open(a))
	}

	// A wake whose VM is up is up.
	wake.Key = "a wake that ran"
	if _, _, err := a.Admit(wake); err != nil {
		t.Fatal(err)
	}
	h.yard.mu.Lock()
	v := h.yard.vms[teamA+"-run-1"]
	v.Exited, v.UnitActive = false, true
	h.yard.mu.Unlock()
	a = reopened(t, h, b)
	settle()
	if _, held := a.Holding(id); !held || open(a) != 0 {
		t.Fatalf("a wake whose VM is up: held %v, %d open", held, open(a))
	}

	// A start whose VM is not there is given up.
	gone := wakepool.ID{Team: teamB, Session: "run-9"}
	if _, _, err := a.Admit(Ask{ID: gone, Generation: 1, Kind: wakepool.Start, Key: "a start that made nothing", Sandboxes: 1, Now: h.clock}); err != nil {
		t.Fatal(err)
	}
	a = reopened(t, h, b)
	settle()
	if _, held := a.Holding(gone); held || open(a) != 0 {
		t.Fatalf("a start that made nothing kept its floor: held %v, %d open", held, open(a))
	}
	if _, held := a.Holding(id); !held {
		t.Error("settling one team's start gave up another team's floor")
	}
}

// A start or a wake that a restart found had started nothing is over: the
// controller's retry with the same key is refused for good, as a reply
// and not as a machine that cannot answer, and makes or starts nothing. A
// new generation, or a new call, is new work and gets its floor.
func TestARetryOfAnAttemptARestartGaveUpIsRefusedForGood(t *testing.T) {
	h := newLot(t, true)
	_, b := accounted(t, h, teamA)
	b.basis.Machine.PhysicalCores = 4
	a := reopened(t, h, b)
	ctx, l := h.on(teamA, firstOfA)
	id := wakepool.ID{Team: teamA, Session: "run-1"}

	// Stopped after the floor was given and before the checks wrote the
	// create down.
	if _, _, err := a.Admit(Ask{ID: id, Generation: 1, Kind: wakepool.Start, Key: orderCreate, Sandboxes: 1, Now: h.clock}); err != nil {
		t.Fatal(err)
	}
	a = reopened(t, h, b)
	if err := h.service.SettleAccounts(t.Context(), h.yard.List); err != nil {
		t.Fatal(err)
	}
	retry := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2))
	if retry.GetStatus() != hostcall.StatusRefused || retry.GetRefusedClass() != "" || !strings.Contains(retry.GetError(), "ended") || h.recorded() != 0 || len(h.yard.did()) != 0 {
		t.Fatalf("the retry of a create a restart gave up = %v, recorded generation %d, engine asked %v", retry, h.recorded(), h.yard.did())
	}
	if again := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); again.GetStatus() != hostcall.StatusRefused {
		t.Fatalf("the same retry again = %v", again)
	}
	next := h.stated(teamA, firstOfA, func(s *placementv1.Statement) { s.Generation, s.CreateID = 2, "create0000000002" })
	call := createCall("op-create-2", 2)
	call.Generation = 2
	if made := h.create(ctx, next, call); made.GetStatus() != hostcall.StatusDone {
		t.Fatalf("a create under a new generation = %v", made)
	}
	held, ok := a.Holding(id)
	if !ok || held.Generation != 2 {
		t.Fatalf("the new generation's create holds %+v, %v", held, ok)
	}

	// A sleep of the generation that is gone gives up nothing of this one.
	h.service.slept(teamA, "run-1", 1)
	if now, still := a.Holding(id); !still || now != held {
		t.Errorf("an older generation's sleep left the floor %+v, held: %v", now, still)
	}

	// A wake that was admitted and never reached the machine's record of
	// calls: the same call again is refused for good, a new call wakes.
	boot := &hostpb.CallRequest{OpId: "op-boot", RunId: "run-1", Generation: 2, Seq: 3, Op: "boot"}
	if reply := h.boot(ctx, boot); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the first boot = %v", reply)
	}
	if reply, err := h.service.Call(ctx, &hostpb.CallRequest{OpId: "op-stop", RunId: "run-1", Generation: 2, Seq: 4, Op: "stop"}); err != nil || reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the stop = %v, %v", reply, err)
	}
	h.stop()
	record, err := h.s.worker.VM(l, "run-1")
	if err != nil {
		t.Fatal(err)
	}
	lost := &hostpb.CallRequest{OpId: "op-wake", RunId: "run-1", Generation: 2, Seq: 5, Op: "boot"}
	if _, _, err = a.Admit(Ask{ID: id, Generation: 2, Kind: wakepool.Wake, Key: callID(record.Controller, lost), Now: h.clock}); err != nil {
		t.Fatal(err)
	}
	a = reopened(t, h, b)
	if err = h.service.SettleAccounts(t.Context(), h.yard.List); err != nil {
		t.Fatal(err)
	}
	starts := h.starts(teamA)
	if reply, callErr := h.service.Call(ctx, lost); callErr != nil || reply.GetStatus() != hostcall.StatusRefused || !strings.Contains(reply.GetError(), "ended") || h.starts(teamA) != starts {
		t.Fatalf("the retry of a wake a restart gave up = %v, %v, with %d more starts", reply, callErr, h.starts(teamA)-starts)
	}
	fresh := &hostpb.CallRequest{OpId: "op-wake-2", RunId: "run-1", Generation: 2, Seq: 5, Op: "boot"}
	if reply, callErr := h.service.Call(ctx, fresh); callErr != nil || reply.GetStatus() != hostcall.StatusDone || h.starts(teamA) != starts+1 {
		t.Fatalf("a new wake after that = %v, %v, with %d more starts", reply, callErr, h.starts(teamA)-starts)
	}
	if _, still := a.Holding(id); !still {
		t.Error("the new wake holds no floor")
	}
}

// A create that stopped after the checks wrote it down and before any VM
// was made is over too: its retry is answered from the record, as a
// create this machine never carried out, and makes nothing with no floor.
func TestARetryOfACreateWrittenDownAndNeverMadeMakesNothing(t *testing.T) {
	h := newLot(t, true)
	_, b := accounted(t, h, teamA)
	b.basis.Machine.PhysicalCores = 4
	a := reopened(t, h, b)
	_, l := h.on(teamA, firstOfA)
	id := wakepool.ID{Team: teamA, Session: "run-1"}
	statement := h.stated(teamA, firstOfA, nil)
	if _, _, err := a.Admit(Ask{ID: id, Generation: 1, Kind: wakepool.Start, Key: orderCreate, Sandboxes: 1, Now: h.clock}); err != nil {
		t.Fatal(err)
	}
	req := createCall("op-create", 2)
	call, err := admitOf(req.Spec)
	if err != nil {
		t.Fatal(err)
	}
	if created, err := h.s.worker.CreateUnderOrder(l, statement, workercheck.Request{
		Session: "run-1", Kind: "session", Class: "standard", Shape: workercheck.Shape{CPUMillis: 2000, MemoryBytes: 2 << 30}, EndsAt: h.now.Add(time.Hour), Call: call,
	}, h.clock); err != nil || created.Repeat {
		t.Fatalf("record create = %+v, %v", created, err)
	}
	h.restart()
	a = reopened(t, h, b)
	ctx, _ := h.on(teamA, firstOfA)
	unavailable := errors.New("inventory unavailable")
	if err := h.service.SettleAccounts(t.Context(), func(context.Context) ([]vm.VM, error) {
		return nil, unavailable
	}); !errors.Is(err, unavailable) {
		t.Fatalf("settle without inventory = %v", err)
	}
	changed := createCall("op-other", 6)
	changed.Spec.Command = []string{"/bin/sh", "-c", "other"}
	want := wakepool.Hold{ID: id, Generation: 1, Attempt: 1}
	for _, retry := range []*hostpb.CallRequest{req, createCall("op-again", 4), changed, createCall("op-create", 2)} {
		reply := h.create(ctx, statement, retry)
		if reply.GetStatus() != hostcall.StatusRefused || reply.GetState() != nil || !strings.Contains(reply.GetError(), "took no create of this VM") {
			t.Fatalf("retry %s = %v", retry.GetOpId(), reply)
		}
		if got := a.Unsettled(); len(got) != 1 || got[0] != want {
			t.Fatalf("after %s, open attempts = %+v, want only %+v", retry.GetOpId(), got, want)
		}
		if got := h.yard.did(); len(got) != 0 || h.entered != 0 {
			t.Fatalf("after %s, engine calls = %v, gate entries = %d", retry.GetOpId(), got, h.entered)
		}
	}

	if err := h.service.SettleAccounts(t.Context(), h.yard.List); err != nil {
		t.Fatal(err)
	}
	if _, held := a.Holding(id); held {
		t.Fatal("a create that made nothing kept its floor across the restart")
	}
	for range 2 {
		retry := h.create(ctx, statement, createCall("op-create", 2))
		if retry.GetStatus() != hostcall.StatusRefused || len(h.yard.did()) != 0 {
			t.Fatalf("the retry of a create written down and never made = %v, engine asked %v", retry, h.yard.did())
		}
	}
	if _, held := a.Holding(id); held {
		t.Error("the refused retry took a floor")
	}
}

// A pause gives the session's floor up and a resume asks for one again,
// once however often it is sent. A resume that gets none is refused with
// the line it crossed and leaves the VM paused.
func TestAPauseGivesTheFloorUpAndAResumeAsksForItAgain(t *testing.T) {
	h := newLot(t, true)
	a, _ := accounted(t, h, teamA, teamB)
	ctx, _ := h.on(teamA, firstOfA)
	other, _ := h.on(teamB, onlyOfB)
	id := wakepool.ID{Team: teamA, Session: "run-1"}
	if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create = %v", reply)
	}
	if reply := h.boot(ctx, bootCall("op-boot", 3)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the first boot = %v", reply)
	}
	call := func(op, opID string, seq int64) *hostpb.CallReply {
		t.Helper()
		reply, err := h.service.Call(ctx, &hostpb.CallRequest{OpId: opID, RunId: "run-1", Generation: 1, Seq: seq, Op: op})
		if err != nil {
			t.Fatalf("the %s %s: %v", op, opID, err)
		}
		return reply
	}
	holds := func(when string, want bool) {
		t.Helper()
		if _, held := a.Holding(id); held != want {
			t.Fatalf("%s the session holds a floor: %v, want %v", when, held, want)
		}
	}
	paused := func() bool {
		h.yard.mu.Lock()
		defer h.yard.mu.Unlock()
		return h.yard.vms[teamA+"-run-1"].Paused
	}

	if reply := call("pause", "op-pause", 4); reply.GetStatus() != hostcall.StatusDone || !paused() {
		t.Fatalf("the pause = %v", reply)
	}
	holds("once paused", false)
	if reply := call("resume", "op-resume", 5); reply.GetStatus() != hostcall.StatusDone || paused() {
		t.Fatalf("the resume = %v", reply)
	}
	holds("once resumed", true)
	if reply := call("resume", "op-resume", 5); reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() {
		t.Fatalf("the same resume again = %v", reply)
	}
	holds("after the same resume again", true)
	if use, err := a.Use(); err != nil || use.Awake+use.InFlight != 1 {
		t.Fatalf("a resume sent twice holds %+v, %v", use, err)
	}

	if reply := call("pause", "op-pause-2", 6); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the second pause = %v", reply)
	}
	holds("once paused again", false)
	if reply := h.create(other, h.stated(teamB, onlyOfB, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("another team's create once the floor is free = %v", reply)
	}
	refused := call("resume", "op-resume-2", 7)
	if refused.GetStatus() != hostcall.StatusRefused || refused.GetRefusedClass() == "" || !paused() {
		t.Fatalf("a resume with no floor left = %v, paused %v", refused, paused())
	}
	holds("after a resume that got no floor", false)
}
