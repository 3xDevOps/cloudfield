package scheduler

import (
	"errors"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// TestTerminalOfActsOnlyOnItsContainer: a stop or reset for one container
// refuses, under the terminal's lock, once another has replaced it, and
// leaves the replacement running.
func TestTerminalOfActsOnlyOnItsContainer(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	first, err := e.sched.EnsureTerminal(t.Context(), e.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	status, err := e.sched.TerminalStatus(t.Context(), e.member.ID)
	if err != nil || status.Container != first.ContainerID {
		t.Fatalf("status = %+v, %v; want container %s", status, err, first.ContainerID)
	}
	if err = e.sched.ResetEnvironment(t.Context(), e.member.ID); err != nil {
		t.Fatal(err)
	}
	second, err := e.sched.EnsureTerminal(t.Context(), e.member.ID)
	if err != nil || second.ContainerID == first.ContainerID {
		t.Fatalf("restart = %+v, %v; want a new container", second, err)
	}
	if err = e.sched.StopTerminalOf(t.Context(), e.member.ID, first.ContainerID); !errors.Is(err, ErrTerminalReplaced) {
		t.Errorf("stop of the old container = %v, want ErrTerminalReplaced", err)
	}
	if err = e.sched.ResetEnvironmentOf(t.Context(), e.member.ID, first.ContainerID); !errors.Is(err, ErrTerminalReplaced) {
		t.Errorf("reset of the old container = %v, want ErrTerminalReplaced", err)
	}
	if _, getErr := e.rt.get(runtime.ID(second.ContainerID)); getErr != nil {
		t.Fatalf("replacement after refused calls = %v, want it kept", getErr)
	}
	if status, err = e.sched.TerminalStatus(t.Context(), e.member.ID); err != nil || !status.Running || status.Container != second.ContainerID {
		t.Fatalf("status after refused calls = %+v, %v; want %s still running", status, err, second.ContainerID)
	}
	if err = e.sched.StopTerminalOf(t.Context(), e.member.ID, second.ContainerID); err != nil {
		t.Fatalf("stop of the current container = %v", err)
	}
}

// TestDraftRunningEnvironmentNeverStarts: a draft of a stopped environment
// refuses and starts nothing.
func TestDraftRunningEnvironmentNeverStarts(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	if _, err := e.sched.DraftRunningEnvironment(t.Context(), e.member.ID, time.Now()); !errors.Is(err, ErrTerminalNotRunning) {
		t.Fatalf("draft of a stopped environment = %v, want ErrTerminalNotRunning", err)
	}
	if status, err := e.sched.TerminalStatus(t.Context(), e.member.ID); err != nil || status.Running || status.Container != "" {
		t.Fatalf("status after the draft = %+v, %v; want nothing started", status, err)
	}
}
