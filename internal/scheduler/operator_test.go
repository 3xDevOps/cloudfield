package scheduler

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/operator"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

func TestOperatorRebootSavesWorkingVM(t *testing.T) {
	e, fr := newFreezeEnv(t)
	e.sched.recoveryReadyOnce.Do(func() { close(e.sched.recoveryReady) })
	vm := e.launchVM(t, fr.memoryRuntime, acpmock.PromptWait, 3<<30)
	run := e.runOf(t, vm)
	ctx := t.Context()
	if err := e.sched.PrepareReboot(ctx); err != nil {
		t.Fatal(err)
	}
	if !fr.isSaved(vm) || !fr.foundFrozen(vm) || !e.asleep(run) {
		t.Fatal("working session not saved asleep")
	}
	if _, err := e.sched.admitStart(ctx); err == nil {
		t.Fatal("admitted during reboot")
	}
	if err := e.sched.WakeRun(ctx, run, ""); err == nil {
		t.Fatal("woke during reboot")
	}
}

func TestOperatorHoldStopsAdmission(t *testing.T) {
	s := &Scheduler{cfg: Config{Operator: &operator.Policy{VerifiedHold: func() (bool, bool) { return true, false }}}, capacityGate: make(chan struct{}, 1)}
	if _, err := s.admitStart(t.Context()); err == nil {
		t.Fatal("accepted a start")
	}
	if _, err := s.reserveCapacity(t.Context()); err == nil {
		t.Fatal("reserved capacity")
	}
}

func TestOperatorPauseAndResume(t *testing.T) {
	var paused atomic.Bool
	e, mr := newMemoryEnvWith(t, func(mr *memoryRuntime) runtime.Runtime {
		return &freezeRuntime{memoryRuntime: mr, savedFrozen: map[runtime.ID]bool{}}
	}, func(c *Config) {
		c.Operator = &operator.Policy{VerifiedHold: func() (bool, bool) { return paused.Load(), false }}
	})
	e.sched.recoveryReadyOnce.Do(func() { close(e.sched.recoveryReady) })
	vm := e.launchVM(t, mr, acpmock.PromptWait, 3<<30)
	run := e.runOf(t, vm)
	ctx := t.Context()
	paused.Store(true)
	if err := e.sched.SleepForOperator(ctx); err != nil {
		t.Fatal(err)
	}
	if !mr.isSaved(vm) || !e.asleep(run) {
		t.Fatal("session not saved")
	}
	if err := e.sched.WakeRun(ctx, run, ""); err == nil {
		t.Fatal("woke during pause")
	}
	paused.Store(false)
	if !e.asleep(run) {
		t.Fatal("resuming compute woke session without use")
	}
	if err := e.sched.WakeRun(ctx, run, ""); err != nil {
		t.Fatal(err)
	}
	if e.asleep(run) {
		t.Fatal("still asleep after wake")
	}
}

