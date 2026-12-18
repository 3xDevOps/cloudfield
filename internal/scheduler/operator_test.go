package scheduler

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/acphost/acpmock"
	"github.com/3xDevOps/cloudfield/internal/operator"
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
