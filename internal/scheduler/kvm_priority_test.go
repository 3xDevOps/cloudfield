//go:build kvm

package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// TestKVMStandardSessionRunsAheadForCPUUntilItsTerminalPrints launches a
// Standard session whose agent prints nothing for its first seconds, as one
// that is still loading does, and reads the cpu.weight the kernel holds for
// its VM's unit: raised while the terminal is silent, the weight of every
// other unit once it has printed.
func TestKVMStandardSessionRunsAheadForCPUUntilItsTerminalPrints(t *testing.T) {
	const silent = 4 * time.Second
	e, vms := kvmScheduler(t, func(cfg *Config) {
		cfg.Harnesses = map[string]HarnessSpec{
			"claude": {TUIArgs: []string{"sh", "-c", "sleep 4; echo started; exec sleep 600"}},
		}
	})
	e.sched.UseCoordination(&fakeCoordinator{root: t.TempDir()}, t.TempDir(), false)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	run, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "", "claude", domain.LaunchTUI)
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	launched := time.Now()
	sc, err := e.sched.readSidecar(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), time.Minute)
		defer ccancel()
		_ = vms.Destroy(cctx, runtime.ID(sc.ContainerID))
	})
	unit := "cloudfield-" + sc.ContainerID + ".service"
	weight := func() string {
		t.Helper()
		data, readErr := os.ReadFile(filepath.Join("/sys/fs/cgroup", runtime.SessionSlice, unit, "cpu.weight"))
		if readErr != nil {
			t.Fatal(readErr)
		}
		return strings.TrimSpace(string(data))
	}
	for time.Since(launched) < silent/2 {
		if got := weight(); got != "1000" {
			t.Fatalf("%s after the launch, with nothing printed, the unit's cpu.weight is %s, want 1000", time.Since(launched).Round(time.Millisecond), got)
		}
		time.Sleep(100 * time.Millisecond)
	}
	for deadline := launched.Add(silent + 30*time.Second); weight() != "100"; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s after the launch the unit's cpu.weight is %s, want 100", time.Since(launched).Round(time.Millisecond), weight())
		}
	}
	t.Logf("cpu.weight 100 %s after the launch returned", time.Since(launched).Round(time.Millisecond))
}
