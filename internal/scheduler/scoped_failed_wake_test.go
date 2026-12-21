package scheduler

import (
	"fmt"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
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

				if err := s.WakeRun(ctx, run, ""); err == nil {
					t.Fatal("the wake succeeded while every attach fails")
				}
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
