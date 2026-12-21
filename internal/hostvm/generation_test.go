package hostvm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

// makeAt admits and creates run-1 at generation for team, to end at
// firstEnd, with an egress list of that generation or with none, boots
// nothing, and returns the create's answer.
func (f *teamsFixture) makeAt(team teamkey.Key, generation int64, image string, list bool) *hostpb.CallReply {
	f.t.Helper()
	admitted := f.call(team, &hostpb.CallRequest{OpId: fmt.Sprintf("op-%d-admit", generation), RunId: "run-1", Op: "admit", Generation: generation, Seq: 1})
	if admitted.GetStatus() != hostcall.StatusDone {
		f.t.Fatalf("admit of generation %d = %v", generation, admitted)
	}
	created, err := f.teams.Call(vm.EndingAt(onLink(f.t, team), firstEnd), f.createAt(generation, image, list, admitted))
	if err != nil {
		f.t.Fatal(err)
	}
	return created
}

func (f *teamsFixture) createAt(generation int64, image string, list bool, admitted *hostpb.CallReply) *hostpb.CallRequest {
	spec := hostSpec("run-1")
	if image != "" {
		spec.Image = image
	}
	spec.EgressList.Generation = generation
	if !list {
		spec.EgressList = nil
	}
	return &hostpb.CallRequest{
		OpId: fmt.Sprintf("op-%d-create", generation), RunId: "run-1", Op: "create", Generation: generation, Seq: 2, Spec: spec, Reservation: admitted.GetReservation(),
	}
}

// reserved reports whether the machine's admission holds room for start.
func (f *teamsFixture) reserved(start string) bool {
	a := f.teams.budget
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, r := range a.held {
		if r.run == start {
			return true
		}
	}
	return a.byRun[start] != nil
}

// pausedEgress stops a Set of one version on its way in, until release is
// closed.
type pausedEgress struct {
	*fakeEgress
	version          int64
	entered, release chan struct{}
}

func (p *pausedEgress) Set(req *hostpb.EgressRequest) (int64, error) {
	if req.GetVersion() == p.version {
		p.entered <- struct{}{}
		<-p.release
	}
	return p.fakeEgress.Set(req)
}

// An egress list that passed its generation's check as the VM's destroy
// began is either kept before the destroy drops the VM's list or refused:
// a destroy that answered done leaves no list, and the VM made next with
// no list of its own has none.
func TestAnEgressListThatArrivesAsItsVMIsDestroyedIsNotKept(t *testing.T) {
	f := newTeamsFixture(t)
	egress := &pausedEgress{fakeEgress: f.egress, version: 9, entered: make(chan struct{}), release: make(chan struct{})}
	f.teams = NewTeams(f.engine, egress, f.holds, func() scheduler.MachineStatus { return roomy }, f.dir, linkIdentity, f.enter)
	t.Cleanup(func() { _ = f.teams.Close() })
	const key = "taaaaaaaaaaaa-run-1"
	if created := f.makeAt(teamA, 1, "", true); created.GetStatus() != hostcall.StatusDone {
		t.Fatalf("create = %v", created)
	}
	pushed := make(chan error, 1)
	go func() {
		_, err := f.teams.Egress(onLink(t, teamA), &hostpb.EgressRequest{RunId: "run-1", Generation: 1, Version: 9, Hosts: []string{"late.example.com"}})
		pushed <- err
	}()
	<-egress.entered
	type answer struct {
		reply *hostpb.CallReply
		err   error
	}
	destroyed := make(chan answer, 1)
	go func() {
		reply, err := f.teams.Call(onLink(t, teamA), &hostpb.CallRequest{OpId: "op-1-destroy", RunId: "run-1", Op: "destroy", Generation: 1, Seq: 3})
		destroyed <- answer{reply, err}
	}()
	// The destroy ends while the list waits where nothing orders the two,
	// and waits for the list where something does: only then is the wait
	// here as long as its bound.
	var got answer
	select {
	case got = <-destroyed:
	case <-time.After(time.Second):
	}
	close(egress.release)
	pushErr := <-pushed
	if got.reply == nil && got.err == nil {
		got = <-destroyed
	}
	if got.err != nil || got.reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("destroy = %v, %v", got.reply, got.err)
	}
	if f.egress.has(key) {
		t.Fatalf("the destroy answered done and the list of the destroyed VM is kept: %v (its push: %v)", f.egress.lists[key], pushErr)
	}
	if created := f.makeAt(teamA, 2, "", false); created.GetStatus() != hostcall.StatusDone {
		t.Fatalf("create of generation 2 = %v", created)
	}
	if f.egress.has(key) {
		t.Errorf("a VM of generation 2 made with no list has the list %v", f.egress.lists[key])
	}
}

