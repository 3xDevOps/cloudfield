package scheduler

import (
	"slices"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func TestSwitchAgentOrAccountInEnhancedSession(t *testing.T) {
	t.Parallel()
	e, rt, _ := newFallbackEnv(t, func(cfg *Config) {
		enhancedClaude(cfg)
		cfg.Harnesses["fake"] = HarnessSpec{TUIArgs: []string{"acp-mock"}, ACPArgs: []string{"acp-mock"}}
	})
	e.share(t)
	writeHomeFiles(t, e.adaHome, ".claude/.credentials.json")
	ctx := t.Context()
	run, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "Original task text", "claude", domain.LaunchACP,
		domain.LaunchOptions{Fallback: domain.AccountFallback{Disabled: true}})
	if err != nil {
		t.Fatal(err)
	}
	waitItems(t, e.sched, run.ID, "original turn", turnEnded("end_turn", 1))
	admit := func(begin func() error) error { return begin() }
	if err = e.sched.SwitchAgent(ctx, run.ID, e.member.ID, e.owner.ID, "claude", "", admit); err != nil {
		t.Fatalf("switch account: %v", err)
	}
	afterAccount, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterAccount.AccountMember() != e.owner.ID || afterAccount.Branch != run.Branch || afterAccount.Harness != "claude" {
		t.Fatalf("after account switch: %+v", afterAccount)
	}
	execs := rt.all()
	if methods := execs[len(execs)-1].agent.Methods(); !slices.Contains(methods, acp.AgentMethodSessionResume) {
		t.Fatalf("account switch did not resume: %v", methods)
	}
	if err = e.sched.SwitchAgent(ctx, run.ID, e.member.ID, e.member.ID, "claude", "", admit); err != nil {
		t.Fatalf("switch back to owner account: %v", err)
	}
	if err = e.sched.SwitchAgent(ctx, run.ID, e.member.ID, e.member.ID, "fake", "Keep the prior result", admit); err != nil {
		t.Fatalf("switch agent: %v", err)
	}
	afterAgent, err := e.db.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterAgent.Harness != "fake" || afterAgent.AccountMember() != e.member.ID || afterAgent.Branch != run.Branch || !afterAgent.Fallback.Disabled {
		t.Fatalf("after agent switch: %+v", afterAgent)
	}
	execs = rt.all()
	last := execs[len(execs)-1]
	if methods := last.agent.Methods(); !slices.Contains(methods, acp.AgentMethodSessionNew) || slices.Contains(methods, acp.AgentMethodSessionResume) {
		t.Fatalf("agent switch did not start a new conversation: %v", methods)
	}
	prompts := last.wire.prompts(t)
	if len(prompts) != 1 || prompts[0][0].Text == nil || !strings.Contains(prompts[0][0].Text.Text, "Original task text") ||
		!strings.Contains(prompts[0][0].Text.Text, "Keep the prior result") {
		t.Fatalf("handoff prompts = %+v", prompts)
	}
	segments, err := e.db.ListRunAccountSegments(ctx, run.ID)
	if err != nil || len(segments) != 4 || segments[1].Reason != store.RunAccountSwitchReason || segments[2].Reason != store.RunAccountSwitchReason || segments[3].Reason != store.RunAgentSwitchReason {
		t.Fatalf("account segments = %+v, %v", segments, err)
	}
}
