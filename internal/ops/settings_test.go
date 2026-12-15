package ops

import (
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// accessToolsSession is assistantSession with assistant-access on.
func accessToolsSession(t *testing.T, call Call) *mcp.ClientSession {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "aether", Version: "v0"}, nil)
	RegisterAssistant(srv, call, true)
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

// TestMySettingsReadsEachActionsMethod: each action of aether_my_settings
// calls its one method with only the params that method takes, and
// returns the reply under untrusted, a brief's text clipped.
func TestMySettingsReadsEachActionsMethod(t *testing.T) {
	f := newFake(t)
	f.answers[protocol.MethodMemoryBrief] = returns(protocol.MemoryBriefResult{Text: strings.Repeat("b", maxText+50)})
	f.answers[protocol.MethodGrantGet] = returns(protocol.GrantGetResult{})
	f.answers[protocol.MethodMemberDeviceList] = returns(protocol.MemberDeviceListResult{})
	f.answers[protocol.MethodAgentLoginList] = returns(protocol.AgentLoginListResult{})
	f.answers[protocol.MethodConfigTree] = returns(protocol.ConfigTreeResult{})
	cs := accessToolsSession(t, f.call)
	for action, want := range map[string]struct{ method, params string }{
		"grant":        {protocol.MethodGrantGet, `{"workspace_id":"ws-1"}`},
		"devices":      {protocol.MethodMemberDeviceList, `null`},
		"logins":       {protocol.MethodAgentLoginList, `{"agent":"claude"}`},
		"config_files": {protocol.MethodConfigTree, `{"harness":"claude","path":"agents"}`},
		"brief":        {protocol.MethodMemoryBrief, `{"workspace_id":"ws-1"}`},
	} {
		_, out := run(t, cs, "aether_my_settings", map[string]any{"action": action, "workspace_id": "ws-1", "agent": "claude", "harness": "claude", "path": "agents"})
		if got := called(f, want.method); len(got) != 1 || got[0].params != want.params {
			t.Errorf("%s called %s with %+v, want %s", action, want.method, got, want.params)
		}
		if _, ok := out["untrusted"]; !ok {
			t.Errorf("%s = %v, want the reply under untrusted", action, out)
		}
	}
	_, out := run(t, cs, "aether_my_settings", map[string]any{"action": "brief", "workspace_id": "ws-1"})
	if text := jsonOf(t, out["untrusted"]); strings.Count(text, "b") > maxText+5 || !strings.Contains(text, "…") {
		t.Fatalf("brief = %s, want its text clipped", text)
	}
}