// A VM made with no egress list has none: not one that was kept for a
// generation whose create made no VM.
func TestAVMMadeWithNoListKeepsNoneOfAnotherGeneration(t *testing.T) {
	f := newTeamsFixture(t)
	const key = "taaaaaaaaaaaa-run-1"
	f.engine.createErr = errors.New("vm runtime: base disk for aether/standard:1: not staged")
	if created := f.makeAt(teamA, 1, "", false); created.GetStatus() != hostcall.StatusFailed {
		t.Fatalf("a create whose engine made nothing = %v", created)
	}
	f.engine.createErr = nil
	// Taken or refused, the list is of generation 1.
	_, _ = f.teams.Egress(onLink(t, teamA), &hostpb.EgressRequest{RunId: "run-1", Generation: 1, Version: 9, Hosts: []string{"old.example.com"}})
	if created := f.makeAt(teamA, 2, "", false); created.GetStatus() != hostcall.StatusDone {
		t.Fatalf("create of generation 2 = %v", created)
	}
	if f.egress.has(key) {
		t.Errorf("a VM of generation 2 made with no list has the list %v", f.egress.lists[key])
	}
}

// A first boot starts only the VM of the generation its call names. One
// of another generation is refused before its caller is asked and before
// any room is held under that generation, whatever its caller's check
// would say, and the VM is still started by its own first boot.
func TestAFirstBootOfAnotherGenerationThanItsCallStartsNothing(t *testing.T) {
	for name, still := range map[string]func() error{
		"its caller's check stands": stands,
		"its caller's check fails":  func() error { return errors.New("the team's order is not the one the VM was made under") },
	} {
		f := newTeamsFixture(t)
		if created := f.makeAt(teamA, 2, "", true); created.GetStatus() != hostcall.StatusDone {
			t.Fatalf("%s: create = %v", name, created)
		}
		var asked atomic.Int32
		ctx := FirstBoot(onLink(t, teamA), 1, firstEnd, func() error {
			asked.Add(1)
			return still()
		})
		reply, err := f.teams.Call(ctx, &hostpb.CallRequest{OpId: "op-boot", RunId: "run-1", Op: "boot", Generation: 2, Seq: 3})
		if err != nil {
			t.Fatal(err)
		}
		if reply.GetStatus() != hostcall.StatusRefused || reply.GetState() != nil {
			t.Errorf("%s: a first boot of generation 1 on a boot of generation 2 = %v", name, reply)
		}
		if got := asked.Load(); got != 0 {
			t.Errorf("%s: the first boot asked its caller %d times, want never", name, got)
		}
		if got := f.boots(); len(got) != 0 {
			t.Errorf("%s: the engine was asked %v", name, got)
		}
		if f.reserved("taaaaaaaaaaaa-run-1/1") {
			t.Errorf("%s: the machine holds room for a start of generation 1, which it has no VM of", name)
		}
		reply, err = f.teams.Call(FirstBoot(onLink(t, teamA), 2, firstEnd, stands), &hostpb.CallRequest{OpId: "op-boot-2", RunId: "run-1", Op: "boot", Generation: 2, Seq: 4})
		if err != nil {
			t.Fatal(err)
		}
		if reply.GetStatus() != hostcall.StatusDone || !reply.GetState().GetBooted() || reply.GetState().GetGeneration() != 2 {
			t.Errorf("%s: the VM's own first boot = %v", name, reply)
		}
	}
}

// named checks that the machine names run-1's VM for team A at generation
// want and at no other, with zero for none.
func (f *teamsFixture) named(when string, want int64) {
	f.t.Helper()
	ctx := onLink(f.t, teamA)
	if made, err := f.teams.Made(ctx, "run-1"); err != nil || made != want {
		f.t.Errorf("%s: Made = %d, %v, want %d", when, made, err, want)
	}
	for generation := int64(1); generation <= 3; generation++ {
		key, err := f.teams.VMKey(ctx, "run-1", generation)
		if (err == nil) != (generation == want) || err == nil && key != "taaaaaaaaaaaa-run-1" {
			f.t.Errorf("%s: VMKey of generation %d = %q, %v, with a VM of generation %d", when, generation, key, err, want)
		}
	}
}

