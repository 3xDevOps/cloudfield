package scheduler

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/operator"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/serverunit"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type admissionRuntime struct {
	*fakeRuntime
	capacityMu  sync.Mutex
	host        runtime.HostCapacity
	capacityErr error
	probe       func(context.Context) error
	create      func(context.Context) error
}

func (r *admissionRuntime) Capacity(ctx context.Context) (runtime.HostCapacity, error) {
	if r.probe != nil {
		if err := r.probe(ctx); err != nil {
			return runtime.HostCapacity{}, err
		}
	}
	r.capacityMu.Lock()
	defer r.capacityMu.Unlock()
	return r.host, r.capacityErr
}

func (r *admissionRuntime) Create(ctx context.Context, spec runtime.Spec) (runtime.ID, error) {
	if r.create != nil {
		if err := r.create(ctx); err != nil {
			return "", err
		}
	}
	return r.fakeRuntime.Create(ctx, spec)
}

func (r *admissionRuntime) setHost(host runtime.HostCapacity) {
	r.capacityMu.Lock()
	defer r.capacityMu.Unlock()
	r.host = host
}

func healthyAdmissionHost() runtime.HostCapacity {
	return runtime.HostCapacity{
		Filesystems:          []runtime.FilesystemCapacity{{Name: "Docker data-root", TotalBytes: 100 << 30, FreeBytes: 80 << 30}},
		MemoryTotalBytes:     32 << 30,
		MemoryAvailableBytes: 24 << 30,
	}
}

func healthyAdmissionData(string) (disk.Usage, error) {
	return disk.Usage{TotalBytes: 100 << 30, FreeBytes: 80 << 30}, nil
}

// admissionScheduler is a scheduler with only what admission reads.
func admissionScheduler(cfg Config) *Scheduler {
	s := &Scheduler{cfg: cfg, capacityGate: make(chan struct{}, 1)}
	useLedger(s, 0)
	return s
}

// useLedger gives s the ledger New makes, for the reserve override s has
// now and a host with memory bytes of RAM that saves VM memory, 0 for one
// that saves none.
func useLedger(s *Scheduler, memory uint64) {
	s.cfg.Ledger = disk.NewLedger(s.dataFilesystem, s.cfg.MinFreeBytes, memory)
}

func newAdmissionEnv(t *testing.T, mutate func(*Config)) (*testEnv, *admissionRuntime) {
	t.Helper()
	var rt *admissionRuntime
	e := newTestEnv(t, func(cfg *Config) {
		rt = &admissionRuntime{fakeRuntime: cfg.Runtime.(*fakeRuntime), host: healthyAdmissionHost()}
		cfg.Runtime = rt
		if mutate != nil {
			mutate(cfg)
		}
	})
	return e, rt
}

func TestCapacityDiskAdmissionBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name         string
		total, floor uint64
		override     int64
	}{
		{name: "small minimum", total: 40 << 30, floor: 5 << 30},
		{name: "five percent", total: 200 << 30, floor: 10 << 30},
		{name: "large maximum", total: 800 << 30, floor: 20 << 30},
		{name: "explicit override", total: 200 << 30, floor: 7 << 30, override: 7 << 30},
	} {
		for _, resource := range []string{"Cloudfield data filesystem", "containerd snapshotter"} {
			t.Run(tc.name+"/"+resource, func(t *testing.T) {
				for _, delta := range []uint64{1, 0} {
					host := healthyAdmissionHost()
					free := tc.floor + startupDiskBytes - delta
					measure := healthyAdmissionData
					if resource == "Cloudfield data filesystem" {
						measure = func(string) (disk.Usage, error) {
							return disk.Usage{TotalBytes: tc.total, FreeBytes: free}, nil
						}
					} else {
						host.Filesystems = append(host.Filesystems, runtime.FilesystemCapacity{Name: resource, TotalBytes: tc.total, FreeBytes: free})
					}
					s := admissionScheduler(Config{Runtime: &admissionRuntime{host: host}, MinFreeBytes: tc.override, filesystemCapacity: measure})
					release, err := s.tryReserveCapacity(t.Context(), &memoryClaim{bytes: startupMemoryBytes})
					if delta != 0 {
						if !errors.Is(err, ErrDiskFull) || !strings.Contains(err.Error(), resource) {
							t.Fatalf("one byte below headroom: %v", err)
						}
					} else {
						if err != nil {
							t.Fatalf("exact headroom refused: %v", err)
						}
						release()
						release() // multiple cleanup paths must not underflow accounting
					}
					if booked := s.cfg.Ledger.Booked(); booked != 0 {
						t.Fatalf("booking leaked: %d", booked)
					}
				}
			})
		}
	}
}

