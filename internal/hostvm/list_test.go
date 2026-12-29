package hostvm

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

// readingEngine runs each hook once: listing before and listed after the
// engine reads its VMs, reading before and read after it reads one. A read
// made from inside a hook runs none.
type readingEngine struct {
	*fakeEngine
	listing, listed, reading, read func()
}

func (e *readingEngine) List(ctx context.Context) ([]vm.VM, error) {
	listing, listed := e.listing, e.listed
	e.listing, e.listed = nil, nil
	if listing != nil {
		listing()
	}
	vms, err := e.fakeEngine.List(ctx)
	if listed != nil {
		listed()
	}
	return vms, err
}

func (e *readingEngine) State(ctx context.Context, key string) (vm.VM, error) {
	reading, read := e.reading, e.read
	e.reading, e.read = nil, nil
	if reading != nil {
		reading()
	}
	v, err := e.fakeEngine.State(ctx, key)
	if read != nil {
		read()
	}
	return v, err
}

// A VM that is made and destroyed while a List reads the machine's VMs is
// not given: the session has no VM when the List answers, and never had
// one of no generation. So it is for the VM as the List first reads it and
// for the one it reads again.
func TestAListGivesNoVMMadeAndDestroyedAsItIsRead(t *testing.T) {
	for _, again := range []bool{false, true} {
		name := "as the machine's VMs are read"
		if again {
			name = "as the VM is read again"
		}
		f := newTeamsFixture(t)
		engine := &readingEngine{fakeEngine: f.engine}
		f.teams = NewTeams(engine, f.egress, f.holds, func() scheduler.MachineStatus { return roomy }, f.dir, linkIdentity, f.enter)
		t.Cleanup(func() { _ = f.teams.Close() })
		makeIt := func(generation int64) {
			if created := f.makeAt(generation, fmt.Sprintf("image/a:%d", generation), true); created.GetStatus() != hostcall.StatusDone {
				t.Fatalf("%s: create of generation %d = %v", name, generation, created)
			}
		}
		destroy := func(generation int64) {
			reply := f.call(teamA, &hostpb.CallRequest{OpId: fmt.Sprintf("op-%d-destroy", generation), RunId: "run-1", Op: "destroy", Generation: generation, Seq: 3})
			if reply.GetStatus() != hostcall.StatusDone {
				t.Fatalf("%s: destroy of generation %d = %v", name, generation, reply)
			}
		}
		if again {
			// The VM the List first read is gone, so it reads the session's
			// VM again: that one is made before and destroyed after the read.
			makeIt(1)
			engine.listed = func() {
				destroy(1)
				engine.reading = func() { makeIt(2) }
				engine.read = func() { destroy(2) }
			}
		} else {
			engine.listing = func() { makeIt(1) }
			engine.listed = func() { destroy(1) }
		}
		if vms := f.list(teamA); len(vms) != 0 {
			t.Errorf("%s: the list gives %v for a session with no VM", name, vms)
		}
	}
}

// A half-made VM that is destroyed and made again at its own generation
// while a List reads it is given as the VM that replaced it, with that
// VM's state and sequence. So it is for the VM as the List first reads it
// and for the one it reads again.
func TestAListGivesAVMMadeAgainAtItsGenerationAsItIsThen(t *testing.T) {
	for _, again := range []bool{false, true} {
		name := "as the machine's VMs are read"
		if again {
			name = "as the VM is read again"
		}
		f := newFixture(t)
		engine := &readingEngine{fakeEngine: f.engine}
		if err := f.svc.Close(); err != nil {
			t.Fatal(err)
		}
		svc, err := New(engine, f.egress, f.holds, f.measure, f.journal, time.Now(), func(string) (func(), error) { return func() {}, nil })
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = svc.Close() })
		f.svc = svc
		const run = "run-mmmmmmmmmm"
		halfMake := func() {
			f.engine.halfMake = true
			if r := f.call(run, "create", hostSpec(run)); r.GetStatus() != hostcall.StatusFailed {
				t.Fatalf("%s: a create that stopped half way = %v", name, r)
			}
		}
		makeAgain := func() {
			f.engine.halfMake = false
			if r := f.call(run, "destroy", nil); r.GetStatus() != hostcall.StatusDone {
				t.Fatalf("%s: destroy = %v", name, r)
			}
			if r := f.call(run, "create", hostSpec(run)); r.GetStatus() != hostcall.StatusDone {
				t.Fatalf("%s: create again = %v", name, r)
			}
		}
		if again {
			// The List holds no generation for the VM it first read, so it
			// reads the session's VM again: that one is replaced after the
			// read.
			engine.listing = func() {
				halfMake()
				engine.read = makeAgain
			}
		} else {
			halfMake()
			engine.listed = makeAgain
		}
		list, err := f.svc.List(t.Context(), &hostpb.ListRequest{})
		if err != nil {
			t.Fatalf("%s: list: %v", name, err)
		}
		vms := list.GetVms()
		if len(vms) != 1 || vms[0].GetPartial() || vms[0].GetImage() != "cloudfield/standard:1" || vms[0].GetGeneration() != 1 || vms[0].GetSeq() != f.seq {
			t.Errorf("%s: the list gives %v, want the whole VM made again at generation 1 with its create's sequence %d", name, vms, f.seq)
		}
	}
}