// A create that made no VM leaves none to name, before and after the
// machine's agent restarts, and still refuses an older generation. A VM
// that is being made, and one left half made, are named by their create.
func TestACreateThatMadeNoVMLeavesNoneToName(t *testing.T) {
	f := newTeamsFixture(t)
	f.engine.createErr = errors.New("vm runtime: base disk for aether/standard:1: not staged")
	if created := f.makeAt(teamA, 2, "", true); created.GetStatus() != hostcall.StatusFailed {
		t.Fatalf("a create whose engine made nothing = %v", created)
	}
	f.named("after a create that made nothing", 0)
	if err := f.teams.Close(); err != nil {
		t.Fatal(err)
	}
	f.open()
	f.named("after the create and a restart", 0)
	if older := f.call(teamA, &hostpb.CallRequest{OpId: "op-1-admit", RunId: "run-1", Op: "admit", Generation: 1, Seq: 1}); older.GetStatus() != hostcall.StatusRefused {
		t.Errorf("an admit of generation 1 after a create of generation 2 = %v", older)
	}

	f.engine.createErr, f.engine.creating = nil, make(chan struct{})
	admitted := f.call(teamA, &hostpb.CallRequest{OpId: "op-3-admit", RunId: "run-1", Op: "admit", Generation: 3, Seq: 1})
	if admitted.GetStatus() != hostcall.StatusDone {
		t.Fatalf("admit of generation 3 = %v", admitted)
	}
	type answer struct {
		reply *hostpb.CallReply
		err   error
	}
	making := make(chan answer, 1)
	go func() {
		reply, err := f.teams.Call(vm.EndingAt(onLink(t, teamA), firstEnd), f.createAt(3, "", true, admitted))
		making <- answer{reply, err}
	}()
	<-f.engine.creating
	f.named("while the create of generation 3 runs", 3)
	f.engine.creating <- struct{}{}
	if got := <-making; got.err != nil || got.reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("create of generation 3 = %v, %v", got.reply, got.err)
	}
	f.named("after the create of generation 3", 3)

	half := newTeamsFixture(t)
	half.engine.halfMake = true
	if created := half.makeAt(teamA, 1, "", true); created.GetStatus() != hostcall.StatusFailed {
		t.Fatalf("a create that stopped half way = %v", created)
	}
	half.named("with a VM half made", 1)
}

// listingEngine runs listed once, after the engine has read its VMs for a
// List and before the List goes on.
type listingEngine struct {
	*fakeEngine
	listed func()
}

func (e *listingEngine) List(ctx context.Context) ([]vm.VM, error) {
	vms, err := e.fakeEngine.List(ctx)
	if listed := e.listed; listed != nil {
		e.listed = nil
		listed()
	}
	return vms, err
}

// A List gives each VM with its own generation: a VM that is destroyed,
// or destroyed and made again at the next generation, while the machine's
// VMs are read is given as it is then, not as the VM that was read under
// the generation of the one that replaced it.
func TestAListGivesAVMReplacedAsItIsReadUnderItsOwnGeneration(t *testing.T) {
	for name, replaced := range map[string]bool{"destroyed": false, "destroyed and made again": true} {
		f := newTeamsFixture(t)
		engine := &listingEngine{fakeEngine: f.engine}
		f.teams = NewTeams(engine, f.egress, f.holds, func() scheduler.MachineStatus { return roomy }, f.dir, linkIdentity, f.enter)
		t.Cleanup(func() { _ = f.teams.Close() })
		if created := f.makeAt(teamA, 1, "image/a:1", true); created.GetStatus() != hostcall.StatusDone {
			t.Fatalf("%s: create = %v", name, created)
		}
		engine.listed = func() {
			if reply := f.call(teamA, &hostpb.CallRequest{OpId: "op-1-destroy", RunId: "run-1", Op: "destroy", Generation: 1, Seq: 3}); reply.GetStatus() != hostcall.StatusDone {
				t.Fatalf("%s: destroy = %v", name, reply)
			}
			if !replaced {
				return
			}
			if created := f.makeAt(teamA, 2, "image/a:2", true); created.GetStatus() != hostcall.StatusDone {
				t.Fatalf("%s: create of generation 2 = %v", name, created)
			}
		}
		vms := f.list(teamA)
		if !replaced {
			if len(vms) != 0 {
				t.Errorf("%s: the list gives %v for a session with no VM", name, vms)
			}
			continue
		}
		if len(vms) != 1 || vms[0].GetGeneration() != 2 || vms[0].GetImage() != "image/a:2" || vms[0].GetSeq() != 2 {
			t.Errorf("%s: the list gives %v, want the VM of generation 2 with its own image and sequence", name, vms)
		}
	}
}

