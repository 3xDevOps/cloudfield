package ops

import (
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// RegisterAssistantSet adds to srv the assistant's ops that call only
// methods, whose switch is on and that are not behind assistant-actions or
// assistant-memory or assistant-screens, for a turn the Assistant started on its own, which is
// offered just those, without the fields behind assistant-actions.
func RegisterAssistantSet(srv *mcp.Server, call Call, methods []string, access bool, on func(name string) bool) {
	register(srv, Assistant, call, nil, access, false, true, func(o Op) bool {
		return o.Tier != TierNone && (access || !o.Access) && !o.Daily && o.Switch != SwitchMemory && o.Switch != SwitchScreens && (o.Switch == "" || on(o.Switch)) &&
			!slices.ContainsFunc(o.Methods, func(m string) bool { return !slices.Contains(methods, m) })
	})
}
