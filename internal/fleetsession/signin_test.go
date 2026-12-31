package fleetsession

import (
	"context"
	"crypto/ed25519"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
	"github.com/cloudfield-ai/cloudfield/internal/wakepool"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
	"github.com/cloudfield-ai/cloudfield/wire/signed"
)

// signInKey is the opaque name of one made-up sign-in attempt.
const signInKey = "0123456789abcdefghijklmnopqrstuv"

// signInCall is op of generation 1 of the VM called name, which carries
// no session ID.
func signInCall(name, id, op string, seq int64) *hostpb.CallRequest {
	req := &hostpb.CallRequest{OpId: id, RunId: name, Generation: 1, Seq: seq, Op: op}
	if op == "create" {
		req.Spec = createCall(id, seq).GetSpec()
		req.Spec.Env = nil
	}
	return req
}

// signInStated is the statement of a sign-in's VM called name.
func (h *lot) signInStated(team string, host ed25519.PrivateKey, name string) string {
	return h.stated(team, host, func(s *placementv1.Statement) {
		s.Session, s.Kind, s.EndBy = name, string(vmkind.SignIn), signed.At(h.now.Add(20*time.Minute))
	})
}

// A controller makes the VM of a sign-in under its team's order, to end
// when its statement says, and starts it once. Two teams do so under one
// name, each for its own VM.
func TestASignInsVMIsMadeUnderAnOrderToEndWhenItsStatementSays(t *testing.T) {
	h := newLot(t, true)
	end := h.now.Add(20 * time.Minute)
	var want []string
	for _, c := range []struct {
		team string
		host ed25519.PrivateKey
	}{{teamA, firstOfA}, {teamB, onlyOfB}} {
		ctx, l := h.on(c.team, c.host)
		key := c.team + "-" + signInKey
		reply := h.create(ctx, h.signInStated(c.team, c.host, signInKey), signInCall(signInKey, "op-create", "create", 2))
		if reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() {
			t.Fatalf("team %s's create of a sign-in's VM = %v", c.team, reply)
		}
		made, err := h.yard.State(t.Context(), key)
		if err != nil || made.Partial || !made.EndsAt.Equal(end) {
			t.Fatalf("team %s's VM is %+v, %v: want one made whole to end at %s", c.team, made, err, end)
		}
		record, err := h.s.worker.VM(l, signInKey)
		if err != nil || record.Kind != string(vmkind.SignIn) || record.Admission.Under != workercheck.UnderOrder || !record.EndsAt.Equal(end) {
			t.Fatalf("the checks record team %s's create as %+v, %v", c.team, record, err)
		}
		reply = h.boot(ctx, signInCall(signInKey, "op-boot", "boot", 3))
		if reply.GetStatus() != hostcall.StatusDone || !reply.GetState().GetBooted() {
			t.Fatalf("team %s's first boot of a sign-in's VM = %v", c.team, reply)
		}
		want = append(want, "create "+key, "start "+key)
	}
	if got := h.yard.did(); !slices.Equal(got, want) {
		t.Errorf("the engine was asked %v, want %v", got, want)
	}
}

// A sign-in's VM never has a session's name, and a session's never a
// sign-in's: such a create charges nothing.
func TestASignInAndASessionNeverShareAName(t *testing.T) {
	h := newLot(t, true)
	ctx, _ := h.on(teamA, firstOfA)
	asSession := h.stated(teamA, firstOfA, func(s *placementv1.Statement) { s.Session = signInKey })
	for name, c := range map[string]struct {
		statement string
		req       *hostpb.CallRequest
	}{
		"a sign-in named as a session": {h.signInStated(teamA, firstOfA, "run-1"), createCall("op-1", 2)},
		"a session named as a sign-in": {asSession, signInCall(signInKey, "op-2", "create", 2)},
	} {
		if reply := h.create(ctx, c.statement, c.req); reply.GetStatus() != hostcall.StatusRefused {
			t.Errorf("%s = %v; want it refused", name, reply)
		}
	}
	if residents := h.s.worker.Residents(); len(residents) != 0 || len(h.yard.did()) != 0 {
		t.Errorf("the checks record %v and the engine was asked %v; want nothing", residents, h.yard.did())
	}
}

// signedIn has team's controller make and start the VM of signInKey.
func (h *lot) signedIn(ctx context.Context, team string, host ed25519.PrivateKey) {
	h.t.Helper()
	if reply := h.create(ctx, h.signInStated(team, host, signInKey), signInCall(signInKey, "op-create", "create", 2)); reply.GetStatus() != hostcall.StatusDone {
		h.t.Fatalf("team %s's create of a sign-in's VM = %v", team, reply)
	}
	if reply := h.boot(ctx, signInCall(signInKey, "op-boot", "boot", 3)); reply.GetStatus() != hostcall.StatusDone {
		h.t.Fatalf("team %s's first boot of a sign-in's VM = %v", team, reply)
	}
}

// has reports whether the machine holds a VM and the checks a record of
// team's name.
func (h *lot) has(team, name string) (made, recorded bool) {
	h.t.Helper()
	_, err := h.yard.State(h.t.Context(), team+"-"+name)
	for _, r := range h.s.worker.Residents() {
		recorded = recorded || r.Team == team && r.Session == name
	}
	return err == nil, recorded
}

