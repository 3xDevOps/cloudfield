package ops

import (
	"slices"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func sessionControlTools(t *testing.T, f *fakeServer) *mcp.ClientSession {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "cloudfield", Version: "v0"}, nil)
	RegisterAssistant(srv, f.call, true, true, func(string) bool { return false })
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

// TestSessionControlActions: each action of cloudfield_session_control calls
// its method with its params, and only it.
func TestSessionControlActions(t *testing.T) {
	for _, tc := range []struct {
		args   map[string]any
		method string
		params string
	}{
		{map[string]any{"action": "interrupt", "run_id": "run:run-1"}, protocol.MethodRunInterrupt, `{"run_id":"run-1"}`},
		{map[string]any{"action": "set_model", "run_id": "run-1", "model": "sonnet"}, protocol.MethodRunOptionSet, `{"run_id":"run-1","model":"sonnet"}`},
		{map[string]any{"action": "wake", "run_id": "run-1"}, protocol.MethodRunWake, `{"run_id":"run-1"}`},
		{map[string]any{"action": "release", "run_id": "run-1"}, protocol.MethodRunRelease, `{"run_id":"run-1"}`},
		{map[string]any{"action": "cancel_wait", "run_id": "run-1", "wait_id": "w-1"}, protocol.MethodRunWaitCancel, `{"run_id":"run-1","wait_id":"w-1"}`},
		{map[string]any{"action": "cancel_launch", "run_id": "run-9"}, protocol.MethodLaunchWaitingCancel, `{"id":"run-9"}`},
		{map[string]any{"action": "conversation", "run_id": "run-1", "conversation": "new"}, protocol.MethodRunConversation, `{"run_id":"run-1","action":"new"}`},
		{map[string]any{"action": "subsessions", "run_id": "run-1", "subsessions": "default"}, protocol.MethodRunChildrenAllow, `{"run_id":"run-1","children":""}`},
		{map[string]any{"action": "subsessions", "run_id": "run-1", "subsessions": "on"}, protocol.MethodRunChildrenAllow, `{"run_id":"run-1","children":"on"}`},
		{map[string]any{"action": "republish", "run_id": "run-1"}, protocol.MethodRunRepublish, `{"run_id":"run-1"}`},
	} {
		f := newFake(t)
		f.answers[tc.method] = returns(struct{}{})
		run(t, sessionControlTools(t, f), "cloudfield_session_control", tc.args)
		if len(f.calls) != 1 || f.calls[0].method != tc.method || f.calls[0].params != tc.params {
			t.Errorf("%v called %+v, want only %s %s", tc.args, f.calls, tc.method, tc.params)
		}
	}
}

// TestDailySessionToolBytes: cloudfield_session_control's entry on the
// assistant's tool list, measured as TestConnectorToolList measures, is at
// most 1450 bytes.
func TestDailySessionToolBytes(t *testing.T) {
	res, err := sessionControlTools(t, newFake(t)).ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(res.Tools, func(tool *mcp.Tool) bool { return tool.Name == "cloudfield_session_control" })
	if i < 0 {
		t.Fatal("cloudfield_session_control is not listed")
	}
	tool := res.Tools[i]
	size := len(tool.Name) + len(tool.Description) + len(jsonOf(t, tool.InputSchema))
	t.Logf("cloudfield_session_control: %d bytes", size)
	if size > 1450 {
		t.Fatalf("cloudfield_session_control is %d bytes, want at most 1450", size)
	}
}
