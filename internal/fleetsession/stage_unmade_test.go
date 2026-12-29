package fleetsession

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// checks is what the machine's checks have stored.
func (h *lot) checks() workercheck.State {
	h.t.Helper()
	state, err := workercheck.FileStore{Path: filepath.Join(h.dir, "host", "checks.json")}.Load()
	if err != nil {
		h.t.Fatal(err)
	}
	return state
}

// noRoom is a machine with no room for one more start.
var noRoom = scheduler.MachineStatus{MemoryTotalBytes: 8 << 30, MemoryAvailableBytes: 1 << 30, MemoryFloorBytes: 1 << 30, StartMemoryBytes: 512 << 20}

// The checks write a create down before the machine admits it. Where the
// machine then refused it, at its admit or at its turn to make the VM, no
// VM was made and none ever is under that create. A discard for exactly
// that create is kept and the checks retire the create's record, so the
// session is its controller's to place again. What the checks keep of the
// create stays: its generation and its statement are used. No admission
// is answered for the generation, which made nothing.
func TestADiscardRetiresACreateTheMachineRefused(t *testing.T) {
	for name, refuse := range map[string]func(h *lot){
		"at its admit, for want of room": func(h *lot) { h.room = noRoom },
		"at its turn, its statement's time to start having passed": func(h *lot) {
			h.entering = func(entered int) {
				if entered == 2 {
					h.clock = h.now.Add(placementv1.Life + signed.ClockTolerance + time.Second)
				}
			}
		},
		"at its turn, the machine taking no new VM": func(h *lot) {
			h.entering = func(entered int) {
				if entered == 2 {
					h.s.LocalReady(false)
				}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newLot(t, true)
			ctx, l := h.on(teamA, firstOfA)
			statement := h.stated(teamA, firstOfA, nil)
			refuse(h)
			if reply := h.create(ctx, statement, createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusRefused {
				t.Fatalf("the create = %v", reply)
			}
			h.entering = nil
			if got := h.yard.did(); len(got) != 0 || h.recorded() != 1 {
				t.Fatalf("the engine was asked %v, and the checks record generation %d", got, h.recorded())
			}

			// Only the discard of exactly that create.
			for held, edit := range map[string]func(*hostvm.Binding){
				"another create":     func(b *hostvm.Binding) { b.Create = laterCreate },
				"another generation": func(b *hostvm.Binding) { b.Generation = 2 },
			} {
				b := stagedFor(teamA)
				edit(&b)
				if ran, err := h.step(l, b, DiscardStep); !errors.Is(err, ErrStageHeld) || ran {
					t.Errorf("a discard for %s = %v, kept: %v", held, err, ran)
				}
			}
			for _, step := range []string{StageStep, FreshStep} {
				if ran, err := h.step(l, stagedFor(teamA), step); !errors.Is(err, ErrStageRefused) || errors.Is(err, ErrStageHeld) || ran {
					t.Errorf("a %s for the create the machine refused = %v, kept: %v", step, err, ran)
				}
			}
			if h.recorded() != 1 {
				t.Fatal("a refused step retired the create's record")
			}

			if ran, err := h.step(l, stagedFor(teamA), DiscardStep); err != nil || !ran {
				t.Fatalf("the discard for the create the machine refused = %v, kept: %v", err, ran)
			}
			evidence := func(when string) {
				t.Helper()
				state := h.checks()
				if len(state.VMs) != 0 {
					t.Errorf("%s the checks still record %+v", when, state.VMs)
				}
				if len(state.Ended) != 1 || state.Ended[0].Session != "run-1" || state.Ended[0].Generation != 1 || state.Ended[0].Grant != orderCreate || !state.Ended[0].Unmade {
					t.Errorf("%s the checks keep %+v of the generation that ended", when, state.Ended)
				}
				if state.Generations[teamA+"/run-1"] != 1 || len(state.Grants) != 1 {
					t.Errorf("%s the session's highest generation is %d, with %d statements used", when, state.Generations[teamA+"/run-1"], len(state.Grants))
				}
			}
			evidence("after the discard")
			if _, err := h.service.Admitted(ctx, "run-1", 1); status.Code(err) != codes.FailedPrecondition {
				t.Errorf("the admission of a generation that made nothing was answered: %v", err)
			}

			// Its answer may have been lost: asked again it is kept again.
			if ran, err := h.step(l, stagedFor(teamA), DiscardStep); err != nil || !ran {
				t.Errorf("the same discard again = %v, kept: %v", err, ran)
			}
			for _, step := range []string{StageStep, FreshStep} {
				if ran, err := h.step(l, stagedFor(teamA), step); !errors.Is(err, ErrStageRefused) || ran {
					t.Errorf("a %s for the retired generation = %v, kept: %v", step, err, ran)
				}
			}
			h.room, h.clock = scheduler.MachineStatus{}, h.now
			h.restart()
			ctx, l = h.on(teamA, firstOfA)
			if ran, err := h.step(l, stagedFor(teamA), DiscardStep); err != nil || !ran {
				t.Errorf("the same discard after a restart = %v, kept: %v", err, ran)
			}
			evidence("after the discard was asked again")

			// The statement stays used, and the session takes its next
			// generation.
			if reply := h.create(ctx, statement, createCall("op-again", 4)); reply.GetStatus() != hostcall.StatusRefused {
				t.Errorf("the refused create's statement, sent again = %v", reply)
			}
			if got := h.yard.did(); len(got) != 0 {
				t.Fatalf("the engine was asked %v", got)
			}
			if reply := h.create(ctx, h.laterStated(firstOfA), laterCall("op-next")); reply.GetStatus() != hostcall.StatusDone {
				t.Errorf("the session's next generation = %v", reply)
			}
		})
	}
}

// A machine may stop once it refused a create and before its checks wrote
// that down. The checks kept the name of the create's admit before the
// machine was asked, so a discard reads the refusal from the machine's
// record of calls and answers and is kept all the same.
func TestADiscardFindsARefusalTheChecksDidNotWriteDown(t *testing.T) {
	for _, tc := range []struct {
		name        string
		refuse      func(*lot)
		missingCall bool
	}{
		{"at its admit", func(h *lot) { h.room = noRoom }, false},
		{"without the admit reference", func(h *lot) { h.room = noRoom }, true},
		{"at its turn", func(h *lot) {
			h.entering = func(entered int) {
				if entered == 2 {
					h.s.LocalReady(false)
				}
			}
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newLot(t, true)
			ctx, _ := h.on(teamA, firstOfA)
			tc.refuse(h)
			if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusRefused {
				t.Fatalf("the create = %v", reply)
			}
			h.entering, h.room = nil, scheduler.MachineStatus{}
			state := h.checks()
			if len(state.VMs) != 1 || !state.VMs[0].Unmade {
				t.Fatalf("the checks record %+v of the refused create", state.VMs)
			}
			// As a machine that stopped before that was written leaves it.
			h.s.Close()
			if err := h.teams.Close(); err != nil {
				t.Fatal(err)
			}
			state.VMs[0].Unmade = false
			if tc.missingCall {
				state.VMs[0].Call = ""
			}
			if err := (workercheck.FileStore{Path: filepath.Join(h.dir, "host", "checks.json")}).Save(state); err != nil {
				t.Fatal(err)
			}
			h.open(true)
			h.restartAged(teamA, 25*time.Hour)
			_, l := h.on(teamA, firstOfA)
			if tc.missingCall {
				for range 2 {
					if ran, err := h.step(l, stagedFor(teamA), DiscardStep); ran || !errors.Is(err, ErrStageHeld) {
						t.Fatalf("discard = %v, kept: %v", err, ran)
					}
					state = h.checks()
					if len(state.VMs) != 1 || state.VMs[0].Unmade || state.VMs[0].Grant != orderCreate || len(state.Ended) != 0 {
						t.Fatalf("after discard: standing %+v, ended %+v", state.VMs, state.Ended)
					}
				}
				return
			}
			if ran, err := h.step(l, stagedFor(teamA), DiscardStep); err != nil || !ran {
				t.Fatalf("the discard = %v, kept: %v", err, ran)
			}
			if state = h.checks(); len(state.VMs) != 0 || len(state.Ended) != 1 || !state.Ended[0].Unmade {
				t.Errorf("after the discard the checks record %+v, and %+v as ended", state.VMs, state.Ended)
			}
		})
	}
}

// Nothing is discarded for a create that is written down and not known to
// have been refused by the machine: one the machine never answered, one it
// stopped in the middle of, and one whose session has a VM here all the
// same. Asking the create again does not make it known.
func TestNothingIsDiscardedForACreateNotKnownToBeRefused(t *testing.T) {
	held := func(t *testing.T, h *lot, l *workercheck.Link, when string) {
		t.Helper()
		if ran, err := h.step(l, stagedFor(teamA), DiscardStep); !errors.Is(err, ErrStageHeld) || ran {
			t.Errorf("%s, the discard = %v, kept: %v", when, err, ran)
		}
		if h.recorded() != 1 {
			t.Errorf("%s, the checks record generation %d", when, h.recorded())
		}
	}

	t.Run("the machine was never asked", func(t *testing.T) {
		h := newLot(t, true)
		ctx, l := h.on(teamA, firstOfA)
		statement := h.stated(teamA, firstOfA, nil)
		// As a machine that stopped once its checks had written the create
		// down leaves them.
		admit, err := admitOf(createCall("op-create", 2).GetSpec())
		if err != nil {
			t.Fatal(err)
		}
		if _, err = h.s.worker.CreateUnderOrder(l, statement, workercheck.Request{
			Session: "run-1", Kind: "session", Class: "standard", Shape: workercheck.Shape{CPUMillis: 2000, MemoryBytes: 2 << 30},
			EndsAt: signed.At(h.now.Add(time.Hour)).Time, Call: admit,
		}, h.now); err != nil {
			t.Fatal(err)
		}
		held(t, h, l, "with no answer of the machine")
		if reply := h.create(ctx, statement, createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusRefused {
			t.Fatalf("the create asked again = %v", reply)
		}
		held(t, h, l, "with the create asked again and no answer of the machine")
	})

	t.Run("the machine stopped during the create", func(t *testing.T) {
		h := newLot(t, true)
		ctx, _ := h.on(teamA, firstOfA)
		statement := h.stated(teamA, firstOfA, nil)
		reached, release, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
		h.yard.making = func() {
			close(reached)
			<-release
		}
		cut := h.service
		go func() {
			defer close(returned)
			_, _ = cut.Create(ctx, statement, createCall("op-create", 2))
		}()
		t.Cleanup(func() {
			close(release)
			<-returned
		})
		<-reached
		h.restart()
		ctx, l := h.on(teamA, firstOfA)
		if reply := h.create(ctx, statement, createCall("op-after", 4)); reply.GetStatus() != hostcall.StatusInterrupted {
			t.Fatalf("the create asked again = %v", reply)
		}
		held(t, h, l, "with a create cut short")
	})

	t.Run("the session has a VM the refused create did not make", func(t *testing.T) {
		h := newLot(t, true)
		ctx, l := h.on(teamA, firstOfA)
		h.room = noRoom
		if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusRefused {
			t.Fatalf("the create = %v", reply)
		}
		key := teamA + "-run-1"
		h.yard.mu.Lock()
		h.yard.vms[key] = &vm.VM{Key: key}
		h.yard.mu.Unlock()
		held(t, h, l, "with a VM of the session on the machine")
	})
}
