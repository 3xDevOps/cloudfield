//go:build integration

package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// An Enhanced Claude Code session ends its turn with a shell command running
// in the background until a file exists. Only the turn of a plain message
// sent then creates the file, so the agent must take that message while the
// command runs. A second message reaches the agent after the command ended,
// whether Claude Code reported back on it inside the first message's turn
// or in a turn of its own. A message sent while a prompt's turn works waits
// for that turn's end and then reaches the agent once.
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

	post := func(turn string, work step) string {
		t.Helper()
		r.model.script(turn, work, step{command: reportCommand("answered", turn)})
		var posted protocol.RunRoomPostResult
		if err := r.ctrl.Call(protocol.MethodRunInject, protocol.RunInjectParams{
			RunID: a.run.ID, Message: tagged(turn) + " do the scripted steps.", IdempotencyKey: turn,
		}, &posted); err != nil {
			t.Fatalf("run.inject %s: %v", turn, err)
		}
		t.Logf("%s: receipt %q outcome %q", turn, posted.Receipt, posted.Outcome)
		return posted.Outcome
	}
	reported := func(turn string) {
		t.Helper()
		a.waitFor(ctx, t, "the report the agent makes in "+turn, func() bool { return len(a.receipts(t, turn)) > 0 })
	}
	whileRunning, afterEnd := a.marker+"/while-running", a.marker+"/after-it-ended"
	post(whileRunning, step{command: "touch " + latch})
	reported(whileRunning)
	// Reported once the command has run to its end after the release.
	post(afterEnd, step{command: "until [ -e " + latch + "-done ]; do sleep 1; done; " + reportCommand("answered", finished)})
	reported(afterEnd)
	if len(a.receipts(t, finished)) == 0 {
		t.Errorf("the command did not run to its end after the message's turn released it")
	}

	// A message sent while a prompt's turn works is queued behind it, and
	// starts a turn of its own, once, when that turn has ended.
	held, behind := a.marker+"/held", a.marker+"/behind-a-turn"
	post(held, step{command: "sleep 30"})
	if outcome := post(behind, step{command: "true"}); outcome != acphost.OutcomeQueued {
		t.Fatalf("a message sent while a turn works had outcome %q, want %q", outcome, acphost.OutcomeQueued)
	}
	reported(behind)
	page, err := a.srv.srv.sched.ACPHistory(domain.RunID(a.run.ID), 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	heldAt, heldEnd, behindAt, deliveries := -1, -1, -1, 0
	for i, it := range page.Items {
		switch {
		case it.Kind == acphost.KindMessage && it.Message.Role == "user" && strings.Contains(it.Message.Text, tagged(held)):
			heldAt = i
		case it.Kind == acphost.KindTurnEnd && heldAt >= 0 && heldEnd < 0:
			heldEnd = i
		case it.Kind == acphost.KindMessage && it.Message.Role == "user" && strings.Contains(it.Message.Text, tagged(behind)):
			behindAt = i
			deliveries++
		}
	}
	if deliveries != 1 || heldEnd < 0 || behindAt < heldEnd || len(a.receipts(t, held)) == 0 {
		t.Errorf("the queued message reached the agent %d times, at item %d; the turn it waited for began at %d and ended at %d, with %d reports\nsession items:\n%s",
			deliveries, behindAt, heldAt, heldEnd, len(a.receipts(t, held)), a.items(t, 20))
	}
}

// turnEnds counts the session's ended turns that a prompt started.
func (a *realAgentRun) turnEnds(t *testing.T) int {
	t.Helper()
	return a.ended(t, func(it acphost.Item) bool { return !it.Autonomous })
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