func TestOperatorLoginSharing(t *testing.T) {
	e := newLoginShareEnv(t)
	dir := t.TempDir()
	data := []byte(`{"seq":1,"team_id":"tabcdefghijkl","operator-owns":true,"compute":"active","limits":{},"settings":{"account_sharing":"keys_only"}}`)
	if err := os.WriteFile(filepath.Join(dir, "operator.last.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	policy, err := operator.Open(filepath.Join(dir, "missing"), dir)
	if err != nil {
		t.Fatal(err)
	}
	s := &Scheduler{cfg: Config{Operator: policy, Logins: e.logins}}
	work := e.addLogin(t, e.owner.ID, "lgn-work000000", "work", workLogin)
	console := e.addLogin(t, e.owner.ID, "lgn-work000001", "console", "")
	if err = s.operatorLogin(e.member.ID, work, "claude"); err == nil {
		t.Fatal("accepted shared subscription")
	}
	if err = s.operatorLogin(e.owner.ID, work, "claude"); err != nil {
		t.Fatal(err)
	}
	if err = s.operatorLogin(e.member.ID, console, "claude"); err != nil {
		t.Fatal(err)
	}
}

func TestOperatorPauseKeepsContainer(t *testing.T) {
	var paused atomic.Bool
	e := newTestEnv(t, func(c *Config) {
		c.Operator = &operator.Policy{VerifiedHold: func() (bool, bool) { return paused.Load(), false }}
	})
	e.sched.recoveryReadyOnce.Do(func() { close(e.sched.recoveryReady) })
	run, c := e.launchFake(t, "pause")
	defer c.exitNow(0)
	paused.Store(true)
	ctx := t.Context()
	if err := e.sched.SleepForOperator(ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.sched.Busy(ctx); got.Paused != 1 {
		t.Fatalf("busy %+v", got)
	}
	if err := e.sched.Resume(ctx, run.ID, e.member.ID); err == nil {
		t.Fatal("resumed during compute pause")
	}
	paused.Store(false)
	if err := e.sched.Resume(ctx, run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
}

func TestOperatorEndWaitsForCompute(t *testing.T) {
	for _, hold := range []string{"pause", "reboot"} {
		t.Run(hold, func(t *testing.T) {
			clock, advance := movableClock()
			var paused atomic.Bool
			e, vr, _, _ := newVMEnv(t, func(cfg *Config) {
				cfg.Now = clock
				cfg.captureAnswer = 50 * time.Millisecond
				cfg.Operator = &operator.Policy{VerifiedHold: func() (bool, bool) { return paused.Load(), false }}
			})
			run := e.launchACP(t, "say pong")
			waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
			e.sleepRun(t, run.ID)
			paused.Store(hold == "pause")
			e.sched.rebooting.Store(hold == "reboot")
			if err := e.end(t, run.ID, "close"); err != nil {
				t.Fatal(err)
			}
			waitFor(t, "the pending save", func() bool {
				state := e.sched.Sandbox(run.ID)
				return state.RetryAt != "" && state.Step == protocol.SandboxStepWaitToSave
			})
			if tries, ending := e.bootTries(run.ID); !ending || tries != 0 || vr.boots.Load() != 0 || e.rt.byName(string(run.ID)) == nil {
				t.Fatalf("ending %v, retries %d, boots %d, VM kept %v", ending, tries, vr.boots.Load(), e.rt.byName(string(run.ID)) != nil)
			}
			paused.Store(false)
			e.sched.rebooting.Store(false)
			advance(time.Minute)
			waitFor(t, "the end to finish", func() bool {
				e.sched.drainOne(t.Context())
				_, ending := e.bootTries(run.ID)
				return !ending
			})
			e.waitEnded(t, run.ID)
			if len(e.git.commitsFor(run.ID)) != 1 || vr.boots.Load() != 1 || e.rt.byName(string(run.ID)) != nil {
				t.Fatalf("commits %q, boots %d, VM kept %v", e.git.commitsFor(run.ID), vr.boots.Load(), e.rt.byName(string(run.ID)) != nil)
			}
		})
	}
}

func TestOperatorBootLimits(t *testing.T) {
	dir := t.TempDir()
	data := []byte(`{"team_id":"tabcdefghijkl","operator-owns":false,"compute":"active","seq":1,"limits":{"vcpus":2,"memory_bytes":2147483648},"settings":{"boot_vcpus":1,"boot_memory_bytes":4294967296}}`)
	if err := os.WriteFile(filepath.Join(dir, "operator.last.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	policy, err := operator.Open(filepath.Join(dir, "missing"), dir)
	if err != nil {
		t.Fatal(err)
	}
	e := newTestEnv(t, func(c *Config) { c.Operator = policy; c.RunCPULimit = 4; c.RunMemoryBytes = 8 << 30 })
	for _, override := range []domain.RunLimits{{}, {CPUs: 8, MemoryBytes: 8 << 30}} {
		got, err := e.sched.runLimits(t.Context(), &domain.Run{Limits: override})
		if err != nil || got.CPUs != 1 || got.MemoryBytes != 2<<30 {
			t.Fatalf("boot limits %+v: %v", got, err)
		}
	}
}
