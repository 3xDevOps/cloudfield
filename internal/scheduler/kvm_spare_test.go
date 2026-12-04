//go:build kvm

package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

// TestKVMALaunchClaimsAPausedSpare launches the mock agent in a real VM and
// waits for the spare that launch leaves, whose vCPUs are stopped once its
// agent has started. The launches after it are each the spare made before
// them: no VM boots and no agent starts between the launch and its task's
// turn. It logs a cold launch's time beside each claim's.
func TestKVMALaunchClaimsAPausedSpare(t *testing.T) {
	e, first, _ := kvmEnhancedSession(t, func(cfg *Config) {
		cfg.Store = storetest.Unscoped{DB: cfg.Store.(storetest.Unscoped).WithSpares()}
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		e.sched.DropSpares(ctx, e.member.ID, true)
	})
	spare := func() domain.RunID {
		t.Helper()
		var run domain.RunID
		waitFor(t, "the spare session", func() bool {
			e.sched.mu.Lock()
			defer e.sched.mu.Unlock()
			for _, slot := range e.sched.members[e.member.ID].slots {
				if slot.spare != nil && slot.spare.ready {
					if !slot.spare.paused {
						t.Fatal("the ready spare's vCPUs were not stopped")
					}
					run = slot.spare.run
				}
			}
			return run != ""
		})
		return run
	}
	// The launches carry no task and the first message follows them: this
	// environment's checkouts are no git repositories, and a claim with a
	// task renames the checkout's branch after it.
	turn := func(cold bool, held time.Duration) *domain.Run {
		t.Helper()
		began := time.Now()
		run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP)
		if err != nil {
			t.Fatalf("the launch after the spare waited %s: %v", held, err)
		}
		returned := time.Since(began)
		if _, err = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "say pong"}, false, nil); err != nil {
			t.Fatalf("the first message: %v", err)
		}
		sent := time.Since(began)
		waitItems(t, e.sched, run.ID, "the first message's turn", turnEnded("end_turn", 1))
		t.Logf("cold %t, spare paused for %s: launch returned in %s, first message accepted %s and its turn ended %s after the launch began",
			cold, held, returned.Round(time.Millisecond), sent.Round(time.Millisecond), time.Since(began).Round(time.Millisecond))
		return run
	}
	for _, held := range []time.Duration{0, 30 * time.Second, 3 * time.Minute} {
		want := spare()
		time.Sleep(held)
		run := turn(false, held)
		if run.ID != want || run.ID == first.ID {
			t.Fatalf("the launch made %s, want the spare %s", run.ID, want)
		}
		sc, err := e.sched.readSidecar(run.ID)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			_ = e.cfg.Runtime.Destroy(ctx, runtime.ID(sc.ContainerID))
		})
	}
	spare()
	e.sched.DropSpares(t.Context(), e.member.ID, true)
	cold := turn(true, 0)
	sc, err := e.sched.readSidecar(cold.ID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_ = e.cfg.Runtime.Destroy(ctx, runtime.ID(sc.ContainerID))
	})
}

// keptBranchGit names a claimed spare's branch as its checkout's is named
// already: this environment's checkouts are no git repositories, and a claim
// renames the checkout's branch after its task.
type keptBranchGit struct{ GitEngine }

func (keptBranchGit) NameRunBranch(_ context.Context, run domain.RunID, _ string) (string, error) {
	return "aether/run-" + string(run), nil
}

// TestKVMAClaimReturnsBeforeItsAgentTakesTheTask claims a paused spare in a
// real VM with a model and a task, for an agent that answers the task at
// once and for one that sends nothing for it, which counts as having it
// after 1.5 s. Neither launch waits for that: it logs when each returned and
// when its agent had the task.
func TestKVMAClaimReturnsBeforeItsAgentTakesTheTask(t *testing.T) {
	e, _, _ := kvmEnhancedSession(t, func(cfg *Config) {
		cfg.Store = storetest.Unscoped{DB: cfg.Store.(storetest.Unscoped).WithSpares()}
		cfg.Git = keptBranchGit{cfg.Git}
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		e.sched.DropSpares(ctx, e.member.ID, true)
	})
	// The agent sends nothing until the command has run, also when the
	// session's instructions follow the task.
	silent := acpmock.PromptRun + "sleep 3"
	for _, task := range []string{"say pong", silent, "say pong", silent} {
		want := e.waitSpare(t)
		began := time.Now()
		run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, task, "claude", domain.LaunchACP, domain.LaunchOptions{Model: "opus"})
		if err != nil {
			t.Fatalf("the launch of %q: %v", task, err)
		}
		returned := time.Since(began)
		sc, err := e.sched.readSidecar(run.ID)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			_ = e.cfg.Runtime.Destroy(ctx, runtime.ID(sc.ContainerID))
		})
		e.opened(t, run.ID)
		t.Logf("task %q: launch returned in %s, its agent had the task %s after the launch began", task, returned.Round(time.Millisecond), time.Since(began).Round(time.Millisecond))
		if run.ID != want {
			t.Fatalf("the launch made %s, want the spare %s", run.ID, want)
		}
		if returned >= 1500*time.Millisecond {
			t.Errorf("the launch of %q returned after %s: it waited for its agent to take the task", task, returned)
		}
	}
}

// TestKVMARestartRemovesAHaltedSpare leaves a spare halted in a real VM and
// starts the next server on it. That server takes the spare for no session
// asleep in memory: it runs the VM again and removes it, and the member's
// own session, which ran through the restart, answers its next prompt.
func TestKVMARestartRemovesAHaltedSpare(t *testing.T) {
	e, first, _ := kvmEnhancedSession(t, func(cfg *Config) {
		cfg.Store = storetest.Unscoped{DB: cfg.Store.(storetest.Unscoped).WithSpares()}
	})
	spare := e.waitSpare(t)
	sc, err := e.sched.readSidecar(spare)
	if err != nil {
		t.Fatal(err)
	}
	cid := runtime.ID(sc.ContainerID)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_ = e.cfg.Runtime.Destroy(ctx, cid)
	})
	vms := e.cfg.Runtime.(runtime.HaltRuntime)
	if !vms.Halted(t.Context(), cid) {
		t.Fatal("the waiting spare's VM is not halted")
	}
	began := time.Now()
	next := e.restartACP(t)
	recovered := time.Since(began)
	if vms.Halted(t.Context(), cid) {
		t.Fatal("recovery left the spare's VM halted")
	}
	if state := next.Sleep(spare); state.AsleepSince != nil {
		t.Fatalf("recovery took the halted spare for a session asleep: %+v", state)
	}
	waitFor(t, "the leftover spare to go", func() bool {
		spares, listErr := next.cfg.Store.ListSpareRuns(t.Context())
		_, vmErr := e.cfg.Runtime.Inspect(t.Context(), cid)
		return listErr == nil && len(spares) == 0 && errors.Is(vmErr, runtime.ErrNotFound)
	})
	t.Logf("the next server was ready %s after the restart began and the halted spare was gone after %s",
		recovered.Round(time.Millisecond), time.Since(began).Round(time.Millisecond))
	if _, err = next.Inject(t.Context(), first.ID, e.member.ID, domain.AgentPrompt{Text: "after the restart"}, false, nil); err != nil {
		t.Fatalf("a prompt to the member's session after the restart: %v", err)
	}
	waitItems(t, next, first.ID, "a turn after the restart", turnEnded("end_turn", 2))
}
