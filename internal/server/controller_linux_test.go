package server

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/operator"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
	"github.com/cloudfield-ai/cloudfield/internal/sshd"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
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
		"a session no worker has": {Image: "example.test/standard:v1", Command: []string{"true"}, CreationKey: "run-a", Env: map[string]string{"CLOUDFIELD_RUN_ID": "run-a"}},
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
	s, err := New(t.Context(), cfg)
	if err != nil {
		t.Fatalf("the operator's vm_unload_seconds does not stand in for vm-unload-after: %v", err)
	}
	if err = s.Close(); err != nil {
		t.Error(err)
	}
}

const controllerSettings = `{"seq":%d,"team_id":%q,"operator-owns":true,"compute":"active","limits":{},"settings":{%s}}`

// controllerPolicy is the policy of a server whose operator file, which only
// root can provide, is source, and whose last accepted copy is saved.
func controllerPolicy(t *testing.T, saved, source string) (policy *operator.Policy, sourcePath, savedPath string) {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("requires a root-owned source")
	}
	dir := t.TempDir()
	sourcePath, savedPath = filepath.Join(dir, "operator.json"), filepath.Join(dir, "operator.last.json")
	for path, data := range map[string]string{sourcePath: source, savedPath: saved} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	policy, err := operator.Open(sourcePath, dir)
	if err != nil {
		t.Fatal(err)
	}
	return policy, sourcePath, savedPath
}

// An operator file that sets vm_unload_seconds to zero while a controller
// runs is refused and not saved, so the controller starts again.
func TestAControllerRefusesALiveUnloadTimeOfZero(t *testing.T) {
	saved := fmt.Sprintf(controllerSettings, 1, "tabcdefghijkl", `"vm_unload_seconds":3600`)
	policy, sourcePath, savedPath := controllerPolicy(t, saved, saved)
	cfg := controllerConfig(t)
	cfg.Operator = policy
	s, err := New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(sourcePath, fmt.Appendf(nil, controllerSettings, 2, "tabcdefghijkl", `"vm_unload_seconds":0`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = (&operatorService{d: Deps{Config: cfg, Store: s.db}}).reload(t.Context()); err == nil || !strings.Contains(err.Error(), "vm_unload_seconds") {
		t.Errorf("reload = %v, want a refusal that names vm_unload_seconds", err)
	}
	if got := policy.Current().Seq; got != 1 {
		t.Errorf("seq %d is in force, want 1", got)
	}
	if data, readErr := os.ReadFile(savedPath); readErr != nil || string(data) != saved {
		t.Errorf("saved copy = %s, %v; want it unchanged", data, readErr)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if cfg.Operator, err = operator.Open(sourcePath, filepath.Dir(savedPath)); err != nil {
		t.Fatal(err)
	}
	if s, err = New(t.Context(), cfg); err != nil {
		t.Fatalf("restart: %v", err)
	}
	if err = s.Close(); err != nil {
		t.Error(err)
	}
}

// Saved settings a controller cannot run with give way to a newer operator
// file it can, audited and saved as any replacement is, and to nothing else.
func TestAControllerReplacesSavedSettingsItCannotRunWith(t *testing.T) {
	const team, fits = "tabcdefghijkl", `"vm_unload_seconds":60,"boot_vcpus":4`
	for _, tt := range []struct {
		name, saved, source string
		seq                 int
		team                string
		mode                os.FileMode
		refusal             string
	}{
		{"unload time", `"vm_unload_seconds":0`, fits, 6, team, 0o600, ""},
		{"worker CPUs", `"boot_vcpus":5`, fits, 6, team, 0o600, ""},
		{"same sequence", `"vm_unload_seconds":0`, fits, 5, team, 0o600, "seq must exceed 5"},
		{"another team", `"vm_unload_seconds":0`, fits, 6, "tbbbbbbbbbbbb", 0o600, "team_id changed"},
		{"writable by others", `"vm_unload_seconds":0`, fits, 6, team, 0o666, "owned by root"},
		{"newer but no better", `"vm_unload_seconds":0`, `"boot_vcpus":5`, 6, team, 0o600, "boot_vcpus exceeds worker CPUs"},
		{"unchanged", `"vm_unload_seconds":0`, `"vm_unload_seconds":0`, 5, team, 0o600, "vm_unload_seconds"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			saved := fmt.Sprintf(controllerSettings, 5, team, tt.saved)
			source := fmt.Sprintf(controllerSettings, tt.seq, tt.team, tt.source)
			policy, sourcePath, savedPath := controllerPolicy(t, saved, source)
			if err := os.Chmod(sourcePath, tt.mode); err != nil {
				t.Fatal(err)
			}
			cfg := controllerConfig(t)
			cfg.Operator = policy
			s, err := New(t.Context(), cfg)
			wantSaved := source
			if tt.refusal != "" {
				wantSaved = saved
				if err == nil {
					_ = s.Close()
				}
				if err == nil || !strings.Contains(err.Error(), tt.refusal) {
					t.Errorf("start = %v, want a refusal with %q", err, tt.refusal)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = s.Close() }()
				if got := policy.Current().Seq; got != uint64(tt.seq) {
					t.Errorf("seq %d is in force, want %d", got, tt.seq)
				}
				entries, auditErr := s.db.ListAudit(t.Context(), store.AuditQuery{Method: "operator.vm_unload_seconds", Limit: 10})
				if auditErr != nil || len(entries) != 1 || entries[0].Via != "operator" || !entries[0].Security {
					t.Errorf("audit = %+v, %v; want the replacement", entries, auditErr)
				}
			}
			if data, readErr := os.ReadFile(savedPath); readErr != nil || string(data) != wantSaved {
				t.Errorf("saved copy = %s, %v; want %s", data, readErr, wantSaved)
			}
		})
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