func TestCapacityMemoryAdmissionBoundaries(t *testing.T) {
	for _, total := range []uint64{16 << 30, 64 << 30} {
		t.Run(fmt.Sprint(total), func(t *testing.T) {
			floor := max(uint64(2<<30), total/10)
			rt := &admissionRuntime{host: healthyAdmissionHost()}
			s := admissionScheduler(Config{Runtime: rt, MinFreeBytes: -1})
			host := rt.host
			host.MemoryTotalBytes = total
			host.MemoryAvailableBytes = floor + startupMemoryBytes - 1
			rt.setHost(host)
			if _, err := s.reserveCapacity(t.Context()); !errors.Is(err, ErrMemoryPressure) || errors.Is(err, ErrDiskFull) {
				t.Fatalf("low memory with disk disabled: %v", err)
			}
			host.MemoryAvailableBytes++
			rt.setHost(host)
			release, err := s.reserveCapacity(t.Context())
			if err != nil {
				t.Fatalf("exact memory headroom refused: %v", err)
			}
			release()
		})
	}
}

func TestCapacityUnknownRefusesWithoutReservations(t *testing.T) {
	for _, resource := range []string{"data", "runtime", "memory", "missing storage"} {
		t.Run(resource, func(t *testing.T) {
			rt := &admissionRuntime{host: healthyAdmissionHost()}
			s := admissionScheduler(Config{Runtime: rt, filesystemCapacity: healthyAdmissionData})
			switch resource {
			case "data":
				s.cfg.filesystemCapacity = func(string) (disk.Usage, error) { return disk.Usage{}, errors.New("statfs failed") }
			case "runtime":
				rt.capacityErr = errors.New("containerd snapshotter root is unknown")
			case "memory":
				rt.host.MemoryTotalBytes = 0
			case "missing storage":
				rt.host.Filesystems = nil
			}
			if _, err := s.reserveCapacity(t.Context()); !errors.Is(err, ErrCapacityUnknown) || errors.Is(err, ErrDiskFull) {
				t.Fatalf("unknown capacity: %v", err)
			}
			if s.cfg.Ledger.Booked() != 0 {
				t.Fatal("failed probe leaked a booking")
			}
		})
	}
}

func TestCapacityRuntimeWithoutProbeStillChecksData(t *testing.T) {
	s := admissionScheduler(Config{Runtime: newFakeRuntime(), DataDir: "data-volume", StateDir: "scheduler-volume", filesystemCapacity: func(path string) (disk.Usage, error) {
		if path == "data-volume" {
			return disk.Usage{TotalBytes: 50 << 30, FreeBytes: 1 << 30}, nil
		}
		return healthyAdmissionData(path)
	}})
	if _, err := s.tryReserveCapacity(t.Context(), &memoryClaim{bytes: startupMemoryBytes}); !errors.Is(err, ErrDiskFull) {
		t.Fatalf("data guard bypassed by custom runtime: %v", err)
	}
	s.cfg.MinFreeBytes = -1
	release, err := s.reserveCapacity(t.Context())
	if err != nil {
		t.Fatalf("explicitly disabled disk guard: %v", err)
	}
	release()
}

