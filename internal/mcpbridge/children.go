package mcpbridge

import (
	"context"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/coordhooks"
	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type childStartInput struct {
	Harness        string `json:"harness" jsonschema:"agent from cloudfield_subsession_options"`
	Model          string `json:"model,omitempty" jsonschema:"model id; empty keeps the agent's default"`
	Mode           string `json:"mode,omitempty" jsonschema:"standard, enhanced or background; empty picks enhanced where installed, else standard, or background where mail cannot wake the agent in standard"`
	Purpose        string `json:"purpose" jsonschema:"3-8 words shown in the dashboard, e.g. adversarial review of auth change"`
	Task           string `json:"task" jsonschema:"everything the child needs: it sees only this text and your last commit"`
	IdempotencyKey string `json:"idempotency_key" jsonschema:"a stable key you choose; a retry with the same key returns the first receipt"`
}

// registerChildTools adds the child-run tools when this run's server offers
// child runs at all; the server still refuses a start it does not allow.
func registerChildTools(ctx context.Context, srv *mcp.Server, socket string) {
	var status protocol.CoordStatusResult
	if err := coordtransport.Call(ctx, socket, protocol.MethodCoordStatus, nil, &status); err != nil ||
		!slices.Contains(status.Capabilities, protocol.MethodChildOptions) {
		return
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name: "cloudfield_subsession_options",
		Description: "Whether this session may start subsessions, why not, the tree's limits and usage, and each agent a subsession may use with its state: ready, exhausted, not-installed, not-signed-in or off (the owner turned it off for subsessions). " +
			"Call it once before cloudfield_subsession_start, and again only after an error. Pass harness to list that agent's models.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in protocol.ChildOptionsParams) (*mcp.CallToolResult, protocol.ChildOptionsResult, error) {
		var out protocol.ChildOptionsResult
		if err := coordtransport.Call(ctx, socket, protocol.MethodChildOptions, in, &out); err != nil {
			return failed(err), out, nil
		}
		return nil, out, nil
	})
	mcp.AddTool(srv, &mcp.Tool{
		Name: "cloudfield_subsession_start",
		Description: "Start a subsession: a separate Cloudfield session with a fresh context and its own sandbox and branch from your last published commit (commit first), on any installed agent and model. It runs on the owner's account and keeps the parent's login for the same agent. An agent does not choose or name a login. " +
			coordhooks.OneSessionRule + " " + coordhooks.ReviewerRule + " " + coordhooks.SubsessionRule + " " +
			"The subsession sees only task: state the goal, the files it owns and must not touch, how to verify and what to report, with repository-relative paths. Its report arrives in cloudfield_inbox and wakes you; follow the receipt's next. A subsession cannot start subsessions. " +
			"Honor the number of subsessions and the agents the user asks for. A retry with the same idempotency_key returns the first receipt.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in childStartInput) (*mcp.CallToolResult, protocol.ChildReceipt, error) {
		var out protocol.ChildReceipt
		if err := coordtransport.Call(ctx, socket, protocol.MethodChildStart, in, &out); err != nil {
			return failed(err), out, nil
		}
		return nil, out, nil
	})
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "cloudfield_subsessions",
		Description: "List your subsessions, or one by run_id, with state, latest report, branch and the account it runs on. Message a subsession with cloudfield_send, unless it has an ended_at: its session is over and reads no mail.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in protocol.ChildListParams) (*mcp.CallToolResult, protocol.ChildListResult, error) {
		out := protocol.ChildListResult{Children: []protocol.Child{}}
		if err := coordtransport.Call(ctx, socket, protocol.MethodChildList, in, &out); err != nil {
			return failed(err), out, nil
		}
		return nil, out, nil
	})
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "cloudfield_subsession_cancel",
		Description: "Stop one of your subsessions, or drop it from the queue.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in protocol.ChildRunParams) (*mcp.CallToolResult, protocol.Child, error) {
		var out protocol.Child
		if err := coordtransport.Call(ctx, socket, protocol.MethodChildCancel, in, &out); err != nil {
			return failed(err), out, nil
		}
		return nil, out, nil
	})
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "cloudfield_subsession_discard",
		Description: "Delete the checkout Cloudfield keeps for one of your ended subsessions, with the work in it that no branch holds. This cannot be undone.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in protocol.ChildRunParams) (*mcp.CallToolResult, protocol.ChildDiscardResult, error) {
		out := protocol.ChildDiscardResult{Discarded: []protocol.ChildKept{}}
		if err := coordtransport.Call(ctx, socket, protocol.MethodChildDiscard, in, &out); err != nil {
			return failed(err), out, nil
		}
		return nil, out, nil
	})
}
