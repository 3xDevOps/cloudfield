package vm

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/hostproto/hostpb"
)

type movingListHosts struct {
	*fakeHosts
	moving bool
}

func (h *movingListHosts) List(ctx context.Context, host domain.HostID) (*hostpb.ListReply, error) {
	reply, err := h.fakeHosts.List(ctx, host)
	if h.moving && host == "machine-1" {
		// The old worker answered before the move, but its reply arrives after it.
		h.vms["run-a"] = &hostpb.VMState{RunId: "run-a", Booted: true, Exited: true, ExitCode: 17}
		h.move("machine-2", 4)
		h.moved("run-a", "machine-1", 3)
		h.moved("run-a", "machine-2", 4)
	}
	return reply, err
}

func TestWaitAcrossAWorkerMove(t *testing.T) {
	for name, tc := range map[string]struct{ exited, moving bool }{
		"exited":             {exited: true},
		"absent":             {},
		"exited during move": {exited: true, moving: true},
		"absent during move": {moving: true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				hosts := &movingListHosts{fakeHosts: newFakeHosts("run-a"), moving: tc.moving}
				hosts.vms["run-a"] = &hostpb.VMState{RunId: "run-a", Generation: 3, Booted: true}
				m := mustRemote(t, hosts)
				old, ok := m.on("run-a")
				if !ok {
					t.Fatal("missing original VM")
				}
				if tc.exited {
					hosts.exit(9)
				} else {
					delete(hosts.vms, "run-a")
				}
				if !tc.moving {
					state, err := m.listed(t.Context(), old)
					if err != nil || (tc.exited && !state.GetExited()) || (!tc.exited && state != nil) {
						t.Fatalf("old listing = %v, %v, want %s", state, err, name)
					}
					hosts.moved("run-a", "machine-2", 3)
					if current, found := m.on("run-a"); !found || current != old || current.host != "machine-1" || current.generation != 3 {
						t.Fatalf("before move = %+v, want machine-1 at generation 3", current)
					}
					return
				}
				ctx, cancel := context.WithTimeout(t.Context(), 5*remoteWaitPoll)
				defer cancel()
				status, err := m.wait(ctx, old)
				if err != nil || status.Code != 17 {
					t.Fatalf("wait = %+v, %v, want exit 17 on the new worker", status, err)
				}
				next, ok := m.on("run-a")
				if !ok || next == old || next.host != "machine-2" || next.generation != 4 {
					t.Fatalf("current VM = %+v, want machine-2 at generation 4", next)
				}
			})
		})
	}
}
