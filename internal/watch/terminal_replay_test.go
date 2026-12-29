package watch

import "testing"

func TestTerminalExitReplayV1(t *testing.T) {
	h := newWaitHarness(t)
	run := h.run(h.ada, "Build")
	h.terms.set(run.ID, "build", "b1", runningProcess)
	h.mustReport(run, "terminal:build:exited")
	h.restart()
	h.pending(run.ID)
	h.terms.set(run.ID, "build", "b1", exitedWith(17))
	h.clock.advance(2 * waitTerminalPoll)
	h.svc.TerminalExited(run.ID)
	h.wakeHas(run.ID, "exited with exit status 17")
	h.restart()
	h.svc.TerminalExited(run.ID)
	h.clock.advance(2 * waitTerminalPoll)
	h.settle()
	if got := len(h.inbox.messages(run.ID)); got != 1 {
		t.Fatalf("got %d wakes after replay, want 1", got)
	}
}
