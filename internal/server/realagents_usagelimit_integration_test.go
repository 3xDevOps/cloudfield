//go:build integration

package server

import (
	"context"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// TestIntegrationRealCodexEnhancedUsageLimit: the model answers Enhanced
// Codex with a 429 whose error type is usage_limit_reached, which the real
// adapter returns from session/prompt as a usageLimitExceeded error, and
// Aether reads as the member's usage limit. Ada has no second login, so the
// run stays on her account and ends with the limit as its reason.
func TestIntegrationRealCodexEnhancedUsageLimit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	r := startRealAgents(ctx, t, nil)
	a := &realAgentRun{srv: r.srv, ctrl: r.ctrl, model: r.model, workspace: string(r.e.ws.ID), agent: "codex", mode: domain.LaunchACP, marker: "real-agent-codex-enhanced-limit"}
	turn := a.marker + "/turn"
	r.model.script(turn, step{limit: true})
	r.launch(t, a, tagged(turn)+" do the scripted step.")
	const want = "Usage limit reached on Ada's account; no other account is shared to fall back on"
	a.waitFor(ctx, t, "the usage limit in the run", func() bool { return a.get(t).Reason == want })
	if run := a.get(t); !needsYou(run) {
		t.Errorf("run %s/%s (%s) does not need you, want it to", run.Status, run.Activity, run.Reason)
	}
}
