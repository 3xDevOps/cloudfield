package scheduler

import (
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/ptyhost"
)

func TestFailedExitReasonCarriesTheAgentsLastLine(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "migrate", "fake", domain.LaunchHeadless)
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	c := e.rt.byName(string(run.ID))
	c.output("applying 0042_add_invoice_index\r\n")
	c.output(`migration 0042_add_invoice_index failed: relation "invoices" does not exist` + "\r\n\r\n")
	c.output("Error: " + strings.Repeat("x", 300) + "\r\n")
	c.exitNow(1)

	row := e.waitStoreStatus(t, run.ID, domain.RunFailed)
	want := "agent exited 1: Error: " + strings.Repeat("x", 190) + "..."
	if row.Reason != want {
		t.Fatalf("reason = %q, want %q", row.Reason, want)
	}
}

func TestTerminalExitDetail(t *testing.T) {
	t.Parallel()
	host, err := ptyhost.New(ptyhost.Config{TranscriptDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = host.Close() })
	e := newTestEnv(t, func(cfg *Config) { cfg.PTY = host })
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "accents", "fake", domain.LaunchHeadless)
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	c := e.rt.byName(string(run.ID))
	c.output("working\r\n\x1b[120G\x1b[0mX\x1b[0m\u0301\r\n")
	c.exitNow(1)

	if row := e.waitStoreStatus(t, run.ID, domain.RunFailed); row.Reason != "agent exited 1: X\u0301" {
		t.Fatalf("reason = %q, want %q", row.Reason, "agent exited 1: X\u0301")
	}
}

func TestASessionEndsWithItsLastLineWhateverItsLetters(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	var runs []domain.RunID
	for _, task := range []string{"first", "second"} {
		run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, task, "fake", domain.LaunchHeadless)
		if err != nil {
			t.Fatalf("Launch: %v", err)
		}
		e.waitStoreStatus(t, run.ID, domain.RunRunning)
		runs = append(runs, run.ID)
	}
	c := e.rt.byName(string(runs[0]))
	c.output("ȺȾ Setup Script\r\n")
	c.exitNow(1)
	if row, want := e.waitStoreStatus(t, runs[0], domain.RunFailed), "agent exited 1: ȺȾ Setup Script failed"; row.Reason != want {
		t.Fatalf("reason = %q, want %q", row.Reason, want)
	}

	e.rt.byName(string(runs[1])).exitNow(0)
	if row := e.waitStoreStatus(t, runs[1], domain.RunCompleted); row.Reason != exitedCompletedReason {
		t.Fatalf("session %s reason = %q, want %q", runs[1], row.Reason, exitedCompletedReason)
	}
}

func TestFailedExitReasonWithoutOutput(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	run, err := e.sched.Launch(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "silent", "fake", domain.LaunchHeadless)
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	e.rt.byName(string(run.ID)).exitNow(3)

	if row := e.waitStoreStatus(t, run.ID, domain.RunFailed); row.Reason != "agent exited 3" {
		t.Fatalf("reason = %q, want agent exited 3", row.Reason)
	}
}
