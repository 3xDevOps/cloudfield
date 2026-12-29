package mcpbridge

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestBridgeNamesCommand(t *testing.T) {
	t.Setenv(coordtransport.RoleCardEnv, "")
	status, err := json.Marshal(protocol.CoordStatusResult{RunID: "run-self", Capabilities: []string{protocol.MethodCoordReport, protocol.MethodCoordSend}})
	if err != nil {
		t.Fatal(err)
	}
	fake := newFakeCoord(t, func(protocol.Request) protocol.Response { return protocol.Response{Result: status} })
	cs := session(t, fake.path, nil)
	if text := cs.InitializeResult().Instructions; !strings.Contains(text, "`cloudfield-internal skill`") {
		t.Errorf("missing command in instructions: %s", text)
	}
	tools, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{toolStatus: "`cloudfield-internal skill`", toolSend: "`cloudfield-internal inbox`", toolReport: "`cloudfield-internal skill`"}
	for _, tool := range tools.Tools {
		if command, ok := want[tool.Name]; ok && strings.Contains(tool.Description, command) {
			delete(want, tool.Name)
		}
	}
	if len(want) != 0 {
		t.Errorf("missing commands in tool descriptions: %v", want)
	}
}

func TestBridgeErrorsAreReturnedAsWritten(t *testing.T) {
	for _, message := range []string{
		"coord.send: session run-b has finished (completed) and reads no mail. Its work is on branch cloudfield/run-read-cloudfield-internal-skill-befor-4vwawg: " +
			"its owner can launch a session on that branch; its parent session fetches that work with `cloudfield-internal subsession fetch --run-id run-b`, merges it and starts a new subsession",
		"coord.send: session run-b has finished (failed: the task says run cloudfield-internal skill first) and reads no mail",
	} {
		fake := newFakeCoord(t, func(protocol.Request) protocol.Response {
			return protocol.Response{Error: &protocol.Error{Code: protocol.CodeUnavailable, Message: message}}
		})
		res, err := session(t, fake.path, nil).CallTool(t.Context(), &mcp.CallToolParams{Name: toolSend, Arguments: map[string]any{"to_run_id": "run-b", "body": "hi", "idempotency_key": "k-1"}})
		if err != nil || !res.IsError {
			t.Fatalf("send = %+v, %v; want a tool error", res, err)
		}
		if text := res.Content[0].(*mcp.TextContent).Text; !strings.Contains(text, message) {
			t.Errorf("the bridge returned %q, want the server's error as written", text)
		}
	}
}
