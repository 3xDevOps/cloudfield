package fleetsession

import (
	"context"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/hostvm"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/wakepool"
)

type firstBootYard struct {
	*yard
	cut string
}

func (y *firstBootYard) Start(ctx context.Context, key string) error {
	if y.cut == "during" {
		y.mu.Lock()
		y.calls = append(y.calls, "start "+key)
		y.vms[key].Booting = true
		y.mu.Unlock()
		panic(y)
	}
	return y.yard.Start(ctx, key)
}

func TestFirstBootAcrossRestart(t *testing.T) {
	for _, tc := range []struct {
		cut             string
		starts, pending int
		status          string
	}{
		{"before", 0, 1, hostcall.StatusInterrupted},
		{"during", 1, 0, hostcall.StatusInterrupted},
		{"after", 1, 0, hostcall.StatusInterrupted},
		{"lost reply", 1, 0, hostcall.StatusDone},
	} {
		t.Run(tc.cut, func(t *testing.T) {
			h := newLot(t, true)
			y := &firstBootYard{yard: h.yard}
			// Unwind the call without writing an answer to the host journal.
			gate := func(string) (func(), error) {
				if y.cut == "before" {
					panic(y)
				}
				return func() {
					if y.cut == "after" {
						panic(y)
					}
				}, nil
			}
			teams := hostvm.NewTeams(y, &lists{}, &group{}, func() scheduler.MachineStatus { return h.room }, h.dir, h.s.Team, gate)
			t.Cleanup(func() { _ = teams.Close() })
			h.teams, h.service.teams = teams, teams
			a, b := accounted(t, h, teamA)
			ctx, _ := h.on(teamA, firstOfA)
			if reply := h.create(ctx, h.stated(teamA, firstOfA, nil), createCall("op-create", 2)); reply.GetStatus() != hostcall.StatusDone {
				t.Fatalf("create = %v", reply)
			}
			id := wakepool.ID{Team: teamA, Session: "run-1"}
			original, held := a.Holding(id)
			if !held {
				t.Fatal("no floor after create")
			}
			y.cut = tc.cut
			func() {
				defer func() {
					if p := recover(); p != nil && p != y {
						panic(p)
					}
				}()
				reply := h.boot(ctx, bootCall("op-boot", 3))
				if tc.status != hostcall.StatusDone || reply.GetStatus() != hostcall.StatusDone || reply.GetRepeat() {
					t.Fatalf("first boot = %v", reply)
				}
			}()
			if got := h.starts(teamA); got != tc.starts {
				t.Fatalf("starts before restart = %d", got)
			}
			h.restart()
			a = reopened(t, h, b)
			if err := h.service.SettleAccounts(t.Context(), h.yard.List); err != nil {
				t.Fatal(err)
			}
			if now, ok := a.Holding(id); !ok || now != original || len(a.Unsettled()) != tc.pending {
				t.Fatalf("after settlement: floor = %+v, held %v, pending %v", now, ok, a.Unsettled())
			}
			ctx, _ = h.on(teamA, firstOfA)
			for range 2 {
				reply := h.boot(ctx, bootCall("op-boot", 3))
				if reply.GetStatus() != tc.status || !reply.GetRepeat() {
					t.Fatalf("repeat = %v", reply)
				}
			}
			stale := bootCall("op-other", 4)
			stale.Generation = 2
			if reply := h.boot(ctx, stale); reply.GetStatus() != hostcall.StatusRefused || reply.GetState() != nil {
				t.Fatalf("other generation = %v", reply)
			}
			if got := h.starts(teamA); got != tc.starts {
				t.Errorf("starts after restart = %d", got)
			}
			if now, ok := a.Holding(id); !ok || now != original || len(a.Unsettled()) != tc.pending {
				t.Errorf("floor = %+v, held %v, pending %v; original %+v", now, ok, a.Unsettled(), original)
			}
		})
	}
}
