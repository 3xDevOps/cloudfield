package mcpbridge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/3xDevOps/cloudfield/internal/coordhooks"
	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// Tests name the command themselves, whatever container runs them.
func init() { newCLIPath = "" }

// The bridge's instructions and tool descriptions name the command the
// container has: the new name only where its path is an executable file.
func TestBridgeNamesTheContainersCommand(t *testing.T) {
	t.Setenv(coordtransport.RoleCardEnv, "")
	status, err := json.Marshal(protocol.CoordStatusResult{RunID: "run-self", Capabilities: []string{protocol.MethodCoordReport, protocol.MethodCoordSend}})
	if err != nil {
		t.Fatal(err)
	}
	fake := newFakeCoord(t, func(protocol.Request) protocol.Response { return protocol.Response{Result: status} })
	exe := filepath.Join(t.TempDir(), coordhooks.NewCLI)
	if err := os.WriteFile(exe, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { newCLIPath = "" })
	for _, tc := range []struct{ path, want, other string }{
		{"", coordhooks.OldCLI, coordhooks.NewCLI},
		{exe, coordhooks.NewCLI, coordhooks.OldCLI},
	} {
		newCLIPath = tc.path
		cs := session(t, fake.path, nil)
		text := cs.InitializeResult().Instructions
		tools, err := cs.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tool := range tools.Tools {
			text += "\n" + tool.Description
		}
		if !strings.Contains(text, "`"+tc.want+" skill`") || strings.Contains(text, tc.other) {
			t.Errorf("with the new path at %q the bridge does not name only %s:\n%s", tc.path, tc.want, text)
		}
	}
}

// The server names the command the caller's container has where it writes
// an error, so the bridge returns the error as written, also in a container
// with the new path: a branch or a session's reason that contains the old
// name is quoted text, and a person's words that mention the command stay
// theirs.
func TestBridgeErrorsAreReturnedAsWritten(t *testing.T) {
	exe := filepath.Join(t.TempDir(), coordhooks.NewCLI)
	if err := os.WriteFile(exe, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	newCLIPath = exe
	t.Cleanup(func() { newCLIPath = "" })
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
