//go:build kvm

package scheduler

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

func benchEnv(name string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil {
		return v
	}
	return def
}

func benchCgroup(cid runtime.ID, file string) string {
	data, _ := os.ReadFile(filepath.Join("/sys/fs/cgroup/aether.slice", "aether-vm-"+strings.TrimPrefix(string(cid), "vm-")+".service", file))
	return strings.TrimSpace(string(data))
}

// benchWaited is how long some thread of cid's unit has waited for a CPU,
// in milliseconds.
func benchWaited(cid runtime.ID) float64 {
	for _, line := range strings.Split(benchCgroup(cid, "cpu.pressure"), "\n") {
		if strings.HasPrefix(line, "some ") {
			if i := strings.Index(line, "total="); i >= 0 {
				n, _ := strconv.ParseFloat(line[i+len("total="):], 64)
				return n / 1e3
			}
		}
	}
	return 0
}

func benchUsage(cid runtime.ID) float64 {
	for _, line := range strings.Split(benchCgroup(cid, "cpu.stat"), "\n") {
		if v, ok := strings.CutPrefix(line, "usage_usec "); ok {
			n, _ := strconv.ParseFloat(v, 64)
			return n / 1e6
		}
	}
	return 0
}

// TestKVMBenchLaunchUnderLoad is not part of the change: it measures launch
// to agent ready with CPUFIRST_BUSY 8-vCPU session VMs burning CPU.
func TestKVMBenchLaunchUnderLoad(t *testing.T) {
	busy, runs := benchEnv("CPUFIRST_BUSY", 0), benchEnv("CPUFIRST_RUNS", 6)
	agent := filepath.Join(t.TempDir(), "acp-mock")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", agent, "./internal/acphost/acpmock/agent")
	build.Dir = "../.."
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOFLAGS=")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the mock agent: %v\n%s", err, out)
	}
	e, vms := kvmScheduler(t, func(cfg *Config) {
		cfg.Harnesses = map[string]HarnessSpec{
			"claude": {ACPArgs: []string{"sh", "-c", `ACP_MOCK_BALLAST_MIB=` + strconv.Itoa(kvmAgentMiB) + ` exec "$HOME/.local/bin/acp-mock"`}},
		}
		cfg.RunCPULimit, cfg.RunMemoryBytes, cfg.RunPidsLimit = 8, 4<<30, 4096
	})
	e.sched.UseCoordination(&fakeCoordinator{root: t.TempDir()}, t.TempDir(), false)
	home, err := e.cfg.Homes.Path(e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	bin, err := os.ReadFile(agent)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Join(home, ".local/bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(home, ".local/bin/acp-mock"), bin, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Minute)
	defer cancel()
	var cids []runtime.ID
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer ccancel()
		for _, cid := range cids {
			_ = vms.Destroy(cctx, cid)
		}
	})
	// launch returns how long Launch took, and how long until the task's
	// turn had ended, with the weights read as Launch returned and after.
	launch := func() (domain.RunID, runtime.ID, time.Duration, time.Duration, string) {
		t.Helper()
		start := time.Now()
		run, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", "claude", domain.LaunchACP, domain.LaunchOptions{Scheduled: true})
		if err != nil {
			t.Fatalf("Launch: %v", err)
		}
		returned := time.Since(start)
		if run.Spare {
			t.Fatalf("launch %s claimed a spare", run.ID)
		}
		sc, err := e.sched.readSidecar(run.ID)
		if err != nil {
			t.Fatal(err)
		}
		cid := runtime.ID(sc.ContainerID)
		cids = append(cids, cid)
		during := benchCgroup(cid, "cpu.weight")
		bootWaited, bootUsed := benchWaited(cid), benchUsage(cid)*1e3
		for deadline := time.Now().Add(5 * time.Minute); ; time.Sleep(2 * time.Millisecond) {
			page, err := e.sched.ACPHistory(run.ID, 0, 0)
			if err == nil && turnEnded("end_turn", 1)(page.Items) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("launch %s: no turn end in 5 minutes", run.ID)
			}
		}
		ready := time.Since(start)
		waited, used := benchWaited(cid), benchUsage(cid)*1e3
		time.Sleep(500 * time.Millisecond)
		return run.ID, cid, returned, ready, fmt.Sprintf("%s->%s boot_cpu_ms=%.0f boot_cpu_wait_ms=%.0f agent_cpu_ms=%.0f agent_cpu_wait_ms=%.0f",
			during, benchCgroup(cid, "cpu.weight"), bootUsed, bootWaited, used-bootUsed, waited-bootWaited)
	}
	var burners []runtime.ID
	for i := range busy {
		_, cid, returned, ready, weights := launch()
		t.Logf("busy VM %d: launch %s, ready %s, weight %s", i, returned.Round(time.Millisecond), ready.Round(time.Millisecond), weights)
		for deadline := time.Now().Add(10 * time.Second); benchCgroup(cid, "cpu.weight") != "100" && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		}
		if w := benchCgroup(cid, "cpu.weight"); w != "100" {
			t.Fatalf("busy VM %d has cpu.weight %s before it burns", i, w)
		}
		const burn = `for i in 1 2 3 4 5 6 7 8; do setsid sh -c 'while :; do :; done' >/dev/null 2>&1 </dev/null & done`
		if code, _, stderr, err := vms.Exec(ctx, cid, []string{"/bin/sh", "-c", burn}, ""); err != nil || code != 0 {
			t.Fatalf("start the burners: %d %v %s", code, err, stderr)
		}
		burners = append(burners, cid)
	}
	load := func() string {
		var before []float64
		for _, cid := range burners {
			before = append(before, benchUsage(cid))
		}
		time.Sleep(3 * time.Second)
		var cores []string
		total := 0.0
		for i, cid := range burners {
			c := (benchUsage(cid) - before[i]) / 3
			total += c
			cores = append(cores, fmt.Sprintf("%.1f", c))
		}
		avg, _ := os.ReadFile("/proc/loadavg")
		psi, _ := os.ReadFile("/proc/pressure/cpu")
		return fmt.Sprintf("busy VMs use %.1f cores (%s); loadavg %s; %s", total, strings.Join(cores, " "), strings.TrimSpace(string(avg)), strings.SplitN(string(psi), "\n", 2)[0])
	}
	if busy > 0 {
		time.Sleep(20 * time.Second)
	}
	t.Logf("before the runs: %s", load())
	var returns, readies []time.Duration
	for i := range runs {
		run, cid, returned, ready, weights := launch()
		t.Logf("RUN %d busy=%d launch_ms=%d ready_ms=%d weight=%s run=%s", i, busy, returned.Milliseconds(), ready.Milliseconds(), weights, run)
		returns, readies = append(returns, returned), append(readies, ready)
		if err := vms.Destroy(ctx, cid); err != nil {
			t.Logf("destroy %s: %v", cid, err)
		}
		time.Sleep(2 * time.Second)
	}
	t.Logf("after the runs: %s", load())
	slices.Sort(returns)
	slices.Sort(readies)
	t.Logf("SUMMARY busy=%d runs=%d launch returned: min %s median %s max %s; agent ready and task answered: min %s median %s max %s",
		busy, runs, returns[0].Round(time.Millisecond), returns[len(returns)/2].Round(time.Millisecond), returns[len(returns)-1].Round(time.Millisecond),
		readies[0].Round(time.Millisecond), readies[len(readies)/2].Round(time.Millisecond), readies[len(readies)-1].Round(time.Millisecond))
}
