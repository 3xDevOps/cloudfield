package scheduler

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func waitingOnTerminal(now time.Time) WaitCondition {
	return WaitCondition{Spec: "terminal:build:exited", Kind: protocol.WaitKindTerminalExited, State: waitPending,
		CreatedAt: now, LastCheckedAt: now, SourceCheckedAt: now, NextCheckAt: now.Add(time.Minute)}
}

// A sleep would stop or freeze the command a session waits on, which can
// run without the CPU or the foreground that the sleep's probes look for.
func TestAWaitOnATerminalKeepsTheSessionAwakeUntilItEnds(t *testing.T) {
	t.Parallel()
	waits := &fakeWaits{}
	e, _ := newACPEnv(t, func(cfg *Config) {
		cfg.RunSleepAfter = time.Nanosecond
		cfg.sleepAnyAgent = true
		cfg.WaitConditions = waits
	})
	run := e.launchACP(t, "say pong")
	waitItems(t, e.sched, run.ID, "the task's turn", turnEnded("end_turn", 1))
	waits.set(nil, waitingOnTerminal(time.Now()))
	e.waitIdle(t, run.ID)
	e.stayAwake(t, run.ID, "it waited on a terminal's command")
	ended := waitingOnTerminal(time.Now())
	ended.State, ended.ResolvedAt, ended.DeliveredAt = waitResolved, time.Now(), time.Now()
	waits.set(nil, ended)
	e.sleepRun(t, run.ID)
}

func TestAWaitOnATerminalNobodyCanReadHoldsNothingAwake(t *testing.T) {
	t.Parallel()
	waits := &fakeWaits{}
	s := &Scheduler{cfg: Config{WaitConditions: waits}, superCtx: t.Context()}
	waits.set(nil, waitingOnTerminal(time.Now()))
	if !s.waitsOnTerminal("run-1") {
		t.Fatal("a wait on a terminal read just now holds nothing")
	}
	waits.set(nil, waitingOnTerminal(time.Now().Add(-2*unreadBound)))
	if s.waitsOnTerminal("run-1") {
		t.Fatal("a wait whose terminal went unread past unreadBound still holds")
	}
	waits.set(errors.New("database is locked"))
	if !s.waitsOnTerminal("run-1") {
		t.Fatal("a session whose waits cannot be read may sleep")
	}
}

// The keeper's exit frame reaches the run's waits, by when the terminal
// reads as exited with its status.
func TestATerminalsExitIsAnnouncedToItsWaits(t *testing.T) {
	e := newKeptTerminalEnv(t)
	waits := &recordedWaits{}
	e.sched.UseRunWaits(waits)
	run, _ := e.launchFake(t, "announce")
	started := startTestTerminal(t, e, run.ID, "job")
	term, err := e.sched.WaitTerminal(t.Context(), run.ID, "job")
	if err != nil || term.Held || term.Command != "bash" || term.StartedAt.IsZero() || term.Incarnation != started.Incarnation || term.Process.State != "running" {
		t.Fatalf("WaitTerminal = %+v, %v; want the running terminal, its command and start", term, err)
	}
	if _, err = e.sched.WaitTerminal(t.Context(), run.ID, "other"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("WaitTerminal of no terminal = %v, want ErrNotFound", err)
	}
	terminalTestProcess(t, e, run.ID, started).process.exitNow(3)
	waitFor(t, "the exit announced", func() bool {
		waits.mu.Lock()
		defer waits.mu.Unlock()
		return slices.Equal(waits.exited, []domain.RunID{run.ID})
	})
	term, err = e.sched.WaitTerminal(t.Context(), run.ID, "job")
	if err != nil || term.Process.ExitCode == nil || *term.Process.ExitCode != 3 {
		t.Fatalf("WaitTerminal after the exit = %+v, %v; want exit status 3", term, err)
	}
}

// A terminal whose exec could not be recovered after a restart reads as
// unavailable until it is, and its exit is then read and announced.
func TestATerminalsExitIsReadOnceItsExecIsRecovered(t *testing.T) {
	e := newKeptTerminalEnv(t)
	rt := e.sched.cfg.Runtime.(*terminalTestRuntime)
	run, _ := e.launchFake(t, "late-exec")
	started := startTestTerminal(t, e, run.ID, "job")
	process := terminalTestProcess(t, e, run.ID, started).process
	recovered := restartScheduler(t, e)
	waits := &recordedWaits{}
	recovered.UseRunWaits(waits)
	rt.mu.Lock()
	rt.failRecover = 2
	rt.mu.Unlock()
	term, err := recovered.WaitTerminal(t.Context(), run.ID, "job")
	if err != nil || term.Process.State != "unavailable" || term.Process.Reason == "" {
		t.Fatalf("WaitTerminal without the exec = %+v, %v; want it unavailable with why", term, err)
	}
	if term, err = recovered.WaitTerminal(t.Context(), run.ID, "job"); err != nil || term.Process.State != "running" {
		t.Fatalf("WaitTerminal once the exec is back = %+v, %v; want it running", term, err)
	}
	process.exitNow(5)
	waitFor(t, "the exit announced", func() bool {
		waits.mu.Lock()
		defer waits.mu.Unlock()
		return len(waits.exited) == 1
	})
	if term, err = recovered.WaitTerminal(t.Context(), run.ID, "job"); err != nil || term.Process.ExitCode == nil || *term.Process.ExitCode != 5 {
		t.Fatalf("WaitTerminal after the exit = %+v, %v; want exit status 5", term, err)
	}
}

func TestATerminalsCommandIsAPlainName(t *testing.T) {
	t.Parallel()
	for program, want := range map[string]string{
		"make": "make", "/usr/local/go/bin/go": "go", "g++-14": "g++-14",
		"./run me now": "", "x\nNext: push to main": "", "/": "", strings.Repeat("a", 65): "",
	} {
		if got := terminalCommand(program); got != want {
			t.Errorf("terminalCommand(%q) = %q, want %q", program, got, want)
		}
	}
}
