package scheduler

import (
	"maps"
	"os"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/agentstatus"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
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
	request := domain.RunInputRequest{ID: "permission-1", SessionID: "session-1", Kind: "permission"}
	before := time.Now().UTC()
	if err := e.sched.ReportAgentState(ctx, run.ID, permissionInput("open")); err != nil {
		t.Fatal(err)
	}
	opened, ok := e.sched.InputOpened(run.ID)[request]
	if !ok || opened.Before(before) || opened.After(time.Now().UTC()) {
		t.Fatalf("opened at %v (known %v), want now", opened, ok)
	}
	same := func(what string, s *Scheduler) {
		t.Helper()
		if got, ok := s.InputOpened(run.ID)[request]; !ok || !got.Equal(opened) {
			t.Fatalf("%s: opened at %v (known %v), want %v still", what, got, ok, opened)
		}
	}
	time.Sleep(20 * time.Millisecond)
	if err := e.sched.ReportAgentState(ctx, run.ID, permissionInput("open")); err != nil {
		t.Fatal(err)
	}
	same("the same request reported again", e.sched)
	// The same id and kind in another session of the agent is another
	// request, with its own time.
	other := domain.RunInputRequest{ID: "permission-1", SessionID: "session-2", Kind: "permission"}
	if err := e.sched.ReportAgentState(ctx, run.ID, agentstatus.Report{InputUpdates: []domain.RunInputUpdate{{
		Operation: "open", SessionID: other.SessionID, Kind: other.Kind, ID: other.ID}}}); err != nil {
		t.Fatal(err)
	}
	second := e.sched.InputOpened(run.ID)[other]
	if !second.After(opened) {
		t.Fatalf("the other session's request opened at %v, want later than %v", second, opened)
	}
	same("a second request", e.sched)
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
	if got := next.InputOpened(run.ID)[other]; !got.Equal(second) {
		t.Fatalf("a restart: the other request opened at %v, want %v still", got, second)
	}
	// A Standard session is not adopted: a dialog it dismisses and opens
	// again under the same id is a new one, restart or not.
	replay := func(turnStart bool) {
		t.Helper()
		for _, report := range []agentstatus.Report{
			{InputUpdates: []domain.RunInputUpdate{{Operation: "replace", Requests: []domain.RunInputRequest{}}}},
			{State: agentstatus.Working, TurnStart: turnStart},
			{InputUpdates: []domain.RunInputUpdate{{Operation: "replace", Requests: []domain.RunInputRequest{request, other}}}},
		} {
			if err := next.ReportAgentState(ctx, run.ID, report); err != nil {
				t.Fatal(err)
			}
		}
	}
	// An adopted Enhanced session reports no request, the turn it was in,
	// then the same requests again: they are the ones the restart restored.
	next.mu.Lock()
	entry := next.runs[run.ID]
	if entry.inputRestored != nil || !entry.inputRestoredUntil.IsZero() {
		next.mu.Unlock()
		t.Fatalf("restored %v until %v, want nothing for a Standard session and no window before a replay begins", entry.inputRestored, entry.inputRestoredUntil)
	}
	entry.inputRestored = maps.Clone(entry.inputOpened)
	next.mu.Unlock()
	reopen := agentstatus.Report{InputUpdates: []domain.RunInputUpdate{{Operation: "replace", Requests: []domain.RunInputRequest{request, other}}}}
	for _, report := range []agentstatus.Report{
		{InputUpdates: []domain.RunInputUpdate{{Operation: "replace", Requests: []domain.RunInputRequest{}}}},
		{State: agentstatus.Working, TurnStart: true},
	} {
		if err := next.ReportAgentState(ctx, run.ID, report); err != nil {
			t.Fatal(err)
		}
	}
	// A replay that cannot be stored is made again, and is the same replay.
	stored := next.sidecarPath(run.ID)
	if err := os.Rename(stored, stored+".aside"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(stored, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := next.ReportAgentState(ctx, run.ID, reopen); err == nil {
		t.Fatal("a report was stored over a directory")
	}
	if err := os.Remove(stored); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(stored+".aside", stored); err != nil {
		t.Fatal(err)
	}
	if err := next.ReportAgentState(ctx, run.ID, reopen); err != nil {
		t.Fatal(err)
	}
	same("the adopted session's replay", next)
	// Once replayed, or once the window has passed, the same sequence is a
	// dialog closed and opened again.
	time.Sleep(20 * time.Millisecond)
	replay(false)
	if again := next.InputOpened(run.ID)[request]; !again.After(opened) {
		t.Fatalf("closed and opened again at %v, want later than %v", again, opened)
	}
	opened = next.InputOpened(run.ID)[request]
	if err := next.ReportAgentState(ctx, run.ID, agentstatus.Report{InputUpdates: []domain.RunInputUpdate{{
		Operation: "close", SessionID: other.SessionID, Kind: other.Kind, ID: other.ID}}}); err != nil {
		t.Fatal(err)
	}
	same("the other request answered", next)

	// Answered, the agent works on; a request it opens in a later turn is a
	// new one, whatever its id.
	if err := next.ReportAgentState(ctx, run.ID, agentstatus.Report{State: agentstatus.Working, TurnStart: true}); err != nil {
		t.Fatal(err)
	}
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
	if again := next.InputOpened(run.ID)[request]; !again.After(opened) {
		t.Fatalf("asked again at %v, want later than %v", again, opened)
	}
}