// swept is one look for the sign-ins whose end has come.
func (h *lot) swept() {
	h.t.Helper()
	ctx, stop := context.WithCancel(h.t.Context())
	stop()
	h.service.EndAttempts(ctx)
}

// A controller removes its own sign-in's VM, of the generation it names.
// The answer is done only once the VM and its record are gone, also when
// it is asked again, and the create sent again then makes nothing.
func TestASignInsVMIsRemovedByItsOwnControllerAlone(t *testing.T) {
	h := newLot(t, true)
	ctx, _ := h.on(teamA, firstOfA)
	other, _ := h.on(teamB, onlyOfB)
	h.signedIn(ctx, teamA, firstOfA)
	h.signedIn(other, teamB, onlyOfB)

	later := signInCall(signInKey, "op-later", "destroy", 4)
	later.Generation = 2
	if reply, err := h.service.Call(ctx, later); err != nil || reply.GetStatus() != hostcall.StatusRefused {
		t.Errorf("a removal of another generation = %v, %v", reply, err)
	}
	for _, op := range []string{"pause", "resume", "stop", "boot"} {
		if reply, err := h.service.Call(ctx, signInCall(signInKey, "op-"+op, op, 4)); err != nil || reply.GetStatus() != hostcall.StatusRefused {
			t.Errorf("a %s of a sign-in's VM = %v, %v", op, reply, err)
		}
	}
	if made, recorded := h.has(teamA, signInKey); !made || !recorded {
		t.Fatalf("after the refused calls the VM is there %v and recorded %v", made, recorded)
	}

	// A removal that fails is no removal, and the same call goes on.
	h.yard.destroyErr = errors.New("made-up failure")
	remove := signInCall(signInKey, "op-remove", "destroy", 4)
	if reply, err := h.service.Call(ctx, remove); err == nil {
		t.Fatalf("a removal the engine failed = %v", reply)
	}
	if made, recorded := h.has(teamA, signInKey); !made || !recorded {
		t.Fatalf("after a failed removal the VM is there %v and recorded %v", made, recorded)
	}
	h.yard.destroyErr = nil
	for range 2 {
		if reply, err := h.service.Call(ctx, remove); err != nil || reply.GetStatus() != hostcall.StatusDone || reply.GetOpId() != "op-remove" {
			t.Fatalf("the removal = %v, %v", reply, err)
		}
		if made, recorded := h.has(teamA, signInKey); made || recorded {
			t.Fatalf("after the removal the VM is there %v and recorded %v", made, recorded)
		}
	}
	if made, recorded := h.has(teamB, signInKey); !made || !recorded {
		t.Errorf("the other team's sign-in is there %v and recorded %v", made, recorded)
	}
	if reply := h.create(ctx, h.signInStated(teamA, firstOfA, signInKey), signInCall(signInKey, "op-create", "create", 2)); reply.GetStatus() != hostcall.StatusRefused {
		t.Errorf("the create sent again after the removal = %v", reply)
	}
	if made, _ := h.has(teamA, signInKey); made {
		t.Error("the create sent again made a VM")
	}
}

// A removal of a sign-in the machine never made has its create, which may
// still be on its way, make nothing, also after a restart.
func TestARemovalThatComesBeforeTheCreateLeavesNothingToMake(t *testing.T) {
	h := newLot(t, true)
	ctx, _ := h.on(teamA, firstOfA)
	for range 2 {
		if reply, err := h.service.Call(ctx, signInCall(signInKey, "op-remove", "destroy", 4)); err != nil || reply.GetStatus() != hostcall.StatusDone {
			t.Fatalf("a removal of a sign-in never made = %v, %v", reply, err)
		}
	}
	h.restart()
	ctx, _ = h.on(teamA, firstOfA)
	if reply := h.create(ctx, h.signInStated(teamA, firstOfA, signInKey), signInCall(signInKey, "op-create", "create", 2)); reply.GetStatus() != hostcall.StatusRefused {
		t.Errorf("the create that came late = %v", reply)
	}
	if made, recorded := h.has(teamA, signInKey); made || recorded {
		t.Errorf("the create that came late made a VM %v and a record %v", made, recorded)
	}
	// The other team's sign-in of that name is its own.
	other, _ := h.on(teamB, onlyOfB)
	h.signedIn(other, teamB, onlyOfB)
}

