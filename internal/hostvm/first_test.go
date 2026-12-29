package hostvm

import (
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

// roomForOne is a machine with room for one start and no more.
func roomForOne() scheduler.MachineStatus {
	m := roomy
	m.MemoryAvailableBytes = m.MemoryFloorBytes + m.StartMemoryBytes
	return m
}

func (f *teamsFixture) machine(m scheduler.MachineStatus) {
	f.teams.budget.mu.Lock()
	defer f.teams.budget.mu.Unlock()
	f.teams.budget.measure = func() scheduler.MachineStatus { return m }
}

// firstEnd is the end made gives its VMs.
var firstEnd = time.Unix(1_900_000_000, 0)

// made admits and creates run-1 at generation 1 for team, as start does
// and with firstEnd as the VM's end, boots nothing, and returns the
// answers to the admit and the create.
func (f *teamsFixture) made(team teamkey.Key) (admitted, created *hostpb.CallReply) {
	f.t.Helper()
	admitted = f.call(team, &hostpb.CallRequest{OpId: "op-admit", RunId: "run-1", Op: "admit", Generation: 1, Seq: 1})
	if admitted.GetStatus() != hostcall.StatusDone {
		return admitted, nil
	}
	created, err := f.teams.Call(vm.EndingAt(onLink(f.t, team), firstEnd), &hostpb.CallRequest{
		OpId: "op-create", RunId: "run-1", Op: "create", Generation: 1, Seq: 2, Spec: hostSpec("run-1"), Reservation: admitted.GetReservation(),
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return admitted, created
}

func (f *teamsFixture) firstBoot(team teamkey.Key, id string, seq int64, still func() error) *hostpb.CallReply {
	f.t.Helper()
	return f.firstBootEnding(team, id, seq, firstEnd, still)
}

func (f *teamsFixture) firstBootEnding(team teamkey.Key, id string, seq int64, end time.Time, still func() error) *hostpb.CallReply {
	f.t.Helper()
	reply, err := f.teams.Call(FirstBoot(onLink(f.t, team), 1, end, still), &hostpb.CallRequest{OpId: id, RunId: "run-1", Op: "boot", Generation: 1, Seq: seq})
	if err != nil {
		f.t.Fatal(err)
	}
	return reply
}

func (f *teamsFixture) boots() []string {
	return slices.DeleteFunc(f.engine.called(), func(call string) bool { return !strings.HasPrefix(call, "boot ") })
}

func stands() error { return nil }

// A first boot starts the VM its team's create made, once, having asked
// its caller's check once and with the machine's gate held for the start.
// Asked again it is answered from the record; a VM that has started is not
// started as its first start again. Two teams do so with one session ID,
// generation, sequence and call ID.
func TestAFirstBootStartsAVMThatWasMadeOnce(t *testing.T) {
	f := newTeamsFixture(t)
	var want []string
	for _, team := range []teamkey.Key{teamA, teamB} {
		if _, created := f.made(team); created.GetStatus() != hostcall.StatusDone {
			t.Fatalf("team %s's create = %v", team, created)
		}
		var asked atomic.Int32
		still := func() error {
			asked.Add(1)
			if got := f.holding(); !slices.Equal(got, []string{team.String() + "-run-1"}) {
				t.Errorf("team %s's first boot asks its caller with the gate held by %v", team, got)
			}
			return nil
		}
		reply := f.firstBoot(team, "op-boot", 3, still)
		if reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() || !reply.GetState().GetBooted() || reply.GetState().GetGeneration() != 1 {
			t.Fatalf("team %s's first boot = %v", team, reply)
		}
		want = append(want, "boot "+team.String()+"-run-1")
		if reply = f.firstBoot(team, "op-boot", 3, still); reply.GetStatus() != hostcall.StatusDone || !reply.GetRepeat() {
			t.Errorf("team %s's first boot asked again = %v", team, reply)
		}
		if reply = f.firstBoot(team, "op-boot-2", 4, still); reply.GetStatus() != hostcall.StatusRefused || reply.GetState() != nil {
			t.Errorf("team %s's first boot of a VM that has started = %v", team, reply)
		}
		if got := asked.Load(); got != 1 {
			t.Errorf("team %s's first boot asked its caller %d times, want once", team, got)
		}
	}
	if got := f.boots(); !slices.Equal(got, want) {
		t.Errorf("the engine was asked %v, want %v", got, want)
	}
	if got := f.holding(); len(got) != 0 {
		t.Errorf("the gate is held by %v after the boots ended", got)
	}
}

// A first boot that may not start its VM when its turn comes starts
// nothing, is answered as refused, and is answered so again.
func TestAFirstBootThatMayNotStartStartsNothing(t *testing.T) {
	gone := errors.New("the team's order is not the one the VM was made under")
	key := teamA.String() + "-run-1"
	for name, c := range map[string]struct {
		// none leaves the session with no VM; half with one half made.
		none, half bool
		before     func(f *teamsFixture)
		still      func() error
		want       string
	}{
		"its caller's check fails": {still: func() error { return gone }, want: gone.Error()},
		"the gate is shut":         {before: func(f *teamsFixture) { f.shut(errors.New("this machine is draining")) }, want: "this machine is draining"},
		"the VM is held":           {before: func(f *teamsFixture) { _ = f.holds.Hold(key, 1, "admin") }},
		"the VM is held while the boot waits for the group": {before: func(f *teamsFixture) {
			f.holds.operating = func() { _ = f.holds.Hold(key, 1, "admin") }
		}, want: "session run-1 is held (admin): it runs only once every hold is released"},
		"the VM is half made":     {half: true},
		"the session has no VM":   {none: true},
		"the machine has no room": {before: func(f *teamsFixture) { m := roomy; m.MemoryAvailableBytes = m.MemoryFloorBytes; f.machine(m) }},
		"the machine cannot measure": {before: func(f *teamsFixture) {
			m := roomy
			m.MemoryError = "read /proc/meminfo: permission denied"
			f.machine(m)
		}},
	} {
		f := newTeamsFixture(t)
		f.engine.halfMake = c.half
		seq := int64(1)
		if !c.none {
			if _, created := f.made(teamA); (created.GetStatus() == hostcall.StatusDone) == c.half {
				t.Fatalf("%s: create = %v", name, created)
			}
			seq = 3
		}
		if c.before != nil {
			c.before(f)
		}
		still := c.still
		if still == nil {
			still = stands
		}
		for _, repeat := range []bool{false, true} {
			reply := f.firstBoot(teamA, "op-boot", seq, still)
			if reply.GetStatus() != hostcall.StatusRefused || reply.GetRepeat() != repeat || reply.GetState() != nil || c.want != "" && reply.GetError() != c.want {
				t.Errorf("%s: first boot (asked again: %v) = %v", name, repeat, reply)
			}
		}
		if got := f.boots(); len(got) != 0 {
			t.Errorf("%s: the engine was asked %v", name, got)
		}
		if got := f.holding(); len(got) != 0 {
			t.Errorf("%s: the gate is held by %v after the refusal", name, got)
		}
	}
}

// A first boot that waits its turn asks its caller only then: what stood
// when it was asked for and no longer does when it would start refuses it,
// and gives back its room.
func TestAFirstBootAsksItsCallerWhenItsTurnComes(t *testing.T) {
	f := newTeamsFixture(t)
	f.machine(roomForOne())
	if _, created := f.made(teamA); created.GetStatus() != hostcall.StatusDone {
		t.Fatalf("create = %v", created)
	}
	var withdrawn atomic.Bool
	f.holds.operating = func() { withdrawn.Store(true) }
	still := func() error {
		if withdrawn.Load() {
			return errors.New("the team was withdrawn")
		}
		return nil
	}
	if reply := f.firstBoot(teamA, "op-boot", 3, still); reply.GetStatus() != hostcall.StatusRefused || reply.GetError() != "the team was withdrawn" {
		t.Fatalf("a first boot whose caller's check changed while it waited = %v", reply)
	}
	if got := f.boots(); len(got) != 0 {
		t.Fatalf("the engine was asked %v", got)
	}
	f.holds.operating = nil
	if admitted, created := f.made(teamB); created.GetStatus() != hostcall.StatusDone {
		t.Errorf("another team's start in the room the refused boot gave back: admit %v, create %v", admitted, created)
	}
}

// On a machine with room for one start, the VM whose create holds that
// room is started in it, no other team's is admitted beside it, and the
// room is another's once the boot has ended.
func TestAFirstBootCountsTheRoomItsCreateHoldsOnce(t *testing.T) {
	f := newTeamsFixture(t)
	f.machine(roomForOne())
	if _, created := f.made(teamA); created.GetStatus() != hostcall.StatusDone {
		t.Fatalf("create = %v", created)
	}
	if admitted, _ := f.made(teamB); admitted.GetStatus() != hostcall.StatusRefused {
		t.Fatalf("another team was admitted beside a VM that holds the machine's one place: %v", admitted)
	}
	during := func() error {
		if _, _, err := f.teams.budget.admit(teamB.String() + "-run-2/1"); err == nil {
			t.Error("another team was admitted while the first boot was about to start")
		}
		return nil
	}
	if reply := f.firstBoot(teamA, "op-boot", 3, during); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the first boot of the VM that holds the machine's one place = %v", reply)
	}
	admitted := f.call(teamB, &hostpb.CallRequest{OpId: "op-admit-2", RunId: "run-1", Op: "admit", Generation: 1, Seq: 2})
	if admitted.GetStatus() != hostcall.StatusDone {
		t.Fatalf("another team's admit once the boot ended = %v", admitted)
	}
	created, err := f.teams.Call(vm.EndingAt(onLink(t, teamB), firstEnd), &hostpb.CallRequest{
		OpId: "op-create", RunId: "run-1", Op: "create", Generation: 1, Seq: 3, Spec: hostSpec("run-1"), Reservation: admitted.GetReservation(),
	})
	if err != nil || created.GetStatus() != hostcall.StatusDone {
		t.Fatalf("another team's create = %v", created)
	}
	if reply := f.firstBoot(teamB, "op-boot", 4, stands); reply.GetStatus() != hostcall.StatusDone {
		t.Errorf("another team's first boot = %v", reply)
	}
}

// A VM made before the machine's agent restarted holds no room after it:
// its first boot takes room of its own, and is refused while another
// team's start has the machine's one place.
func TestAFirstBootAfterARestartTakesRoomOfItsOwn(t *testing.T) {
	f := newTeamsFixture(t)
	if _, created := f.made(teamA); created.GetStatus() != hostcall.StatusDone {
		t.Fatalf("create = %v", created)
	}
	if err := f.teams.Close(); err != nil {
		t.Fatal(err)
	}
	f.open()
	f.machine(roomForOne())
	if _, created := f.made(teamB); created.GetStatus() != hostcall.StatusDone {
		t.Fatalf("another team's create after the restart = %v", created)
	}
	if reply := f.firstBoot(teamA, "op-boot", 3, stands); reply.GetStatus() != hostcall.StatusRefused {
		t.Fatalf("a first boot beside another team's VM that holds the machine's one place = %v", reply)
	}
	if got := f.boots(); len(got) != 0 {
		t.Fatalf("the engine was asked %v", got)
	}
	if reply := f.firstBoot(teamB, "op-boot", 3, stands); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the first boot of the VM that holds the place = %v", reply)
	}
	if reply := f.firstBoot(teamA, "op-boot-2", 4, stands); reply.GetStatus() != hostcall.StatusDone {
		t.Errorf("the first boot once the place is free = %v", reply)
	}
}

// starting holds a first boot's room until release, with no expiry, and
// counts the room a create still holds for it once.
func TestStartingHoldsRoomForOneBoot(t *testing.T) {
	a, c := newTestAdmission(roomForOne())
	token, _, err := a.admit("a-run-1/1")
	if err == nil {
		err = a.spend("a-run-1/1", token)
	}
	if err != nil {
		t.Fatal(err)
	}
	a.created("a-run-1/1")
	if err = a.starting("a-run-1/1"); err != nil {
		t.Fatalf("starting in the room the create holds = %v", err)
	}
	if err = a.starting("b-run-1/1"); hostcall.ClassOf(err) != hostcall.ClassMemory {
		t.Fatalf("starting beside a boot that holds the one place = %v", err)
	}
	c.now = c.now.Add(startHold + time.Minute)
	if _, _, err = a.admit("b-run-1/1"); err == nil {
		t.Fatal("a boot that is still running gave its room up")
	}
	a.release("a-run-1/1")
	if err = a.starting("b-run-1/1"); err != nil {
		t.Fatalf("starting once the boot ended = %v", err)
	}
	if err = a.starting("a-run-1/1"); err == nil {
		t.Fatal("two boots started in one place")
	}
	a.release("b-run-1/1")
	if _, _, err = a.admit("c-run-1/1"); err != nil {
		t.Errorf("admit once every boot ended = %v", err)
	}
}

// A create's hold that expired is no longer its boot's: the boot takes
// room as any other start does.
func TestStartingAfterItsCreatesHoldExpired(t *testing.T) {
	a, c := newTestAdmission(roomForOne())
	token, _, err := a.admit("a-run-1/1")
	if err == nil {
		err = a.spend("a-run-1/1", token)
	}
	if err != nil {
		t.Fatal(err)
	}
	a.created("a-run-1/1")
	c.now = c.now.Add(startHold + time.Second)
	if err = a.starting("b-run-1/1"); err != nil {
		t.Fatalf("starting in the room an expired hold left = %v", err)
	}
	if err = a.starting("a-run-1/1"); err == nil {
		t.Fatal("a boot whose create's hold expired started beside the boot that took its place")
	}
	a.release("b-run-1/1")
	if err = a.starting("a-run-1/1"); err != nil {
		t.Fatalf("starting once the place is free = %v", err)
	}
	a.release("a-run-1/1")
	if _, _, err = a.admit("c-run-1/1"); err != nil {
		t.Errorf("admit once every boot ended = %v", err)
	}
}

// A first boot asks its caller once it holds its room, so what stops
// standing while the machine is measured refuses it: nothing starts, and
// the room is another's.
func TestAFirstBootAsksItsCallerAfterItTookItsRoom(t *testing.T) {
	f := newTeamsFixture(t)
	f.machine(roomForOne())
	if _, created := f.made(teamA); created.GetStatus() != hostcall.StatusDone {
		t.Fatalf("create = %v", created)
	}
	var withdrawn atomic.Bool
	f.teams.budget.mu.Lock()
	f.teams.budget.measure = func() scheduler.MachineStatus {
		withdrawn.Store(true)
		return roomForOne()
	}
	f.teams.budget.mu.Unlock()
	still := func() error {
		if withdrawn.Load() {
			return errors.New("the team was withdrawn")
		}
		return nil
	}
	if reply := f.firstBoot(teamA, "op-boot", 3, still); reply.GetStatus() != hostcall.StatusRefused || reply.GetError() != "the team was withdrawn" {
		t.Fatalf("a first boot whose caller's check changed while the machine was measured = %v", reply)
	}
	if got := f.boots(); len(got) != 0 {
		t.Fatalf("the engine was asked %v", got)
	}
	if admitted, created := f.made(teamB); created.GetStatus() != hostcall.StatusDone {
		t.Errorf("another team's start in the room the refused boot gave back: admit %v, create %v", admitted, created)
	}
}

// A create's hold that runs out while the machine is measured is still
// its boot's one start: a machine with no room refuses the boot, and one
// with room for it keeps the place held.
func TestStartingCountsItsStartWhenItsHoldRunsOutAsItMeasures(t *testing.T) {
	for _, room := range []bool{false, true} {
		c := &clock{now: time.Unix(1_800_000_000, 0)}
		m, late := roomForOne(), time.Duration(0)
		a := newAdmission(func() scheduler.MachineStatus {
			c.now = c.now.Add(late)
			return m
		}, c.Now)
		token, _, err := a.admit("a-run-1/1")
		if err == nil {
			err = a.spend("a-run-1/1", token)
		}
		if err != nil {
			t.Fatal(err)
		}
		a.created("a-run-1/1")
		late = startHold + time.Minute
		if !room {
			m.MemoryAvailableBytes = m.MemoryFloorBytes
		}
		if err = a.starting("a-run-1/1"); (err == nil) != room {
			t.Errorf("starting on a machine with room for it: %t; its hold ran out as it measured: %v", room, err)
		}
		if _, _, err = a.admit("b-run-1/1"); err == nil {
			t.Errorf("another start was admitted beside it (room for the boot: %t)", room)
		}
	}
}

// A first boot starts only a VM that was made with the end the boot
// names: not one made with another end, one made with none, or any VM
// when the boot names none.
func TestAFirstBootOfAVMWithAnotherEndStartsNothing(t *testing.T) {
	for name, c := range map[string]struct {
		// made is the end the VM is made with, and asked the boot's.
		made, asked time.Time
	}{
		"a VM made with another end": {made: firstEnd, asked: firstEnd.Add(time.Second)},
		"a VM made with no end":      {asked: firstEnd},
		"a boot that names no end":   {made: firstEnd},
		"no end at all":              {},
	} {
		f := newTeamsFixture(t)
		admitted := f.call(teamA, &hostpb.CallRequest{OpId: "op-admit", RunId: "run-1", Op: "admit", Generation: 1, Seq: 1})
		ctx := onLink(t, teamA)
		if !c.made.IsZero() {
			ctx = vm.EndingAt(ctx, c.made)
		}
		created, err := f.teams.Call(ctx, &hostpb.CallRequest{
			OpId: "op-create", RunId: "run-1", Op: "create", Generation: 1, Seq: 2, Spec: hostSpec("run-1"), Reservation: admitted.GetReservation(),
		})
		if err != nil || created.GetStatus() != hostcall.StatusDone {
			t.Fatalf("%s: create = %v, %v", name, created, err)
		}
		if reply := f.firstBootEnding(teamA, "op-boot", 3, c.asked, stands); reply.GetStatus() != hostcall.StatusRefused || reply.GetState() != nil {
			t.Errorf("%s: first boot = %v", name, reply)
		}
		if got := f.boots(); len(got) != 0 {
			t.Errorf("%s: the engine was asked %v", name, got)
		}
	}
}
