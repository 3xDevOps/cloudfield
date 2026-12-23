package server

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/operator"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/sshd"
	"github.com/3xDevOps/cloudfield/internal/workerrelease"
)

func controllerConfig(t *testing.T) Config {
	t.Helper()
	site := newWorkerSite(t)
	workers := site.cfg
	workers.StateDir, workers.StateTarget, workers.Class, workers.Lifetime = "state", "/state", "std", time.Hour
	workers.CPUs = 4
	workers.Mark = workerrelease.LocalDisk
	// The site's certificate is for its own host key, not this server's.
	workers.Certificate = tls.Certificate{}
	dir := t.TempDir()
	if _, err := sshd.LoadOrCreateHostKey(HostKeyPath(dir)); err != nil {
		t.Fatal(err)
	}
	return Config{
		DataDir: dir, Addr: "127.0.0.1:0", Operator: site.policy, Workers: &workers, ControllerOnly: true,
		SessionRuntime: SessionRuntimeVM, VMKernel: "/nonexistent/vmlinux", DurableCommits: true, CarryGitWork: true,
		ScopedSessions: true, VMSleepAfter: time.Minute, VMUnloadAfter: time.Hour, StandardImage: "example.test/standard:v1",
	}
}

// A controller-only server starts and recovers where there is no guest
// kernel and none of the host's tools but git, reaches no Docker daemon,
// and refuses every sandbox no worker holds.
func TestAControllerNeedsNothingOfItsMachine(t *testing.T) {
	cfg := controllerConfig(t)
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err = os.Symlink(git, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	daemon, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = daemon.Close() }()
	t.Setenv("DOCKER_HOST", "tcp://"+daemon.Addr().String())

	s, err := New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := s.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	if _, ok := s.rt.(*vm.Runtime); !ok || s.docker != nil || len(s.egress) != 0 {
		t.Fatalf("runtime %T, docker %v, %d egress proxies; want the VM runtime alone", s.rt, s.docker, len(s.egress))
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ended := make(chan error, 1)
	go func() { ended <- s.sched.Start(ctx) }()
	select {
	case <-s.sched.RecoveryReady():
	case err = <-ended:
		t.Fatalf("the scheduler ended before it recovered: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("the scheduler did not recover")
	}
	cancel()
	if err = <-ended; err != nil {
		t.Fatal(err)
	}

	for what, spec := range map[string]runtime.Spec{
		"a session no worker has": {Image: "example.test/standard:v1", Command: []string{"true"}, CreationKey: "run-a", Env: map[string]string{"AETHER_RUN_ID": "run-a"}},
		"a member's terminal":     {Image: "example.test/standard:v1", Command: []string{"true"}, CreationKey: "terminal:mem-a"},
		"another container":       {Image: "example.test/standard:v1", Command: []string{"true"}},
	} {
		if id, createErr := s.rt.Create(t.Context(), spec); !errors.Is(createErr, runtime.ErrControllerOnly) {
			t.Errorf("create %s = %q, %v; want ErrControllerOnly", what, id, createErr)
		}
	}
	if _, err = os.Stat(filepath.Join(cfg.DataDir, "vm")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the controller made a directory for VMs: %v", err)
	}
	_ = daemon.(*net.TCPListener).SetDeadline(time.Now().Add(50 * time.Millisecond))
	if conn, acceptErr := daemon.Accept(); acceptErr == nil {
		_ = conn.Close()
		t.Error("the controller dialed a Docker daemon")
	}
}

func TestAControllerRefusesASettingItCannotRunWith(t *testing.T) {
	base := controllerConfig(t)
	if err := checkController(base); err != nil {
		t.Fatal(err)
	}
	saved := func(settings string) *operator.Policy {
		dir := t.TempDir()
		file := `{"seq":1,"team_id":"tabcdefghijkl","operator-owns":true,"compute":"active","limits":{},"settings":{` + settings + `}}`
		if err := os.WriteFile(filepath.Join(dir, "operator.last.json"), []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
		p, err := operator.Open(filepath.Join(dir, "operator.json"), dir)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	for want, change := range map[string]func(*Config){
		"workers":           func(c *Config) { c.Workers = nil },
		"session-runtime":   func(c *Config) { c.SessionRuntime = SessionRuntimeDocker },
		"durable-commits":   func(c *Config) { c.DurableCommits = false },
		"carry-git-work":    func(c *Config) { c.CarryGitWork = false },
		"scoped-sessions":   func(c *Config) { c.ScopedSessions = false },
		"vm-sleep-after":    func(c *Config) { c.VMSleepAfter = 0 },
		"vm-unload-after":   func(c *Config) { c.VMUnloadAfter = 0 },
		"vm_unload_seconds": func(c *Config) { c.Operator = saved(`"vm_unload_seconds":0`) },
		"Workers.CPUs":      func(c *Config) { workers := *c.Workers; workers.CPUs = 0; c.Workers = &workers },
		"boot_vcpus":        func(c *Config) { c.Operator = saved(`"boot_vcpus":5`) },
		"shared-helpers":    func(c *Config) { c.SharedHelpers = true },
		"Config.Runtime":    func(c *Config) { c.Runtime = workspaceDeletionRuntime{} },
	} {
		cfg := base
		change(&cfg)
		if _, err := New(t.Context(), cfg); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("a controller without %s = %v, want an error that names it", want, err)
		}
	}
	cfg := base
	cfg.VMUnloadAfter, cfg.Operator = 0, saved(`"vm_unload_seconds":3600`)
	if err := checkController(cfg); err != nil {
		t.Errorf("the operator's vm_unload_seconds does not stand in for vm-unload-after: %v", err)
	}
}

// A session's automatic CPU limit on a controller comes from its workers'
// CPUs, not the controller's own, and a configured limit stays.
func TestAControllerTakesItsSessionCPULimitFromItsWorkers(t *testing.T) {
	workerCPUs := 3
	if goruntime.NumCPU() == workerCPUs {
		workerCPUs = 5
	}
	for configured, want := range map[float64]float64{0: float64(workerCPUs), 1.5: 1.5} {
		cfg := controllerConfig(t)
		cfg.Workers.CPUs, cfg.RunCPULimit = workerCPUs, configured
		s, err := New(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		var got protocol.ServerRunLimits
		if perr := memoryCall(t, s, memoryMember(t, s, "Ada"), protocol.MethodServerRunLimits, struct{}{}, &got); perr != nil {
			t.Fatal(perr)
		}
		if got.Default.CPUs != want {
			t.Errorf("run-cpus %v on workers of %d CPUs: a session gets %v, want %v", configured, workerCPUs, got.Default.CPUs, want)
		}
	}
}
