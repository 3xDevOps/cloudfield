package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// TestDailyLaunchCardOnlyNeverPassedByRuleOrAutoApproval: a launch naming
// permission_prompts or branch raises its card although a saved rule
// covers the same launch without them and auto-approval is on, and its
// card offers no rule.
func TestDailyLaunchCardOnlyNeverPassedByRuleOrAutoApproval(t *testing.T) {
	svc, m, db, sock := newDailyRuleService(t)
	plain := protocol.RunLaunchParams{WorkspaceID: "ws-1", Harness: "claude", Mode: "acp", NoFallback: true, Task: "fix the login flake"}
	c, done := card(t, svc, sock, m, protocol.MethodRunLaunch, plain)
	if _, err := svc.ApproveAlways(t.Context(), "m1", c.ID); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
	db.settings["m1"] = store.AssistantSettings{AutoApprove: true}
	for name, change := range map[string]func(*protocol.RunLaunchParams){
		"permission_prompts allow": func(p *protocol.RunLaunchParams) { p.PermissionPrompts = protocol.PermissionPromptsAllow },
		"permission_prompts ask":   func(p *protocol.RunLaunchParams) { p.PermissionPrompts = protocol.PermissionPromptsAsk },
		"branch":                   func(p *protocol.RunLaunchParams) { p.Branch = "fix/login-flake" },
	} {
		p := plain
		change(&p)
		c, done := card(t, svc, sock, m, protocol.MethodRunLaunch, p)
		if c.Rule != nil {
			t.Errorf("%s: card offers %+v, want no rule", name, c.Rule)
		}
		raw, _ := json.Marshal(p)
		if _, ok := svc.ruleKey(t.Context(), m, protocol.AssistantConfirmation{Method: protocol.MethodRunLaunch, Params: raw}); ok {
			t.Errorf("%s: ruleKey offers a rule", name)
		}
		if svc.autoApprovable(protocol.AssistantConfirmation{Method: protocol.MethodRunLaunch, Params: raw}) {
			t.Errorf("%s: auto-approvable", name)
		}
		if err := svc.Confirm(t.Context(), "m1", c.ID, false); err != nil {
			t.Fatal(err)
		}
		if err := wait(t, done); err == nil {
			t.Errorf("%s: declined card's call passed", name)
		}
	}
}

// TestDailyCardOffersNoRule: a launch whose card has a daily payload raises
// that card although a saved rule covers the same launch without it, the
// card offers no rule, and saving one from it is refused.
func TestDailyCardOffersNoRule(t *testing.T) {
	svc, m, _, sock := newDailyRuleService(t)
	plain := protocol.RunLaunchParams{WorkspaceID: "ws-1", Harness: "claude", Mode: "acp", NoFallback: true, Task: "fix the login flake"}
	c, done := card(t, svc, sock, m, protocol.MethodRunLaunch, plain)
	if _, err := svc.ApproveAlways(t.Context(), "m1", c.ID); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
	linked := plain
	linked.LinearIssueURL = "https://linear.app/example/issue/ENG-12"
	c, done = card(t, svc, sock, m, protocol.MethodRunLaunch, linked)
	if c.Daily == nil || c.Rule != nil {
		t.Fatalf("card daily = %+v, rule = %+v; want a daily card offering no rule", c.Daily, c.Rule)
	}
	if _, err := svc.ApproveAlways(t.Context(), "m1", c.ID); !errors.Is(err, ErrNoRule) {
		t.Fatalf("always approve on a daily card = %v, want %v", err, ErrNoRule)
	}
	if err := svc.Confirm(t.Context(), "m1", c.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, done); err == nil {
		t.Fatal("declined daily card's call passed")
	}
}

// TestDailyLaunchEffortKeepsRuleKey:a launch naming effort alone stays
// one a rule whose key names that effort passes.
func TestDailyLaunchEffortKeepsRuleKey(t *testing.T) {
	svc, m, _, sock := newDailyRuleService(t)
	launch := protocol.RunLaunchParams{WorkspaceID: "ws-1", Harness: "claude", Mode: "acp", NoFallback: true, Effort: "high", Task: "fix the login flake"}
	c, done := card(t, svc, sock, m, protocol.MethodRunLaunch, launch)
	if c.Rule == nil || c.Rule.Key.Effort != "high" {
		t.Fatalf("card rule = %+v, want one keyed on effort high", c.Rule)
	}
	if _, err := svc.ApproveAlways(t.Context(), "m1", c.ID); err != nil {
		t.Fatal(err)
	}
	if err := wait(t, done); err != nil {
		t.Fatal(err)
	}
	launch.Task = "another task"
	if err := callTool(t, svc, sock, m, protocol.MethodRunLaunch, launch, false, false); err != nil {
		t.Fatalf("launch with the same effort under its rule = %v", err)
	}
	launch.Effort = "low"
	if err := callTool(t, svc, sock, m, protocol.MethodRunLaunch, launch, true, false); err == nil {
		t.Fatal("launch with another effort passed without its card")
	}
}

// newDailyRuleService is newRuleService on a server with assistant-access
// and assistant-actions on.
// launchAgents answers agent.list with Claude Code and its effort levels.
type launchAgents struct{ *ruleServer }

func (f launchAgents) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if method == protocol.MethodAgentList {
		return json.RawMessage(`{"agents":[{"name":"claude","display_name":"Claude Code","effort_levels":["low","medium","high"]}]}`), nil
	}
	return f.ruleServer.Call(ctx, method, params)
}

func newDailyRuleService(t *testing.T) (*Service, *member, *memStore, string) {
	t.Helper()
	db := newMemStore()
	svc := New(Config{Dir: t.TempDir(), Store: db, Host: &fakeHost{}, Access: true, Actions: true})
	t.Cleanup(func() { _ = svc.Close() })
	m := inTurn(svc.member("m1"))
	fake := launchAgents{&ruleServer{gone: map[string]bool{}, broken: map[string]bool{}}}
	svc.cfg.Caller = func(domain.MemberID) tools.Caller { return fake }
	srv := svc.toolServer(m)
	srv.Caller = actionCaller{Caller: fake, s: svc, m: m}
	sock := filepath.Join(t.TempDir(), "a.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	return svc, m, db, sock
}

// TestCardOnlyLaunchRuleFollowsTheSwitch: auto-approval and approval rules
// take a launch naming branch or permission_prompts as any launch while
// assistant-actions is off, and never while it is on.
func TestCardOnlyLaunchRuleFollowsTheSwitch(t *testing.T) {
	raw, _ := json.Marshal(protocol.RunLaunchParams{WorkspaceID: "ws-1", Harness: "claude", Branch: "fix/login-flake", PermissionPrompts: protocol.PermissionPromptsAllow})
	c := protocol.AssistantConfirmation{Method: protocol.MethodRunLaunch, Params: raw}
	off, _, _ := newActionService(t)
	on, _, _, _ := newDailyRuleService(t)
	if !off.autoApprovable(c) || on.autoApprovable(c) {
		t.Fatalf("auto-approvable with the option off = %v, on = %v; want true, false", off.autoApprovable(c), on.autoApprovable(c))
	}
}
