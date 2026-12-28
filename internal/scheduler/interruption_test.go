package scheduler

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

func TestAgentInterruptionDoesNotRenewTheDeadVMConsole(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 5, 8, 12, 30, 0, 0, time.UTC)
	now := start
	cfg := Config{StateDir: t.TempDir(), Runtime: vmRuntime{}, Now: func() time.Time { return now }}
	s := &Scheduler{cfg: cfg}
	const run = "run-a"
	tail := bytes.Repeat([]byte("x"), runtime.ConsoleTailBytes)
	if err := s.recordInterruption(run, runtime.Failure{Reason: "VM stopped", Console: append([]byte("omit"), tail...)}); err != nil {
		t.Fatal(err)
	}
	now = start.Add(6 * 24 * time.Hour)
	if err := s.recordInterruption(run, runtime.Failure{Reason: "agent exited 1"}); err != nil {
		t.Fatal(err)
	}
	s = &Scheduler{cfg: cfg}
	s.sweepConsoles(t.Context())
	if got := s.LastInterruption(run, true); got == nil || got.Reason != "agent exited 1" || got.ConsoleUntil != "2026-05-15T12:30:00Z" {
		t.Fatalf("after the agent stopped: %+v", got)
	}
	if got, err := s.RunConsole(run); err != nil || !bytes.Equal(got, tail) {
		t.Fatalf("retained %d bytes, %v; want just the last 64 KiB", len(got), err)
	}
	now = start.Add(7 * 24 * time.Hour)
	if _, err := s.RunConsole(run); !os.IsNotExist(err) {
		t.Fatalf("expired console before sweep: %v", err)
	}
	if got := s.LastInterruption(run, true); got == nil || got.ConsoleUntil != "" || got.Reason != "agent exited 1" {
		t.Fatalf("after console expiry: %+v", got)
	}
	s = &Scheduler{cfg: cfg}
	s.sweepConsoles(t.Context())
	if _, err := os.Stat(filepath.Join(s.interruptionDir(), run+".console")); !os.IsNotExist(err) {
		t.Fatalf("expired console on disk after restart: %v", err)
	}
}

func TestConsoleRequiresMatchingSessionAndVM(t *testing.T) {
	t.Parallel()
	s := &Scheduler{cfg: Config{StateDir: t.TempDir(), Runtime: vmRuntime{}, Now: time.Now}}
	if err := s.recordInterruption("one", runtime.Failure{Reason: "VM stopped", Console: []byte("private")}); err != nil {
		t.Fatal(err)
	}
	for _, ext := range []string{".json", ".console"} {
		if err := os.Link(filepath.Join(s.interruptionDir(), "one"+ext), filepath.Join(s.interruptionDir(), "two"+ext)); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []domain.RunID{"two", "../interruptions/one"} {
		if _, err := s.RunConsole(id); !os.IsNotExist(err) || s.LastInterruption(id, true) != nil {
			t.Fatalf("another session's diagnostics visible as %s: %v", id, err)
		}
	}
	docker := &Scheduler{cfg: Config{StateDir: s.cfg.StateDir, Now: time.Now}}
	if _, err := docker.RunConsole("one"); !os.IsNotExist(err) {
		t.Fatalf("without VM runtime: %v", err)
	}
	if err := s.recordInterruption("one", runtime.Failure{Reason: "VM stopped again", Console: []byte{}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RunConsole("one"); !os.IsNotExist(err) {
		t.Fatalf("old console still available after a new VM stopped without output: %v", err)
	}
}

func TestDeletingTheSessionRemovesItsDiagnostics(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, func(c *Config) { c.Runtime = vmFakeRuntime{c.Runtime.(*fakeRuntime)} })
	run := &domain.Run{WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "done", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunFailed, CreatedAt: time.Now().UTC()}
	if err := e.db.CreateRun(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.recordInterruption(run.ID, runtime.Failure{Reason: "VM stopped", Console: []byte("private")}); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.DeleteRun(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.sched.RunConsole(run.ID); !os.IsNotExist(err) || e.sched.LastInterruption(run.ID, true) != nil {
		t.Fatalf("diagnostics retained after deletion: %v", err)
	}
}
