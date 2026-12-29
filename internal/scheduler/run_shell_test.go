package scheduler

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
)

func TestEnsureRunShellTabStartsBashInWorkspace(t *testing.T) {
	t.Parallel()
	e := newTerminalTestEnv(t, func(c *Config) { c.WorktreeMount = "/workspace" })
	run, _ := e.launchFake(t, "shell")

	if err := e.sched.EnsureRunShellTab(t.Context(), run.ID, "tab-1", 100, 30); err != nil {
		t.Fatalf("EnsureRunShellTab: %v", err)
	}
	active := e.sched.cfg.PTY.ActiveSessions("run-shell:" + string(run.ID) + ":")
	if len(active) != 1 || active[0] != ptyhost.RunShellSession(run.ID, "tab-1") {
		t.Fatalf("active shell sessions = %v", active)
	}
	calls := e.rt.execTTYCalls()
	if len(calls) != 1 || strings.Join(calls[0].argv, " ") != "/bin/bash -l" || calls[0].workDir != e.cfg.WorktreeMount {
		t.Fatalf("ExecTTY calls = %+v, want bash in %q", calls, e.cfg.WorktreeMount)
	}
}

func TestEnsureRunShellTabFallsBackToSh(t *testing.T) {
	t.Parallel()
	e := newTerminalTestEnv(t, nil)
	run, _ := e.launchFake(t, "shell fallback")
	e.sched.cfg.Runtime.(*terminalTestRuntime).failBash = true

	if err := e.sched.EnsureRunShellTab(t.Context(), run.ID, "fallback", 80, 24); err != nil {
		t.Fatalf("EnsureRunShellTab fallback: %v", err)
	}
	calls := e.rt.execTTYCalls()
	if len(calls) != 2 || strings.Join(calls[1].argv, " ") != "/bin/sh -l" {
		t.Fatalf("ExecTTY fallback calls = %+v", calls)
	}
}

func TestEnsureRunShellTabRejectsInvalidAndMissingRuns(t *testing.T) {
	t.Parallel()
	e := newTerminalTestEnv(t, nil)
	if err := e.sched.EnsureRunShellTab(t.Context(), "missing", "tab", 80, 24); !errors.Is(err, ptyhost.ErrNoSession) {
		t.Fatalf("missing session error = %v, want ErrNoSession", err)
	}
	run, _ := e.launchFake(t, "shell validation")
	if err := e.sched.EnsureRunShellTab(t.Context(), run.ID, "Bad_tab", 80, 24); err == nil || !strings.Contains(err.Error(), "tab") {
		t.Fatalf("invalid tab error = %v", err)
	}
}

func TestEnsureRunShellTabWaitsForRecovery(t *testing.T) {
	t.Parallel()
	e := newTerminalTestEnv(t, nil)
	run, _ := e.launchFake(t, "recover shell")
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	delete(e.sched.runs, run.ID)
	e.sched.mu.Unlock()
	go func() {
		time.Sleep(75 * time.Millisecond)
		e.sched.mu.Lock()
		e.sched.runs[run.ID] = entry
		e.sched.mu.Unlock()
	}()

	if err := e.sched.EnsureRunShellTab(t.Context(), run.ID, "recovered", 80, 24); err != nil {
		t.Fatalf("EnsureRunShellTab during recovery: %v", err)
	}
}

func TestEnsureRunShellTabCreatesAndReconnectsForStalledLiveRun(t *testing.T) {
	t.Parallel()
	e := newTerminalTestEnv(t, nil)
	run, _ := e.launchFake(t, "stalled shell")
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	err := e.sched.transitionLocked(t.Context(), run.ID, entry.workspaceID, entry.status, domain.RunNeedsAttention, "stalled: test", "")
	e.sched.mu.Unlock()
	if err != nil {
		t.Fatalf("mark run stalled: %v", err)
	}

	if err := e.sched.EnsureRunShellTab(t.Context(), run.ID, "stalled", 80, 24); err != nil {
		t.Fatalf("create shell for stalled run: %v", err)
	}
	if err := e.sched.EnsureRunShellTab(t.Context(), run.ID, "stalled", 80, 24); err != nil {
		t.Fatalf("reconnect shell for stalled run: %v", err)
	}
	if got := len(e.rt.execTTYCalls()); got != 1 {
		t.Fatalf("ExecTTY calls = %d, want 1 after reconnect", got)
	}
}

func TestEnsureRunShellTabEnforcesFourTabLimitAndIsIdempotent(t *testing.T) {
	t.Parallel()
	e := newTerminalTestEnv(t, nil)
	run, _ := e.launchFake(t, "shell limit")
	for _, tab := range []string{"one", "two", "three", "four"} {
		if err := e.sched.EnsureRunShellTab(t.Context(), run.ID, tab, 80, 24); err != nil {
			t.Fatalf("EnsureRunShellTab(%q): %v", tab, err)
		}
	}
	if err := e.sched.EnsureRunShellTab(t.Context(), run.ID, "five", 80, 24); !errors.Is(err, ErrRunShellTabLimit) {
		t.Fatalf("fifth tab error = %v", err)
	}
	if err := e.sched.EnsureRunShellTab(t.Context(), run.ID, "one", 80, 24); err != nil {
		t.Fatalf("idempotent EnsureRunShellTab: %v", err)
	}
	if got := len(e.rt.execTTYCalls()); got != 4 {
		t.Fatalf("ExecTTY calls after idempotent ensure = %d, want 4", got)
	}
}

