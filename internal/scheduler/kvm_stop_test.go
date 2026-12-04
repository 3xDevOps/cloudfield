//go:build kvm

package scheduler

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
)

// TestKVMServerStopDoesNotWaitOnHaltedVMs halts idle Enhanced sessions in
// real VMs and stops the server over them, which must not wait for a guest
// whose vCPUs are stopped. The next server finds each session asleep with
// its VM still halted in memory, and a prompt to each wakes it for a turn
// of the agent that ran before the stop. AETHER_VM_TEST_HALTED sets how
// many sessions are halted (default 3).
func TestKVMServerStopDoesNotWaitOnHaltedVMs(t *testing.T) {
	halted := 3
	if v := os.Getenv("AETHER_VM_TEST_HALTED"); v != "" {
		var err error
		if halted, err = strconv.Atoi(v); err != nil {
			t.Fatal(err)
		}
	}
	e, first, cid := kvmEnhancedSession(t, func(cfg *Config) {
		cfg.VMSleepAfter, cfg.VMUnloadAfter = 2*time.Second, time.Hour
	})
	vms := e.cfg.Runtime.(*vm.Runtime)
	sessions := map[domain.RunID]runtime.ID{first.ID: cid}
	for len(sessions) < halted {
		run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP)
		if err != nil {
			t.Fatalf("launch %d: %v", len(sessions)+1, err)
		}
		sc, err := e.sched.readSidecar(run.ID)
		if err != nil {
			t.Fatal(err)
		}
		sessions[run.ID] = runtime.ID(sc.ContainerID)
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			_ = vms.Destroy(ctx, runtime.ID(sc.ContainerID))
		})
		waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	}
	for run, vmID := range sessions {
		e.sleepRun(t, run)
		if state := e.sched.Sleep(run); !state.InMemory || !vms.Halted(t.Context(), vmID) {
			t.Fatalf("idle session %s is %+v, its VM halted %v; want it asleep and halted in memory", run, state, vms.Halted(t.Context(), vmID))
		}
	}

	began := time.Now()
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	stopped := time.Since(began)
	t.Logf("the server stopped over %d halted VMs in %s", halted, stopped.Round(time.Millisecond))
	next := e.startNextACP(t)
	t.Logf("the next server was ready %s after the stop began", time.Since(began).Round(time.Millisecond))
	for run, vmID := range sessions {
		if state := next.Sleep(run); !state.InMemory || !vms.Halted(t.Context(), vmID) {
			t.Fatalf("after the restart session %s is %+v, its VM halted %v; want it asleep and halted in memory", run, state, vms.Halted(t.Context(), vmID))
		}
		woke := time.Now()
		if _, err := next.Inject(t.Context(), run, e.member.ID, domain.AgentPrompt{Text: "after the restart"}, false, nil); err != nil {
			t.Fatalf("a prompt to halted session %s after the restart: %v", run, err)
		}
		waitItems(t, next, run, "a turn after the restart", turnEnded("end_turn", 2))
		t.Logf("a prompt to %s was answered %s after it was sent", run, time.Since(woke).Round(time.Millisecond))
	}
	if stopped > 2*time.Second {
		t.Fatalf("the server took %s to stop over %d halted VMs", stopped.Round(time.Millisecond), halted)
	}
}
