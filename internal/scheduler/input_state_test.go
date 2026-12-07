package scheduler

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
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

// A request open when a session is closed is no need while it is closed.
// A Relaunch that thaws the same agent, which still shows it, has it read
// again with a row that needs a member; one that starts the agent again,
// from a VM's disk or after a server restart, drops it.
func TestARelaunchKeepsTheRequestsOfTheSameFrozenAgent(t *testing.T) {
	t.Parallel()
	reporting := func(t *testing.T) (*testEnv, domain.RunID) {
		e := newReportingEnv(t, func(cfg *Config) { cfg.StallThreshold = time.Hour })
		run, _ := launchWithPermission(t, e)
		e.closeFrozen(t, run.ID)
		return e, run.ID
	}
	for _, tc := range []struct {
		name  string
		start func(*testing.T) (*testEnv, domain.RunID)
		want  []string
	}{
		{"thawed", reporting, []string{"permission-1"}},
		{"started again after a server restart", func(t *testing.T) (*testEnv, domain.RunID) {
			e, run := reporting(t)
			e.sched = e.restartACP(t)
			return e, run
		}, []string{}},
		{"started again from a VM's disk", func(t *testing.T) (*testEnv, domain.RunID) {
			e := newSwitchEnv(t, func(cfg *Config) {
				cfg.Runtime = &saveRuntime{acpRuntime: cfg.Runtime.(*acpRuntime), saved: map[runtime.ID]string{}}
			})
			run := e.launch(t, "fix the flaky test", domain.LaunchTUI)
			waitFor(t, "the container running", func() bool { return containerState(e.container(t, run.ID)) == "running" })
			e.sched.mu.Lock()
			e.sched.runs[run.ID].pendingInputs = []domain.RunInputRequest{{ID: "permission-1", SessionID: "session-1", Kind: "permission"}}
			e.sched.mu.Unlock()
			if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
				t.Fatal(err)
			}
			if state := e.sched.Sleep(run.ID); state.AsleepSince == nil || state.Saved {
				t.Fatalf("the closed VM is %+v, want it stopped without its memory", state)
			}
			return e.testEnv, run.ID
		}, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, run := tc.start(t)
			if got, want := inputState(e, run), "inputs=[] held=false"; got != want {
				t.Fatalf("closed: %s, want %s", got, want)
			}
			if _, ierr := e.sched.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "go on"}, false, nil); ierr == nil || !strings.Contains(ierr.Error(), "requires a running") {
				t.Fatalf("message to the closed session: %v, want it refused as not running", ierr)
			}
			sub, err := e.bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Run: run, Types: []events.Type{events.TypeRunInput}}})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = sub.Close() }()
			relaunched, err := e.sched.Relaunch(t.Context(), run, e.member.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got, want := inputState(e, run), fmt.Sprintf("inputs=%v held=false", tc.want); got != want {
				t.Fatalf("relaunched: %s, want %s", got, want)
			}
			if len(tc.want) == 0 {
				return
			}
			row, gerr := e.db.GetRun(t.Context(), run)
			if gerr != nil || row.Activity != domain.ActivityNeedsYou {
				t.Fatalf("row after the relaunch = %+v, %v; want it needing a member", row, gerr)
			}
			if relaunched.Activity != row.Activity || relaunched.StatusSeq != row.StatusSeq {
				t.Fatalf("Relaunch returned %s at status_seq %d, the row is %s at %d", relaunched.Activity, relaunched.StatusSeq, row.Activity, row.StatusSeq)
			}
			select {
			case ev := <-sub.Events():
				if p, ok := ev.Payload.(events.RunInputPayload); !ok || len(p.PendingInputs) != 1 || p.PendingInputs[0].ID != "permission-1" {
					t.Fatalf("published %+v, want the open request", ev.Payload)
				}
			case <-time.After(waitTimeout):
				t.Fatal("the relaunched session's open request was not published")
			}
		})
	}
}

// A frozen agent waiting only on a sudo decision still waits on it after a
// Relaunch thaws it: the row needs a member and the request is published.
func TestARelaunchKeepsASudoRequestOfTheSameFrozenAgent(t *testing.T) {
	t.Parallel()
	e, _, run := newSudoEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	request, done := startSudo(t, e, ctx, run.ID, protocol.RunSudoParams{Argv: []string{"apt-get", "install", "-y", "jq"}, Dir: "/"})
	defer func() {
		cancel()
		<-done
	}()
	if err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	if got, want := inputState(e, run.ID), "inputs=[] held=false"; got != want {
		t.Fatalf("closed: %s, want %s", got, want)
	}
	sub, err := e.bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Run: run.ID, Types: []events.Type{events.TypeRunInput}}})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sub.Close() }()
	if _, err = e.sched.Relaunch(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if got, want := inputState(e, run.ID), fmt.Sprintf("inputs=[%s] held=false", request.ID); got != want {
		t.Fatalf("relaunched: %s, want %s", got, want)
	}
	if row, gerr := e.db.GetRun(t.Context(), run.ID); gerr != nil || row.Activity != domain.ActivityNeedsYou {
		t.Fatalf("row after the relaunch = %+v, %v; want it needing a member", row, gerr)
	}
	select {
	case ev := <-sub.Events():
		if p, ok := ev.Payload.(events.RunInputPayload); !ok || len(p.PendingInputs) != 1 || p.PendingInputs[0].ID != request.ID {
			t.Fatalf("published %+v, want the sudo request", ev.Payload)
		}
	case <-time.After(waitTimeout):
		t.Fatal("the relaunched session's sudo request was not published")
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
