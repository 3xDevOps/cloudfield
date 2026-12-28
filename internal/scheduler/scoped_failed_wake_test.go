package scheduler

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A scoped VM halted in memory that a stop would lose something from stays
// halted when its wake fails, as its stop mark and a compute pause leave
// it, whether this server held it or a restart left it to the wake. One
// with nothing to lose is stopped with its disks kept.
func TestAFailedWakeLeavesAScopedVMHaltedWhereAStopWouldLoseSomething(t *testing.T) {
	t.Parallel()
	for _, restarted := range []bool{false, true} {
		for name, lose := range map[string]func(*supervised){
			"its terminal's conversation has no id": func(entry *supervised) { entry.launchMode, entry.agentSessionID = domain.LaunchTUI, "not an id" },
			"a request waits for an answer":         func(entry *supervised) { entry.pendingInputs = []domain.RunInputRequest{{}} },
			"nothing to lose":                       nil,
		} {
			t.Run(fmt.Sprintf("%s, restarted %v", name, restarted), func(t *testing.T) {
				t.Parallel()
				e, hr, cid := newScopedStopEnv(t, time.Hour, func(cfg *Config) { cfg.sleepAnyAgent = true })
				ctx := t.Context()
				run := e.runOf(t, cid)
				e.sleepRun(t, run)
				s := e.sched
				if restarted {
					// The restart finds the VM running and cannot pause it,
					// so no take-up holds it.
					s = e.restartAfter(t, func() {
						if err := hr.Unhalt(ctx, cid); err != nil {
							t.Fatal(err)
						}
						hr.beforeHalt = failingHalt
					})
					hr.beforeHalt = nil
				}
				attachFails(hr, true)
				s.mu.Lock()
				entry := s.runs[run]
				if lose != nil {
					lose(entry)
				}
				stays, held, card := s.staysPausedLocked(entry), entry.asleepHeld, holdsCardLocked(entry)
				s.mu.Unlock()
				if stays != (lose != nil) || held == restarted || card {
					t.Fatalf("before the wake the session stays paused %v, is held %v, holds a card %v; this test wants %v, %v, false", stays, held, card, lose != nil, !restarted)
				}

				unhalts := hr.unhalts.Load()
				if err := s.WakeRun(ctx, run, ""); err == nil || !strings.Contains(err.Error(), "attach: made to fail") {
					t.Fatalf("the wake while every attach fails: %v; want it failed at the attach", err)
				}
				if !restarted && hr.unhalts.Load() == unhalts {
					t.Fatal("the failed wake did not run the halted VM again")
				}
				// The restarted server's take-up of halted VMs can find this
				// one only now, and runs it under the lifecycle lock.
				entry.lifecycleMu.Lock()
				defer entry.lifecycleMu.Unlock()
				state, vm := s.Sleep(run), containerState(e.container(t, run))
				if lose == nil {
					if vm != "stopped" || state.InMemory || hr.saveCount() != 0 {
						t.Fatalf("after the failed wake the session reads %+v with its VM %s after %d saves; want it stopped with its disks kept", state, vm, hr.saveCount())
					}
					return
				}
				if vm == "stopped" || !hr.Halted(ctx, cid) || !state.InMemory || state.AsleepSince == nil || hr.saveCount() != 0 {
					t.Fatalf("after the failed wake the session reads %+v with its VM %s, halted %v, after %d saves; want it asleep and halted in memory, nothing saved",
						state, vm, hr.Halted(ctx, cid), hr.saveCount())
				}
			})
		}
	}
}

