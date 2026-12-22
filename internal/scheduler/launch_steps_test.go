package scheduler

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/timeline"
)

// steppedRuntime ends the steps a VM's start does, which has a guest_setup
// with no setup script too. fail is the start's error after them.
type steppedRuntime struct {
	*fakeRuntime
	fail error
}

func (r *steppedRuntime) Start(ctx context.Context, id runtime.ID) error {
	for _, step := range []string{"unit", "guest_boot", "guest_setup", "helper_boot"} {
		runtime.Step(ctx, step)
	}
	if r.fail != nil {
		return r.fail
	}
	return r.fakeRuntime.Start(ctx, id)
}

// stepsEnv is a testEnv on a VM-like runtime whose events are kept, as a
// server's are.
func stepsEnv(t *testing.T, fail error) (*testEnv, *events.SQLiteLog) {
	t.Helper()
	log, err := events.OpenSQLiteLog(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	bus, err := events.NewInProc(t.Context(), log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	e := newTestEnv(t, func(cfg *Config) {
		cfg.Bus = bus
		cfg.Runtime = &steppedRuntime{fakeRuntime: cfg.Runtime.(*fakeRuntime), fail: fail}
	})
	e.bus = bus
	return e, log
}

// launchTold is what the statuses and sandbox states of e's sessions said,
// in order, with the sandbox states the default timeline keeps left over.
func launchTold(t *testing.T, e *testEnv, log *events.SQLiteLog) (told []string, kept int) {
	t.Helper()
	read := timeline.NewReader(log)
	all, err := read.Page(t.Context(), timeline.Filter{Workspace: e.ws.ID, Types: []events.Type{events.TypeRunStatus, events.TypeRunSleep}}, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range all.Events {
		switch p := ev.Payload.(type) {
		case events.RunStatusPayload:
			told = append(told, "status "+string(p.To))
		case events.RunSleepPayload:
			told = append(told, p.Sandbox.State+" "+p.Sandbox.Step)
		}
	}
	feed, err := read.Page(t.Context(), timeline.Filter{Workspace: e.ws.ID}, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range feed.Events {
		if ev.Type == events.TypeRunSleep {
			kept++
		}
	}
	return told, kept
}

func TestALaunchTellsTheStepItIsAt(t *testing.T) {
	t.Parallel()
	for script, want := range map[string][]string{
		"":     {"status provisioning", "starting Checking out the branch", "starting Starting sandbox", "starting Starting the agent", "status running", "awake "},
		"true": {"status provisioning", "starting Checking out the branch", "starting Starting sandbox", "starting Running setup", "starting Starting the agent", "status running", "awake "},
	} {
		t.Run("setup script "+script, func(t *testing.T) {
			t.Parallel()
			e, log := stepsEnv(t, nil)
			if err := e.db.SetWorkspaceEnvironment(t.Context(), e.ws.ID, domain.WorkspaceEnvironment{SetupPolicy: domain.SetupPolicy{Script: script}}); err != nil {
				t.Fatal(err)
			}
			run, _ := e.launchFake(t, "work")
			if told, kept := launchTold(t, e, log); !slices.Equal(told, want) || kept != 0 {
				t.Fatalf("the launch told %q, %d of its steps on the default timeline; want %q and none", told, kept, want)
			}
			if got := e.sched.Sandbox(run.ID); got.State != protocol.SandboxAwake || got.Step != "" {
				t.Fatalf("sandbox after the launch = %+v; want it awake", got)
			}
		})
	}
}

func TestAFailedLaunchLeavesNoStep(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		destroy error
		left    string
	}{
		"its container is gone": {left: protocol.SandboxNone},
		// The container stays the session's until its removal is confirmed.
		"its container could not be removed": {destroy: errors.New("no answer"), left: protocol.SandboxAwake},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, log := stepsEnv(t, errors.New("no room to start"))
			e.rt.destroyErr = tc.destroy
			if _, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "work", "fake", domain.LaunchTUI); err == nil {
				t.Fatal("the launch did not fail")
			}
			want := []string{"status provisioning", "starting Checking out the branch", "starting Starting sandbox", "status failed", tc.left + " "}
			if told, kept := launchTold(t, e, log); !slices.Equal(told, want) || kept != 0 {
				t.Fatalf("the launch told %q, %d of its steps on the default timeline; want %q and none", told, kept, want)
			}
		})
	}
}
