package scheduler

import (
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

type priorityRuntime struct {
	*acpRuntime
	mu    sync.Mutex
	ended []runtime.ID
}

func (r *priorityRuntime) EndStartPriority(id runtime.ID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ended = append(r.ended, id)
}

func (r *priorityRuntime) endedFor() []runtime.ID {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.ended)
}

func TestALaunchAndAWakeEndTheStartPriorityOnceTheAgentIsThere(t *testing.T) {
	t.Parallel()
	var vms *priorityRuntime
	e, _ := newACPEnv(t, func(cfg *Config) {
		cfg.RunSleepAfter = time.Nanosecond
		cfg.sleepAnyAgent = true
		vms = &priorityRuntime{acpRuntime: cfg.Runtime.(*acpRuntime)}
		cfg.Runtime = vms
	})
	run := e.launchACP(t, "say pong")
	sc, err := e.sched.readSidecar(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	cid := runtime.ID(sc.ContainerID)
	if got := vms.endedFor(); !slices.Equal(got, []runtime.ID{cid}) {
		t.Fatalf("after the launch's agent opened, the start priority was ended for %v, want %s once", got, cid)
	}
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	e.sleepRun(t, run.ID)
	if err = e.sched.WakeRun(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if got := vms.endedFor(); !slices.Equal(got, []runtime.ID{cid, cid}) {
		t.Fatalf("after the wake, the start priority was ended for %v, want %s twice", got, cid)
	}
}

func TestAStandardLaunchEndsTheStartPriorityAtItsTerminalsFirstOutput(t *testing.T) {
	t.Parallel()
	var vms *priorityRuntime
	e, _ := newACPEnv(t, func(cfg *Config) {
		vms = &priorityRuntime{acpRuntime: cfg.Runtime.(*acpRuntime)}
		cfg.Runtime = vms
	})
	_, c := e.launchFake(t, "")
	time.Sleep(4 * startOutputPoll)
	if got := vms.endedFor(); len(got) != 0 {
		t.Fatalf("before the agent printed anything, the start priority was ended for %v", got)
	}
	c.output("ready")
	waitFor(t, "the start priority ended", func() bool { return len(vms.endedFor()) == 1 })
}

func TestARelaunchOfASleepingSessionEndsTheStartPriority(t *testing.T) {
	t.Parallel()
	var vms *priorityRuntime
	e, _ := newACPEnv(t, func(cfg *Config) {
		vms = &priorityRuntime{acpRuntime: cfg.Runtime.(*acpRuntime)}
		cfg.Runtime = vms
	})
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	c := e.container(t, run.ID)
	e.rt.stopErr, e.rt.stopHook = errors.New("docker: context canceled"), func() { c.endProcess(137) }
	err := e.sched.CloseRun(t.Context(), run.ID, e.member.ID, domain.RunMerged)
	e.rt.stopErr, e.rt.stopHook = nil, nil
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the closed session asleep", func() bool { return e.sched.Sleep(run.ID).AsleepSince != nil })
	before := len(vms.endedFor())
	if _, err = e.sched.Relaunch(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Relaunch: %v", err)
	}
	if got := len(vms.endedFor()) - before; got != 1 {
		t.Fatalf("the relaunch ended the start priority %d times, want once", got)
	}
}