// A controller's sessions take no memory of its machine, whose runtime
// measures nothing. Its data filesystem still admits each start.
func TestAControllerAdmitsOnItsDataFilesystemAlone(t *testing.T) {
	free := uint64(80 << 30)
	s := admissionScheduler(Config{
		Runtime: &admissionRuntime{fakeRuntime: newFakeRuntime(), capacityErr: runtime.ErrControllerOnly}, DataDir: "data-volume",
		filesystemCapacity: func(string) (disk.Usage, error) { return disk.Usage{TotalBytes: 100 << 30, FreeBytes: free}, nil },
	})
	if _, err := s.tryReserveCapacity(t.Context(), &memoryClaim{bytes: startupMemoryBytes}); !errors.Is(err, ErrCapacityUnknown) {
		t.Fatalf("a server that is no controller = %v, want ErrCapacityUnknown", err)
	}
	s.cfg.ControllerOnly = true
	release, err := s.tryReserveCapacity(t.Context(), &memoryClaim{bytes: 1 << 60})
	if err != nil {
		t.Fatal(err)
	}
	release()
	free = 1 << 30
	if _, err = s.tryReserveCapacity(t.Context(), &memoryClaim{bytes: startupMemoryBytes}); !errors.Is(err, ErrDiskFull) {
		t.Fatalf("a controller with a full disk = %v, want ErrDiskFull", err)
	}
}

func TestConcurrentProvisioningCannotReuseHeadroom(t *testing.T) {
	for _, resource := range []string{"memory", "disk"} {
		for _, outcome := range []string{"success", "error", "cancel"} {
			t.Run(resource+"/"+outcome, func(t *testing.T) {
				e, rt := newAdmissionEnv(t, nil)
				host := healthyAdmissionHost()
				want := ErrMemoryPressure
				if resource == "memory" {
					host.MemoryAvailableBytes = host.MemoryTotalBytes/10 + startupMemoryBytes
				} else {
					host.Filesystems[0].FreeBytes = 5<<30 + startupDiskBytes
					want = ErrDiskFull
				}
				rt.setHost(host)
				entered, proceed := make(chan struct{}), make(chan struct{})
				var calls atomic.Int32
				rt.create = func(ctx context.Context) error {
					if calls.Add(1) != 1 {
						return nil
					}
					close(entered)
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-proceed:
					}
					if outcome == "error" {
						return errors.New("create failed")
					}
					return nil
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				first := make(chan error, 1)
				go func() {
					_, err := e.sched.Launch(ctx, e.ws.ID, e.member.ID, e.member.ID, "first", "fake", domain.LaunchTUI)
					first <- err
				}()
				select {
				case <-entered:
				case <-time.After(waitTimeout):
					t.Fatal("first launch never reached Create")
				}
				if _, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "second", "fake", domain.LaunchTUI); !errors.Is(err, want) {
					t.Fatalf("concurrent launch reused headroom: %v", err)
				}
				runs, err := e.db.ListRunsByWorkspace(t.Context(), e.ws.ID)
				if err != nil || len(runs) != 1 {
					t.Fatalf("refused launch mutated rows: %d, %v", len(runs), err)
				}
				if outcome == "cancel" {
					cancel()
				} else {
					close(proceed)
				}
				select {
				case err := <-first:
					if (err == nil) != (outcome == "success") {
						t.Fatalf("first launch outcome %s: %v", outcome, err)
					}
				case <-time.After(waitTimeout):
					t.Fatal("first launch did not finish")
				}
				if _, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "after release", "fake", domain.LaunchTUI); err != nil {
					t.Fatalf("reservation survived %s: %v", outcome, err)
				}
			})
		}
	}
}

func TestCapacityProbeDoesNotHoldSchedulerLockAndHonorsCancellation(t *testing.T) {
	e, rt := newAdmissionEnv(t, nil)
	entered := make(chan struct{})
	var calls atomic.Int32
	rt.probe = func(ctx context.Context) error {
		if calls.Add(1) != 1 {
			return nil
		}
		close(entered)
		<-ctx.Done()
		return ctx.Err()
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := e.sched.reserveCapacity(ctx)
		done <- err
	}()
	<-entered
	snapshot := make(chan *terminalSupervision, 1)
	go func() {
		snapshot <- e.sched.lookupTerminal(e.member.ID)
	}()
	select {
	case terminal := <-snapshot:
		if terminal != nil {
			t.Fatal("capacity probe created an unrelated member terminal")
		}
	case <-time.After(time.Second):
		t.Fatal("capacity IO blocked the member terminal lookup")
	}
	canceled, cancelWait := context.WithCancel(t.Context())
	cancelWait()
	if _, err := e.sched.reserveCapacity(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("waiting admission ignored cancellation: %v", err)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("probe ignored cancellation: %v", err)
	}
	release, err := e.sched.reserveCapacity(t.Context())
	if err != nil {
		t.Fatalf("canceled probe blocked later admission: %v", err)
	}
	release()
}

