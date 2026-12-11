package scheduler

import (
	"fmt"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
)

func inputState(e *testEnv, run domain.RunID) string {
	inputs, held := e.sched.InputState(run)
	ids := make([]string, 0, len(inputs))
	for _, in := range inputs {
		ids = append(ids, in.ID)
	}
	return fmt.Sprintf("inputs=%v held=%v", ids, held)
}

// Each fact that keeps a member from answering holds the run's needs, and a
// request it hid comes back when it ends without the run ending.
func TestInputStateHoldsWhileNobodyCanAnswer(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		set  func(*supervised, bool)
		want string
	}{
		{"finalizing", func(e *supervised, on bool) { e.finalizing = on }, "inputs=[permission-1] held=true"},
		{"exit observed", func(e *supervised, on bool) { e.exitObserved = on }, "inputs=[] held=true"},
		{"exit yielded to a move", func(e *supervised, on bool) { e.exitYielded = on }, "inputs=[permission-1] held=true"},
		{"retained", func(e *supervised, on bool) { e.retained = on }, "inputs=[] held=true"},
		{"destroy pending", func(e *supervised, on bool) { e.destroyPending = on }, "inputs=[] held=true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newReportingEnv(t, func(cfg *Config) { cfg.StallThreshold = time.Hour })
			run, _ := launchWithPermission(t, e)
			const open = "inputs=[permission-1] held=false"
			if got := inputState(e, run.ID); got != open {
				t.Fatalf("before: %s, want %s", got, open)
			}
			e.sched.mu.Lock()
			tc.set(e.sched.runs[run.ID], true)
			e.sched.mu.Unlock()
			if got := inputState(e, run.ID); got != tc.want {
				t.Fatalf("with %s: %s, want %s", tc.name, got, tc.want)
			}
			e.sched.mu.Lock()
			tc.set(e.sched.runs[run.ID], false)
			e.sched.mu.Unlock()
			if got := inputState(e, run.ID); got != open {
				t.Fatalf("after %s ended: %s, want %s", tc.name, got, open)
			}
		})
	}
}

// Pause holds a run's needs and Resume ends the hold with its requests.
func TestInputStateHoldsAPausedRun(t *testing.T) {
	t.Parallel()
	e := newReportingEnv(t, func(cfg *Config) { cfg.StallThreshold = time.Hour })
	run, _ := launchWithPermission(t, e)
	if err := e.sched.Pause(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if got, want := inputState(e, run.ID), "inputs=[permission-1] held=true"; got != want {
		t.Fatalf("paused: %s, want %s", got, want)
	}
	if err := e.sched.Resume(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if got, want := inputState(e, run.ID), "inputs=[permission-1] held=false"; got != want {
		t.Fatalf("resumed: %s, want %s", got, want)
	}
}

// The terminal row ends an exit's hold.
func TestInputStateHoldEndsAtTheTerminalRow(t *testing.T) {
	t.Parallel()
	e := newReportingEnv(t, func(cfg *Config) { cfg.StallThreshold = time.Hour })
	run, c := launchWithPermission(t, e)
	release := exitInCommit(t, e, c)
	if got, want := inputState(e, run.ID), "inputs=[] held=true"; got != want {
		release()
		t.Fatalf("in the exit: %s, want %s", got, want)
	}
	release()
	e.waitStoreStatus(t, run.ID, domain.RunCompleted)
	if got, want := inputState(e, run.ID), "inputs=[] held=false"; got != want {
		t.Fatalf("after the exit: %s, want %s", got, want)
	}
}

// A move's claim on a run that stays where it is ends the hold with the
// request still open, and has the run read again with or without one: a
// reader that held its needs back during the claim cleared them.
func TestAReleasedMoveClaimHasTheRunReadAgain(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		request bool
		want    []string
	}{{"request open", true, []string{"permission-1"}}, {"no request", false, []string{}}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newReportingEnv(t, func(cfg *Config) { cfg.StallThreshold = time.Hour })
			var run *domain.Run
			if tc.request {
				run, _ = launchWithPermission(t, e)
			} else {
				run, _ = e.launchReporting(t)
				e.waitStoreStatus(t, run.ID, domain.RunRunning)
			}
			e.sched.mu.Lock()
			entry := e.sched.runs[run.ID]
			entry.finalizing, entry.moving, entry.moveFrom = true, true, entry.containerID
			e.sched.mu.Unlock()
			if got, want := inputState(e, run.ID), fmt.Sprintf("inputs=%v held=true", tc.want); got != want {
				t.Fatalf("claimed: %s, want %s", got, want)
			}
			sub, err := e.bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Run: run.ID, Types: []events.Type{events.TypeRunInput}}})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = sub.Close() }()
			if finalized, _ := e.sched.releaseMoveClaim(entry); finalized {
				t.Fatal("the release finalized a running session")
			}
			if got, want := inputState(e, run.ID), fmt.Sprintf("inputs=%v held=false", tc.want); got != want {
				t.Fatalf("released: %s, want %s", got, want)
			}
			select {
			case ev := <-sub.Events():
				p, ok := ev.Payload.(events.RunInputPayload)
				if !ok || len(p.PendingInputs) != len(tc.want) || tc.request && p.PendingInputs[0].ID != "permission-1" {
					t.Fatalf("published %+v, want the open requests %v", ev.Payload, tc.want)
				}
			case <-time.After(waitTimeout):
				t.Fatal("the run was not published again")
			}
		})
	}
}
