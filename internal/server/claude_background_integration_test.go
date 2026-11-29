//go:build integration

package server

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// An Enhanced Claude Code session ends its turn with a shell command running
// in the background until a file exists. Only the turn of a plain message
// sent then creates the file, so the agent must take that message while the
// command runs. Claude Code then reports back on the ended command in a turn
// of its own, and a second message reaches the agent after it.
func TestIntegrationClaudeQueuedMessage(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	r := startRealAgents(ctx, t, nil)
	a := &realAgentRun{srv: r.srv, ctrl: r.ctrl, model: r.model, workspace: string(r.e.ws.ID), agent: "claude", mode: domain.LaunchACP, marker: "queued"}
	latch, first, finished := "/tmp/queued-release", a.marker+"/first", a.marker+"/work-finished"
	r.model.script(first,
		step{command: "until [ -e " + latch + " ]; do sleep 1; done; touch " + latch + "-done", background: true},
		step{command: reportCommand("answered", first)})
	r.launch(t, a, tagged(first)+" do the scripted steps.")
	// The turn ends only if the command went to the background: nothing has
	// released it yet.
	a.waitFor(ctx, t, "the first turn's end", func() bool { return a.turnEnds(t) >= 1 })

	send := func(turn string, work step) {
		t.Helper()
		r.model.script(turn, work, step{command: reportCommand("answered", turn)})
		var posted protocol.RunRoomPostResult
		if err := r.ctrl.Call(protocol.MethodRunInject, protocol.RunInjectParams{
			RunID: a.run.ID, Message: tagged(turn) + " do the scripted steps.", IdempotencyKey: turn,
		}, &posted); err != nil {
			t.Fatalf("run.inject %s: %v", turn, err)
		}
		t.Logf("%s: receipt %q outcome %q", turn, posted.Receipt, posted.Outcome)
		a.waitFor(ctx, t, "the report the agent makes in "+turn, func() bool { return len(a.receipts(t, turn)) > 0 })
	}
	reported := a.taskTurns(t)
	send(a.marker+"/while-running", step{command: "touch " + latch})
	a.waitFor(ctx, t, "Claude Code's own turn reporting back on the released command", func() bool { return a.taskTurns(t) > reported })
	// Reported only when the command ran to its end after the release.
	send(a.marker+"/after-it-ended", step{command: "test -e " + latch + "-done && " + reportCommand("answered", finished)})
	if len(a.receipts(t, finished)) == 0 {
		t.Errorf("the command did not run to its end after the message's turn released it")
	}
}

// turnEnds counts the session's ended turns that a prompt started.
func (a *realAgentRun) turnEnds(t *testing.T) int {
	t.Helper()
	return a.ended(t, func(it acphost.Item) bool { return !it.Autonomous })
}

// taskTurns counts the ended turns Claude Code ran on its own to report
// back on a background task.
func (a *realAgentRun) taskTurns(t *testing.T) int {
	t.Helper()
	return a.ended(t, func(it acphost.Item) bool { return it.Autonomous && it.Origin == "task-notification" })
}

func (a *realAgentRun) ended(t *testing.T, match func(acphost.Item) bool) int {
	t.Helper()
	page, err := a.srv.srv.sched.ACPHistory(domain.RunID(a.run.ID), 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, it := range page.Items {
		if it.Kind == acphost.KindTurnEnd && match(it) {
			n++
		}
	}
	return n
}

// items are the session's last n history items, cut short.
func (a *realAgentRun) items(t *testing.T, n int) string {
	t.Helper()
	page, err := a.srv.srv.sched.ACPHistory(domain.RunID(a.run.ID), 0, 0)
	if err != nil {
		return "ACP history: " + err.Error()
	}
	items := page.Items
	if len(items) > n {
		items = items[len(items)-n:]
	}
	var out []byte
	for _, it := range items {
		raw, _ := json.Marshal(it)
		if len(raw) > 400 {
			raw = raw[:400]
		}
		out = append(append(out, raw...), '\n')
	}
	return string(out)
}
