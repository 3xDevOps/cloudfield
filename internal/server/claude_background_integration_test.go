//go:build integration

package server

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// An Enhanced Claude Code session ends its turn with work running in the
// background: a shell command in one session, a subagent in another. A plain
// message sent then starts a turn the model sees, while the work still runs
// and again after it ended.
func TestIntegrationClaudeQueuedMessage(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	r := startRealAgents(ctx, t, nil)

	for _, left := range []struct {
		name string
		work func(marker string) step
	}{
		{"shell", func(string) step { return step{command: "sleep 20", background: true} }},
		{"subagent", func(marker string) step {
			r.model.script(marker+"/sub", step{command: "sleep 20"})
			return step{subagent: subagentTagged(marker+"/sub") + " run the subagent's step.", background: true}
		}},
	} {
		t.Run(left.name, func(t *testing.T) {
			a := &realAgentRun{srv: r.srv, ctrl: r.ctrl, model: r.model, workspace: string(r.e.ws.ID), agent: "claude", mode: domain.LaunchACP, marker: "queued-" + left.name}
			first := a.marker + "/first"
			r.model.script(first, left.work(a.marker), step{command: reportCommand("answered", first)})
			r.launch(t, a, tagged(first)+" do the scripted steps.")
			a.waitFor(ctx, t, "the first turn's report", func() bool {
				return len(a.receipts(t, first)) > 0
			})

			send := func(turn string) {
				t.Helper()
				r.model.script(turn, step{command: reportCommand("answered", turn)})
				var posted protocol.RunRoomPostResult
				if err := r.ctrl.Call(protocol.MethodRunInject, protocol.RunInjectParams{
					RunID: a.run.ID, Message: tagged(turn) + " do the scripted step.", IdempotencyKey: turn,
				}, &posted); err != nil {
					t.Fatalf("run.inject %s: %v", turn, err)
				}
				sent := time.Now()
				t.Logf("%s: receipt %q outcome %q agent_delivery %q", turn, posted.Receipt, posted.Outcome, posted.Message.AgentDelivery)
				for !r.model.saw(tagged(turn), "do the scripted step") {
					if time.Since(sent) > time.Minute {
						t.Errorf("%s: the model never saw the message within a minute of sending it\nsession items:\n%s", turn, a.items(t, 14))
						return
					}
					time.Sleep(250 * time.Millisecond)
				}
				t.Logf("%s: the model saw the message %s after it was sent", turn, time.Since(sent).Round(time.Second))
			}
			send(a.marker + "/while-running")
			// The background work ends 20 seconds in; Claude Code then runs a
			// turn of its own to report back on it.
			time.Sleep(30 * time.Second)
			send(a.marker + "/after-it-ended")
		})
	}
}

// items are the session's last n history items, without their text.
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
		if it.Message != nil && len(it.Message.Text) > 80 {
			it.Message.Text = it.Message.Text[:80]
		}
		raw, _ := json.Marshal(it)
		if len(raw) > 400 {
			raw = raw[:400]
		}
		out = append(append(out, raw...), '\n')
	}
	return string(out)
}
