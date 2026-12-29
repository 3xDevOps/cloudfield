package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/sysstats"
)

type buildCPURuntime struct{ *fakeRuntime }

func (r buildCPURuntime) CPUUse(ctx context.Context) (map[runtime.ID]sysstats.CgroupCPUStat, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	stats := map[runtime.ID]sysstats.CgroupCPUStat{}
	for id, c := range r.containers {
		if c.currentState() == "running" {
			wait := 17000.0
			stats[id] = sysstats.CgroupCPUStat{UsageUsec: 63000, PressureSomeUsec: &wait}
		}
	}
	return stats, nil
}

func TestReleasedResumeLogsBuildCPU(t *testing.T) {
	logs := captureLog(t)
	procRoot = t.TempDir()
	t.Cleanup(func() { procRoot = isolatedProcRoot })
	if err := os.Mkdir(filepath.Join(procRoot, "pressure"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(procRoot, "pressure", "cpu"), []byte("some avg10=12.50 avg60=0.00 avg300=0.00 total=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := newReportingEnv(t, func(cfg *Config) {
		cfg.RunReleaseAfter = time.Hour
		cfg.Runtime = buildCPURuntime{cfg.Runtime.(*fakeRuntime)}
	})
	run := e.idleSession(t)
	ctx := t.Context()
	if err := e.sched.Release(ctx, run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	e.waitReleased(t, run.ID)
	checkActionLog(t, logs, run.ID, "scheduler: sandbox release done", "cause=requested", "kept=false")
	if err := e.sched.Resume(ctx, run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	lines := logs.of("scheduler: sandbox build steps", run.ID)
	if len(lines) != 1 || !strings.Contains(lines[0], "host_cpu_some_avg10=12.5 running_vms=1 vm_cpu_ms=63 vm_cpu_wait_ms=17 ") {
		t.Fatalf("build CPU counters: %v", lines)
	}
}

func TestIdleReleaseLogsKeptCheckout(t *testing.T) {
	logs := captureLog(t)
	e := releaseEnv(t)
	run := e.idleSession(t)
	e.git.mu.Lock()
	e.git.removeErr = os.ErrPermission
	e.git.mu.Unlock()
	e.unused(run.ID)
	e.releasePasses(t, run.ID)
	e.waitReleased(t, run.ID)
	checkActionLog(t, logs, run.ID, "scheduler: sandbox release done", "cause=idle", "kept=true")
}

func checkActionLog(t *testing.T, logs *logLines, run domain.RunID, msg, kind, kept string) {
	t.Helper()
	var lines []string
	waitFor(t, msg+" "+kind, func() bool {
		lines = logs.of(msg, run)
		if strings.HasPrefix(kind, "action=") {
			lines = slices.DeleteFunc(lines, func(line string) bool { return !strings.Contains(line, " "+kind+" ") })
		}
		return len(lines) > 0
	})
	if len(lines) != 1 {
		t.Fatalf("want one %s line, got %v", msg, lines)
	}
	for _, field := range []string{kind, kept, "duration_ms="} {
		if !strings.Contains(lines[0], field) {
			t.Errorf("missing %q in %s", field, lines[0])
		}
	}
	if strings.Contains(lines[0], " GB") || strings.Contains(lines[0], "branch=") {
		t.Errorf("unexpected session details in %s", lines[0])
	}
}
