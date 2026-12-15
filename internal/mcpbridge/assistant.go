package mcpbridge

import (
	"context"
	"os"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/3xDevOps/cloudfield/internal/coordtransport"
	"github.com/3xDevOps/cloudfield/internal/ops"
)

// AssistantSocketPath is the assistant tool socket inside the assistant's
// own sandbox.
const AssistantSocketPath = "/run/aether-assistant/assistant.sock"

// registerAssistantTools registers the assistant's tools, or with methods
// only those that call nothing else. It lists the reads behind the server's
// assistant-access option only while the server says it is on. The list is
// presentation: the tool socket refuses those reads itself while it is off.
func registerAssistantTools(srv *mcp.Server, socket string, methods []string) {
	call := func(ctx context.Context, method string, params, out any) error {
		return coordtransport.ProtocolError(coordtransport.Call(ctx, socket, method, params, out))
	}
	access := os.Getenv(coordtransport.AssistantAccessEnv) == "1"
	if len(methods) > 0 {
		ops.RegisterAssistantSet(srv, call, methods, access)
		return
	}
	ops.RegisterAssistant(srv, call, access)
}