func TestCapacityRefusalPrecedesRunMutationAndDoesNotEvict(t *testing.T) {
	e, rt := newAdmissionEnv(t, nil)
	run, container := e.launchFake(t, "existing")
	host := healthyAdmissionHost()
	host.MemoryAvailableBytes = 1
	rt.setHost(host)
	if _, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "refused", "fake", domain.LaunchTUI); !errors.Is(err, ErrMemoryPressure) {
		t.Fatalf("new launch under memory pressure: %v", err)
	}
	if container.currentState() != "running" {
		t.Fatal("refusal evicted existing work")
	}
	e.base.mu.Lock()
	captures := len(e.base.calls)
	e.base.mu.Unlock()
	if captures != 1 {
		t.Fatal("refused launch captured another base")
	}
	replayed, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, run.Task, run.Harness, run.Mode, domain.LaunchOptions{ReservedRunID: run.ID})
	if err != nil || replayed.ID != run.ID {
		t.Fatalf("idempotent reserved-run replay charged capacity: %+v, %v", replayed, err)
	}
	runs, err := e.db.ListRunsByWorkspace(t.Context(), e.ws.ID)
	if err != nil || len(runs) != 1 {
		t.Fatalf("refused/replayed launch created rows: %d, %v", len(runs), err)
	}
}

func TestCapacityMemberEnvironmentReusesExistingContainer(t *testing.T) {
	e, rt := newAdmissionEnv(t, func(cfg *Config) {
		cfg.RunCPULimit, cfg.RunMemoryBytes, cfg.RunPidsLimit = 2.5, 12<<30, 6000
	})
	host := healthyAdmissionHost()
	host.MemoryAvailableBytes = 1
	rt.setHost(host)
	if _, err := e.sched.EnsureTerminal(t.Context(), e.member.ID); !errors.Is(err, ErrMemoryPressure) {
		t.Fatalf("new member environment under pressure: %v", err)
	}
	if _, err := e.db.GetTerminal(t.Context(), e.member.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("refused terminal created a row: %v", err)
	}
	rt.setHost(healthyAdmissionHost())
	terminal, err := e.sched.EnsureTerminal(t.Context(), e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	container, err := rt.get(runtime.ID(terminal.ContainerID))
	if err != nil {
		t.Fatal(err)
	}
	if container.spec.CPULimit != 2.5 || container.spec.MemoryLimitBytes != 12<<30 || container.spec.PidsLimit != 6000 {
		t.Fatalf("member environment missing explicit budgets: %+v", container.spec)
	}
	_, ordinary := e.launchFake(t, "explicit budgets")
	if ordinary.spec.CPULimit != 2.5 || ordinary.spec.MemoryLimitBytes != 12<<30 || ordinary.spec.PidsLimit != 6000 {
		t.Fatalf("ordinary run missing explicit budgets: %+v", ordinary.spec)
	}
	rt.setHost(host)
	again, err := e.sched.EnsureTerminal(t.Context(), e.member.ID)
	if err != nil || again.ContainerID != terminal.ContainerID {
		t.Fatalf("existing terminal charged another admission: %+v, %v", again, err)
	}
}

func TestThinkingWorkersAreNotChargedTheirMemoryCeilings(t *testing.T) {
	e, rt := newAdmissionEnv(t, nil)
	host := healthyAdmissionHost()
	// Enough actual headroom for one startup at a time, despite a 32 GiB host
	// running eight workers whose individual 8 GiB ceilings total 64 GiB.
	host.MemoryAvailableBytes = host.MemoryTotalBytes/10 + startupMemoryBytes
	rt.setHost(host)
	for i := range 8 {
		run, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, fmt.Sprintf("worker %d", i), "fake", domain.LaunchHeadless,
			domain.LaunchOptions{ReservedRunID: domain.RunID(fmt.Sprintf("capacity-worker-%d", i))})
		if err != nil {
			t.Fatalf("thinking worker %d charged prior maxima: %v", i, err)
		}
		container := rt.byName(string(run.ID))
		if container == nil || container.spec.MemoryLimitBytes != 8<<30 || container.spec.CPULimit != float64(min(8, goruntime.NumCPU())) || container.spec.PidsLimit != 4096 {
			t.Fatalf("worker %d has no managed budget: %+v", i, container)
		}
	}
}

