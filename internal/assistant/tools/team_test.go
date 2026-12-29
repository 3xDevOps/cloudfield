package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/ops"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// bridgeSession is the assistant's tool list with assistant-access on,
// calling the tool socket sock as the bridge does.
func bridgeSession(t *testing.T, sock string) *mcp.ClientSession {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "cloudfield", Version: "v0"}, nil)
	ops.RegisterAssistant(srv, func(ctx context.Context, method string, params, out any) error {
		return coordtransport.ProtocolError(coordtransport.Call(ctx, sock, method, params, out))
	}, true, false, func(string) bool { return false })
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

// TestTeamTextIsUntrustedAndScreened: the text people and agents wrote in
// question history, side questions and waiting launches reaches the
// assistant under untrusted, and a token in it, such as one in a waiting
// launch's task, reads [secret].
func TestTeamTextIsUntrustedAndScreened(t *testing.T) {
	cs := bridgeSession(t, serveServer(t, &Server{Caller: &cannedCaller{}, Member: "m1", Access: true, AdmitRead: allowReads}))
	for action, text := range map[string]string{
		"questions": "Which database?",
		"side":      "Why this fix?",
		"waiting":   "deploy with",
	} {
		args := map[string]any{"action": action, "workspace_id": "ws-1", "run_id": "run-1"}
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "cloudfield_team_state", Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(res.StructuredContent)
		if res.IsError || strings.Contains(string(raw), "ghp_") || !strings.Contains(string(raw), "[secret]") {
			t.Errorf("%s = %s, want every token screened", action, raw)
			continue
		}
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		var rows []map[string]any
		for _, v := range out {
			list, _ := v.([]any)
			for _, item := range list {
				rows = append(rows, item.(map[string]any))
			}
		}
		if len(rows) == 0 {
			t.Errorf("%s = %s, want rows", action, raw)
			continue
		}
		for _, row := range rows {
			untrusted, _ := json.Marshal(row["untrusted"])
			delete(row, "untrusted")
			outside, _ := json.Marshal(row)
			if !strings.Contains(string(untrusted), text) || strings.Contains(string(outside), text) {
				t.Errorf("%s row %s with untrusted %s, want its text only under untrusted", action, outside, untrusted)
			}
		}
	}
}

// TestWaitingLaunchByIDIsRefusedOnTheSocket: by id the server answers a
// super admin with any member's waiting launch, so the socket refuses
// launch.waiting.list with an id before the call, even from a super
// admin's assistant, and the tool takes no id.
func TestWaitingLaunchByIDIsRefusedOnTheSocket(t *testing.T) {
	fc := &cannedCaller{}
	sock := serveServer(t, &Server{Caller: fc, Member: "admin-1", Access: true, AdmitRead: allowReads})
	err := coordtransport.Call(t.Context(), sock, protocol.MethodLaunchWaitingList, protocol.LaunchWaitingListParams{ID: "run-other"}, nil)
	if rpcCode(t, err) != protocol.CodeInvalidParams {
		t.Fatalf("launch.waiting.list by id = %v, want invalid params", err)
	}
	if got := fc.called(); len(got) != 0 {
		t.Fatalf("launch.waiting.list by id reached the server: %v", got)
	}
	if err = coordtransport.Call(t.Context(), sock, protocol.MethodLaunchWaitingList, struct{}{}, nil); err != nil {
		t.Fatalf("launch.waiting.list = %v", err)
	}
	res, err := bridgeSession(t, sock).CallTool(t.Context(), &mcp.CallToolParams{Name: "cloudfield_team_state", Arguments: map[string]any{"action": "waiting", "id": "run-other"}})
	if err == nil && !res.IsError {
		t.Fatalf("cloudfield_team_state waiting with an id = %+v, want it refused", res.Content)
	}
}
