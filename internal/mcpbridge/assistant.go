package mcpbridge

import (
	"context"
	"os"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/ops"
)

// AssistantSocketPath is the assistant tool socket inside the assistant's
// own sandbox.
const AssistantSocketPath = "/run/cloudfield-assistant/assistant.sock"

// registerAssistantTools registers the assistant's tools, or with methods
// only those that call nothing else. It lists the reads behind the server's
// assistant-access option, and the actions behind assistant-actions, only
// while the server says each is on. The list is presentation: the tool
// socket refuses those calls itself while it is off.
func registerAssistantTools(srv *mcp.Server, socket string, methods []string, memory, screens bool) {
	call := func(ctx context.Context, method string, params, out any) error {
		return coordtransport.ProtocolError(coordtransport.Call(ctx, socket, method, params, out))
	}
	access := os.Getenv(coordtransport.AssistantAccessEnv) == "1"
	on := func(name string) bool {
		return name == ops.SwitchMemory && memory || name == ops.SwitchScreens && screens
	}
	if len(methods) > 0 {
		ops.RegisterAssistantSet(srv, call, methods, access, on)
		return
	}
	ops.RegisterAssistant(srv, call, access, os.Getenv(coordtransport.AssistantActionsEnv) == "1", on)
	if adapter := os.Getenv(coordtransport.AssistantInstallEnv); adapter != "" {
		mcp.AddTool(srv, &mcp.Tool{
			Name:        "cloudfield_environment_install",
			Description: "Propose a package for future sessions. Set persistent to true. The member must approve the pending card.",
		}, func(ctx context.Context, _ *mcp.CallToolRequest, in tools.InstallRequest) (*mcp.CallToolResult, tools.InstallReply, error) {
			var out tools.InstallReply
			if err := call(ctx, tools.MethodInstall, tools.InstallProposal{InstallRequest: in, Adapter: adapter}, &out); err != nil {
				return failed(err), out, nil
			}
			return nil, out, nil
		})
	}
}