// A destroy removes no session's VM, no VM the checks record nothing of
// and none of the team's other controller.
func TestARemovalLeavesEveryVMThatIsNoSignInOfItsController(t *testing.T) {
	h := newLot(t, true)
	ctx, _ := h.on(teamA, firstOfA)
	session := h.stated(teamA, firstOfA, func(s *placementv1.Statement) { s.CreateID = "create0000000002" })
	if reply := h.create(ctx, session, createCall("op-session", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("a session's create = %v", reply)
	}
	if reply, err := h.service.Call(ctx, signInCall("run-1", "op-1", "destroy", 4)); err != nil || reply.GetStatus() != hostcall.StatusRefused {
		t.Errorf("a removal of a session's VM = %v, %v", reply, err)
	}
	if made, recorded := h.has(teamA, "run-1"); !made || !recorded {
		t.Errorf("the session's VM is there %v and recorded %v", made, recorded)
	}

	stray := teamA + "-" + signInKey
	h.yard.vms[stray] = &vm.VM{Key: stray}
	if reply, err := h.service.Call(ctx, signInCall(signInKey, "op-2", "destroy", 4)); err == nil {
		t.Errorf("a removal of a VM with no record = %v", reply)
	}
	if h.yard.vms[stray] == nil {
		t.Error("a VM with no record was removed")
	}
	delete(h.yard.vms, stray)

	h.signedIn(ctx, teamA, firstOfA)
	second, _ := h.on(teamA, secondOfA)
	if reply, err := h.service.Call(second, signInCall(signInKey, "op-3", "destroy", 4)); err == nil && reply.GetStatus() == hostcall.StatusDone {
		t.Errorf("a removal by the team's other controller = %v", reply)
	}
	if made, recorded := h.has(teamA, signInKey); !made || !recorded {
		t.Errorf("after the other controller's removal the VM is there %v and recorded %v", made, recorded)
	}
}

// A sign-in goes once its end has come, with no link and also after a
// restart, and a session that ends then does not.
func TestASignInGoesAtItsEndWithNoLink(t *testing.T) {
	h := newLot(t, true)
	ctx, l := h.on(teamA, firstOfA)
	h.signedIn(ctx, teamA, firstOfA)
	end := h.now.Add(20 * time.Minute)
	session := h.stated(teamA, firstOfA, func(s *placementv1.Statement) {
		s.CreateID, s.EndBy = "create0000000002", signed.At(end)
	})
	if reply := h.create(ctx, session, createCall("op-session", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("a session's create = %v", reply)
	}
	h.s.CloseLink(l)

	h.clock = end.Add(-time.Second)
	h.swept()
	if made, recorded := h.has(teamA, signInKey); !made || !recorded {
		t.Fatalf("before its end the sign-in is there %v and recorded %v", made, recorded)
	}
	h.restart()
	h.clock = end
	h.yard.destroyErr = errors.New("made-up failure")
	h.swept()
	if made, recorded := h.has(teamA, signInKey); !made || !recorded {
		t.Fatalf("after a removal that failed the sign-in is there %v and recorded %v", made, recorded)
	}
	h.yard.destroyErr = nil
	h.swept()
	if made, recorded := h.has(teamA, signInKey); made || recorded {
		t.Errorf("after its end the sign-in is there %v and recorded %v", made, recorded)
	}
	if made, recorded := h.has(teamA, "run-1"); !made || !recorded {
		t.Errorf("after its end the session is there %v and recorded %v", made, recorded)
	}
}

// A sign-in holds a floor of the machine like a session, and gives it up
// when it is removed.
func TestASignInGivesItsFloorUpWhenItIsRemoved(t *testing.T) {
	h := newLot(t, true)
	a, _ := accounted(t, h, teamA, teamB)
	ctx, _ := h.on(teamA, firstOfA)
	other, _ := h.on(teamB, onlyOfB)
	h.signedIn(ctx, teamA, firstOfA)
	if _, held := a.Holding(wakepool.ID{Team: teamA, Session: signInKey}); !held {
		t.Fatal("a sign-in that is up holds no floor")
	}
	// The machine has one floor.
	if reply := h.create(other, h.stated(teamB, onlyOfB, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusRefused {
		t.Fatalf("a create with no floor left = %v", reply)
	}
	if reply, err := h.service.Call(ctx, signInCall(signInKey, "op-remove", "destroy", 4)); err != nil || reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the removal = %v, %v", reply, err)
	}
	// Its create sent again takes no floor for good.
	if reply := h.create(ctx, h.signInStated(teamA, firstOfA, signInKey), signInCall(signInKey, "op-create", "create", 2)); reply.GetStatus() != hostcall.StatusRefused {
		t.Fatalf("the create sent again after the removal = %v", reply)
	}
	if reply := h.create(other, h.stated(teamB, onlyOfB, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Errorf("a create once the sign-in is gone = %v", reply)
	}
}

// A sign-in's create states an end within the kind's lifetime.
func TestASignInThatWouldOutliveItsKindIsRefused(t *testing.T) {
	h := newLot(t, true)
	ctx, _ := h.on(teamA, firstOfA)
	row, _ := vmkind.Of(vmkind.SignIn)
	long := h.stated(teamA, firstOfA, func(s *placementv1.Statement) {
		s.Session, s.Kind, s.EndBy = signInKey, string(vmkind.SignIn), signed.At(h.now.Add(row.Lifetime+time.Second))
	})
	if reply := h.create(ctx, long, signInCall(signInKey, "op-create", "create", 2)); reply.GetStatus() != hostcall.StatusRefused {
		t.Errorf("a create that ends too late = %v", reply)
	}
	if made, recorded := h.has(teamA, signInKey); made || recorded {
		t.Errorf("it made a VM %v and a record %v", made, recorded)
	}
}
