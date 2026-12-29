//go:build integration

package server

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// An Enhanced Claude Code session ends its turn with a shell command running
// in the background until a file exists. Only the turn of a plain message
// sent then creates the file, so the agent must take that message while the
// command runs, and that turn reports only once the command has run to its
// end. A second message, sent after that report, reaches the agent whether
// Claude Code reported back on the command inside the first message's turn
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

	var posts []string
	post := func(turn string, work step) string {
		t.Helper()
		r.model.script(turn, work, step{command: reportCommand("answered", turn)})
		var posted protocol.RunRoomPostResult
		if err := r.ctrl.Call(protocol.MethodRunInject, protocol.RunInjectParams{
			RunID: a.run.ID, Message: said(turn), IdempotencyKey: turn,
		}, &posted); err != nil {
			t.Fatalf("run.inject %s: %v", turn, err)
		}
		posts = append(posts, turn)
		t.Logf("%s: receipt %q outcome %q", turn, posted.Receipt, posted.Outcome)
		return posted.Outcome
	}
	reported := func(turn string) {
		t.Helper()
		a.waitFor(ctx, t, "the report the agent makes in "+turn, func() bool { return len(a.receipts(t, turn)) > 0 })
	}
	run := domain.RunID(a.run.ID)
	whileRunning, afterEnd := a.marker+"/while-running", a.marker+"/after-it-ended"
	// The same shell reports once the command has run to its end, which only
	// this release allows; a wait cut short reports nothing.
	post(whileRunning, step{command: "touch " + latch + "; until [ -e " + latch + "-done ]; do sleep 1; done; " + reportCommand("answered", finished)})
	reported(finished)
	reported(whileRunning)
	post(afterEnd, step{command: "true"})
	reported(afterEnd)

	// A message sent while a prompt's turn works is queued behind it, and
	// starts a turn of its own, once, when that turn has ended.
	quiesce(ctx, t, r.srv.srv, run)
	held, behind := a.marker+"/held", a.marker+"/behind-a-turn"
	// Claude Code refuses a shell call that only sleeps, so the model holds
	// its answer, and the turn with it, until the message's outcome is read.
	release := make(chan struct{})
	free := sync.OnceFunc(func() { close(release) })
	defer free()
	post(held, step{command: "true", hold: release})
	outcome := post(behind, step{command: "true"})
	free()
	if outcome != acphost.OutcomeQueued {
		t.Fatalf("a message sent while a turn works had outcome %q, want %q\nsession items:\n%s", outcome, acphost.OutcomeQueued, a.items(t, 20))
	}
	reported(behind)
	quiesce(ctx, t, r.srv.srv, run)
	page, err := a.srv.srv.sched.ACPHistory(run, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	heldEnd, behindAt, got := -1, -1, map[string]int{}
	for i, it := range page.Items {
		if it.Kind == acphost.KindTurnEnd && got[held] > 0 && heldEnd < 0 {
			heldEnd = i
		}
		if it.Kind != acphost.KindMessage || it.Message.Role != "user" {
			continue
		}
		for _, turn := range posts {
			got[turn] += strings.Count(it.Message.Text, said(turn))
		}
		if got[behind] > 0 && behindAt < 0 {
			behindAt = i
		}
	}
	for _, turn := range posts {
		if got[turn] != 1 {
			t.Errorf("the agent was given %s whole %d times, want once", turn, got[turn])
		}
	}
	if heldEnd < 0 || behindAt < heldEnd || len(a.receipts(t, held)) == 0 {
		t.Errorf("the queued message reached the agent at item %d; the turn it waited for ended at %d, with %d reports", behindAt, heldEnd, len(a.receipts(t, held)))
	}
	if t.Failed() {
		t.Logf("session items:\n%s", a.items(t, 40))
	}
}

// said is the message a test posts to have the agent run a script.
func said(script string) string { return tagged(script) + " do the scripted steps." }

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
