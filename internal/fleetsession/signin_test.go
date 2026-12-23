package fleetsession

import (
	"crypto/ed25519"
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/vmkind"
	"github.com/3xDevOps/cloudfield/internal/workercheck"
	placementv1 "github.com/3xDevOps/cloudfield/wire/placement/v1"
	"github.com/3xDevOps/cloudfield/wire/signed"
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