func TestRunBudgetValidationPrecedesSchedulerState(t *testing.T) {
	for _, tc := range []struct {
		name         string
		cpu          float64
		memory, pids int64
	}{
		{name: "negative CPU", cpu: -1},
		{name: "NaN CPU", cpu: math.NaN()},
		{name: "infinite CPU", cpu: math.Inf(1)},
		{name: "overflow CPU", cpu: math.MaxFloat64},
		{name: "underflow CPU", cpu: 1e-300},
		{name: "negative memory", memory: -1},
		{name: "negative processes", pids: -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "must-not-exist")
			_, err := New(Config{StateDir: dir, RunCPULimit: tc.cpu, RunMemoryBytes: tc.memory, RunPidsLimit: tc.pids})
			if err == nil || !strings.Contains(err.Error(), "run-") {
				t.Fatalf("budget was not rejected first: %v", err)
			}
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Fatalf("invalid config created scheduler state: %v", err)
			}
		})
	}
}

func TestRunDiskDefaultsTo32GiBAndANegativeLimitIsNone(t *testing.T) {
	for _, c := range []struct{ set, want int64 }{{0, 32 << 30}, {-1, -1}, {10 << 30, 10 << 30}} {
		cfg := Config{RunDiskBytes: c.set}
		resolveRunBudgets(&cfg)
		if cfg.RunDiskBytes != c.want {
			t.Errorf("run-disk %d resolves to %d, want %d", c.set, cfg.RunDiskBytes, c.want)
		}
	}
}

func TestCapacityCanceledBeforeProbe(t *testing.T) {
	for _, busy := range []bool{false, true} {
		t.Run(fmt.Sprintf("busy=%t", busy), func(t *testing.T) {
			var probes atomic.Int32
			rt := &admissionRuntime{host: healthyAdmissionHost(), probe: func(context.Context) error {
				probes.Add(1)
				return nil
			}}
			s := admissionScheduler(Config{Runtime: rt, MinFreeBytes: -1})
			if busy {
				s.capacityGate <- struct{}{}
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			_, err := s.reserveCapacity(ctx)
			if !errors.Is(err, context.Canceled) || !errors.Is(err, ErrCapacityUnknown) {
				t.Fatalf("canceled admission lost its capacity classification: %v", err)
			}
			if probes.Load() != 0 || s.cfg.Ledger.Booked() != 0 {
				t.Fatal("canceled admission probed capacity or reserved headroom")
			}
			if busy {
				<-s.capacityGate
			}
			release, err := s.reserveCapacity(t.Context())
			if err != nil {
				t.Fatalf("canceled admission kept the gate: %v", err)
			}
			release()
		})
	}
}

func TestUpdaterCapacityRefusalAndCreateFailureRelease(t *testing.T) {
	e, rt := newAdmissionEnv(t, nil)
	spec := runtime.Spec{
		Name: "harness-update-capacity", CreationKey: "harness-update-capacity",
		Mounts: []runtime.Mount{{HostPath: t.TempDir(), ContainerPath: "/home/agent"}},
	}
	var creates atomic.Int32
	createFailure := errors.New("updater create failed")
	rt.create = func(context.Context) error {
		creates.Add(1)
		return createFailure
	}
	host := healthyAdmissionHost()
	host.MemoryAvailableBytes = 1
	rt.setHost(host)
	if _, _, err := e.sched.updateInContainer(t.Context(), spec, "fake", "update"); !errors.Is(err, ErrMemoryPressure) {
		t.Fatalf("updater bypassed memory admission: %v", err)
	}
	if creates.Load() != 0 {
		t.Fatal("refused updater reached runtime Create")
	}
	host.MemoryAvailableBytes = host.MemoryTotalBytes/10 + startupMemoryBytes
	rt.setHost(host)
	if _, _, err := e.sched.updateInContainer(t.Context(), spec, "fake", "update"); !errors.Is(err, createFailure) {
		t.Fatalf("updater did not reach Create with sufficient capacity: %v", err)
	}
	release, err := e.sched.reserveCapacity(t.Context())
	if err != nil {
		t.Fatalf("failed updater leaked its startup allowance: %v", err)
	}
	release()
}

func TestRunLimitsPrecedence(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.RunCPULimit, c.RunMemoryBytes, c.RunPidsLimit = 8, 8<<30, 4096 })
	ctx := context.Background()
	if _, err := e.sched.cfg.Store.UpdateServerRunLimits(ctx, "", ptr(4.0), ptr(int64(2<<30)), nil); err != nil {
		t.Fatal(err)
	}
	got, err := e.sched.runLimits(ctx, &domain.Run{Limits: domain.RunLimits{MemoryBytes: 1 << 30}})
	if err != nil {
		t.Fatal(err)
	}
	if want := (domain.RunLimits{CPUs: 4, MemoryBytes: 1 << 30, Pids: 4096}); got != want {
		t.Fatalf("runLimits = %+v, want %+v: the session beats the server, the server beats the flags", got, want)
	}
}

