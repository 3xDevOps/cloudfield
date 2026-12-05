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
		run := e.waitSpare(t)
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		for _, slot := range e.sched.members[e.member.ID].slots {
			for _, sp := range slot.spares {
				if !sp.paused {
					t.Fatal("a ready spare's vCPUs were not stopped")
				}
			}
		}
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

// TestKVMARestartKeepsAHaltedSpareForTheNextLaunch leaves a spare halted in
// a real VM and starts the next server on it. That server leaves the VM
// halted, and the member's next launch is the spare: the server runs the VM
// again and attaches to the agent the last server started, which takes the
// first message. It logs that launch's time beside the same launch after a
// restart with no spare, which starts cold. The member's own session, which
// ran through both restarts, answers its next prompt. A spare kept over a
// third restart and claimed by no launch is removed with its VM.
func TestKVMARestartKeepsAHaltedSpareForTheNextLaunch(t *testing.T) {
	e, first, _ := kvmEnhancedSession(t, func(cfg *Config) {
		cfg.Store = storetest.Unscoped{DB: cfg.Store.(storetest.Unscoped).WithSpares()}
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		e.sched.DropSpares(ctx, e.member.ID, true)
	})
	vmOf := func(run domain.RunID) runtime.ID {
		t.Helper()
		sc, err := e.sched.readSidecar(run)
		if err != nil {
			t.Fatal(err)
		}
		cid := runtime.ID(sc.ContainerID)
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			_ = e.cfg.Runtime.Destroy(ctx, cid)
		})
		return cid
	}
	launch := func(what string) *domain.Run {
		t.Helper()
		began := time.Now()
		run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchACP)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		returned := time.Since(began)
		if _, err = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "say pong"}, false, nil); err != nil {
			t.Fatalf("%s: the first message: %v", what, err)
		}
		sent := time.Since(began)
		waitItems(t, e.sched, run.ID, "the first message's turn", turnEnded("end_turn", 1))
		t.Logf("%s: launch returned in %s, first message accepted %s and its turn ended %s after the launch began",
			what, returned.Round(time.Millisecond), sent.Round(time.Millisecond), time.Since(began).Round(time.Millisecond))
		return run
	}
	spare := e.waitSpare(t)
	cid := vmOf(spare)
	vms := e.cfg.Runtime.(runtime.HaltRuntime)
	if !vms.Halted(t.Context(), cid) {
		t.Fatal("the waiting spare's VM is not halted")
	}
	restart := func(with string) time.Duration {
		t.Helper()
		began := time.Now()
		if err := e.sched.Close(); err != nil {
			t.Fatal(err)
		}
		stopped := time.Since(began)
		swept := make(chan struct{})
		e.cfg.startupSwept = func() { close(swept) }
		e.sched = e.startNextACP(t)
		t.Logf("the server stopped in %s and the next was ready %s after the restart began, with %s",
			stopped.Round(time.Millisecond), time.Since(began).Round(time.Millisecond), with)
		e.sched.UseCoordination(&fakeCoordinator{root: t.TempDir()}, t.TempDir(), false)
		// The next server's startup cache sweep holds the member's cache
		// lock, and a launch that finds it held leaves the spare and
		// starts cold.
		<-swept
		return stopped
	}
	// The halted spare's guest answers nothing, and the stop does not ask it.
	if stopped := restart("the spare kept"); stopped > 2*time.Second {
		t.Fatalf("the server took %s to stop over a halted spare", stopped.Round(time.Millisecond))
	}
	if kept := e.spare(); kept != spare || !vms.Halted(t.Context(), cid) {
		t.Fatalf("the next server keeps spare %q, halted %v; want %s as it waited", kept, vms.Halted(t.Context(), cid), spare)
	}
	if claimed := launch("after a restart that kept the spare"); claimed.ID != spare || claimed.ID == first.ID {
		t.Fatalf("the launch made %s, want the spare %s", claimed.ID, spare)
	}
	if vms.Halted(t.Context(), cid) {
		t.Fatal("the claimed session's VM is still halted")
	}
	// The claim left a spare of its own: without it the same launch after a
	// restart starts cold.
	e.waitSpare(t)
	e.sched.DropSpares(t.Context(), e.member.ID, true)
	restart("no spare")
	vmOf(launch("after a restart with no spare").ID)
	if _, err := e.sched.Inject(t.Context(), first.ID, e.member.ID, domain.AgentPrompt{Text: "after the restarts"}, false, nil); err != nil {
		t.Fatalf("a prompt to the member's session after the restarts: %v", err)
	}
	waitItems(t, e.sched, first.ID, "a turn after the restarts", turnEnded("end_turn", 2))
	// A kept spare no launch claims goes with its VM, its agent never
	// attached to.
	left := e.waitSpare(t)
	leftVM := vmOf(left)
	restart("the spare kept")
	if kept := e.spare(); kept != left {
		t.Fatalf("the next server keeps spare %q, want %s", kept, left)
	}
	e.sched.DropSpares(t.Context(), e.member.ID, true)
	e.waitNoSpares(t)
	if _, err := e.cfg.Runtime.Inspect(t.Context(), leftVM); !errors.Is(err, runtime.ErrNotFound) {
		t.Fatalf("the removed spare's VM: %v, want it gone", err)
	}
}
