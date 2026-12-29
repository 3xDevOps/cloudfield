package fleetsession

import (
	"slices"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
	"github.com/cloudfield-ai/cloudfield/internal/workercheck"
	placementv1 "github.com/cloudfield-ai/cloudfield/wire/placement/v1"
)

// A team whose epoch rises above a VM is held and frozen by the rise,
// whatever controller of another key then links at the new epoch.
// That controller's heartbeats and thaw lift nothing, its create of the
// same session makes nothing, and the VM stays in the machine's census as
// its team's. The controller that made the VM, linked at the team's epoch
// with its own key, thaws the team.
func TestADisplacedVMHoldsItsTeamOnTheSessionPath(t *testing.T) {
	h := newLot(t, true)
	w := fenced(t, h.s, workercheck.DefaultFenceTimes)
	fence := h.s.fenced()
	ctx, _ := h.on(teamA, firstOfA)
	if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create = %v", reply)
	}
	if reply := h.boot(ctx, bootCall("op-boot", 3)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the first boot = %v", reply)
	}
	census := h.service.Census(h.yard.List, nil)
	counted := func(what string) {
		t.Helper()
		got, err := census(t.Context())
		if err != nil {
			t.Fatalf("%s the census: %v", what, err)
		}
		if len(got.Sessions) != 1 || got.Sessions[0].ID.Session != "run-1" || got.Sessions[0].Generation != 1 || got.Sandboxes[teamkey.Key(teamA)] != 1 {
			t.Fatalf("%s the census is %+v; want the one VM of team A at generation 1", what, got)
		}
	}
	counted("before the rise")
	if err := fence.Tick(t.Context(), h.now); err != nil {
		t.Fatal(err)
	}
	if acts := w.did(); len(acts) != 0 {
		t.Fatalf("with its controller linked the fence acted on %v", acts)
	}

	if err := h.assign(h.s, teamA, 4, 2); err != nil {
		t.Fatal(err)
	}
	later, laterLink, err := h.connect(h.s, teamA, 4, secondOfA)
	if err != nil {
		t.Fatal(err)
	}
	other := WithLink(t.Context(), later)
	guard, err := h.s.Guard(later)
	if err != nil {
		t.Fatal(err)
	}
	// The rise itself holds the team and has it frozen, before any move
	// of the fence.
	for deadline := time.Now().Add(5 * time.Second); !fence.Frozen(teamkey.Key(teamA)); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the rise left team A unfrozen; the fence acted on %v", w.did())
		}
	}
	acted := len(h.yard.did())
	for range 3 {
		if err = guard.Answered(); err != nil {
			t.Fatal(err)
		}
		if err = fence.Tick(t.Context(), h.now); err != nil {
			t.Fatal(err)
		}
		if _, err = h.service.Group(other, &hostpb.GroupRequest{Action: "thaw"}); status.Code(err) != codes.Unavailable {
			t.Fatalf("the new controller's thaw = %v", err)
		}
		if state := groupOf(t, h, other, "state"); !state.GetFrozen() || !state.GetFenced() || !fence.Frozen(teamkey.Key(teamA)) {
			t.Fatalf("after the rise the team reads as %v, its freeze confirmed %v", state, fence.Frozen(teamkey.Key(teamA)))
		}
	}
	if acts := w.did(); !slices.Contains(acts, "freeze "+teamA) || slices.Contains(acts, "thaw "+teamA) {
		t.Fatalf("after the rise the fence acted on %v; want team A frozen and never thawed", acts)
	}
	next := h.stated(teamA, secondOfA, func(s *placementv1.Statement) { s.Epoch, s.Seq, s.Generation, s.CreateID = 4, 2, 2, "create0000000002" })
	call := createCall("op-create-2", 2)
	call.Generation = 2
	if reply, createErr := h.service.Create(other, next, call); createErr == nil && reply.GetStatus() == hostcall.StatusDone {
		t.Fatalf("the new controller's create of the displaced session = %v", reply)
	}
	if h.recorded() != 1 || len(h.yard.did()) != acted {
		t.Fatalf("after the new controller's calls the checks keep generation %d and the engine was asked %v", h.recorded(), h.yard.did()[acted:])
	}
	counted("while the team is held")
	shuts(t, "the new controller's connection", laterLink, 0)

	own, _, err := h.connect(h.s, teamA, 4, firstOfA)
	if err != nil {
		t.Fatal(err)
	}
	if state := groupOf(t, h, WithLink(t.Context(), own), "thaw"); state.GetFrozen() || state.GetFenced() || fence.Frozen(teamkey.Key(teamA)) {
		t.Fatalf("with the VM's own controller linked at the team's epoch the thaw left %v", state)
	}
	if acts := w.did(); !slices.Equal(acts[len(acts)-2:], []string{"thaw " + teamA, "restore " + teamA}) {
		t.Fatalf("the thaw acted on %v", acts)
	}
	if err = fence.Tick(t.Context(), h.now); err != nil {
		t.Fatal(err)
	}
	if state := groupOf(t, h, other, "state"); state.GetFrozen() {
		t.Fatalf("with no VM displaced the next move left the team as %v", state)
	}
	counted("after the thaw")
}