func ptr[T any](v T) *T { return &v }

func TestCapacityMemoryPressureAdmission(t *testing.T) {
	writeFile := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	proc, cgroups := t.TempDir(), t.TempDir()
	procRoot, cgroupRoot = proc, cgroups
	t.Cleanup(func() { procRoot, cgroupRoot = isolatedProcRoot, isolatedProcRoot })
	writeFile(filepath.Join(proc, strconv.Itoa(os.Getpid()), "cgroup"), "0::/system.slice/cloudfield-server.service\n")
	serverPressure := filepath.Join(cgroups, "system.slice", "cloudfield-server.service", "memory.pressure")
	psi := func(avg10, avg60 string) string {
		return "some avg10=" + avg10 + " avg60=" + avg60 + " avg300=1.00 total=1\nfull avg10=0 avg60=0 avg300=0 total=0\n"
	}
	s := admissionScheduler(Config{Runtime: &admissionRuntime{host: healthyAdmissionHost()}, MinFreeBytes: -1})

	writeFile(serverPressure, psi("99.00", "10.00"))
	_, err := s.tryReserveCapacity(t.Context(), &memoryClaim{bytes: startupMemoryBytes})
	if !errors.Is(err, ErrMemoryPressure) || !strings.Contains(err.Error(), "10.0% of the last 60s") || s.cfg.Ledger.Booked() != 0 {
		t.Fatalf("high pressure: %v (booked %d)", err, s.cfg.Ledger.Booked())
	}

	writeFile(serverPressure, psi("99.00", "9.99"))
	release, err := s.tryReserveCapacity(t.Context(), &memoryClaim{bytes: startupMemoryBytes})
	if err != nil {
		t.Fatalf("a short burst with low avg60 refused: %v", err)
	}
	release()

	// A session thrashing inside its own limit stalls the host-wide file, not the server's cgroup.
	writeFile(serverPressure, psi("0.00", "0.00"))
	writeFile(filepath.Join(proc, "pressure", "memory"), psi("100.00", "100.00"))
	release, err = s.tryReserveCapacity(t.Context(), &memoryClaim{bytes: startupMemoryBytes})
	if err != nil {
		t.Fatalf("host-wide pressure refused with the server's cgroup idle: %v", err)
	}
	release()

	if err = os.Remove(serverPressure); err != nil {
		t.Fatal(err)
	}
	release, err = s.tryReserveCapacity(t.Context(), &memoryClaim{bytes: startupMemoryBytes})
	if err != nil {
		t.Fatalf("cgroup without memory.pressure refused: %v", err)
	}
	release()

	// A server in the root cgroup would read the host-wide file.
	writeFile(filepath.Join(proc, strconv.Itoa(os.Getpid()), "cgroup"), "0::/\n")
	writeFile(filepath.Join(cgroups, "memory.pressure"), psi("100.00", "100.00"))
	release, err = s.tryReserveCapacity(t.Context(), &memoryClaim{bytes: startupMemoryBytes})
	if err != nil {
		t.Fatalf("root cgroup refused: %v", err)
	}
	release()
	writeFile(filepath.Join(proc, strconv.Itoa(os.Getpid()), "cgroup"), "0::/system.slice/cloudfield-server.service\n")

	writeFile(serverPressure, "garbage\n")
	if _, err = s.tryReserveCapacity(t.Context(), &memoryClaim{bytes: startupMemoryBytes}); !errors.Is(err, ErrCapacityUnknown) {
		t.Fatalf("malformed memory.pressure: %v, want ErrCapacityUnknown", err)
	}
}

