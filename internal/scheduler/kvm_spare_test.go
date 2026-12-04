//go:build kvm

package scheduler

import (
	"context"
	"testing"
	"time"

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

// TestKVMARestartKeepsAHaltedSpareForTheNextLaunch leaves a spare halted in
// a real VM and starts the next server on it. That server leaves the VM
// halted, and the member's next launch is the spare: the server runs the VM
// again and attaches to the agent the last server started, which takes the
// first message. It logs that launch's time beside the same launch after a
// restart with no spare, which starts cold. The member's own session, which
// ran through both restarts, answers its next prompt.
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
	restart := func(with string) {
		t.Helper()
		began := time.Now()
		e.sched = e.restartACP(t)
		t.Logf("the next server was ready %s after the restart began, with %s", time.Since(began).Round(time.Millisecond), with)
		e.sched.UseCoordination(&fakeCoordinator{root: t.TempDir()}, t.TempDir(), false)
	}
	restart("the spare kept")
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
}
