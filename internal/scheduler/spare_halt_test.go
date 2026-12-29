package scheduler

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

func (r *spareRuntime) Halt(ctx context.Context, id runtime.ID) error { return r.halts.Halt(ctx, id) }

func (r *spareRuntime) Unhalt(ctx context.Context, id runtime.ID) error {
	return r.halts.Unhalt(ctx, id)
}

func (r *spareRuntime) Halted(ctx context.Context, id runtime.ID) bool {
	return r.halts.Halted(ctx, id)
}

// A waiting spare's VM is halted as an idle session's is, but the spare is
// no session asleep: the timed unload never saves it, and the claim runs it
// again.
func TestAWaitingSpareIsHaltedAndNeverUnloaded(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t, func(cfg *Config) { cfg.VMUnloadAfter = time.Nanosecond })
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	cid := e.cid(t, spare)
	if state := e.sched.Sleep(spare); !rt.Halted(t.Context(), cid) || state.AsleepSince != nil {
		t.Fatalf("the waiting spare's VM is halted %v and reads %+v; want it halted and not asleep", rt.Halted(t.Context(), cid), state)
	}
	e.sched.sleepIdle(t.Context())
	if got := rt.did(); len(got) != 0 || !rt.Halted(t.Context(), cid) || e.spare() != spare {
		t.Fatalf("the sleep sweep did %q to a host with a halted spare, which is halted %v; want it left as it waits", got, rt.Halted(t.Context(), cid))
	}
	if run := e.launchClaude(t, "say pong again", domain.LaunchOptions{}); run.ID != spare {
		t.Fatalf("the launch is %s, want the spare %s", run.ID, spare)
	}
	if rt.Halted(t.Context(), cid) || rt.halts.unhalts.Load() != 1 {
		t.Fatalf("the claimed session's VM is halted %v after %d unhalts", rt.Halted(t.Context(), cid), rt.halts.unhalts.Load())
	}
	waitItems(t, e.sched, spare, "the claimed task's turn", turnEnded("end_turn", 1))
}

// A halted spare goes before a session asleep in memory is saved, as it
// goes before one that is awake.
func TestAHaltedSpareGoesBeforeASessionAsleepInMemoryIsSaved(t *testing.T) {
	t.Parallel()
	for name, short := range map[string]uint64{"the spare's memory is enough": 256 << 20, "still short without the spare": 0} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, rt := newSpareEnv(t, func(cfg *Config) { cfg.VMSleepAfter, cfg.VMUnloadAfter = time.Nanosecond, time.Hour })
			session, spare := spareAndSession(t, e, rt)
			e.sleepRun(t, e.runOf(t, session))
			if !rt.Halted(t.Context(), session) || !rt.Halted(t.Context(), spare) {
				t.Fatalf("halted: the idle session %v, the spare %v; want both", rt.Halted(t.Context(), session), rt.Halted(t.Context(), spare))
			}
			want := []string{"destroy " + string(spare)}
			if short == 0 {
				rt.setAvailable(testFloor - 700<<20)
				// Saved as it stands, which freezes it first.
				want = append(want, "freeze "+string(session), "save "+string(session))
			} else {
				rt.setAvailable(testFloor + short)
			}
			release, err := e.sched.reserveLaunch(t.Context(), "", false, nil)
			if err != nil {
				t.Fatalf("a launch short of memory was refused: %v", err)
			}
			release()
			if got := rt.did(); !slices.Equal(got, want) {
				t.Fatalf("a launch short of memory did %q, want %q", got, want)
			}
		})
	}
}
