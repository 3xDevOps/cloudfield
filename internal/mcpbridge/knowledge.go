package mcpbridge

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

const (
	toolKnowledgeSearch  = "cloudfield_knowledge_search"
	toolKnowledgePropose = "cloudfield_knowledge_propose"
)

// unlistedTools answer a call but stay out of tools/list until Release 1 of
// the knowledge layer is on.
var unlistedTools = []string{toolKnowledgeSearch, toolKnowledgePropose}

type knowledgeSearchInput struct {
	Query string `json:"query,omitempty" jsonschema:"words matched against active items' titles, bodies and cited files, best first; omit to list the newest active items"`
	ID    string `json:"id,omitempty" jsonschema:"an item id: return that item and its versions; the other fields are then ignored"`
	Type  string `json:"type,omitempty" jsonschema:"only items of this type"`
}

type knowledgeSearchOutput struct {
	Items    []protocol.KnowledgeItem    `json:"items"`
	Versions []protocol.KnowledgeVersion `json:"versions,omitempty"`
}

type knowledgeProposeInput struct {
	Text      string `json:"text" jsonschema:"the rule, at most 2048 bytes; its first line is its title"`
	Scope     string `json:"scope,omitempty" jsonschema:"run: this session only; member: your owner's sessions; workspace when omitted; repository or path with ref"`
	Ref       string `json:"ref,omitempty" jsonschema:"the repository, or newline-joined path globs, a repository or path scope names"`
	ExpiresIn *int   `json:"expires_in_minutes,omitempty" jsonschema:"set to make it a directive that expires after this many minutes, 1 to 1440"`
}

func registerKnowledgeTools(srv *mcp.Server, socket string) error {
	search, err := jsonschema.For[knowledgeSearchInput](nil)
	if err != nil {
		return err
	}
	search.Properties["type"].Enum = []any{"rule", "knowledge", "lesson", "decision"}
	propose, err := jsonschema.For[knowledgeProposeInput](nil)
	if err != nil {
		return err
	}
	propose.Properties["scope"].Enum = []any{"run", "member", "workspace", "repository", "path"}

	mcp.AddTool(srv, &mcp.Tool{
		Name:        toolKnowledgeSearch,
		Description: "Search the workspace's active rules and team knowledge, or show one item with its versions. A rule you proposed is not listed until a person makes it active; pass its id to show it.",
		InputSchema: search,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in knowledgeSearchInput) (*mcp.CallToolResult, knowledgeSearchOutput, error) {
		out := knowledgeSearchOutput{Items: []protocol.KnowledgeItem{}}
		if in.ID != "" {
			var shown protocol.KnowledgeShowResult
			if err := coordtransport.Call(ctx, socket, protocol.MethodKnowledgeShow, protocol.KnowledgeShowParams{ID: in.ID}, &shown); err != nil {
				return failed(err), out, nil
			}
			out.Items, out.Versions = []protocol.KnowledgeItem{shown.Item}, shown.Versions
			return nil, out, nil
		}
		var found protocol.KnowledgeListResult
		var err error
		if in.Query == "" {
			err = coordtransport.Call(ctx, socket, protocol.MethodKnowledgeList, protocol.KnowledgeListParams{Type: in.Type}, &found)
		} else {
			err = coordtransport.Call(ctx, socket, protocol.MethodKnowledgeSearch, protocol.KnowledgeSearchParams{Words: in.Query, Type: in.Type}, &found)
		}
		if err != nil {
			return failed(err), out, nil
		}
		if found.Items != nil {
			out.Items = found.Items
		}
		return nil, out, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name: toolKnowledgePropose,
		Description: "Propose a rule every session in its scope would follow, or a directive that expires. It stays a proposal until a person makes it active: " +
			"members who read the workspace see it, and no other session does; the server refuses text holding a secret.",
		InputSchema: propose,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in knowledgeProposeInput) (*mcp.CallToolResult, protocol.KnowledgeItemResult, error) {
		p := protocol.KnowledgeWriteParams{Type: "rule", Text: in.Text, Scope: in.Scope, ScopeRef: in.Ref}
		if in.ExpiresIn != nil {
			if *in.ExpiresIn < 1 || *in.ExpiresIn > 1440 {
				return failed(&protocol.Error{Code: protocol.CodeInvalidParams, Message: fmt.Sprintf("expires_in_minutes is %d; a directive expires after 1 to 1440 minutes, or omit it for a rule that does not expire", *in.ExpiresIn)}), protocol.KnowledgeItemResult{}, nil
			}
			t := time.Now().Add(time.Duration(*in.ExpiresIn) * time.Minute).UTC()
			p.Directive, p.ExpiresAt = true, &t
		}
		var out protocol.KnowledgeItemResult
		if err := coordtransport.Call(ctx, socket, protocol.MethodKnowledgePropose, p, &out); err != nil {
			return failed(err), out, nil
		}
		return nil, out, nil
	})

	srv.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			res, err := next(ctx, method, req)
			if list, ok := res.(*mcp.ListToolsResult); ok && err == nil {
				list.Tools = slices.DeleteFunc(list.Tools, func(t *mcp.Tool) bool { return slices.Contains(unlistedTools, t.Name) })
			}
			return res, err
		}
	})
	return nil
}
