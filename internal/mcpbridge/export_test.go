package mcpbridge

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// No tool of the bridge, in a session or for the assistant, exports or
// imports a member's preferences and notes, or their sign-ins: calling
// every tool never sends any of the methods, even to a socket that would
// serve it.
func TestBridgeToolsNeverExport(t *testing.T) {
	status, err := json.Marshal(protocol.CoordStatusResult{RunID: "run-self", Capabilities: []string{protocol.MethodChildOptions}})
	if err != nil {
		t.Fatal(err)
	}
	coord := newFakeCoord(t, func(req protocol.Request) protocol.Response {
		if req.Method == protocol.MethodCoordStatus {
			return protocol.Response{Result: status}
		}
		return protocol.Response{Error: &protocol.Error{Code: protocol.CodeInvalidParams, Message: "refused in this test"}}
	})
	rpc := &rpcServer{answers: map[string]any{protocol.MethodMemberExport: protocol.MemberExportResult{}, protocol.MethodMemberImport: protocol.MemberImportResult{},
		protocol.MethodMemberSignInsExport: protocol.MemberSignInsExportResult{}, protocol.MethodMemberSignInsImport: protocol.MemberSignInsImportResult{}}}
	for name, cs := range map[string]*mcp.ClientSession{
		"session": session(t, coord.path, nil),
		"assistant": assistantSession(t, rpc, func(context.Context, protocol.AssistantConfirmation) error {
			return errors.New("declined in this test")
		}),
	} {
		tools, err := cs.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tool := range tools.Tools {
			if _, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tool.Name, Arguments: map[string]any{}}); err != nil {
				t.Fatalf("%s tool %s: %v", name, tool.Name, err)
			}
		}
	}
	for _, method := range []string{protocol.MethodMemberExport, protocol.MethodMemberImport, protocol.MethodMemberSignInsExport, protocol.MethodMemberSignInsImport} {
		for _, req := range coord.seen() {
			if req.Method == method {
				t.Fatalf("a session tool sent %s", req.Method)
			}
		}
		if got := rpc.called(method); len(got) != 0 {
			t.Fatalf("an assistant tool sent %s: %v", method, got)
		}
	}
}
