package grant

import (
	"encoding/json"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// LaunchNeedsCard reports a run.launch that only a card a person approved
// passes: one naming permission_prompts or branch. Params that do not read
// as a launch's are held to a card too; empty params name neither.
func LaunchNeedsCard(method string, params json.RawMessage) bool {
	if method != protocol.MethodRunLaunch || len(params) == 0 {
		return false
	}
	var p protocol.RunLaunchParams
	if json.Unmarshal(params, &p) != nil {
		return true
	}
	return p.PermissionPrompts != "" || p.Branch != ""
}
