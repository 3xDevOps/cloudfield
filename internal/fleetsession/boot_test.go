package fleetsession

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/3xDevOps/cloudfield/internal/hostcall"
	"github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
)

// laterBoot is a boot Call of generation 1 of run-1 after its first.
func laterBoot(id string, seq int64) *hostpb.CallRequest {
	return &hostpb.CallRequest{OpId: id, RunId: "run-1", Generation: 1, Seq: seq, Op: "boot"}
}

// stop has the engine read team's VM of run-1 as one that exited.
func (h *lot) stop(team string) {
	h.yard.mu.Lock()
	defer h.yard.mu.Unlock()
	v := h.yard.vms[team+"-run-1"]
	v.Exited, v.UnitActive = true, false
}

// starts counts how often the engine was asked to start team's VM.
func (h *lot) starts(team string) int {
	n := 0
	for _, call := range h.yard.did() {
		if call == "start "+team+"-run-1" {
			n++
		}
	}
	return n
}

// A controller boots its own VM again once it started and is stopped, and
// is answered a repeat of the same call from the record. A VM that never
// started, one that runs, another controller's and another generation's
// are not started by it.
func TestAStoppedVMIsBootedAgainByItsOwnController(t *testing.T) {
	h := newLot(t, true)
	ctx, _ := h.on(teamA, firstOfA)
	beside, _ := h.on(teamA, testKey(21))
	other, _ := h.on(teamB, onlyOfB)
	if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create = %v", reply)
	}
	call := func(name string, on context.Context, req *hostpb.CallRequest) *hostpb.CallReply {
		t.Helper()
		reply, err := h.service.Call(on, req)
		if err != nil {
			t.Fatalf("a boot of %s: %v", name, err)
		}
		return reply
	}

	if reply := call("a VM that never started", ctx, laterBoot("op-early", 3)); reply.GetStatus() != hostcall.StatusRefused || h.starts(teamA) != 0 {
		t.Fatalf("a boot of a VM that never started = %v, with %d starts", reply, h.starts(teamA))
	}
	if reply := h.boot(ctx, bootCall("op-boot", 4)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the first boot = %v", reply)
	}
	if reply := call("a VM that runs", ctx, laterBoot("op-running", 5)); reply.GetStatus() != hostcall.StatusRefused || h.starts(teamA) != 1 {
		t.Fatalf("a boot of a VM that runs = %v, with %d starts", reply, h.starts(teamA))
	}

	h.stop(teamA)
	for name, c := range map[string]struct {
		on  context.Context
		req *hostpb.CallRequest
	}{
		"the team's other controller": {beside, laterBoot("op-again", 6)},
		"another team's controller":   {other, laterBoot("op-again", 6)},
		"another generation":          {ctx, &hostpb.CallRequest{OpId: "op-again", RunId: "run-1", Generation: 2, Seq: 1, Op: "boot"}},
	} {
		if reply := call(name, c.on, c.req); reply.GetStatus() != hostcall.StatusRefused || h.starts(teamA) != 1 {
			t.Errorf("a boot by %s = %v, with %d starts", name, reply, h.starts(teamA))
		}
	}

	// A machine that starts no VM boots none, and says so as a refusal.
	h.s.LocalReady(false)
	if reply := call("a VM on a machine that starts none", ctx, laterBoot("op-unready", 6)); reply.GetStatus() != hostcall.StatusRefused || h.starts(teamA) != 1 {
		t.Errorf("a boot on a machine that starts no VM = %v, with %d starts", reply, h.starts(teamA))
	}
	h.s.LocalReady(true)

	// A machine with no room for one more start refuses the boot with the
	// class of what it lacks, and says nothing of its figures.
	h.room = scheduler.MachineStatus{MemoryTotalBytes: 8 << 30, MemoryAvailableBytes: 1 << 30, MemoryFloorBytes: 1 << 30, StartMemoryBytes: 512 << 20}
	full := call("a VM on a machine with no room", ctx, laterBoot("op-full", 7))
	if full.GetStatus() != hostcall.StatusRefused || full.GetRefusedClass() != string(hostcall.ClassMemory) || h.starts(teamA) != 1 {
		t.Errorf("a boot on a machine with no room = %v, with %d starts", full, h.starts(teamA))
	}
	if strings.Contains(full.GetError(), "bytes") {
		t.Errorf("the refusal for room gives the machine's figures: %q", full.GetError())
	}
	h.room = scheduler.MachineStatus{}

	again := call("the stopped VM", ctx, laterBoot("op-again", 8))
	if again.GetStatus() != hostcall.StatusDone || again.GetRepeat() || h.starts(teamA) != 2 {
		t.Fatalf("the boot of a stopped VM = %v, with %d starts", again, h.starts(teamA))
	}
	if repeat := call("the stopped VM, asked again", ctx, laterBoot("op-again", 8)); repeat.GetStatus() != hostcall.StatusDone || !repeat.GetRepeat() || h.starts(teamA) != 2 {
		t.Errorf("the same boot again = %v, with %d starts", repeat, h.starts(teamA))
	}
	if got := h.yard.did(); !slices.Contains(got, "start "+teamA+"-run-1") || h.starts(teamB) != 0 {
		t.Errorf("the engine was asked %v", got)
	}
}

// A boot waits the turn the session's exports and releases take.
func TestABootWaitsTheSessionsTurn(t *testing.T) {
	h := newLot(t, true)
	ctx, l := h.on(teamA, firstOfA)
	if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the create = %v", reply)
	}
	if reply := h.boot(ctx, bootCall("op-boot", 3)); reply.GetStatus() != hostcall.StatusDone {
		t.Fatalf("the first boot = %v", reply)
	}
	h.stop(teamA)

	leave, err := h.service.turn(ctx, l.Team.String()+"/run-1")
	if err != nil {
		t.Fatal(err)
	}
	brief, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	_, err = h.service.Call(brief, laterBoot("op-again", 4))
	cancel()
	if status.Code(err) != codes.DeadlineExceeded || h.starts(teamA) != 1 {
		t.Fatalf("a boot while the session's turn is taken = %v, with %d starts", err, h.starts(teamA))
	}
	leave()
	if reply, callErr := h.service.Call(ctx, laterBoot("op-again", 4)); callErr != nil || reply.GetStatus() != hostcall.StatusDone || h.starts(teamA) != 2 {
		t.Errorf("the boot once the turn is free = %v, %v, with %d starts", reply, callErr, h.starts(teamA))
	}
}
