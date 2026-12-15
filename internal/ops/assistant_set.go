package ops

import (
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// RegisterAssistantSet adds to srv the assistant's ops that call only
// methods, for a turn the Assistant started on its own, which is offered
// just those.
func RegisterAssistantSet(srv *mcp.Server, call Call, methods []string, access bool) {
	register(srv, Assistant, call, nil, access, true, func(o Op) bool {
		return o.Tier != TierNone && (access || !o.Access) &&
			!slices.ContainsFunc(o.Methods, func(m string) bool { return !slices.Contains(methods, m) })
	})
}