var isolatedProcRoot string

// TestMain keeps the admission tests off the host's real procfs and cgroups.
func TestMain(m *testing.M) {
	// Under go test the server binary staged into a session's sandbox is
	// this test binary. The session's supervisor runs it as `report
	// terminal` when its agent exits, which must not run the tests again
	// inside the sandbox.
	if len(os.Args) > 1 && os.Args[1] == "report" {
		os.Exit(0)
	}
	dir, err := os.MkdirTemp("", "procfs")
	if err != nil {
		panic(err)
	}
	isolatedProcRoot, procRoot, cgroupRoot = dir, dir, dir
	serverunit.AliasResolves = func() bool { return false }
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func TestOperatorSessionBootLimits(t *testing.T) {
	dir := t.TempDir()
	data := []byte(`{"seq":1,"team_id":"tabcdefghijkl","operator-owns":true,"compute":"active","limits":{"vcpus":2,"memory_bytes":8000000000},"settings":{"boot_vcpus":4,"boot_memory_bytes":17179869184}}`)
	if err := os.WriteFile(filepath.Join(dir, "operator.last.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	policy, err := operator.Open(filepath.Join(dir, "missing"), dir)
	if err != nil {
		t.Fatal(err)
	}
	e := newTestEnv(t, func(c *Config) {
		c.Operator = policy
		c.LimitNotices = true
		c.RunCPULimit, c.RunMemoryBytes = 8, 8<<30
		c.Runtime = vmFakeRuntime{c.Runtime.(*fakeRuntime)}
	})
	for _, tt := range []struct {
		name   string
		run    *domain.Run
		cpu    float64
		memory int64
	}{
		{"defaults", &domain.Run{}, 2, 8000000000},
		{"requested", &domain.Run{Limits: domain.RunLimits{CPUs: 12, MemoryBytes: 4 << 30}}, 2, 4 << 30},
		{"member environment", nil, 2, 8000000000},
	} {
		got, limitsErr := e.sched.runLimits(t.Context(), tt.run)
		if limitsErr != nil || got.CPUs != tt.cpu || got.MemoryBytes != tt.memory {
			t.Errorf("%s: %+v, %v", tt.name, got, limitsErr)
		}
	}
	run, vm := e.launchFake(t, "check the session size")
	size, err := e.sched.RunSize(t.Context(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(size.Sizes) != 1 || size.Sizes[0].VCPUs != vm.spec.CPULimit || size.Sizes[0].MemoryBytes != vm.spec.MemoryLimitBytes {
		t.Fatalf("reported sizes %+v, launched with %g CPUs and %d bytes", size.Sizes, vm.spec.CPULimit, vm.spec.MemoryLimitBytes)
	}
	e.setAwake(t, domain.AwakeSettings{CPUFloor: 3})
	for requested, want := range map[float64]float64{1: 1, 12: 2} {
		var refusal *CPUFloorRefusal
		err = e.sched.checkCPUFloor(t.Context(), domain.RunLimits{CPUs: requested})
		if !errors.As(err, &refusal) || refusal.Limit != want {
			t.Errorf("requested %g CPUs: got %v, want refusal at %g CPUs", requested, err, want)
		}
	}
}
