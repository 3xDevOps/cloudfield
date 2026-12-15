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

// registerAssistantTools lists the reads behind the server's
// assistant-access option, and the actions behind assistant-actions, only
// while the server says each is on. The list is presentation: the tool
// socket refuses those calls itself while it is off.
func registerAssistantTools(srv *mcp.Server, socket string, memory bool) {
	ops.RegisterAssistant(srv, func(ctx context.Context, method string, params, out any) error {
		return coordtransport.ProtocolError(coordtransport.Call(ctx, socket, method, params, out))
	}, os.Getenv(coordtransport.AssistantAccessEnv) == "1", os.Getenv(coordtransport.AssistantActionsEnv) == "1",
		func(name string) bool { return name == ops.SwitchMemory && memory })
}
