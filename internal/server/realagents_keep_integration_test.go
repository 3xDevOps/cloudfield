//go:build integration

package server

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// keepCases are TestIntegrationRealAgents' checks that a conversation
// outlives Claude Code's own cleanup, and that restoring one after /clear
// charges only what the agent spends after it.
func (r *realAgents) keepCases(ctx context.Context, t *testing.T) {
	// Not parallel: every Claude Code that starts in the member's home reads
	// and writes the one .last-cleanup, so another session's sweep that
	// listed the projects before these files were written can mark the
	// cleanup done after the case removed the mark.
	t.Run("claude-background-keeps-a-31-day-old-transcript", func(t *testing.T) {
		claude := filepath.Join(r.e.dataDir, "homes", string(r.e.ada.id), ".claude")
		projects := filepath.Join(claude, "projects", "-cloudfield-keep")
		if err := os.MkdirAll(projects, 0o700); err != nil {
			t.Fatal(err)
		}
		// The expired one proves Claude Code's cleanup ran, and with a
		// period between 31 and 4000 days.
		kept, expired := filepath.Join(projects, "kept.jsonl"), filepath.Join(projects, "expired.jsonl")
		for path, days := range map[string]int{kept: 31, expired: 4000} {
			if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			old := time.Now().AddDate(0, 0, -days)
			if err := os.Chtimes(path, old, old); err != nil {
				t.Fatal(err)
			}
		}
		// Claude Code skips its cleanup while this records a recent one.
		if err := os.Remove(filepath.Join(claude, ".last-cleanup")); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		a := &realAgentRun{srv: r.srv, ctrl: r.ctrl, model: r.model, workspace: string(r.e.ws.ID), agent: "claude", mode: domain.LaunchHeadless, marker: "real-agent-claude-keep"}
		turn := a.marker + "/turn"
		r.model.script(turn, step{command: reportCommand("success", turn)})
		r.launch(t, a, tagged(turn)+" do the scripted step.")
		a.waitFor(ctx, t, "the run to finish", func() bool { return domain.RunStatus(a.get(t).Status).Terminal() })
		a.waitFor(ctx, t, "Claude Code's cleanup to remove the 4000-day-old transcript", func() bool {
			_, err := os.Stat(expired)
			return errors.Is(err, fs.ErrNotExist)
		})
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("Claude Code's cleanup removed the 31-day-old transcript: %v", err)
		}
	})

	t.Run("claude-enhanced-cleared-restore-charges-what-it-adds", func(t *testing.T) {
		t.Parallel()
		a := r.told(ctx, t, realAgent{name: "claude", harness: "claude", ctrl: r.ctrl, ssh: r.sshClient}, "cleared")
		before := a.settledCharge(ctx, t, 0)
		seq := a.get(t).StatusSeq
		if err := a.ctrl.Call(protocol.MethodRunInject, protocol.RunInjectParams{RunID: a.run.ID, Message: "/clear", IdempotencyKey: a.marker + "/clear"}, nil); err != nil {
			t.Fatalf("run.inject /clear: %v", err)
		}
		a.quiet(ctx, t, seq)

		fact, factOutput := a.marker+"/fact", "aether-fact-42"
		r.model.script(fact, step{command: "echo aether-fact-$((6*7))"}, step{command: reportCommand("answered", fact)})
		seq = a.get(t).StatusSeq
		a.inject(t, fact, "run the command, then report.")
		a.waitIdle(ctx, t, seq)

		r.killAgent(ctx, t, a)
		a.waitFor(ctx, t, "the killed agent started again", func() bool { return a.noticed("Agent killed") && a.live() })
		if got := a.get(t); got.ConversationError != "" {
			t.Fatalf("the restarted agent did not restore the conversation: %s", got.ConversationError)
		}
		ask := a.marker + "/ask"
		r.model.script(ask, step{command: reportCommand("answered", ask)})
		seq = a.get(t).StatusSeq
		a.inject(t, ask, "what did the command print?")
		a.waitIdle(ctx, t, seq)
		switch cleared, older := r.model.saw(tagged(ask), factOutput), r.model.saw(tagged(ask), realAgentOutput); {
		case cleared && !older:
			t.Logf("the restore brought back the conversation started by /clear")
		case older && !cleared:
			t.Logf("the restore brought back the conversation from before /clear")
		default:
			t.Errorf("the restored conversation holds the output of the fact %v and of the first command %v, want exactly one", cleared, older)
		}
		a.settledCharge(ctx, t, before)
	})
}

// settledCharge waits until what the run.cost events charged beyond before
// equals the agent cost on the session's row, and returns that cost. Both
// count from the last total that started from zero, so a restore that lost
// the row's baseline charges twice or not at all, and never settles.
func (a *realAgentRun) settledCharge(ctx context.Context, t *testing.T, before float64) float64 {
	t.Helper()
	last := math.NaN()
	deadline := time.Now().Add(time.Minute)
	for {
		charged := a.charged(t) - before
		row, known, err := a.srv.srv.db.RunAgentCost(ctx, domain.RunID(a.run.ID))
		if err != nil {
			t.Fatalf("the session's agent cost: %v", err)
		}
		if known && charged > 0 && math.Abs(charged-row) < 1e-9 && charged == last {
			return row
		}
		if time.Now().After(deadline) {
			t.Fatalf("run.cost events charged %v, and the session's row holds %v (known %v)", charged, row, known)
		}
		last = charged
		time.Sleep(500 * time.Millisecond)
	}
}

// charged sums what a's run.cost events charged.
func (a *realAgentRun) charged(t *testing.T) float64 {
	t.Helper()
	var sum float64
	var after uint64
	for {
		var page protocol.WorkspaceTimelineResult
		if err := a.ctrl.Call(protocol.MethodWorkspaceTimeline, protocol.WorkspaceTimelineParams{
			WorkspaceID: a.workspace, RunID: a.run.ID, Types: []string{string(events.TypeRunCost)}, AfterSeq: after,
		}, &page); err != nil {
			t.Fatalf("workspace.timeline: %v", err)
		}
		for _, ev := range page.Events {
			var p events.RunCostPayload
			if err := json.Unmarshal(ev.Payload, &p); err != nil {
				t.Fatal(err)
			}
			sum += p.CostUSD
		}
		if !page.More {
			return sum
		}
		after = page.NextSeq
	}
}

// quiet waits until a's status moved past after and its agent has no turn
// in flight across two polls: a turn without a report is followed by a
// reminder turn.
func (a *realAgentRun) quiet(ctx context.Context, t *testing.T, after int64) {
	t.Helper()
	last := int64(-1)
	a.waitFor(ctx, t, "the agent to stop working", func() bool {
		seq := a.get(t).StatusSeq
		if _, _, _, busy := a.srv.srv.sched.AgentTurn(domain.RunID(a.run.ID)); busy {
			last = -1
			return false
		}
		settled := seq > after && seq == last
		last = seq
		return settled
	})
}
