package scheduler

import (
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// A request keeps the time it opened: through a second request, through the
// stall check parking the quiet turn that waits on it, and through a
// restart. A request that closes and opens again is a new one.
func TestARequestKeepsWhenItOpened(t *testing.T) {
	t.Parallel()
	e := newReportingEnv(t, func(cfg *Config) { cfg.StallThreshold = time.Hour })
	ctx := t.Context()
	run, _ := e.launchReporting(t)
	e.waitStoreStatus(t, run.ID, domain.RunRunning)
	before := time.Now().UTC()
	if err := e.sched.ReportAgentState(ctx, run.ID, permissionInput("open")); err != nil {
		t.Fatal(err)
	}
	opened, ok := e.sched.InputOpened(run.ID)["permission-1"]
	if !ok || opened.Before(before) || opened.After(time.Now().UTC()) {
		t.Fatalf("opened at %v (known %v), want now", opened, ok)
	}
	same := func(what string, s *Scheduler) {
		t.Helper()
		if got, ok := s.InputOpened(run.ID)["permission-1"]; !ok || !got.Equal(opened) {
			t.Fatalf("%s: opened at %v (known %v), want %v still", what, got, ok, opened)
		}
	}
	time.Sleep(20 * time.Millisecond)
	if err := e.sched.ReportAgentState(ctx, run.ID, permissionInput("open")); err != nil {
		t.Fatal(err)
	}
	same("the same request reported again", e.sched)
	quietFor(t, e)
	if row := e.waitStoreStatus(t, run.ID, domain.RunNeedsAttention); row.Activity != domain.ActivityNeedsYou {
		t.Fatalf("the quiet turn parked as %s %q, want needs-you", row.Activity, row.Reason)
	}
	same("the quiet turn parked", e.sched)

	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := e.cfg
	cfg.PTY = newFakePTY()
	cfg.PTY.(*fakePTY).logDir = e.pty.logDir
	next, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = next.Close() })
	startScheduler(t, next)
	select {
	case <-next.RecoveryReady():
	case <-time.After(30 * time.Second):
		t.Fatal("recovery did not finish")
	}
	same("a restart", next)

	if err := next.ReportAgentState(ctx, run.ID, permissionInput("close")); err != nil {
		t.Fatal(err)
	}
	if got := next.InputOpened(run.ID); len(got) != 0 {
		t.Fatalf("after the answer: %v, want no request", got)
	}
	time.Sleep(20 * time.Millisecond)
	if err := next.ReportAgentState(ctx, run.ID, permissionInput("open")); err != nil {
		t.Fatal(err)
	}
	if again := next.InputOpened(run.ID)["permission-1"]; !again.After(opened) {
		t.Fatalf("asked again at %v, want later than %v", again, opened)
	}
}