// A team's controller learns the class of the room that is short when an
// admit or a first boot is refused for want of it, and no class when the
// machine cannot measure itself: when the call is refused, when it is
// asked again, and after the machine's agent restarts. Neither the answer
// nor the team's journal holds a figure, a filesystem or a path of the
// machine. A machine that keeps no teams apart still says them.
func TestATeamLearnsTheClassOfAShortageAndNothingOfTheMachine(t *testing.T) {
	short := roomy
	short.MemoryAvailableBytes = short.MemoryFloorBytes
	full := roomy
	full.Filesystems = []scheduler.MachineFilesystem{{Name: "Cloudfield data filesystem", TotalBytes: 100 << 30, FreeBytes: 10 << 30, ReserveBytes: 10 << 30}}
	blind := roomy
	blind.MemoryError = "read /proc/meminfo: permission denied"
	lost := roomy
	lost.DiskError = "statfs /var/lib/cloudfield: input/output error"
	machines := map[string]struct {
		machine scheduler.MachineStatus
		class   string
	}{
		"no memory":             {short, "memory"},
		"no disk":               {full, "disk"},
		"memory it cannot read": {blind, ""},
		"a disk it cannot read": {lost, ""},
	}
	told := []string{"Cloudfield data filesystem", "/proc/meminfo", "permission denied", "/var/lib/cloudfield", "input/output", " bytes "}
	for name, c := range machines {
		f := newTeamsFixture(t)
		if _, created := f.made(teamA); created.GetStatus() != hostcall.StatusDone {
			t.Fatalf("%s: create = %v", name, created)
		}
		f.machine(c.machine)
		check := func(call string, repeat bool, reply *hostpb.CallReply) {
			t.Helper()
			if reply.GetStatus() != hostcall.StatusRefused || reply.GetRepeat() != repeat || reply.GetRefusedClass() != c.class {
				t.Errorf("a machine with %s: %s (asked again: %v) = %v, want a refusal of class %q", name, call, repeat, reply, c.class)
			}
			if words := reply.GetError(); words == "" || strings.ContainsAny(words, "0123456789/") || slices.ContainsFunc(told, func(s string) bool { return strings.Contains(words, s) }) {
				t.Errorf("a machine with %s: %s (asked again: %v) tells the team %q", name, call, repeat, words)
			}
		}
		for _, repeat := range []bool{false, true} {
			check("an admit", repeat, f.call(teamA, &hostpb.CallRequest{OpId: "op-admit-2", RunId: "run-2", Op: "admit", Generation: 1, Seq: 1}))
			check("a first boot", repeat, f.firstBoot(teamA, "op-boot", 3, stands))
		}
		if err := f.teams.Close(); err != nil {
			t.Fatal(err)
		}
		journal, err := os.ReadFile(filepath.Join(f.dir, "teams", teamA.String(), "host", "journal.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range told {
			if strings.Contains(string(journal), s) {
				t.Errorf("a machine with %s: the team's journal holds %q", name, s)
			}
		}
		f.open()
		check("an admit after a restart", true, f.call(teamA, &hostpb.CallRequest{OpId: "op-admit-2", RunId: "run-2", Op: "admit", Generation: 1, Seq: 1}))
		check("a first boot after a restart", true, f.firstBoot(teamA, "op-boot", 3, stands))
		if got := f.boots(); len(got) != 0 {
			t.Errorf("a machine with %s: the engine was asked %v", name, got)
		}
	}

	for name, c := range machines {
		f := newFixture(t)
		f.machine = c.machine
		reply := f.call("run-a", "admit", nil)
		if reply.GetStatus() != hostcall.StatusRefused || reply.GetRefusedClass() != c.class || !slices.ContainsFunc(told, func(s string) bool { return strings.Contains(reply.GetError(), s) }) {
			t.Errorf("a machine with %s that keeps no teams apart answers an admit %v, want its own words and class %q", name, reply, c.class)
		}
	}
}