func TestEnsureRunShellTabRejectsPausedStalledRun(t *testing.T) {
	t.Parallel()
	e := newTerminalTestEnv(t, nil)
	run, _ := e.launchFake(t, "paused shell")
	e.sched.mu.Lock()
	entry := e.sched.runs[run.ID]
	err := e.sched.transitionLocked(t.Context(), run.ID, entry.workspaceID, entry.status, domain.RunNeedsAttention, "stalled: test", "")
	entry.paused = true
	e.sched.mu.Unlock()
	if err != nil {
		t.Fatalf("mark run stalled: %v", err)
	}
	if err := e.sched.EnsureRunShellTab(t.Context(), run.ID, "paused", 80, 24); !errors.Is(err, ptyhost.ErrNoSession) {
		t.Fatalf("paused session error = %v, want ErrNoSession", err)
	}
}

// The end of a session whose agent exited stops its shell tabs, and their
// records go with its checkout once its work is on its branch.
func TestFinalizeStopsRunShellTabs(t *testing.T) {
	t.Parallel()
	e := newTerminalTestEnv(t, nil)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "shell cleanup", "fake", domain.LaunchHeadless)
	if err != nil {
		t.Fatal(err)
	}
	c := e.rt.byName(string(run.ID))
	if err := e.sched.EnsureRunShellTab(t.Context(), run.ID, "cleanup", 80, 24); err != nil {
		t.Fatalf("EnsureRunShellTab: %v", err)
	}
	shells := "run-shell:" + string(run.ID) + ":"
	if active := e.sched.cfg.PTY.ActiveSessions(shells); len(active) != 1 {
		t.Fatalf("shell tabs before the agent exited = %v, want one", active)
	}
	c.exitNow(0)
	e.waitStoreStatus(t, run.ID, domain.RunCompleted)
	e.waitEnded(t, run.ID)
	if active := e.sched.cfg.PTY.ActiveSessions(shells); len(active) != 0 {
		t.Fatalf("shell tabs after the end = %v, want none", active)
	}
	if _, err := os.Stat(run.Worktree); !os.IsNotExist(err) {
		t.Fatalf("checkout after the end: %v, want it removed", err)
	}
	if _, err := e.sched.LookupDevelopmentTerminal(t.Context(), run.ID, "cleanup"); !errors.Is(err, ptyhost.ErrNoSession) {
		t.Fatalf("the shell tab's record after its checkout went: %v, want it gone with the checkout", err)
	}
}
func TestRunShellReservationAdoptionSurvivesConcurrentRollback(t *testing.T) {
	e := newTerminalTestEnv(t, nil)
	run, _ := e.launchFake(t, "shell reservation")

	first, err := e.sched.EnsureRunShellTabReserved(t.Context(), run.ID, "shared", 80, 24)
	if err != nil {
		t.Fatalf("first reservation: %v", err)
	}
	second, err := e.sched.EnsureRunShellTabReserved(t.Context(), run.ID, "shared", 80, 24)
	if err != nil {
		t.Fatalf("second reservation: %v", err)
	}
	if err := first.Rollback(t.Context()); err != nil {
		t.Fatalf("loser rollback: %v", err)
	}
	second.Adopt()
	active := e.sched.cfg.PTY.ActiveSessions("run-shell:" + string(run.ID) + ":")
	if len(active) != 1 || active[0] != ptyhost.RunShellSession(run.ID, "shared") {
		t.Fatalf("accepted shell was stopped by loser rollback: %v", active)
	}
}

func TestEnsureRunShellTabRejectsCompletedRun(t *testing.T) {
	t.Parallel()
	e := newTerminalTestEnv(t, nil)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "completed shell", "fake", domain.LaunchHeadless)
	if err != nil {
		t.Fatal(err)
	}
	c := e.rt.byName(string(run.ID))
	c.exitNow(0)
	e.waitStoreStatus(t, run.ID, domain.RunCompleted)

	if err := e.sched.EnsureRunShellTab(t.Context(), run.ID, "completed", 80, 24); !errors.Is(err, ptyhost.ErrNoSession) {
		t.Fatalf("completed session error = %v, want ErrNoSession", err)
	}
	if got := len(e.rt.execTTYCalls()); got != 0 {
		t.Fatalf("ExecTTY calls = %d, want none for completed session", got)
	}
}

func TestEnsureRunShellUsesLiveSidecarBeforeRecoveryRegistersRun(t *testing.T) {
	t.Parallel()
	e := newTerminalTestEnv(t, nil)
	run, _ := e.launchFake(t, "recover sidecar shell")
	e.sched.mu.Lock()
	delete(e.sched.runs, run.ID)
	e.sched.mu.Unlock()

	if err := e.sched.EnsureRunShellTab(t.Context(), run.ID, "recovery-sidecar", 80, 24); err != nil {
		t.Fatalf("EnsureRunShellTab from live sidecar: %v", err)
	}
	if got := len(e.rt.execTTYCalls()); got != 1 {
		t.Fatalf("ExecTTY calls = %d, want 1", got)
	}
}
