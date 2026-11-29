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

// An Enhanced Claude Code session ends its turn with work running in the
// background: a shell command in one session, a subagent in another. The
// work runs until a file exists that only the turn of a plain message sent
// then creates, so the model must take that message while the work runs.
// Claude Code then reports back on the ended work in a turn of its own, and
// a second message reaches the model after it.
func TestIntegrationClaudeQueuedMessage(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	r := startRealAgents(ctx, t, nil)

	for _, left := range []string{"shell", "subagent"} {
		t.Run(left, func(t *testing.T) {
			a := &realAgentRun{srv: r.srv, ctrl: r.ctrl, model: r.model, workspace: string(r.e.ws.ID), agent: "claude", mode: domain.LaunchACP, marker: "queued-" + left}
			latch := "/tmp/" + a.marker + "-release"
			hold := step{command: "until [ -e " + latch + " ]; do sleep 1; done", background: true}
			if left == "subagent" {
				hold.background = false
				r.model.script(a.marker+"/sub", hold)
				hold = step{subagent: subagentTagged(a.marker+"/sub") + " run the subagent's step.", background: true}
			}
			first := a.marker + "/first"
			r.model.script(first, hold, step{command: reportCommand("answered", first)})
			r.launch(t, a, tagged(first)+" do the scripted steps.")
			// The turn ends only if the work went to the background: nothing
			// has released it yet.
			a.waitFor(ctx, t, "the first turn's end with the work still running", func() bool { return a.turnEnds(t, false) >= 1 })

			send := func(turn string, steps ...step) {
				t.Helper()
				r.model.script(turn, append(steps, step{command: reportCommand("answered", turn)})...)
				var posted protocol.RunRoomPostResult
				if err := r.ctrl.Call(protocol.MethodRunInject, protocol.RunInjectParams{
					RunID: a.run.ID, Message: tagged(turn) + " do the scripted steps.", IdempotencyKey: turn,
				}, &posted); err != nil {
					t.Fatalf("run.inject %s: %v", turn, err)
				}
				t.Logf("%s: receipt %q outcome %q", turn, posted.Receipt, posted.Outcome)
				a.waitFor(ctx, t, "the model's request carrying "+turn, func() bool {
					return r.model.saw(tagged(turn), "do the scripted steps")
				})
			}
			reported := a.turnEnds(t, true)
			send(a.marker+"/while-running", step{command: "touch " + latch})
			a.waitFor(ctx, t, "Claude Code's own turn reporting back on the released work", func() bool { return a.turnEnds(t, true) > reported })
			send(a.marker + "/after-it-ended")
		})
	}
}

// turnEnds counts the session's ended turns: those Claude Code ran on its
// own when autonomous, those a prompt started otherwise.
func (a *realAgentRun) turnEnds(t *testing.T, autonomous bool) int {
	t.Helper()
	page, err := a.srv.srv.sched.ACPHistory(domain.RunID(a.run.ID), 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, it := range page.Items {
		if it.Kind == acphost.KindTurnEnd && it.Autonomous == autonomous {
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
