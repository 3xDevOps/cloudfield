package scheduler

import (
	"slices"
	"sync"
	"testing"
	"time"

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
