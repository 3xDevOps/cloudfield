package ops

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

var dailyLaunchFields = []string{"effort", "branch", "permission_prompts"}

func launchInput(t *testing.T, tools []*mcp.Tool) map[string]any {
	t.Helper()
	i := slices.IndexFunc(tools, func(tool *mcp.Tool) bool { return tool.Name == "cloudfield_launch_session" })
	if i < 0 {
		t.Fatal("cloudfield_launch_session is not listed")
	}
	var schema struct {
		Properties map[string]any `json:"properties"`
	}
	if err := json.Unmarshal([]byte(jsonOf(t, tools[i].InputSchema)), &schema); err != nil {
		t.Fatal(err)
	}
	return schema.Properties
}

func dailyAssistantSession(t *testing.T, call Call, actions bool) *mcp.ClientSession {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "cloudfield", Version: "v0"}, nil)
	RegisterAssistant(srv, call, true, actions, func(string) bool { return false })
	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(t.Context(), st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil).Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// TestDailyLaunchSwitchOff: the assistant's launch tool takes effort,
// branch and permission_prompts only while assistant-actions is on, and
// passes each to run.launch; with it off they are neither listed nor
// accepted, and a connector's launch tool lists no effort.
func TestDailyLaunchSwitchOff(t *testing.T) {
	for _, c := range []struct{ access, actions bool }{{false, false}, {true, false}, {false, true}} {
		props := launchInput(t, assistantTools(t, c.access, c.actions))
		for _, field := range dailyLaunchFields {
			if _, ok := props[field]; ok {
				t.Fatalf("with access %v and actions %v the assistant's launch lists %s", c.access, c.actions, field)
			}
		}
	}
	props := launchInput(t, assistantTools(t, true, true))
	for _, field := range dailyLaunchFields {
		if _, ok := props[field]; !ok {
			t.Fatalf("with both options on the assistant's launch does not list %s", field)
		}
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "cloudfield", Version: "v0"}, nil)
	RegisterConnector(srv, func(context.Context, string, any, any) error { return nil }, func(Scope) bool { return true }, nil)
	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(t.Context(), st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil).Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	listed, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := launchInput(t, listed.Tools)["effort"]; ok {
		t.Fatal("a connector's launch lists effort")
	}

	args := map[string]any{"workspace_id": "ws-1", "harness": "claude", "task": "t", "effort": "high", "branch": " fix/login-flake ", "permission_prompts": "allow"}
	f := newFake(t)
	f.answers[protocol.MethodServerInfo] = returns(protocol.ServerInfoResult{Features: []string{protocol.FeatureAutoAllow}})
	f.answers[protocol.MethodRunLaunch] = returns(protocol.RunLaunchResult{Run: protocol.Run{ID: "run-9", Status: "queued"}})
	if text, _, failed := try(t, dailyAssistantSession(t, f.call, false), "cloudfield_launch_session", args); !failed || len(called(f, protocol.MethodRunLaunch)) != 0 {
		t.Fatalf("launch with the daily fields while actions are off = %q, run.launch %v", text, called(f, protocol.MethodRunLaunch))
	}
	run(t, dailyAssistantSession(t, f.call, true), "cloudfield_launch_session", args)
	launches := called(f, protocol.MethodRunLaunch)
	if len(launches) != 1 {
		t.Fatalf("run.launch calls = %v", launches)
	}
	var p protocol.RunLaunchParams
	if err := json.Unmarshal([]byte(launches[0].params), &p); err != nil {
		t.Fatal(err)
	}
	if p.Effort != "high" || p.Branch != "fix/login-flake" || p.PermissionPrompts != protocol.PermissionPromptsAllow {
		t.Fatalf("run.launch params = %+v", p)
	}
}

// TestDailyLaunchPromptsNeedServerFeature: the assistant's launch with
// permission_prompts is refused before any card on a server without
// Always allow.
func TestDailyLaunchPromptsNeedServerFeature(t *testing.T) {
	f := newFake(t)
	f.answers[protocol.MethodRunLaunch] = returns(protocol.RunLaunchResult{Run: protocol.Run{ID: "run-9", Status: "queued"}})
	text, _, failed := try(t, dailyAssistantSession(t, f.call, true), "cloudfield_launch_session",
		map[string]any{"workspace_id": "ws-1", "harness": "claude", "task": "t", "permission_prompts": "allow"})
	if !failed || !strings.Contains(text, "has no Always allow") || len(called(f, protocol.MethodRunLaunch)) != 0 {
		t.Fatalf("permission_prompts on a server without Always allow = %q, run.launch %v", text, called(f, protocol.MethodRunLaunch))
	}
}

// TestAssistantLaunchRejectsBlankBranchBeforeRules: a branch of only
// spaces is refused before anything reaches run.launch, never read as no
// branch.
func TestAssistantLaunchRejectsBlankBranchBeforeRules(t *testing.T) {
	f := newFake(t)
	f.answers[protocol.MethodRunLaunch] = returns(protocol.RunLaunchResult{Run: protocol.Run{ID: "run-9", Status: "queued"}})
	text, _, failed := try(t, dailyAssistantSession(t, f.call, true), "cloudfield_launch_session",
		map[string]any{"workspace_id": "ws-1", "harness": "claude", "task": "t", "branch": " \t "})
	if !failed || !strings.Contains(text, "branch is blank") || len(called(f, protocol.MethodRunLaunch)) != 0 {
		t.Fatalf("launch with a blank branch = %q, run.launch %v", text, called(f, protocol.MethodRunLaunch))
	}
}

// TestLaunchHonorsExplicitEffort: a launch naming an effort is never
// answered with a recent session of another effort, and a template launch
// refuses an effort rather than dropping it.
func TestLaunchHonorsExplicitEffort(t *testing.T) {
	f := newFake(t)
	recent := testRun
	recent.Effort, recent.CreatedAt = "low", time.Now().UTC().Add(-10*time.Second).Format(time.RFC3339)
	f.answers[protocol.MethodRunList] = returns(protocol.RunListResult{Runs: []protocol.Run{recent}})
	f.answers[protocol.MethodRunLaunch] = returns(protocol.RunLaunchResult{Run: protocol.Run{ID: "run-9", Status: "queued"}})
	cs := dailyAssistantSession(t, f.call, true)
	args := map[string]any{"workspace_id": "ws-1", "harness": "claude", "task": testRun.Task, "effort": "high"}
	if _, out := run(t, cs, "cloudfield_launch_session", args); out["run_id"] != "run-9" {
		t.Fatalf("the same task at effort high after one at low = %v, want a new session", out)
	}
	args["effort"] = "low"
	if _, out := run(t, cs, "cloudfield_launch_session", args); out["duplicate"] != true {
		t.Fatalf("the same task at the same effort = %v, want the first session", out)
	}
	text, _, failed := try(t, cs, "cloudfield_launch_session", map[string]any{"workspace_id": "ws-1", "template": "triage", "effort": "high"})
	if !failed || !strings.Contains(text, "so effort cannot be given") {
		t.Fatalf("template launch with an effort = %q, want it refused naming effort", text)
	}
}