// A scoped VM with no card that a failed wake ran and could not pause
// again is stopped with its disks kept, held or not, so a hold applied
// later finds no guest running. One holding a card is left as the failed
// pause leaves it.
func TestAScopedVMWithNoCardAFailedWakeCannotPauseAgainIsStopped(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ held, card bool }{{true, false}, {false, false}, {false, true}} {
		t.Run(fmt.Sprintf("held %v, holds a card %v", c.held, c.card), func(t *testing.T) {
			t.Parallel()
			e, hr, cid := newScopedStopEnv(t, time.Hour, func(cfg *Config) { cfg.sleepAnyAgent = true }, withHolds)
			recovered(e.sched)
			ctx := t.Context()
			run := e.runOf(t, cid)
			e.sleepRun(t, run)
			wake := ctx
			if c.held {
				if err := e.sched.HoldForOperator(ctx, run, store.HoldDetector, "review"); err != nil {
					t.Fatalf("hold: %v", err)
				}
				wake, _ = asAdmin(ctx, e, run)
			}
			attachFails(hr, true)
			hr.beforeHalt = failingHalt
			e.sched.mu.Lock()
			e.sched.runs[run].pendingInputs = []domain.RunInputRequest{{}}
			e.sched.runs[run].asleepCard = c.card
			e.sched.mu.Unlock()

			err := e.sched.WakeRun(wake, run, "")
			if err == nil || !strings.Contains(err.Error(), "attach: made to fail") || !strings.Contains(err.Error(), "halt: made to fail") {
				t.Fatalf("the wake while every attach and halt fails: %v; want both failures named", err)
			}
			state, vm := e.sched.Sleep(run), containerState(e.container(t, run))
			if !c.card {
				if _, still := e.sched.OperatorHold(run); vm != "stopped" || state.InMemory || state.AsleepSince == nil || hr.saveCount() != 0 || still != c.held {
					t.Fatalf("after the failed wake the session reads %+v with its VM %s after %d saves, held %v; want it asleep and stopped with its disks kept, held %v",
						state, vm, hr.saveCount(), still, c.held)
				}
				return
			}
			if vm == "stopped" || hr.Halted(ctx, cid) || !state.InMemory || state.AsleepSince == nil {
				t.Fatalf("after the failed wake the session reads %+v with its VM %s, halted %v; want it asleep in memory and left running",
					state, vm, hr.Halted(ctx, cid))
			}
		})
	}
}

// Each failed wake of a VM kept in memory waits on it anew: the wait it
// replaces ends, so one wait is left, and the guest's exit once awake is
// still taken as the session's end once.
func TestFailedWakesOfAScopedVMLeaveOneWaitOnIt(t *testing.T) {
	t.Parallel()
	e, hr, cid := newScopedStopEnv(t, time.Hour, func(cfg *Config) { cfg.sleepAnyAgent = true })
	ctx := t.Context()
	run := e.runOf(t, cid)
	e.sleepRun(t, run)
	attachFails(hr, true)
	e.sched.mu.Lock()
	e.sched.runs[run].pendingInputs = []domain.RunInputRequest{{}}
	e.sched.mu.Unlock()
	for range 3 {
		if err := e.sched.WakeRun(ctx, run, e.member.ID); err == nil || !strings.Contains(err.Error(), "attach: made to fail") {
			t.Fatalf("the wake while every attach fails: %v; want it failed at the attach", err)
		}
	}
	// Each wake waits twice: the supervision's wait, and its own while it
	// reattaches. Their goroutines may begin after the wake returns, so the
	// count settles only once every one has begun.
	waits := func(begun, want int) {
		t.Helper()
		waitFor(t, fmt.Sprintf("%d waits on the VM begun and at most %d under way", begun, want), func() bool {
			u, b := hr.waits(cid)
			return b == begun && u <= want
		})
		if u, b := hr.waits(cid); u != want || b != begun {
			t.Fatalf("%d of %d waits on the VM under way; want %d of %d", u, b, want, begun)
		}
	}
	waits(7, 1)

	attachFails(hr, false)
	e.sched.mu.Lock()
	e.sched.runs[run].pendingInputs = nil
	e.sched.mu.Unlock()
	if err := e.sched.WakeRun(ctx, run, e.member.ID); err != nil {
		t.Fatalf("the wake: %v", err)
	}
	waits(9, 1)
	sub := e.subscribe(t)
	e.container(t, run).exitNow(0)
	waits(9, 0)
	waitFor(t, "the session's end", func() bool {
		r, err := e.db.GetRun(ctx, run)
		return err == nil && r.Status.Terminal()
	})
	ends := 0
	for {
		select {
		case ev := <-sub.Events():
			if p, ok := ev.Payload.(events.RunStatusPayload); ok && ev.RunID == run && p.To.Terminal() {
				ends++
			}
			continue
		case <-time.After(200 * time.Millisecond):
		}
		break
	}
	if ends != 1 {
		t.Fatalf("the guest's exit ended the session %d times; want once", ends)
	}
}
